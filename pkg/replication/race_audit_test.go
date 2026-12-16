package replication

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"
)

func TestReplicationClient_SettersAndStartStop_NoRace(t *testing.T) {
	c := NewReplicationClient("http://127.0.0.1:1", "r1", nil, 0)
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 25; i++ {
				c.SetOnLSNProgress(func(int64) {})
				c.SetOnTermReceived(func(int64) {})
				c.SetHTTPClient(&http.Client{Timeout: time.Second})
				c.SetClusterToken("tok")
			}
		}()
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.Start(ctx)
	c.Stop()
	wg.Wait()
}

func TestManager_ClusterTokenAndPromoteClose_NoRace(t *testing.T) {
	mgr, err := NewManager(Config{
		NodeID:     "n1",
		Role:       RoleReplica,
		PrimaryURL: "http://127.0.0.1:1",
		SelfURL:    "http://127.0.0.1:2",
		Peers:      []string{"http://127.0.0.1:2", "http://127.0.0.1:3"},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			mgr.SetClusterToken("token-abc")
		}
	}()

	_ = mgr.PromoteWithTerm(2)
	wg.Wait()
}
