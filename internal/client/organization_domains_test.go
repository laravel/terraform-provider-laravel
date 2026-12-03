package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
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
