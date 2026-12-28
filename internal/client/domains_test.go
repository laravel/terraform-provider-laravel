package client

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestFindDomain: the API's name filter matches any part of a name, so only a
// domain with that exact name is the one asked for.
func TestFindDomain(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Path + " " + r.URL.Query().Get("filter[name]"); got != "/api/environments/env-1/domains docs.example.com" {
			t.Errorf("requested %q", got)
		}
		_, _ = fmt.Fprint(w, `{"data": [
			{"id": "domain-1", "attributes": {"name": "old-docs.example.com"}},
			{"id": "domain-2", "attributes": {"name": "docs.example.com"}}
		]}`)
	}))
	defer srv.Close()
	c := NewClient("token", WithBaseURL(srv.URL+"/api"))

	domain, err := c.FindDomain(context.Background(), "env-1", "docs.example.com")
	if err != nil || domain == nil || domain.ID != "domain-2" {
		t.Fatalf("found %+v, %v; want domain-2", domain, err)
	}
}

// TestFindDomainNone: a domain that only contains the name is not a match.
func TestFindDomainNone(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"data": [{"id": "domain-1", "attributes": {"name": "old-docs.example.com"}}]}`)
	}))
	defer srv.Close()
	c := NewClient("token", WithBaseURL(srv.URL+"/api"))

	if domain, err := c.FindDomain(context.Background(), "env-1", "docs.example.com"); err != nil || domain != nil {
		t.Fatalf("found %+v, %v; want none", domain, err)
	}
}
