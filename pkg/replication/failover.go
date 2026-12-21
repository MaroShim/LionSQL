package replication

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

func (m *Manager) startFailoverMonitor(ctx context.Context) {
	failoverCtx, cancel := context.WithCancel(ctx)
	m.failoverCancel = cancel
	m.failoverWg.Add(1)
	go m.runFailoverLoop(failoverCtx)
}

func (m *Manager) runFailoverLoop(ctx context.Context) {
	defer m.failoverWg.Done()

	checkInterval := m.heartbeatTimeout / 3
	if checkInterval < 100*time.Millisecond {
		checkInterval = 100 * time.Millisecond
	}

	jitterMax := m.electionTimeout / 2
	if jitterMax < 100*time.Millisecond {
		jitterMax = 100 * time.Millisecond
	}
	if m.heartbeatTimeout > 0 && jitterMax > m.heartbeatTimeout {
		jitterMax = m.heartbeatTimeout
	}

	sleepCtx := func(d time.Duration) bool {
		if d <= 0 {
			return true
		}
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
			return true
		}
	}

	for {
		// Add small jitter to check interval so replicas do not poll in lockstep.
		wait := checkInterval + time.Duration(rand.Int64N(int64(checkInterval/2)+1))
		if !sleepCtx(wait) {
			return
		}

		m.mu.RLock()
		isReplica := m.role == RoleReplica
		autoFailover := m.autoFailover
		closed := m.closed
		hbTimeout := m.heartbeatTimeout
		m.mu.RUnlock()

		if !isReplica || !autoFailover || closed {
			continue
		}

		lastHB := m.LastHeartbeatTime()
		if lastHB.IsZero() || time.Since(lastHB) <= hbTimeout {
			continue
		}

		// Randomized pre-election jitter breaks lockstep split-vote ties.
		preJitter := time.Duration(rand.Int64N(int64(jitterMax) + 1))
		if !sleepCtx(preJitter) {
			return
		}

		// Re-check after jitter in case a peer already won and reset our heartbeat.
		m.mu.RLock()
		stillEligible := m.role == RoleReplica && m.autoFailover && !m.closed
		m.mu.RUnlock()
		if !stillEligible {
			continue
		}
		lastHB = m.LastHeartbeatTime()
		if lastHB.IsZero() || time.Since(lastHB) <= hbTimeout {
			continue
		}

		won, err := m.ElectLeader(ctx)
		if !won && err != nil {
			// Randomized backoff after failed/split election before retrying.
			backoff := checkInterval + time.Duration(rand.Int64N(int64(jitterMax*2)+1))
			if !sleepCtx(backoff) {
				return
			}
		}
	}
}

func filterRemotePeers(peers []string, selfURL string) []string {
	cleanSelf := strings.TrimRight(strings.TrimSpace(selfURL), "/")
	seen := make(map[string]struct{}, len(peers))
	out := make([]string, 0, len(peers))
	for _, peer := range peers {
		cleanPeer := strings.TrimRight(strings.TrimSpace(peer), "/")
		if cleanPeer == "" || cleanPeer == cleanSelf {
			continue
		}
		if _, exists := seen[cleanPeer]; exists {
			continue
		}
		seen[cleanPeer] = struct{}{}
		out = append(out, cleanPeer)
	}
	return out
}

