package replication_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"lionsql/pkg/replication"
	"lionsql/pkg/storage/memengine"
)

func TestBroadcaster_NegativeLSN_FailClosed(t *testing.T) {
	b := replication.NewWALBroadcaster(100)
	defer b.Close()

	_, _, err := b.Subscribe("replica-1", "127.0.0.1:5001", -5, 100)
	if err == nil {
		t.Fatalf("expected error on negative from_lsn, got nil")
	}
	if !errors.Is(err, replication.ErrInvalidLSN) {
		t.Fatalf("expected ErrInvalidLSN, got %v", err)
	}
}

func TestBroadcaster_FutureLSN_FailClosed(t *testing.T) {
	b := replication.NewWALBroadcaster(100)
	defer b.Close()

	// Broadcast records 1 to 5
	for i := int64(1); i <= 5; i++ {
		b.Broadcast(memengine.WALRecord{LSN: i})
	}

	// Requesting LSN 10 (ahead of latest LSN 5) must fail closed
	_, _, err := b.Subscribe("replica-drift", "127.0.0.1:5002", 10, 100)
	if err == nil {
		t.Fatalf("expected error on future from_lsn=10 when latest is 5, got nil")
	}
	if !errors.Is(err, replication.ErrWALFutureLSN) {
		t.Fatalf("expected ErrWALFutureLSN, got %v", err)
	}
}

func TestReplicationClient_InitialGap_FailClosed(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusOK)
		// Send frame with LSN 5 when replica expects from LSN 0
		w.Write([]byte(`{"lsn":5,"term":1,"ops":[]}` + "\n"))
	}))
	defer server.Close()

	eng := memengine.New()
	defer eng.Close()

	client := replication.NewReplicationClient(server.URL, "replica-gap", eng, 0)
	err := client.StreamOnceForTest(context.Background())
	if err == nil {
		t.Fatalf("expected error on initial LSN gap (received 5 expecting 1), got nil")
	}
}

func TestReplicationClient_StatusGone410_ErrorType(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "replication gap: purged from buffer", http.StatusGone)
	}))
	defer server.Close()

	eng := memengine.New()
	defer eng.Close()

	client := replication.NewReplicationClient(server.URL, "replica-purged", eng, 1)
	err := client.StreamOnceForTest(context.Background())
	if err == nil {
		t.Fatalf("expected error on 410 Gone, got nil")
	}
	if !errors.Is(err, replication.ErrWALHistoryPurged) {
		t.Fatalf("expected error wrapping ErrWALHistoryPurged, got %v", err)
	}
}
