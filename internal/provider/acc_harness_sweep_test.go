package provider

import (
	"slices"
	"testing"

	"github.com/laravel/terraform-provider-laravel/internal/client"
)

// TestWithoutSharedIDs: a Serverless Postgres restore shares its source's ID,
// so a sweep must skip both, whichever of them has the test prefix. Otherwise
// sweeping a test restore deletes the source's databases and the source.
func TestWithoutSharedIDs(t *testing.T) {
	cluster := func(id, name string) client.DatabaseClusterData {
		return client.DatabaseClusterData{ID: id, Attributes: client.DatabaseClusterAttributes{Name: name}}
	}
	got := withoutSharedIDs([]client.DatabaseClusterData{
		cluster("db-1", "production"),
		cluster("db-1", testAccPrefix+"restore"),
		cluster("db-2", testAccPrefix+"cluster"),
		cluster("db-3", "staging"),
	})
	var names []string
	for _, c := range got {
		names = append(names, c.Attributes.Name)
	}
	if want := []string{testAccPrefix + "cluster", "staging"}; !slices.Equal(names, want) {
		t.Errorf("clusters left to sweep = %v, want %v", names, want)
	}
}

// TestParseTestAccPrefix: the prefix decides what a sweep deletes, so one
// that a resource type would reject or rewrite is refused up front.
func TestParseTestAccPrefix(t *testing.T) {
	for _, tc := range []struct {
		in, want string
		ok       bool
	}{
		{"", "tfacc-", true},
		{"tfci-", "tfci-", true},
		{"tf2-", "tf2-", true},
		{"tfci", "", false},
		{"TFCI-", "", false},
		{"tf_ci-", "", false},
		{"tf-ci-", "", false},
		{"2tf-", "", false},
	} {
		got, err := parseTestAccPrefix(tc.in)
		if (err == nil) != tc.ok || got != tc.want {
			t.Errorf("parseTestAccPrefix(%q) = %q, %v; want %q, ok %v", tc.in, got, err, tc.want, tc.ok)
		}
	}
}

// TestTestRecordName: a DNS record is swept by its name relative to the test
// domain, so the domain's own records are never swept, even when the domain's
// name starts with the prefix.
func TestTestRecordName(t *testing.T) {
	domain := testAccPrefix + "zone.dev"
	for _, tc := range []struct{ fqdn, want string }{
		{testAccPrefix + "abc." + domain, testAccPrefix + "abc"},
		{"_sip._tcp." + testAccPrefix + "abc." + domain, "_sip._tcp." + testAccPrefix + "abc"},
		{domain, ""},
		{testAccPrefix + "abc.other.dev", ""},
	} {
		got := testRecordName(tc.fqdn, domain)
		if got != tc.want {
			t.Errorf("testRecordName(%q) = %q, want %q", tc.fqdn, got, tc.want)
		}
		if isTestName(got) != (tc.want != "" && tc.want[0] != '_') {
			t.Errorf("%q would be swept: %v", tc.fqdn, isTestName(got))
		}
	}
}
