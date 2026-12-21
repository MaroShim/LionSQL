package cdc

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

// Streamer coordinates CDC event ingestion, ring-buffer caching, and real-time streaming.
type Streamer struct {
	mu           sync.RWMutex
	subscribers  map[string]*subscriber
	history      []ChangeEvent
	historyCap   int
	historyHead  int
	historyLen   int
	latestLSN    atomic.Int64
	droppedCount atomic.Int64
	closed       atomic.Bool
	nextSubID    atomic.Uint64
	snapshotGen  *SnapshotGenerator
	checkpoints  CheckpointStore
	subWg        sync.WaitGroup
}

type subscriber struct {
	id           string
	ch           chan ChangeEvent
	tableFilter  string
	fromLSN      int64
	cancel       context.CancelFunc
	droppedCount atomic.Int64
}

// NewStreamer creates a new CDC streamer with a bounded ring buffer for historical replay.
func NewStreamer(historyCap int) *Streamer {
	if historyCap <= 0 {
		historyCap = 10000
	}
	return &Streamer{
		subscribers: make(map[string]*subscriber),
		history:     make([]ChangeEvent, historyCap),
		historyCap:  historyCap,
	}
}

// OnWALRecord is the engine hook callback invoked when an atomic transaction commits.
// IMPORTANT ([RULE:LockHierarchy]): Never call back into storage.Engine from OnWALRecord,
// as storage engines invoke this hook while holding walOrderMu (and e.mu on DDL).
func (s *Streamer) OnWALRecord(rec memengine.WALRecord) {
	if s.closed.Load() {
		return
	}
	events := WALRecordToChangeEvents(rec)
	if len(events) == 0 {
		return
	}
	s.latestLSN.Store(rec.LSN)

	s.mu.Lock()
	defer s.mu.Unlock()

	for _, ev := range events {
		// 1. Append to bounded ring buffer
		idx := (s.historyHead + s.historyLen) % s.historyCap
		if s.historyLen < s.historyCap {
			s.history[idx] = ev
			s.historyLen++
		} else {
			s.history[s.historyHead] = ev
			s.historyHead = (s.historyHead + 1) % s.historyCap
		}

		// 2. Non-blocking fan-out to active subscribers ([RULE:NonBlockingSink])
		for _, sub := range s.subscribers {
			if sub.tableFilter != "" && !strings.EqualFold(sub.tableFilter, ev.Table) {
				continue
			}
			select {
			case sub.ch <- ev:
			default:
				// Slow consumer buffer saturated; explicitly record dropped event ([RULE:ExplicitError])
				sub.droppedCount.Add(1)
				s.droppedCount.Add(1)
			}
		}
	}
}

// DroppedCount returns the total number of change events dropped across all subscribers due to buffer saturation.
func (s *Streamer) DroppedCount() int64 {
	return s.droppedCount.Load()
}

// LatestLSN returns the latest Log Sequence Number ingested.
func (s *Streamer) LatestLSN() int64 {
	return s.latestLSN.Load()
}

// SubscriberCount returns the current number of active subscribers.
func (s *Streamer) SubscriberCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.subscribers)
}

// SetSnapshotGenerator attaches a snapshot generator to enable initial baseline snapshot streaming.
func (s *Streamer) SetSnapshotGenerator(gen *SnapshotGenerator) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snapshotGen = gen
}

// SetCheckpointStore attaches a persistent or in-memory checkpoint store.
func (s *Streamer) SetCheckpointStore(store CheckpointStore) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.checkpoints = store
}

// CheckpointStore returns the attached checkpoint store, if any.
func (s *Streamer) CheckpointStore() CheckpointStore {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.checkpoints
}

// SnapshotGenerator returns the attached snapshot generator, if any.
func (s *Streamer) SnapshotGenerator() *SnapshotGenerator {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snapshotGen
}

