package replication

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"lionsql/pkg/storage/memengine"
)

// ErrWALHistoryPurged is returned when the requested from_lsn is older than the earliest
// record retained in the broadcaster's history ring buffer.
var ErrWALHistoryPurged = errors.New("replication gap: requested from_lsn has been purged from history ring buffer")

// ErrWALFutureLSN is returned when the requested from_lsn is ahead of the primary's latest LSN.
var ErrWALFutureLSN = errors.New("replication gap: requested from_lsn is ahead of primary latest LSN")

// ErrInvalidLSN is returned when from_lsn is negative or malformed.
var ErrInvalidLSN = errors.New("replication error: requested from_lsn cannot be negative")

// WALBroadcaster manages real-time WAL stream fan-out to connected secondary replicas.
type WALBroadcaster struct {
	mu           sync.RWMutex
	subscribers  map[string]*subscriber
	history      []memengine.WALRecord
	historyTimes []time.Time
	historyCap   int
	historyHead  int
	historyLen   int
	closed       bool
}

type subscriber struct {
	id         string
	remoteAddr string
	ch         chan memengine.WALRecord
	ackedLSN   int64
	lastSeen   time.Time
	connected  time.Time
	hasGap     bool // marked true if channel buffer overflowed, resulting in eviction
	closeOnce  sync.Once
}

func (s *subscriber) close() {
	s.closeOnce.Do(func() {
		close(s.ch)
	})
}

// NewWALBroadcaster creates a broadcaster with a ring buffer for recent WAL records.
func NewWALBroadcaster(historyCap int) *WALBroadcaster {
	if historyCap <= 0 {
		historyCap = 10000
	}
	return &WALBroadcaster{
		subscribers:  make(map[string]*subscriber),
		history:      make([]memengine.WALRecord, historyCap),
		historyTimes: make([]time.Time, historyCap),
		historyCap:   historyCap,
	}
}

// Broadcast sends a committed WAL record to all active subscribers and caches it in the history buffer.
func (b *WALBroadcaster) Broadcast(rec memengine.WALRecord) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.closed {
		return
	}

	// 1. Append to ring buffer
	now := time.Now()
	idx := (b.historyHead + b.historyLen) % b.historyCap
	if b.historyLen < b.historyCap {
		b.history[idx] = rec
		b.historyTimes[idx] = now
		b.historyLen++
	} else {
		b.history[b.historyHead] = rec
		b.historyTimes[b.historyHead] = now
		b.historyHead = (b.historyHead + 1) % b.historyCap
	}

	// 2. Non-blocking fan-out to all active replica subscribers ([RULE:NonBlockingSink])
	var slowSubscribers []string
	for id, sub := range b.subscribers {
		select {
		case sub.ch <- rec:
		default:
			// Buffer overflow: subscriber is lagging behind.
			// Do NOT silently drop WAL records (which causes corrupt data gaps, [RULE:ExplicitError]).
			// Fail-closed: close the channel immediately and evict the slow subscriber
			// so the replica detects disconnect and safely reconnects/resyncs from its last LSN.
			sub.hasGap = true
			sub.close()
			slowSubscribers = append(slowSubscribers, id)
		}
	}
	for _, id := range slowSubscribers {
		delete(b.subscribers, id)
	}
}

