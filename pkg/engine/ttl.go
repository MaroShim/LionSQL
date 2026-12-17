package engine

import (
	"errors"
	"strings"
	"sync/atomic"
	"time"

	"lionsql/pkg/replication"
	"lionsql/pkg/storage"
)

const (
	defaultTTLSweepInterval = 5 * time.Second
	defaultTTLSweepBatch    = 1000
	ttlCompactThreshold     = int64(10000)
)

type ttlSessionWrapper struct {
	storage.Session
	cs *ClientSession
}

func (w *ttlSessionWrapper) BeginTx(opts storage.TxOptions) (storage.Transaction, error) {
	tx, err := w.Session.BeginTx(opts)
	if err != nil {
		return nil, err
	}
	return wrapSessionTx(w.cs, tx), nil
}

func wrapSessionForTTL(cs *ClientSession, sess storage.Session) storage.Session {
	if sess == nil {
		return nil
	}
	return &ttlSessionWrapper{Session: sess, cs: cs}
}

func wrapTTLCursorForSchema(sch *storage.TableSchema, cur storage.Cursor) storage.Cursor {
	if cur == nil || sch == nil || sch.TTLColumn == "" {
		return cur
	}
	_, ttlIdx, ok := sch.FindColumn(sch.TTLColumn)
	if !ok {
		return cur
	}
	return &ttlFilterCursor{
		Cursor:    cur,
		ttlColIdx: ttlIdx,
		nowUTC:    time.Now().UTC(),
	}
}

func isTTLValueExpired(v storage.Value, nowUTC time.Time) bool {
	if v.IsNull || v.Type == storage.TypeUnknown {
		return false
	}
	if v.Type == storage.TypeDateTime || v.Type == storage.TypeDate {
		return !v.TVal.After(nowUTC)
	}
	return false
}

func isRowExpiredByIdx(row storage.Row, ttlIdx int, nowUTC time.Time) bool {
	if ttlIdx < 0 || ttlIdx >= len(row.Values) {
		return false
	}
	return isTTLValueExpired(row.Values[ttlIdx], nowUTC)
}

func isRecordExpired(rec storage.Record, ttlCol string, nowUTC time.Time) bool {
	if rec == nil || ttlCol == "" {
		return false
	}
	v, ok := rec.Get(ttlCol)
	if !ok {
		return false
	}
	return isTTLValueExpired(v, nowUTC)
}

type ttlFilterCursor struct {
	storage.Cursor
	ttlColIdx int
	nowUTC    time.Time
	err       error
}

func (c *ttlFilterCursor) Next() bool {
	for c.Cursor.Next() {
		row, err := c.Cursor.Row()
		if err != nil {
			c.err = err
			return false
		}
		if isRowExpiredByIdx(row, c.ttlColIdx, c.nowUTC) {
			continue
		}
		return true
	}
	if err := c.Cursor.Err(); err != nil {
		c.err = err
	}
	return false
}

func (c *ttlFilterCursor) Err() error {
	if c.err != nil {
		return c.err
	}
	return c.Cursor.Err()
}

func extractRowPKValue(schema *storage.TableSchema, row storage.Row) (storage.Value, bool) {
	if schema == nil {
		return storage.Value{}, false
	}
	var pkVals []storage.Value
	for i := range schema.Columns {
		if !schema.Columns[i].PrimaryKey {
			continue
		}
		if i >= len(row.Values) {
			return storage.Value{}, false
		}
		pkVals = append(pkVals, row.Values[i])
	}
	if len(pkVals) == 0 {
		return storage.Value{}, false
	}
	if len(pkVals) == 1 {
		return pkVals[0], true
	}
	parts := make([]string, len(pkVals))
	for i, v := range pkVals {
		parts[i] = v.String()
	}
	return storage.StringValue(strings.Join(parts, "\x1f")), true
}