// Subscribe registers a new subscriber channel starting from fromLSN with an optional table filter.
func (s *Streamer) Subscribe(ctx context.Context, fromLSN int64, tableFilter string, bufSize int) (<-chan ChangeEvent, func(), error) {
	if s.closed.Load() {
		return nil, nil, fmt.Errorf("cdc streamer is closed")
	}
	if bufSize <= 0 {
		bufSize = 1024
	}

	subID := fmt.Sprintf("sub_%d", s.nextSubID.Add(1))
	liveCh := make(chan ChangeEvent, bufSize)
	outCh := make(chan ChangeEvent, bufSize)

	sub := &subscriber{
		id:          subID,
		ch:          liveCh,
		tableFilter: tableFilter,
		fromLSN:     fromLSN,
	}

	s.mu.Lock()
	// Collect missed historical events under s.mu.Lock without blocking or silent drops ([P0-10])
	var historicalEvents []ChangeEvent
	if fromLSN >= 0 && s.historyLen > 0 {
		for i := 0; i < s.historyLen; i++ {
			ev := s.history[(s.historyHead+i)%s.historyCap]
			if ev.LSN > fromLSN {
				if tableFilter == "" || strings.EqualFold(tableFilter, ev.Table) {
					historicalEvents = append(historicalEvents, ev)
				}
			}
		}
	}
	subCtx, subCancel := context.WithCancel(ctx)
	sub.cancel = subCancel
	s.subscribers[subID] = sub
	s.mu.Unlock()

	// Lossless Bridge goroutine: guarantees strict FIFO ordering (Historical -> Live)
	// and backpressure without silent drops ([RULE:ZeroOrphan], [P0-10]).
	s.subWg.Add(1)
	go func() {
		defer s.subWg.Done()
		defer close(outCh)

		// 1. Replay all historical events first
		for _, ev := range historicalEvents {
			select {
			case <-subCtx.Done():
				return
			case outCh <- ev:
			}
		}

		// 2. Transition seamlessly to live events
		for {
			select {
			case <-subCtx.Done():
				return
			case ev, ok := <-liveCh:
				if !ok {
					return
				}
				select {
				case <-subCtx.Done():
					return
				case outCh <- ev:
				}
			}
		}
	}()

	var once sync.Once
	cancel := func() {
		once.Do(func() {
			subCancel()
			s.mu.Lock()
			if existing, ok := s.subscribers[subID]; ok {
				delete(s.subscribers, subID)
				close(existing.ch)
			}
			s.mu.Unlock()
		})
	}

	return outCh, cancel, nil
}