// ElectLeader initiates a leader election cycle adhering to Always On highest-LSN precedence.
func (m *Manager) ElectLeader(ctx context.Context) (bool, error) {
	m.mu.Lock()
	if m.role == RolePrimary || !m.autoFailover || m.closed {
		m.mu.Unlock()
		return false, nil
	}

	m.term++
	candidateTerm := m.term
	candidateID := m.nodeID
	candidateURL := m.selfURL
	m.votedFor = m.nodeID
	m.leaderID = ""

	var candidateLSN int64
	if m.eng != nil {
		candidateLSN = m.eng.CurrentLSN()
	} else if m.client != nil {
		candidateLSN = m.client.LastLSN()
	}
	if candidateLSN < m.initialLSN {
		candidateLSN = m.initialLSN
	}

	remotePeers := filterRemotePeers(m.peers, candidateURL)

	quorum := m.quorum
	if quorum <= 0 {
		totalNodes := len(remotePeers) + 1
		quorum = totalNodes/2 + 1
	}
	m.mu.Unlock()

	var votes atomic.Int32
	votes.Store(1) // Vote for self

	if int(votes.Load()) >= quorum {
		if err := m.becomeLeader(candidateTerm); err != nil {
			return false, err
		}
		return true, nil
	}

	voteReq := VoteRequest{
		Term:         candidateTerm,
		CandidateID:  candidateID,
		CandidateURL: candidateURL,
		LastLSN:      candidateLSN,
	}

	electionTimeout := m.electionTimeout
	if electionTimeout <= 0 {
		electionTimeout = 1500 * time.Millisecond
	}
	electionCtx, cancel := context.WithTimeout(ctx, electionTimeout)
	defer cancel()

	var wg sync.WaitGroup
	var higherTerm atomic.Int64

	for _, peerURL := range remotePeers {
		wg.Add(1)
		go func(peerURL string) {
			defer wg.Done()
			resp, err := m.requestVote(electionCtx, peerURL, voteReq)
			if err != nil {
				return
			}
			if resp.Term > candidateTerm {
				higherTerm.Store(resp.Term)
				return
			}
			if resp.VoteGranted {
				votes.Add(1)
			}
		}(peerURL)
	}

	wg.Wait()

	if ht := higherTerm.Load(); ht > candidateTerm {
		m.mu.Lock()
		if ht > m.term {
			m.term = ht
			m.votedFor = ""
			m.leaderID = ""
		}
		m.mu.Unlock()
		return false, ErrSplitBrain
	}

	if int(votes.Load()) >= quorum {
		if err := m.becomeLeader(candidateTerm); err != nil {
			return false, err
		}
		return true, nil
	}

	return false, ErrElectionFailed
}

func (m *Manager) becomeLeader(term int64) error {
	m.mu.Lock()
	if m.term != term || m.closed {
		m.mu.Unlock()
		return ErrStaleTerm
	}

	// 1. Detach streaming client
	client := m.client
	m.client = nil

	// 2. Transition role to Primary
	m.role = RolePrimary
	m.leaderID = m.nodeID
	m.primaryURL = ""
	candidateURL := m.selfURL
	peers := make([]string, len(m.peers))
	copy(peers, m.peers)
	clusterToken := m.clusterToken
	ctx := m.ctx
	canBroadcast := len(peers) > 0 && !m.closed
	if canBroadcast {
		m.failoverWg.Add(1)
	}
	m.mu.Unlock()

	// 3. Stop client outside the lock
	if client != nil {
		client.Stop()
	}

	// 4. Asynchronously broadcast leader announcement to all peers
	if canBroadcast {
		go m.broadcastLeaderAnnouncement(ctx, term, m.nodeID, candidateURL, peers, clusterToken)
	}

	return nil
}

// HandleVote evaluates a candidate's vote request and grants or denies the vote.
func (m *Manager) HandleVote(req VoteRequest) VoteResponse {
	var stopClient *ReplicationClient
	defer func() {
		if stopClient != nil {
			stopClient.Stop()
		}
	}()
	m.mu.Lock()
	defer m.mu.Unlock()

	// 1. Term freshness check
	if req.Term < m.term {
		return VoteResponse{
			Term:        m.term,
			VoteGranted: false,
			Reason:      "stale term",
		}
	}

	// 2. Term step-up: if term is higher, update term and fence local primary if applicable
	if req.Term > m.term {
		m.term = req.Term
		m.votedFor = ""
		m.leaderID = ""
		if m.role == RolePrimary {
			// Fencing: demote old primary to replica to eliminate split-brain write skew
			m.role = RoleReplica
			m.primaryURL = req.CandidateURL
			stopClient = m.restartClientLocked()
		}
	}

	// 3. Zero-loss LSN Precedence Rule:
	// Candidate's LSN must be >= local node's current LSN
	var localLSN int64
	if m.eng != nil {
		localLSN = m.eng.CurrentLSN()
	} else if m.client != nil {
		localLSN = m.client.LastLSN()
	}
	if localLSN < m.initialLSN {
		localLSN = m.initialLSN
	}

	if req.LastLSN < localLSN {
		return VoteResponse{
			Term:        m.term,
			VoteGranted: false,
			Reason:      fmt.Sprintf("candidate LSN %d is behind local LSN %d", req.LastLSN, localLSN),
		}
	}

	// 4. Single-vote invariant per term
	if m.votedFor == "" || m.votedFor == req.CandidateID {
		m.votedFor = req.CandidateID
		m.resetHeartbeatLocked()
		return VoteResponse{
			Term:        m.term,
			VoteGranted: true,
		}
	}

	return VoteResponse{
		Term:        m.term,
		VoteGranted: false,
		Reason:      "already voted for " + m.votedFor,
	}
}

