//go:build cgo && wiredtiger

package wiredtiger

import (
	"errors"
	"strings"

	"lionsql/pkg/storage"
	"lionsql/pkg/storage/fkengine"
)

// wtFkAdapter adapts a WTTx to implement fkengine.StorageTx.
type wtFkAdapter struct {
	tx *WTTx
}

func (a *wtFkAdapter) GetSchema(tableName string) (*storage.TableSchema, error) {
	return a.tx.getTableLocked(tableName)
}

func (a *wtFkAdapter) HasRowByPK(tableName string, pk string, lockParent bool) (bool, error) {
	// In WiredTiger, check if the parent PK exists by seeking raw bytes
	_, err := a.tx.getRawBytesLocked(tableName, storage.StringValue(pk))
	if err != nil {
		if errors.Is(err, storage.ErrKeyNotFound) {
			return false, nil
		}
		return false, err
	}
	if lockParent {
		if err := a.tx.tryAcquireRefLockLocked(tableName, pk); err != nil {
			return false, err
		}
	}
	return true, nil
}

func (a *wtFkAdapter) SeekUniqueIndex(tableName string, cols []string, vals []storage.Value, lockParent bool) (bool, error) {
	tbl, err := a.tx.getTableLocked(tableName)
	if err != nil {
		return false, err
	}

	var matchingIdx *storage.IndexSchema
	for i := range tbl.Indexes {
		idx := &tbl.Indexes[i]
		if len(idx.Columns) == len(cols) {
			match := true
			for cIdx, col := range idx.Columns {
				if !strings.EqualFold(col, cols[cIdx]) {
					match = false
					break
				}
			}
			if match {
				matchingIdx = idx
				break
			}
		}
	}

	if matchingIdx == nil {
		return false, storage.ErrIndexNotFound
	}

	idxKey := extractCompositeIndexKey(vals)
	var cur storage.Cursor
	if storage.IsTemporaryTable(tableName) {
		ttx, tErr := a.tx.ensureTempTxLocked()
		if tErr != nil {
			return false, tErr
		}
		cur, err = ttx.IndexScan(tableName, matchingIdx.Name, &idxKey, &idxKey)
	} else {
		cur, err = a.tx.indexScanBTreeLocked(tableName, matchingIdx.Name, &idxKey, &idxKey, false)
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = cur.Close() }()
	found := cur.Next()
	var matchedPK string
	if found && lockParent {
		matchedPK = cursorCurrentPK(cur, tbl)
	}
	if err := cur.Err(); err != nil {
		return false, err
	}
	if found && lockParent && matchedPK != "" {
		if err := a.tx.tryAcquireRefLockLocked(tbl.Name, matchedPK); err != nil {
			return false, err
		}
	}
	return found, nil
}

func (a *wtFkAdapter) ScanRowsForFK(tableName string, matchFunc func(row storage.Row) bool, lockParent bool) (bool, error) {
	tbl, _ := a.tx.getTableLocked(tableName)
	cur, err := a.tx.scanLocked(tableName)
	if err != nil {
		return false, err
	}
	defer func() { _ = cur.Close() }()

	for cur.Next() {
		row, rErr := cur.Row()
		if rErr != nil {
			return false, rErr
		}
		if matchFunc(row) {
			if lockParent && tbl != nil {
				if pkVal, ok := tbl.ResolveRowPK(row); ok && !pkVal.IsNull {
					if err := a.tx.tryAcquireRefLockLocked(tbl.Name, pkVal.String()); err != nil {
						return false, err
					}
				}
			}
			return true, nil
		}
	}
	if err := cur.Err(); err != nil {
		return false, err
	}
	return false, nil
}

func (a *wtFkAdapter) FindChildPKs(childTable string, fk storage.ForeignKeySchema, parentValues []storage.Value) ([]storage.Value, error) {
	cTbl, err := a.tx.getTableLocked(childTable)
	if err != nil {
		return nil, err
	}
	if _, err := cTbl.PrimaryKeyColumn(); err != nil {
		return nil, err
	}

	cur, err := a.tx.scanLocked(childTable)
	if err != nil {
		return nil, err
	}
	defer func() { _ = cur.Close() }()

	var matchingPKs []storage.Value
	for cur.Next() {
		row, rErr := cur.Row()
		if rErr != nil {
			return nil, rErr
		}
		if fkengine.RowMatchesFK(cTbl, row, fk.ChildColumns, parentValues) {
			if childPK, ok := cTbl.ResolveRowPK(row); ok && !childPK.IsNull {
				matchingPKs = append(matchingPKs, childPK)
			}
		}
	}
	if err := cur.Err(); err != nil {
		return nil, err
	}
	return matchingPKs, nil
}

func (a *wtFkAdapter) CascadeDelete(childTable string, pk storage.Value, depth int) error {
	return a.tx.deleteWithDepthLocked(childTable, pk, depth)
}

func (a *wtFkAdapter) CascadeUpdate(childTable string, pk storage.Value, patch storage.Record, depth int) error {
	cTbl, err := a.tx.getTableLocked(childTable)
	if err != nil {
		return err
	}
	return a.tx.updateLocked(childTable, cTbl, pk, patch)
}
