package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestDNSRecordIDsArePathSegments: an ID that could change which route a
// request reaches is refused before anything is sent. url.JoinPath resolves
// ".." and the client splits a query string off at "?", so "../x" or "x?y"
// would otherwise send a PUT or DELETE somewhere else.
func TestDNSRecordIDsArePathSegments(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	c := NewClient("token", WithBaseURL(srv.URL+"/api"))
	ctx := context.Background()

	for _, id := range []string{"", ".", "..", "../../environments/env-1", "dnsrec-1?x=y", "dnsrec-1#x", "dnsrec-1/x", `dnsrec-1\x`, "dnsrec-%2e%2e", "dnsrec 1", "dnsrec-1\n"} {
		if err := c.DeleteDNSRecord(ctx, "orgdom-1", id); err == nil {
			t.Errorf("DeleteDNSRecord with record ID %q was sent", id)
		}
		if _, err := c.UpdateDNSRecord(ctx, id, "dnsrec-1", DNSRecordRequest{}); err == nil {
			t.Errorf("UpdateDNSRecord with domain ID %q was sent", id)
		}
		if _, err := c.GetOrganizationDomain(ctx, id); err == nil {
			t.Errorf("GetOrganizationDomain with ID %q was sent", id)
		}
	}
	if n := requests.Load(); n != 0 {
		t.Fatalf("%d requests were sent", n)
	}

	if err := c.DeleteDNSRecord(ctx, "orgdom-a2ed24d9", "dnsrec-a2ed24dc"); err != nil {
		t.Fatalf("DeleteDNSRecord with valid IDs: %v", err)
	}
	if n := requests.Load(); n != 1 {
		t.Fatalf("%d requests were sent for valid IDs, want 1", n)
	}
}

// TestSubdomainWritesDoNotOverlap: Terraform applies resources that don't refer
// to each other at the same time, but subdomains can still depend on each other,
// such as when one stops redirecting to another. Each write waits for the one
// before.
func TestSubdomainWritesDoNotOverlap(t *testing.T) {
	var active, overlaps, requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		if active.Add(1) > 1 {
			overlaps.Add(1)
		}
		time.Sleep(20 * time.Millisecond)
		active.Add(-1)
		_, _ = w.Write([]byte(`{"data": {"id": "orgdom-2"}}`))
	}))
	defer srv.Close()
	c := NewClient("token", WithBaseURL(srv.URL+"/api"))
	ctx := context.Background()

	var wg sync.WaitGroup
	for _, write := range []func() error{
		func() error {
			_, err := c.CreateOrganizationSubdomain(ctx, "orgdom-1", CreateOrganizationSubdomainRequest{})
			return err
		},
		func() error {
			_, err := c.UpdateOrganizationSubdomain(ctx, "orgdom-1", "orgdom-2", SubdomainConnection{})
			return err
		},
		func() error { return c.DeleteOrganizationSubdomain(ctx, "orgdom-1", "orgdom-2") },
	} {
		for range 2 {
			wg.Go(func() {
				if err := write(); err != nil {
					t.Error(err)
				}
			})
		}
	}
	wg.Wait()
	if n := requests.Load(); n != 6 {
		t.Errorf("%d requests were sent, want 6", n)
	}
	if n := overlaps.Load(); n != 0 {
		t.Errorf("%d writes started before the previous one ended", n)
	}
}