// SweepExpiredRows scans tables configured with TTL_COLUMN and physically deletes up to
// batchLimit expired rows per table. Safe to call concurrently; skipped on replica nodes.
func (c *Coordinator) SweepExpiredRows(nowUTC time.Time, batchLimit int) (int, error) {
	if c == nil || c.engine == nil {
		return 0, nil
	}
	if c.replication != nil && c.replication.Role() == replication.RoleReplica {
		return 0, nil
	}
	if batchLimit <= 0 {
		batchLimit = defaultTTLSweepBatch
	}
	if nowUTC.IsZero() {
		nowUTC = time.Now().UTC()
	}

	tables, err := c.engine.ListTables()
	if err != nil {
		return 0, err
	}

	var ttlTables []*storage.TableSchema
	for _, sch := range tables {
		if sch != nil && sch.TTLColumn != "" && !storage.IsTemporaryTable(sch.Name) {
			ttlTables = append(ttlTables, sch)
		}
	}
	if len(ttlTables) == 0 {
		return 0, nil
	}

	var sess storage.Session
	if c.pool != nil {
		sess, err = c.pool.AcquireSession()
	} else {
		sess, err = c.engine.NewSession()
	}
	if err != nil {
		return 0, err
	}
	defer func() {
		if c.pool != nil {
			c.pool.ReleaseSession(sess)
		} else {
			_ = sess.Close()
		}
	}()

	totalDeleted := 0
	for _, sch := range ttlTables {
		_, ttlIdx, ok := sch.FindColumn(sch.TTLColumn)
		if !ok {
			continue
		}

		tx, err := sess.BeginTx(storage.TxOptions{})
		if err != nil {
			return totalDeleted, err
		}

		cur, err := tx.Scan(sch.Name)
		if err != nil {
			_ = tx.Rollback()
			if errors.Is(err, storage.ErrTableNotFound) {
				continue
			}
			return totalDeleted, err
		}

		var expiredPKs []storage.Value
		for len(expiredPKs) < batchLimit && cur.Next() {
			row, rowErr := cur.Row()
			if rowErr != nil {
				break
			}
			if !isRowExpiredByIdx(row, ttlIdx, nowUTC) {
				continue
			}
			if pkVal, hasPK := extractRowPKValue(sch, row); hasPK {
				expiredPKs = append(expiredPKs, pkVal)
			}
		}
		curErr := cur.Err()
		_ = cur.Close()
		if curErr != nil {
			_ = tx.Rollback()
			return totalDeleted, curErr
		}

		if len(expiredPKs) == 0 {
			_ = tx.Rollback()
			continue
		}

		deletedInTable := 0
		for _, pk := range expiredPKs {
			if delErr := tx.Delete(sch.Name, pk); delErr != nil {
				if errors.Is(delErr, storage.ErrKeyNotFound) {
					continue
				}
				_ = tx.Rollback()
				deletedInTable = 0
				break
			}
			deletedInTable++
		}
		if deletedInTable == 0 {
			continue
		}
		if commitErr := tx.Commit(); commitErr != nil {
			_ = tx.Rollback()
			if errors.Is(commitErr, storage.ErrSerializationFailure) {
				continue
			}
			return totalDeleted, commitErr
		}
		totalDeleted += deletedInTable
		c.RecordNonWALMutation(sch.Name, int64(deletedInTable))
		c.recordTTLDeletesForCompact(sch.Name, int64(deletedInTable))
	}

	return totalDeleted, nil
}

func (c *Coordinator) recordTTLDeletesForCompact(tableName string, deleted int64) {
	if c == nil || deleted <= 0 {
		return
	}
	compactor, ok := c.engine.(storage.TableCompactor)
	if !ok {
		return
	}
	key := strings.ToLower(tableName)
	val, _ := c.ttlCompactDeletes.LoadOrStore(key, &atomic.Int64{})
	counter := val.(*atomic.Int64)
	if counter.Add(deleted) >= ttlCompactThreshold {
		counter.Store(0)
		_ = compactor.CompactTable(tableName)
	}
}

func (c *Coordinator) ttlSweepLoop(interval time.Duration) {
	defer c.bgWg.Done()
	if interval <= 0 {
		interval = defaultTTLSweepInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-c.stopCh:
			return
		case <-ticker.C:
			_, _ = c.SweepExpiredRows(time.Now().UTC(), defaultTTLSweepBatch)
		}
	}
}