// Subscribe registers a replica subscriber starting from the requested fromLSN.
// It pre-populates the channel with buffered historical records if fromLSN is behind.
// If fromLSN has already been purged from the history ring buffer, ErrWALHistoryPurged is returned.
func (b *WALBroadcaster) Subscribe(replicaID, remoteAddr string, fromLSN int64, bufSize int) (<-chan memengine.WALRecord, func(), error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.closed {
		return nil, nil, ErrStreamClosed
	}

	if fromLSN < 0 {
		return nil, nil, fmt.Errorf("%w: requested from_lsn=%d cannot be negative", ErrInvalidLSN, fromLSN)
	}

	// Gap detection: check if requested fromLSN has already been evicted from ring buffer ([RULE:ExplicitError]).
	if b.historyLen > 0 {
		earliestLSN := b.history[b.historyHead].LSN
		if fromLSN+1 < earliestLSN {
			return nil, nil, fmt.Errorf("%w: requested from_lsn=%d, earliest_available=%d", ErrWALHistoryPurged, fromLSN, earliestLSN)
		}
		latestLSN := b.history[(b.historyHead+b.historyLen-1)%b.historyCap].LSN
		if fromLSN > latestLSN {
			return nil, nil, fmt.Errorf("%w: requested from_lsn=%d exceeds primary latest_lsn=%d", ErrWALFutureLSN, fromLSN, latestLSN)
		}
	}

	if bufSize <= 0 {
		bufSize = 1024
	}
	// Pre-size buffer to comfortably hold all replayed history frames without dropping ([RULE:BoundedBuffers])
	if b.historyLen > 0 && bufSize < b.historyLen+64 {
		bufSize = b.historyLen + 64
	}

	ch := make(chan memengine.WALRecord, bufSize)
	sub := &subscriber{
		id:         replicaID,
		remoteAddr: remoteAddr,
		ch:         ch,
		ackedLSN:   fromLSN,
		lastSeen:   time.Now(),
		connected:  time.Now(),
	}

	// If existing subscriber with same ID, close old one
	if old, exists := b.subscribers[replicaID]; exists {
		old.close()
	}
	b.subscribers[replicaID] = sub

	// Replay history if fromLSN is within our buffer range
	for i := 0; i < b.historyLen; i++ {
		hIdx := (b.historyHead + i) % b.historyCap
		rec := b.history[hIdx]
		if rec.LSN > fromLSN {
			ch <- rec
		}
	}

	var once sync.Once
	cancel := func() {
		once.Do(func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			if current, exists := b.subscribers[replicaID]; exists && current == sub {
				delete(b.subscribers, replicaID)
				sub.close()
			}
		})
	}

	return ch, cancel, nil
}

// UpdateAck updates the last acknowledged LSN and heartbeat timestamp from a replica.
func (b *WALBroadcaster) UpdateAck(replicaID string, lsn int64) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if sub, exists := b.subscribers[replicaID]; exists {
		if lsn > sub.ackedLSN {
			sub.ackedLSN = lsn
		}
		sub.lastSeen = time.Now()
	}
}

// GetReplicas returns a snapshot of connected replica states.
func (b *WALBroadcaster) GetReplicas(primaryLSN int64) []ReplicaInfo {
	b.mu.RLock()
	defer b.mu.RUnlock()

	result := make([]ReplicaInfo, 0, len(b.subscribers))
	now := time.Now()
	for _, sub := range b.subscribers {
		lag := primaryLSN - sub.ackedLSN
		if lag < 0 {
			lag = 0
		}
		state := "STREAMING"
		if now.Sub(sub.lastSeen) > 10*time.Second {
			state = "DISCONNECTED"
		} else if lag > 100 {
			state = "CATCHING_UP"
		}

		var lagMs int64
		if lag > 0 {
			foundUnacked := false
			for i := 0; i < b.historyLen; i++ {
				hIdx := (b.historyHead + i) % b.historyCap
				if b.history[hIdx].LSN > sub.ackedLSN && !b.historyTimes[hIdx].IsZero() {
					lagMs = max(0, now.Sub(b.historyTimes[hIdx]).Milliseconds())
					foundUnacked = true
					break
				}
			}
			if !foundUnacked && !sub.lastSeen.IsZero() {
				lagMs = max(0, now.Sub(sub.lastSeen).Milliseconds())
			}
		}

		result = append(result, ReplicaInfo{
			NodeID:         sub.id,
			RemoteAddr:     sub.remoteAddr,
			ConnectedAt:    sub.connected,
			LastHeartbeat:  sub.lastSeen,
			AckedLSN:       sub.ackedLSN,
			ReplicationLag: lag,
			LagMs:          lagMs,
			State:          state,
		})
	}
	return result
}

// DisconnectAllSubscribers closes and removes all active subscriber channels without marking the broadcaster as closed.
// This is used during demotion so connected replicas detect disconnection immediately and reconnect to the new primary.
func (b *WALBroadcaster) DisconnectAllSubscribers() {
	b.mu.Lock()
	defer b.mu.Unlock()

	for _, sub := range b.subscribers {
		sub.close()
	}
	b.subscribers = make(map[string]*subscriber)
}

// Close shuts down the broadcaster and closes all subscriber channels.
func (b *WALBroadcaster) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.closed {
		return
	}
	b.closed = true
	for _, sub := range b.subscribers {
		sub.close()
	}
	b.subscribers = make(map[string]*subscriber)
}
