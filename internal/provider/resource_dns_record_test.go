package provider

import "testing"

// TestRelativeDNSName: an imported name is written relative to its domain,
// unless the API would read the relative form as fully qualified, which
// would make it name another record.
func TestRelativeDNSName(t *testing.T) {
	for _, tc := range []struct{ fqdn, origin, want string }{
		{"example.com", "example.com", "@"},
		{"www.example.com", "example.com", "www"},
		{"_sip._tcp.example.com", "example.com", "_sip._tcp"},
		{"*.example.com", "example.com", "*"},
		{"mail.example.com.example.com", "example.com", "mail.example.com.example.com"},
		{"example.com.example.com", "example.com", "example.com.example.com"},
		{"www.example.com", "", "www.example.com"},
		{"www.other.com", "example.com", "www.other.com"},
	} {
		if got := relativeDNSName(tc.fqdn, tc.origin); got != tc.want {
			t.Errorf("relativeDNSName(%q, %q) = %q, want %q", tc.fqdn, tc.origin, got, tc.want)
		}
	}
}
