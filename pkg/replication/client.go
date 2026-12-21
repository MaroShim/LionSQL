package replication

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"lionsql/pkg/backup"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

// ReplicationClient streams and replays WAL records from the primary node.
type ReplicationClient struct {
	primaryURL     string
	replicaID      string
	eng            storage.Engine
	lastLSN        atomic.Int64
	lastHeartbeat  atomic.Int64
	stopCh         chan struct{}
	stopped        atomic.Bool
	wg             sync.WaitGroup
	mu             sync.Mutex
	httpClient     *http.Client
	clusterToken   string
	onLSNProgress  func(lsn int64)
	onTermReceived func(term int64)
	cancelFn       context.CancelFunc
}

// NewReplicationClient creates a new WAL stream replication client.
func NewReplicationClient(primaryURL, replicaID string, eng storage.Engine, initialLSN int64) *ReplicationClient {
	c := &ReplicationClient{
		primaryURL: primaryURL,
		replicaID:  replicaID,
		eng:        eng,
		stopCh:     make(chan struct{}),
		httpClient: &http.Client{
			Timeout: 0, // Streaming connection does not timeout
		},
	}
	c.lastLSN.Store(initialLSN)
	c.lastHeartbeat.Store(time.Now().UnixNano())
	return c
}

// SetClusterToken configures the pre-shared cluster authentication token for outgoing requests.
func (c *ReplicationClient) SetClusterToken(token string) {
	c.mu.Lock()
	c.clusterToken = token
	c.mu.Unlock()
}

// SetOnLSNProgress registers a callback triggered whenever a WAL record is successfully applied.
func (c *ReplicationClient) SetOnLSNProgress(fn func(lsn int64)) {
	c.mu.Lock()
	c.onLSNProgress = fn
	c.mu.Unlock()
}

// SetOnTermReceived registers a callback triggered whenever the primary's term is received.
func (c *ReplicationClient) SetOnTermReceived(fn func(term int64)) {
	c.mu.Lock()
	c.onTermReceived = fn
	c.mu.Unlock()
}

// SetHTTPClient sets a custom HTTP client (useful for hermetic tests with mock transports).
func (c *ReplicationClient) SetHTTPClient(client *http.Client) {
	if client != nil {
		c.mu.Lock()
		c.httpClient = client
		c.mu.Unlock()
	}
}

// LastLSN returns the latest LSN applied by this client.
func (c *ReplicationClient) LastLSN() int64 {
	return c.lastLSN.Load()
}

// LastHeartbeatTime returns the timestamp of the last received heartbeat or WAL frame.
func (c *ReplicationClient) LastHeartbeatTime() time.Time {
	nanos := c.lastHeartbeat.Load()
	if nanos == 0 {
		return time.Time{}
	}
	return time.Unix(0, nanos)
}

// ResetHeartbeat resets the last heartbeat timestamp to now.
func (c *ReplicationClient) ResetHeartbeat() {
	c.lastHeartbeat.Store(time.Now().UnixNano())
}

// Start launches the background replication loop.
func (c *ReplicationClient) Start(ctx context.Context) {
	loopCtx, cancel := context.WithCancel(ctx)
	c.mu.Lock()
	c.cancelFn = cancel
	c.mu.Unlock()
	c.wg.Add(1)
	go c.runLoop(loopCtx)
}

// Stop gracefully stops the replication client and instantly aborts active streams.
func (c *ReplicationClient) Stop() {
	if c.stopped.CompareAndSwap(false, true) {
		c.mu.Lock()
		cancel := c.cancelFn
		c.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		close(c.stopCh)
		c.wg.Wait()
	}
}

func (c *ReplicationClient) runLoop(ctx context.Context) {
	defer c.wg.Done()

	backoff := 500 * time.Millisecond
	const maxBackoff = 5 * time.Second

	for {
		select {
		case <-c.stopCh:
			return
		case <-ctx.Done():
			return
		default:
		}

		err := c.streamOnce(ctx)
		if err != nil {
			timer := time.NewTimer(backoff)
			select {
			case <-c.stopCh:
				timer.Stop()
				return
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
				backoff *= 2
				if backoff > maxBackoff {
					backoff = maxBackoff
				}
			}
		} else {
			backoff = 500 * time.Millisecond
		}
	}
}

// StreamOnceForTest executes a single replication stream attempt for testing.
func (c *ReplicationClient) StreamOnceForTest(ctx context.Context) error {
	return c.streamOnce(ctx)
}

