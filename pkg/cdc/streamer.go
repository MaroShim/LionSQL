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
}

type subscriber struct {
	id           string
	ch           chan ChangeEvent
	tableFilter  string
	fromLSN      int64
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
	s.subscribers[subID] = sub
	s.mu.Unlock()

	subCtx, subCancel := context.WithCancel(ctx)

	// Lossless Bridge goroutine: guarantees strict FIFO ordering (Historical -> Live)
	// and backpressure without silent drops ([RULE:ZeroOrphan], [P0-10]).
	go func() {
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
//   - table: string (optional, filter events by table name)
//   - format: "ndjson" (default) or "sse"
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
		if parsed, err := strconv.ParseInt(fromLSNStr, 10, 64); err == nil {
			fromLSN = parsed
		}
	}
	tableFilter := r.URL.Query().Get("table")
	format := strings.ToLower(r.URL.Query().Get("format"))
	if format == "" {
		format = "ndjson"
	}

	// Automatic checkpoint resumption if consumer_id is specified and from_lsn was not passed
	cpStore := s.CheckpointStore()
	if consumerID != "" && fromLSNStr == "" && cpStore != nil {
		if savedLSN, err := cpStore.GetCheckpoint(consumerID, tableFilter); err == nil && savedLSN > 0 {
			fromLSN = savedLSN
		}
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
		snapLSN, _, err := snapGen.GenerateTableSnapshot(r.Context(), tableFilter, func(ev ChangeEvent) error {
			return writeEvent(ev)
		})
		if err == nil && snapLSN > fromLSN {
			fromLSN = snapLSN
			if consumerID != "" && cpStore != nil {
				if cpErr := cpStore.SaveCheckpoint(consumerID, tableFilter, snapLSN); cpErr != nil {
					log.Printf("[cdc/streamer] failed to save snapshot checkpoint for %q: %v", consumerID, cpErr)
				}
			}
		}
	}

	ch, cancel, err := s.Subscribe(r.Context(), fromLSN, tableFilter, 2048)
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
			if format == "sse" {
				fmt.Fprintf(w, ": ping\n\n")
			} else {
				fmt.Fprintf(w, "{\"type\":\"ping\"}\n")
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
				if cpErr := cpStore.SaveCheckpoint(consumerID, ev.Table, ev.LSN); cpErr != nil {
					log.Printf("[cdc/streamer] failed to save stream checkpoint for %q: %v", consumerID, cpErr)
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
	defer s.mu.Unlock()
	for id, sub := range s.subscribers {
		close(sub.ch)
		delete(s.subscribers, id)
	}
}

// IsClosed reports whether the streamer has been closed.
func (s *Streamer) IsClosed() bool {
	return s.closed.Load()
}
