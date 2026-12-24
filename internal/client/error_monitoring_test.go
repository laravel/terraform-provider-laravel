package client

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// TestErrorMonitoringTurnedOnDuringDelete: when a configuration replaces a
// resource with another one for the same environment, Terraform can create and
// delete them at the same time. Error monitoring must end up on, whichever
// comes first.
func TestErrorMonitoringTurnedOnDuringDelete(t *testing.T) {
	var (
		mu       sync.Mutex
		on       = true
		arrived  = map[string]chan struct{}{"POST": make(chan struct{}), "DELETE": make(chan struct{})}
		turnedOn = make(chan struct{})
	)
	// overlap waits for the other request, which comes only when the client
	// lets the two overlap.
	overlap := func(other chan struct{}) {
		select {
		case <-other:
		case <-time.After(200 * time.Millisecond):
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(arrived[r.Method])
		if r.Method == http.MethodPost {
			overlap(arrived["DELETE"])
			mu.Lock()
			on = true
			mu.Unlock()
			close(turnedOn)
			_, _ = io.WriteString(w, `{"data":{"enabled":true}}`)
			return
		}
		overlap(turnedOn)
		mu.Lock()
		on = false
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	c := NewClient("token", WithBaseURL(srv.URL))
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		if _, err := c.EnableErrorMonitoring(context.Background(), "env-1", ErrorMonitoringRequest{}); err != nil {
			t.Error(err)
		}
	}()
	go func() {
		defer wg.Done()
		if err := c.DisableDeletedErrorMonitoring(context.Background(), "env-1"); err != nil {
			t.Error(err)
		}
	}()
	wg.Wait()
	if !on {
		t.Error("error monitoring is off, want on")
	}
}
