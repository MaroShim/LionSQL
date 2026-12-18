package replication

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// RegisterRoutes mounts all replication HTTP endpoints on the given ServeMux.
func (m *Manager) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/replication/stream", m.requireClusterAuth(m.handleStream))
	mux.HandleFunc("GET /api/replication/status", m.requireClusterAuth(m.handleStatus))
	mux.HandleFunc("POST /api/replication/ack", m.requireClusterAuth(m.handleAck))
	mux.HandleFunc("POST /api/replication/promote", m.requireClusterAuth(m.handlePromote))
	mux.HandleFunc("POST /api/replication/demote", m.requireClusterAuth(m.handleDemote))
	mux.HandleFunc("POST /api/replication/vote", m.requireClusterAuth(m.handleVote))
	mux.HandleFunc("POST /api/replication/leader", m.requireClusterAuth(m.handleLeader))
}

func (m *Manager) isAuthorized(r *http.Request) bool {
	m.mu.RLock()
	token := m.clusterToken
	validator := m.authValidator
	m.mu.RUnlock()

	// Allow unauthenticated requests only when neither clusterToken nor authValidator is configured.
	if token == "" && validator == nil {
		return true
	}

	// When cluster token is configured, check authorized credentials:
	// 1. Check X-Cluster-Token header
	reqToken := r.Header.Get("X-Cluster-Token")
	if reqToken != "" && token != "" && subtle.ConstantTimeCompare([]byte(reqToken), []byte(token)) == 1 {
		return true
	}

	// 2. Check ?cluster_token= query parameter
	if qToken := r.URL.Query().Get("cluster_token"); qToken != "" && token != "" {
		if subtle.ConstantTimeCompare([]byte(qToken), []byte(token)) == 1 {
			return true
		}
	}

	// 3. Check Authorization: Bearer <token>
	authHeader := r.Header.Get("Authorization")
	if strings.HasPrefix(authHeader, "Bearer ") {
		bearer := strings.TrimPrefix(authHeader, "Bearer ")
		if bearer != "" {
			if token != "" && subtle.ConstantTimeCompare([]byte(bearer), []byte(token)) == 1 {
				return true
			}
			if validator != nil && validator(bearer) {
				return true
			}
		}
	}

	// 4. Check ?token= query parameter (support SSE / streaming parameter auth)
	if qToken := r.URL.Query().Get("token"); qToken != "" {
		if token != "" && subtle.ConstantTimeCompare([]byte(qToken), []byte(token)) == 1 {
			return true
		}
		if validator != nil && validator(qToken) {
			return true
		}
	}

	return false
}

func (m *Manager) requireClusterAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !m.isAuthorized(r) {
			http.Error(w, "unauthorized cluster access", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

func (m *Manager) handleStream(w http.ResponseWriter, r *http.Request) {
	if m.Role() != RolePrimary {
		http.Error(w, "node is not a primary", http.StatusBadRequest)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	q := r.URL.Query()
	replicaID := q.Get("replica_id")
	if replicaID == "" {
		replicaID = r.RemoteAddr
	}

	fromLSNStr := q.Get("from_lsn")
	var fromLSN int64
	if fromLSNStr != "" {
		parsedLSN, parseErr := strconv.ParseInt(fromLSNStr, 10, 64)
		if parseErr != nil || parsedLSN < 0 {
			http.Error(w, fmt.Sprintf("invalid from_lsn %q", fromLSNStr), http.StatusBadRequest)
			return
		}
		fromLSN = parsedLSN
	}

	ch, cancel, err := m.broadcaster.Subscribe(replicaID, r.RemoteAddr, fromLSN, 1000)
	if err != nil {
		if errors.Is(err, ErrWALHistoryPurged) {
			http.Error(w, fmt.Sprintf("replication gap: %v", err), http.StatusGone)
			return
		}
		if errors.Is(err, ErrWALFutureLSN) || errors.Is(err, ErrInvalidLSN) {
			http.Error(w, fmt.Sprintf("invalid lsn: %v", err), http.StatusBadRequest)
			return
		}
		http.Error(w, fmt.Sprintf("subscribe failed: %v", err), http.StatusBadRequest)
		return
	}
	defer cancel()

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Replication-Term", strconv.FormatInt(m.Term(), 10))
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	heartbeatTicker := time.NewTicker(1 * time.Second)
	defer heartbeatTicker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-heartbeatTicker.C:
			if _, err := fmt.Fprintf(w, ":heartbeat term=%d\n", m.Term()); err != nil {
				return
			}
			flusher.Flush()
		case rec, ok := <-ch:
			if !ok {
				return
			}
			data, err := marshalWALRecordJSON(rec)
			if err != nil {
				return
			}
			if _, err := w.Write(data); err != nil {
				return
			}
			if _, err := w.Write([]byte{'\n'}); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (m *Manager) handleStatus(w http.ResponseWriter, r *http.Request) {
	status := m.Status()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(status)
}

type ackRequest struct {
	NodeID    string `json:"node_id"`
	AckedLSN  int64  `json:"acked_lsn"`
	ReplicaID string `json:"replica_id"`
	LSN       int64  `json:"lsn"`
}

func (m *Manager) handleAck(w http.ResponseWriter, r *http.Request) {
	if m.Role() != RolePrimary {
		http.Error(w, "node is not a primary", http.StatusBadRequest)
		return
	}

	var req ackRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if req.NodeID == "" && req.ReplicaID != "" {
		req.NodeID = req.ReplicaID
	}
	if req.AckedLSN == 0 && req.LSN != 0 {
		req.AckedLSN = req.LSN
	}

	if m.broadcaster != nil {
		m.broadcaster.UpdateAck(req.NodeID, req.AckedLSN)
	}

	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
}

type promoteRequest struct {
	Term int64 `json:"term,omitempty"`
}

func (m *Manager) handlePromote(w http.ResponseWriter, r *http.Request) {
	var req promoteRequest
	if r.Body != nil && r.ContentLength > 0 {
		_ = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req)
	}

	var err error
	if req.Term > 0 {
		err = m.PromoteWithTerm(req.Term)
	} else {
		err = m.Promote()
	}

	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status": "promoted",
		"role":   string(RolePrimary),
		"term":   m.Term(),
	})
}

type demoteRequest struct {
	PrimaryURL string `json:"primary_url"`
	Term       int64  `json:"term,omitempty"`
}

func (m *Manager) handleDemote(w http.ResponseWriter, r *http.Request) {
	var req demoteRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	var err error
	if req.Term > 0 {
		err = m.DemoteWithTerm(req.PrimaryURL, req.Term)
	} else {
		err = m.Demote(req.PrimaryURL)
	}

	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status": "demoted",
		"role":   string(RoleReplica),
		"term":   m.Term(),
	})
}

func (m *Manager) handleVote(w http.ResponseWriter, r *http.Request) {
	var req VoteRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	resp := m.HandleVote(req)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (m *Manager) handleLeader(w http.ResponseWriter, r *http.Request) {
	var ann LeaderAnnouncement
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&ann); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	if err := m.HandleLeaderAnnouncement(ann); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
}