func (c *ReplicationClient) sendAck(ctx context.Context, lsn int64) error {
	if c == nil || c.primaryURL == "" || c.replicaID == "" {
		return nil
	}
	payload, err := json.Marshal(struct {
		NodeID   string `json:"node_id"`
		AckedLSN int64  `json:"acked_lsn"`
	}{
		NodeID:   c.replicaID,
		AckedLSN: lsn,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.primaryURL+"/api/replication/ack", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	c.mu.Lock()
	tok := c.clusterToken
	httpClient := c.httpClient
	c.mu.Unlock()
	if tok != "" {
		req.Header.Set("X-Cluster-Token", tok)
	}
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	return nil
}

func (c *ReplicationClient) streamOnce(ctx context.Context) error {
	fromLSN := c.lastLSN.Load()
	streamURL := fmt.Sprintf("%s/api/replication/stream?from_lsn=%d&replica_id=%s", c.primaryURL, fromLSN, url.QueryEscape(c.replicaID))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, streamURL, nil)
	if err != nil {
		return err
	}
	c.mu.Lock()
	tok := c.clusterToken
	httpClient := c.httpClient
	c.mu.Unlock()
	if tok != "" {
		req.Header.Set("X-Cluster-Token", tok)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusGone {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("%w: status 410: %s", ErrWALHistoryPurged, string(body))
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("replication stream returned status %d: %s", resp.StatusCode, string(body))
	}

	c.lastHeartbeat.Store(time.Now().UnixNano())
	if termStr := resp.Header.Get("X-Replication-Term"); termStr != "" {
		if term, err := strconv.ParseInt(termStr, 10, 64); err == nil {
			c.mu.Lock()
			onTerm := c.onTermReceived
			c.mu.Unlock()
			if onTerm != nil {
				onTerm(term)
			}
		}
	}

	lastAckTime := time.Now()
	reader := bufio.NewReader(resp.Body)
	for {
		select {
		case <-c.stopCh:
			return nil
		case <-ctx.Done():
			return nil
		default:
		}

		line, err := reader.ReadBytes('\n')
		if err != nil {
			return err
		}

		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			if lsn := c.lastLSN.Load(); lsn > 0 && time.Since(lastAckTime) >= 500*time.Millisecond {
				_ = c.sendAck(ctx, lsn)
				lastAckTime = time.Now()
			}
			continue
		}

		c.lastHeartbeat.Store(time.Now().UnixNano())

		// Handle heartbeat ping line (e.g. ":heartbeat" or ":heartbeat term=2")
		if bytes.HasPrefix(line, []byte(":heartbeat")) {
			if idx := bytes.Index(line, []byte("term=")); idx != -1 {
				termStr := string(bytes.TrimSpace(line[idx+5:]))
				if term, err := strconv.ParseInt(termStr, 10, 64); err == nil {
					c.mu.Lock()
					onTerm := c.onTermReceived
					c.mu.Unlock()
					if onTerm != nil {
						onTerm(term)
					}
				}
			}
			if lsn := c.lastLSN.Load(); lsn > 0 && time.Since(lastAckTime) >= 500*time.Millisecond {
				_ = c.sendAck(ctx, lsn)
				lastAckTime = time.Now()
			}
			continue
		}

		var rec memengine.WALRecord
		if err := unmarshalWALRecordJSON(line, &rec); err != nil {
			return fmt.Errorf("replication stream corruption: failed to unmarshal WAL record at line %q: %w", string(line), err)
		}

		currentLSN := c.lastLSN.Load()
		if currentLSN > 0 {
			if rec.LSN <= currentLSN {
				if lsn := c.lastLSN.Load(); lsn > 0 && time.Since(lastAckTime) >= 500*time.Millisecond {
				_ = c.sendAck(ctx, lsn)
				lastAckTime = time.Now()
			}
			continue // Duplicate frame already applied
			}
			if rec.LSN > currentLSN+1 {
				return fmt.Errorf("replication gap detected: expected monotonic LSN %d, received LSN %d", currentLSN+1, rec.LSN)
			}
		} else if currentLSN == 0 && rec.LSN > 1 {
			return fmt.Errorf("replication gap detected: expected initial LSN 1, received LSN %d", rec.LSN)
		}

		// Apply WAL record to local engine
		if err := backup.ApplyWALRecordToEngine(c.eng, rec); err != nil {
			return fmt.Errorf("failed to apply WAL record (LSN=%d): %w", rec.LSN, err)
		}
		if setter, ok := c.eng.(interface{ SetAppliedLSN(int64) }); ok {
			setter.SetAppliedLSN(rec.LSN)
		}

		c.lastLSN.Store(rec.LSN)
		if time.Since(lastAckTime) >= 500*time.Millisecond {
			_ = c.sendAck(ctx, rec.LSN)
			lastAckTime = time.Now()
		}
		c.mu.Lock()
		onProgress := c.onLSNProgress
		c.mu.Unlock()
		if onProgress != nil {
			onProgress(rec.LSN)
		}
	}
}
