package replication

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"lionsql/pkg/storage/memengine"
)

func TestManager_ConfigGettersSettersAndTermDemotion(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()

	mgr, err := NewManager(Config{
		Role:         RolePrimary,
		NodeID:       "node-1",
		SelfURL:      "http://127.0.0.1:18091",
		Peers:        []string{"http://127.0.0.1:18092"},
		AutoFailover: true,
		ClusterToken: "tok-1",
		Engine:       eng,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close()

	if mgr.IsClosed() {
		t.Fatalf("expected IsClosed=false initially")
	}
	if mgr.ClusterToken() != "tok-1" {
		t.Fatalf("expected ClusterToken 'tok-1', got %q", mgr.ClusterToken())
	}
	mgr.SetClusterToken("tok-2")
	if mgr.ClusterToken() != "tok-2" {
		t.Fatalf("expected ClusterToken 'tok-2', got %q", mgr.ClusterToken())
	}
	if !mgr.AutoFailoverEnabled() || mgr.SelfURL() != "http://127.0.0.1:18091" || len(mgr.Peers()) != 1 {
		t.Fatalf("unexpected manager config getters")
	}
	mgr.SetQuorum(2)
	mgr.SetAuthValidator(func(tok string) bool { return tok == "ok" })

	// Stale primary term is ignored; higher term updates term
	mgr.HandlePrimaryTerm(0)
	mgr.HandlePrimaryTerm(2)
	if err := mgr.DemoteWithTerm("http://127.0.0.1:18092", 5); err != nil {
		t.Fatalf("DemoteWithTerm failed: %v", err)
	}
	if mgr.Role() != RoleReplica {
		t.Fatalf("expected RoleReplica after DemoteWithTerm, got %v", mgr.Role())
	}
	st := mgr.Status()
	if st.Role != RoleReplica || st.Term < 5 {
		t.Fatalf("unexpected status after demotion: %+v", st)
	}

	mgr.Close()
	if !mgr.IsClosed() {
		t.Fatalf("expected IsClosed=true after Close")
	}
}

func TestHandlers_AuthMethodsAndErrors(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()

	mgr, err := NewManager(Config{
		Role:         RoleReplica,
		NodeID:       "rep-1",
		PrimaryURL:   "http://127.0.0.1:18091",
		ClusterToken: "secret-tok",
		Engine:       eng,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close()

	mux := http.NewServeMux()
	mgr.RegisterRoutes(mux)

	// Unauthorized request without cluster token -> 401
	reqUnauth := httptest.NewRequest(http.MethodPost, "/api/replication/demote", bytes.NewBufferString(`{}`))
	recUnauth := httptest.NewRecorder()
	mux.ServeHTTP(recUnauth, reqUnauth)
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized, got %d", recUnauth.Code)
	}

	// Wrong HTTP method -> 405
	for _, path := range []string{"/api/replication/ack", "/api/replication/promote", "/api/replication/demote", "/api/replication/vote", "/api/replication/leader"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("X-Cluster-Token", "secret-tok")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("GET %s expected 405, got %d", path, rec.Code)
		}
	}

	// Bad JSON on ack / vote / leader / demote -> 400
	for _, path := range []string{"/api/replication/ack", "/api/replication/vote", "/api/replication/leader", "/api/replication/demote"} {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(`{bad`))
		req.Header.Set("X-Cluster-Token", "secret-tok")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("POST %s bad JSON expected 400, got %d", path, rec.Code)
		}
	}

	// Valid VoteRequest + LeaderAnnouncement
	voteBody, _ := json.Marshal(VoteRequest{CandidateID: "rep-2", Term: 3, LastLSN: 10})
	reqVote := httptest.NewRequest(http.MethodPost, "/api/replication/vote", bytes.NewReader(voteBody))
	reqVote.Header.Set("X-Cluster-Token", "secret-tok")
	recVote := httptest.NewRecorder()
	mux.ServeHTTP(recVote, reqVote)
	if recVote.Code != http.StatusOK {
		t.Fatalf("POST /api/replication/vote expected 200, got %d", recVote.Code)
	}

	leaderBody, _ := json.Marshal(LeaderAnnouncement{LeaderID: "rep-2", LeaderURL: "http://127.0.0.1:18092", Term: 3})
	reqLeader := httptest.NewRequest(http.MethodPost, "/api/replication/leader", bytes.NewReader(leaderBody))
	reqLeader.Header.Set("X-Cluster-Token", "secret-tok")
	recLeader := httptest.NewRecorder()
	mux.ServeHTTP(recLeader, reqLeader)
	if recLeader.Code != http.StatusOK {
		t.Fatalf("POST /api/replication/leader expected 200, got %d", recLeader.Code)
	}

	// Client SetOnLSNProgress & LastHeartbeatTime
	cli := NewReplicationClient("http://127.0.0.1:18091", "rep-1", eng, 0)
	cli.SetOnLSNProgress(func(lsn int64) {})
	if cli.LastHeartbeatTime().IsZero() {
		t.Fatalf("expected non-zero LastHeartbeatTime on initialized client")
	}

	// Valid Promote -> 200 OK (now Primary)
	reqProm := httptest.NewRequest(http.MethodPost, "/api/replication/promote", bytes.NewBufferString(`{"term":4}`))
	reqProm.Header.Set("X-Cluster-Token", "secret-tok")
	recProm := httptest.NewRecorder()
	mux.ServeHTTP(recProm, reqProm)
	if recProm.Code != http.StatusOK {
		t.Fatalf("POST /api/replication/promote expected 200, got %d", recProm.Code)
	}

	// Valid Ack on Primary -> 200 OK
	reqAck := httptest.NewRequest(http.MethodPost, "/api/replication/ack", bytes.NewBufferString(`{"node_id":"rep-1","acked_lsn":5}`))
	reqAck.Header.Set("X-Cluster-Token", "secret-tok")
	recAck := httptest.NewRecorder()
	mux.ServeHTTP(recAck, reqAck)
	if recAck.Code != http.StatusOK {
		t.Fatalf("POST /api/replication/ack expected 200, got %d", recAck.Code)
	}

	// Valid Demote -> 200 OK
	reqDem := httptest.NewRequest(http.MethodPost, "/api/replication/demote", bytes.NewBufferString(`{"primary_url":"http://127.0.0.1:18092","term":6}`))
	reqDem.Header.Set("X-Cluster-Token", "secret-tok")
	recDem := httptest.NewRecorder()
	mux.ServeHTTP(recDem, reqDem)
	if recDem.Code != http.StatusOK {
		t.Fatalf("POST /api/replication/demote expected 200, got %d", recDem.Code)
	}

	// Manager LastHeartbeatTime + WALBroadcaster(0) default cap
	_ = mgr.LastHeartbeatTime()
	wb := NewWALBroadcaster(0)
	wb.Close()
}
