package api

import (
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestWebhookDispatcher_SetTransportConcurrentWithDelivery_NoRace(t *testing.T) {
	d := NewWebhookDispatcher()
	defer d.Close()

	okTransport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader("ok")),
			Header:     make(http.Header),
		}, nil
	})
	d.SetTransport(okTransport)

	if err := d.Register(&Webhook{
		ID:      "h1",
		Name:    "race-hook",
		Table:   "*",
		Events:  []string{"create"},
		URL:     "http://example.invalid/hook",
		Enabled: true,
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 40; i++ {
			d.SetTransport(okTransport)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 40; i++ {
			d.Dispatch(RealtimeEvent{
				Action: ActionCreate,
				Table:  "orders",
				Record: map[string]any{"id": i},
			})
		}
	}()
	wg.Wait()
}