// ServeHTTP implements the HTTP streaming endpoint (e.g. GET /api/cdc/stream).
// Query Parameters:
//   - from_lsn: int64 (optional, replay events committed after this LSN)
//   - table: string (optional for ndjson/sse, required for format=arrow)
//   - format: "ndjson" (default), "sse", or "arrow"
func (s *Streamer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
		return
	}

	fromLSNStr := r.URL.Query().Get("from_lsn")
	consumerID := r.URL.Query().Get("consumer_id")
	snapshotMode := r.URL.Query().Get("snapshot") // "auto" (default if from_lsn <= 0), "never", "always"
	var fromLSN int64
	if fromLSNStr != "" {
		parsed, err := strconv.ParseInt(fromLSNStr, 10, 64)
		if err != nil || parsed < 0 {
			http.Error(w, fmt.Sprintf("invalid from_lsn %q: must be a non-negative integer", fromLSNStr), http.StatusBadRequest)
			return
		}
		fromLSN = parsed
	}
	tableFilter := r.URL.Query().Get("table")
	format := strings.ToLower(r.URL.Query().Get("format"))
	if format == "" {
		if strings.Contains(r.Header.Get("Accept"), ArrowMIMEType) {
			format = "arrow"
		} else {
			format = "ndjson"
		}
	}

	// Automatic checkpoint resumption if consumer_id is specified and from_lsn was not passed
	cpStore := s.CheckpointStore()
	if consumerID != "" && fromLSNStr == "" && cpStore != nil {
		if savedLSN, err := cpStore.GetCheckpoint(consumerID, tableFilter); err == nil && savedLSN > 0 {
			fromLSN = savedLSN
		}
	}

	if format == "arrow" {
		s.serveArrowHTTP(w, r, flusher, tableFilter, consumerID, snapshotMode, fromLSN)
		return
	}

	if format == "sse" {
		w.Header().Set("Content-Type", "text/event-stream")
	} else {
		w.Header().Set("Content-Type", "application/x-ndjson")
	}
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	writeEvent := func(ev ChangeEvent) error {
		if ev.Data == nil && len(ev.rawTuple) > 0 {
			if sg := s.SnapshotGenerator(); sg != nil {
				if tblSchema, err := sg.GetTableSchema(ev.Table); err == nil && tblSchema != nil {
					if decoded, decErr := storage.DecodeTuple(tblSchema, ev.rawTuple); decErr == nil {
						ev.Data = RecordToMap(decoded)
					}
				}
			}
		}
		data, err := ev.ToJSON()
		if err != nil {
			return err
		}
		if format == "sse" {
			if _, err := fmt.Fprintf(w, "id: %d\nevent: change\ndata: %s\n\n", ev.LSN, string(data)); err != nil {
				return err
			}
		} else {
			if _, err := w.Write(data); err != nil {
				return err
			}
			if _, err := w.Write([]byte("\n")); err != nil {
				return err
			}
		}
		flusher.Flush()
		return nil
	}

	// 1. Initial baseline snapshot if requested or on fresh start (fromLSN <= 0 and snapshot != "never")
	snapGen := s.SnapshotGenerator()
	if snapGen != nil && tableFilter != "" && snapshotMode != "never" && (fromLSN <= 0 || snapshotMode == "always") {
		snapLSN, _, snapErr := snapGen.GenerateTableSnapshot(r.Context(), tableFilter, func(ev ChangeEvent) error {
			return writeEvent(ev)
		})
		if snapErr != nil {
			log.Printf("[cdc/streamer] snapshot generation failed for %q: %v", tableFilter, snapErr)
			return
		}
		if snapLSN > fromLSN {
			fromLSN = snapLSN
			if consumerID != "" && cpStore != nil {
				if cpErr := cpStore.SaveCheckpoint(consumerID, tableFilter, snapLSN); cpErr != nil {
					log.Printf("[cdc/streamer] failed to save snapshot checkpoint for %q: %v", consumerID, cpErr)
				}
			}
		}
	}

	ch, cancel, err := s.Subscribe(r.Context(), fromLSN, tableFilter, 131072)
	if err != nil {
		return
	}
	defer cancel()

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			// Keep-alive heartbeat
			var pingErr error
			if format == "sse" {
				_, pingErr = fmt.Fprintf(w, ": ping\n\n")
			} else {
				_, pingErr = fmt.Fprintf(w, "{\"type\":\"ping\"}\n")
			}
			if pingErr != nil {
				return
			}
			flusher.Flush()
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if err := writeEvent(ev); err != nil {
				return
			}
			if consumerID != "" && cpStore != nil && ev.LSN > 0 {
				if cpErr := cpStore.SaveCheckpoint(consumerID, tableFilter, ev.LSN); cpErr != nil {
					log.Printf("[cdc/streamer] failed to save stream checkpoint for %q: %v", consumerID, cpErr)
				}
			}
		}
	}
}

