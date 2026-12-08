package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Every error about a response names the request ID Laravel Cloud gave it, so
// a user who pastes the error gives support the exact request to look up.
func TestErrorsNameTheRequestID(t *testing.T) {
	const id = "0123456789abcdef-EZE"

	tests := map[string]struct {
		handler http.HandlerFunc
		method  string
		out     any
		want    string
	}{
		"error status": {
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"message":"The size value is invalid."}`))
			},
			method: http.MethodPatch,
			want:   "status 422",
		},
		"redirect": {
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "/", http.StatusFound)
			},
			method: http.MethodPost,
			want:   "302 redirect",
		},
		"non-JSON response": {
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				_, _ = w.Write([]byte("<!DOCTYPE html><html></html>"))
			},
			method: http.MethodGet,
			want:   "expected JSON response",
		},
		"oversized response": {
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(strings.Repeat(" ", maxResponseSize+1)))
			},
			method: http.MethodGet,
			want:   "exceeds the",
		},
		"undecodable response": {
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"data":`))
			},
			method: http.MethodGet,
			out:    &map[string]any{},
			want:   "decoding response",
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set(requestIDHeader, id)
				tt.handler(w, r)
			}))
			defer srv.Close()

			c := NewClient("token", WithBaseURL(srv.URL))
			err := c.do(context.Background(), tt.method, Pathf("/instances/inst-1"), nil, tt.out)
			if err == nil {
				t.Fatal("expected an error, got nil")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error %q lost its own message %q", err.Error(), tt.want)
			}
			if !strings.HasSuffix(err.Error(), " (request ID: "+id+")") {
				t.Errorf("error %q does not end with the request ID", err.Error())
			}
			if got := RequestID(err); got != id {
				t.Errorf("RequestID() = %q, want %q", got, id)
			}
		})
	}
}

// Code that checks the status, such as IsNotFound, still sees the APIError,
// which carries the ID in a field of its own.
func TestAPIErrorCarriesTheRequestID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(requestIDHeader, "abc123-LHR")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"Not found."}`))
	}))
	defer srv.Close()

	c := NewClient("token", WithBaseURL(srv.URL))
	err := c.do(context.Background(), http.MethodGet, Pathf("/instances/inst-1"), nil, nil)

	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error %T is not an *APIError", err)
	}
	if apiErr.RequestID != "abc123-LHR" {
		t.Errorf("APIError.RequestID = %q, want %q", apiErr.RequestID, "abc123-LHR")
	}
	if !IsNotFound(err) {
		t.Error("IsNotFound() = false for a 404")
	}
}

// A read retried after a 503 reports the ID of the response it finally gave
// up on, not the first one.
func TestRetriedReadReportsTheLastRequestID(t *testing.T) {
	delay := retryBaseDelay
	retryBaseDelay = time.Millisecond
	t.Cleanup(func() { retryBaseDelay = delay })

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set(requestIDHeader, "first-EZE")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set(requestIDHeader, "last-EZE")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"Not found."}`))
	}))
	defer srv.Close()

	c := NewClient("token", WithBaseURL(srv.URL))
	err := c.do(context.Background(), http.MethodGet, Pathf("/instances/inst-1"), nil, nil)
	if calls.Load() != 2 {
		t.Fatalf("server saw %d requests, want 2", calls.Load())
	}
	if got := RequestID(err); got != "last-EZE" {
		t.Errorf("RequestID() = %q, want %q", got, "last-EZE")
	}
	if strings.Contains(err.Error(), "first-EZE") {
		t.Errorf("error %q names the retried request's ID", err.Error())
	}
}

// A read whose context ends while it waits to retry still names the response
// it was waiting to retry, and is still a context error.
func TestInterruptedRetryKeepsTheRequestID(t *testing.T) {
	t.Run("during the backoff", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set(requestIDHeader, "backoff-EZE")
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"message":"Too Many Attempts."}`))
		}))
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		c := NewClient("token", WithBaseURL(srv.URL))
		err := c.do(ctx, http.MethodGet, Pathf("/instances/inst-1"), nil, nil)

		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("error %q is not context.DeadlineExceeded", err)
		}
		if got := RequestID(err); got != "backoff-EZE" {
			t.Errorf("RequestID() = %q, want %q", got, "backoff-EZE")
		}
		if !strings.HasSuffix(err.Error(), " (request ID: backoff-EZE)") {
			t.Errorf("error %q does not end with the request ID", err.Error())
		}
	})

	t.Run("while the retry waits for the rate limit", func(t *testing.T) {
		delay := retryBaseDelay
		retryBaseDelay = time.Millisecond
		t.Cleanup(func() { retryBaseDelay = delay })

		var c *Client
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Another request's 429 holds the organization's requests back.
			c.limitAll.pause(time.Now().Add(time.Hour))
			w.Header().Set(requestIDHeader, "paused-EZE")
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		c = NewClient(t.Name(), WithBaseURL(srv.URL), WithRateLimits(6000, 6000))
		err := c.do(ctx, http.MethodGet, Pathf("/instances/inst-1"), nil, nil)

		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("error %q is not context.DeadlineExceeded", err)
		}
		if got := RequestID(err); got != "paused-EZE" {
			t.Errorf("RequestID() = %q, want %q", got, "paused-EZE")
		}
	})
}

// An error stays as it was when the response has no request ID, or one that
// does not look like an ID, and when there was no response at all.
func TestErrorsWithoutARequestID(t *testing.T) {
	for name, header := range map[string]string{
		"missing":   "",
		"malformed": "not an id; see https://example.com",
		"too long":  strings.Repeat("a", 65),
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if header != "" {
					w.Header().Set(requestIDHeader, header)
				}
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"message":"Not found."}`))
			}))
			defer srv.Close()

			c := NewClient("token", WithBaseURL(srv.URL))
			err := c.do(context.Background(), http.MethodGet, Pathf("/instances/inst-1"), nil, nil)
			if strings.Contains(err.Error(), "request ID") {
				t.Errorf("error %q names a request ID", err.Error())
			}
			if got := RequestID(err); got != "" {
				t.Errorf("RequestID() = %q, want none", got)
			}
		})
	}

	t.Run("no response", func(t *testing.T) {
		srv := httptest.NewServer(http.NotFoundHandler())
		srv.Close()

		c := NewClient("token", WithBaseURL(srv.URL))
		err := c.do(context.Background(), http.MethodPost, Pathf("/instances"), nil, nil)
		if err == nil {
			t.Fatal("expected an error, got nil")
		}
		if got := RequestID(err); got != "" {
			t.Errorf("RequestID() = %q, want none", got)
		}
	})
}
