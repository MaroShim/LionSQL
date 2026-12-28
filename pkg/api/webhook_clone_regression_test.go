package api

import (
	"sync"
	"testing"
)

func TestWebhook_ReturnedCopiesAreIsolatedUnderConcurrency(t *testing.T) {
	d := NewWebhookDispatcher()
	defer d.Close()

	wh := &Webhook{
		Name:    "iso-test",
		Table:   "orders",
		Events:  []string{"create"},
		URL:     "https://example.com/hook",
		Headers: map[string]string{"X-Init": "1"},
		Enabled: true,
	}
	if err := d.Register(wh); err != nil {
		t.Fatalf("Register: %v", err)
	}

	// Mutate caller's original struct after Register.
	wh.Events[0] = "mutated"
	wh.Headers["X-Init"] = "mutated"

	got, ok := d.Get(wh.ID)
	if !ok {
		t.Fatalf("expected webhook %q", wh.ID)
	}
	if got.Events[0] != "create" || got.Headers["X-Init"] != "1" {
		t.Fatalf("stored webhook mutated by caller: events=%v headers=%v", got.Events, got.Headers)
	}

	// Concurrent Get/List/Update must be race-free under -race.
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				if c, ok := d.Get(wh.ID); ok && c.Headers != nil {
					c.Headers["X-Temp"] = "read-copy"
				}
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_ = d.Update(wh.ID, &Webhook{
					Events:  []string{"update"},
					Headers: map[string]string{"X-Upd": "2"},
					Enabled: true,
				})
			}
		}()
	}
	wg.Wait()
}