// serveArrowHTTP streams snapshot and live CDC events as an Apache Arrow IPC binary stream.
func (s *Streamer) serveArrowHTTP(
	w http.ResponseWriter,
	r *http.Request,
	flusher http.Flusher,
	tableFilter, consumerID, snapshotMode string,
	fromLSN int64,
) {
	if tableFilter == "" {
		http.Error(w, "table query parameter is required for format=arrow", http.StatusBadRequest)
		return
	}
	snapGen := s.SnapshotGenerator()
	if snapGen == nil {
		http.Error(w, "snapshot generator not configured for schema lookup", http.StatusInternalServerError)
		return
	}
	tblSchema, err := snapGen.GetTableSchema(tableFilter)
	if err != nil {
		http.Error(w, fmt.Sprintf("table %q not found: %v", tableFilter, err), http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", ArrowMIMEType)
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	enc := NewArrowBatchEncoder(*tblSchema, DefaultArrowBatchSize)
	defer enc.Release()

	aw := NewArrowStreamWriter(w, enc.Schema())
	defer func() { _ = aw.Close() }()

	cpStore := s.CheckpointStore()
	var lastFlushedLSN int64

	flushBatch := func() error {
		if enc.Pending() == 0 {
			return nil
		}
		batch := enc.Flush()
		if batch == nil {
			return nil
		}
		defer batch.Release()
		if err := aw.WriteBatch(batch); err != nil {
			return err
		}
		flusher.Flush()
		if consumerID != "" && cpStore != nil && lastFlushedLSN > 0 {
			if cpErr := cpStore.SaveCheckpoint(consumerID, tableFilter, lastFlushedLSN); cpErr != nil {
				log.Printf("[cdc/streamer] failed to save arrow checkpoint for %q: %v", consumerID, cpErr)
			}
		}
		return nil
	}

	// 1. Initial baseline snapshot if requested or on fresh start
	if snapshotMode != "never" && (fromLSN <= 0 || snapshotMode == "always") {
		snapLSN, _, snapErr := snapGen.GenerateTableSnapshot(r.Context(), tableFilter, func(ev ChangeEvent) error {
			if ev.LSN > lastFlushedLSN {
				lastFlushedLSN = ev.LSN
			}
			if ev.Data == nil && len(ev.rawTuple) > 0 {
				if decoded, decErr := storage.DecodeTuple(tblSchema, ev.rawTuple); decErr == nil {
					ev.Data = RecordToMap(decoded)
				}
			}
			if enc.AppendEvent(ev) {
				return flushBatch()
			}
			return nil
		})
		if snapErr != nil {
			log.Printf("[cdc/streamer] arrow snapshot generation failed for %q: %v", tableFilter, snapErr)
			return
		}
		if snapLSN > lastFlushedLSN {
				lastFlushedLSN = snapLSN
			}
			if err := flushBatch(); err != nil {
				return
			}
			if snapLSN > fromLSN {
				fromLSN = snapLSN
			}
	}

	ch, cancel, err := s.Subscribe(r.Context(), fromLSN, tableFilter, 131072)
	if err != nil {
		return
	}
	defer cancel()

	// Micro-batch flush ticker (5ms) to keep replication lag sub-millisecond/low-ms without per-row framing overhead.
	// Note: Never write text/JSON keep-alive pings in Arrow mode, as they corrupt the binary IPC stream.
	flushTicker := time.NewTicker(5 * time.Millisecond)
	defer flushTicker.Stop()

	for {
		select {
		case <-r.Context().Done():
			_ = flushBatch()
			return
		case <-flushTicker.C:
			if err := flushBatch(); err != nil {
				return
			}
		case ev, ok := <-ch:
			if !ok {
				_ = flushBatch()
				return
			}
			if ev.LSN > lastFlushedLSN {
				lastFlushedLSN = ev.LSN
			}
			if ev.Data == nil && len(ev.rawTuple) > 0 {
				if decoded, decErr := storage.DecodeTuple(tblSchema, ev.rawTuple); decErr == nil {
					ev.Data = RecordToMap(decoded)
				}
			}
			if enc.AppendEvent(ev) {
				if err := flushBatch(); err != nil {
					return
				}
			}
		}
	}
}

// Close shuts down the streamer and unsubscribes all active listeners.
func (s *Streamer) Close() {
	if s.closed.Swap(true) {
		return
	}
	s.mu.Lock()
	for id, sub := range s.subscribers {
		if sub.cancel != nil {
			sub.cancel()
		}
		close(sub.ch)
		delete(s.subscribers, id)
	}
	s.mu.Unlock()
	s.subWg.Wait()
}

// IsClosed reports whether the streamer has been closed.
func (s *Streamer) IsClosed() bool {
	return s.closed.Load()
}
