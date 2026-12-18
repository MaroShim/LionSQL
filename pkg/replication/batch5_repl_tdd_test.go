package replication

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBatch5_Replication_EmptyClusterTokenStillChecksAuthValidator(t *testing.T) {
	mgr := &Manager{
		clusterToken: "",
		authValidator: func(token string) bool {
			return token == "valid"
		},
	}

	unauthReq := httptest.NewRequest(http.MethodGet, "/api/replication/leader", nil)
	if mgr.isAuthorized(unauthReq) {
		t.Fatalf("expected unauthenticated request to be rejected when authValidator is set, even if clusterToken is empty")
	}

	emptyBearerReq := httptest.NewRequest(http.MethodGet, "/api/replication/leader", nil)
	emptyBearerReq.Header.Set("Authorization", "Bearer ")
	if mgr.isAuthorized(emptyBearerReq) {
		t.Fatalf("expected empty Authorization: Bearer header to be rejected when clusterToken is empty")
	}

	authReq := httptest.NewRequest(http.MethodGet, "/api/replication/leader", nil)
	authReq.Header.Set("Authorization", "Bearer valid")
	if !mgr.isAuthorized(authReq) {
		t.Fatalf("expected valid bearer token to be authorized")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestBatch5_ReplicationClient_SendsAck(t *testing.T) {
	var gotPath, gotToken string
	var gotBody []byte
	client := &ReplicationClient{
		primaryURL:   "http://primary.local",
		replicaID:    "rep-1",
		clusterToken: "tok-secret",
		httpClient: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				gotPath = r.URL.Path
				gotToken = r.Header.Get("X-Cluster-Token")
				if r.Body != nil {
					buf := make([]byte, 512)
					n, _ := r.Body.Read(buf)
					gotBody = buf[:n]
				}
				return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
			}),
		},
	}

	if err := client.sendAck(t.Context(), 42); err != nil {
		t.Fatalf("sendAck failed: %v", err)
	}
	if gotPath != "/api/replication/ack" || gotToken != "tok-secret" || len(gotBody) == 0 {
		t.Fatalf("unexpected ack request path=%q tok=%q body=%q", gotPath, gotToken, string(gotBody))
	}
	var decoded ackRequest
	if err := json.Unmarshal(gotBody, &decoded); err != nil {
		t.Fatalf("failed to unmarshal ack body %q: %v", string(gotBody), err)
	}
	if decoded.NodeID != "rep-1" || decoded.AckedLSN != 42 {
		t.Fatalf("ack payload mismatch: got NodeID=%q AckedLSN=%d, want 'rep-1'/42", decoded.NodeID, decoded.AckedLSN)
	}
}