// HandleLeaderAnnouncement acknowledges a newly elected leader and synchronizes cluster topology.
func (m *Manager) HandleLeaderAnnouncement(ann LeaderAnnouncement) error {
	var stopClient *ReplicationClient
	defer func() {
		if stopClient != nil {
			stopClient.Stop()
		}
	}()
	m.mu.Lock()
	defer m.mu.Unlock()

	if ann.Term < m.term {
		return ErrStaleTerm
	}

	if ann.Term > m.term {
		m.term = ann.Term
		m.votedFor = ""
	}
	m.leaderID = ann.LeaderID

	// Fencing: If this node was previously primary, demote immediately
	if m.role == RolePrimary && ann.LeaderID != m.nodeID {
		m.role = RoleReplica
		m.primaryURL = ann.LeaderURL
		stopClient = m.restartClientLocked()
	} else if m.role == RoleReplica {
		if ann.LeaderURL != "" && ann.LeaderURL != m.primaryURL {
			m.primaryURL = ann.LeaderURL
			stopClient = m.restartClientLocked()
		}
	}

	m.resetHeartbeatLocked()
	return nil
}

// HandlePrimaryTerm checks for a higher term reported by primary stream headers.
func (m *Manager) HandlePrimaryTerm(primaryTerm int64) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if primaryTerm > m.term {
		m.term = primaryTerm
		m.votedFor = ""
		if m.role == RolePrimary {
			m.role = RoleReplica
		}
	}
}

func (m *Manager) requestVote(ctx context.Context, peerURL string, req VoteRequest) (*VoteResponse, error) {
	data, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}

	url := fmt.Sprintf("%s/api/replication/vote", strings.TrimRight(peerURL, "/"))
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	m.mu.RLock()
	tok := m.clusterToken
	m.mu.RUnlock()
	if tok != "" {
		httpReq.Header.Set("X-Cluster-Token", tok)
	}

	resp, err := m.httpClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("vote request returned status %d", resp.StatusCode)
	}

	var voteResp VoteResponse
	if err := json.NewDecoder(resp.Body).Decode(&voteResp); err != nil {
		return nil, err
	}
	return &voteResp, nil
}

func (m *Manager) broadcastLeaderAnnouncement(parentCtx context.Context, term int64, leaderID, leaderURL string, peers []string, clusterToken string) {
	defer m.failoverWg.Done()
	ann := LeaderAnnouncement{
		Term:      term,
		LeaderID:  leaderID,
		LeaderURL: leaderURL,
	}
	data, err := json.Marshal(ann)
	if err != nil {
		return
	}

	if parentCtx == nil {
		parentCtx = context.Background()
	}
	reqCtx, cancel := context.WithTimeout(parentCtx, 2*time.Second)
	defer cancel()
	client := &http.Client{Timeout: 2 * time.Second}
	var wg sync.WaitGroup

	for _, target := range filterRemotePeers(peers, leaderURL) {
		wg.Add(1)
		go func(target string) {
			defer wg.Done()
			url := fmt.Sprintf("%s/api/replication/leader", target)
			req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, url, bytes.NewReader(data))
			if err != nil {
				return
			}
			req.Header.Set("Content-Type", "application/json")
			if clusterToken != "" {
				req.Header.Set("X-Cluster-Token", clusterToken)
			}
			resp, err := client.Do(req)
			if err != nil {
				return
			}
			_ = resp.Body.Close()
		}(target)
	}

	wg.Wait()
}
