package provider

import (
	"fmt"
	"net/http"
	"strings"
)

// hostStatuses is the verification state of one hostname, as the API reports
// it for a domain and for its www. and wildcard subdomains.
func hostStatuses(status string) map[string]any {
	return map[string]any{"hostname_status": status, "ssl_status": status, "origin_status": status}
}

// subdomainOf is a domain's www. or wildcard subdomain, as the API reports it.
// A wildcard needs no verification records of its own.
func subdomainOf(attrs map[string]any, sub, status string) map[string]any {
	name := map[string]string{"www": "www.", "wildcard": "*."}[sub] + attrs["name"].(string)
	host := hostStatuses(status)
	records := map[string]any{
		"ssl": []any{}, "pre_verification": nil, "origin_cname": nil, "dcv": nil,
		"origin": map[string]any{"type": "A", "name": name, "value": "192.0.2.10"},
	}
	if sub == "www" {
		records["pre_verification"] = map[string]any{"type": "TXT", "name": "_cf-custom-hostname." + name, "value": "www-token"}
	}
	host["dns_records"] = records
	return host
}

func hostVerified(host map[string]any) bool {
	return host["hostname_status"] == "verified" && host["ssl_status"] == "verified" && host["origin_status"] == "verified"
}

// domainFullyVerified reports whether the domain and its www. and wildcard
// subdomains are verified.
func domainFullyVerified(attrs map[string]any) bool {
	for _, sub := range []string{"www", "wildcard"} {
		if host, ok := attrs[sub].(map[string]any); ok && !hostVerified(host) {
			return false
		}
	}
	return hostVerified(attrs)
}

// verifyDomain marks every hostname of the domain verified and turns on a
// root_to_www redirect that was waiting for that.
func verifyDomain(attrs map[string]any) {
	verifyHostnames(attrs)
	if attrs["waiting_redirect"] == "root_to_www" {
		attrs["redirect"] = "root_to_www"
	}
	delete(attrs, "waiting_redirect")
}

func verifyHostnames(attrs map[string]any) {
	attrs["stage"], attrs["action_required"] = "origin", nil
	for k, v := range hostStatuses("verified") {
		attrs[k] = v
	}
	for _, sub := range []string{"www", "wildcard"} {
		if _, ok := attrs[sub].(map[string]any); ok {
			attrs[sub] = subdomainOf(attrs, sub, "verified")
		}
	}
}

// seedDomain creates a domain with nothing verified yet. The API reports
// redirect only for root_to_www: www_to_root belongs to the www. subdomain,
// whose redirect it does not report.
func seedDomain(body map[string]any, _ string) map[string]any {
	a := cloneMap(body)
	for k, v := range hostStatuses("pending") {
		a[k] = v
	}
	a["redirect"], a["www"], a["wildcard"] = nil, nil, nil
	if redirect, _ := body["www_redirect"].(string); redirect != "" {
		a["www"] = subdomainOf(a, "www", "pending")
		if redirect == "root_to_www" {
			a["redirect"] = redirect
		}
	}
	a["wildcard_enabled"] = body["wildcard_enabled"] == true
	if a["wildcard_enabled"] == true {
		a["wildcard"] = subdomainOf(a, "wildcard", "pending")
	}
	a["downtime"] = body["verification_method"] != "pre_verification" && body["allow_downtime"] != false
	a["type"] = "root"
	a["stage"] = "pre_verification"
	a["action_required"] = "add_txt_records"
	// dns_records is required in the response and is how an operator learns
	// which records to create.
	a["dns_records"] = map[string]any{
		"ssl": []any{
			map[string]any{
				"type":  "TXT",
				"name":  "_acme-challenge.example.com",
				"value": "dcv-token",
			},
		},
		"pre_verification": map[string]any{
			"type":  "TXT",
			"name":  "_cf-custom-hostname.example.com",
			"value": "verify-token",
		},
		"origin": nil,
		"origin_cname": map[string]any{
			"type":  "CNAME",
			"name":  "example.com",
			"value": "origin.example.net",
		},
		"dcv": nil,
	}
	// Request fields the API does not report back.
	for _, k := range []string{"www_redirect", "verification_method", "allow_downtime"} {
		delete(a, k)
	}
	return a
}

// validateDomainPatch refuses what the API refuses: an update with nothing in
// it, and a new redirect or wildcard while any of the domain's hostnames is
// still verifying.
func validateDomainPatch(attrs, patch map[string]any) string {
	_, method := patch["verification_method"]
	_, redirect := patch["www_redirect"]
	_, wildcard := patch["wildcard_enabled"]
	if !method && !redirect && !wildcard {
		return "Provide a verification method, www redirect, or wildcard setting to update."
	}
	if (redirect || wildcard) && !domainFullyVerified(attrs) {
		return fmt.Sprintf("To change the redirect or wildcard of %s, wait until it and its other hostnames are verified.", attrs["name"])
	}
	return ""
}

// patchDomain changes the domain in place. A subdomain it adds starts out
// pending while the domain stays verified, and a root_to_www redirect that
// needs a new www. subdomain is not reported until that one verifies.
func patchDomain(attrs, patch map[string]any) {
	if v, ok := patch["www_redirect"]; ok {
		redirect, _ := v.(string)
		attrs["redirect"] = nil
		delete(attrs, "waiting_redirect")
		switch {
		case redirect == "":
			attrs["www"] = nil
		case attrs["www"] == nil:
			attrs["www"] = subdomainOf(attrs, "www", "pending")
			attrs["waiting_redirect"] = redirect
		case redirect == "root_to_www":
			attrs["redirect"] = redirect
		}
	}
	if v, ok := patch["wildcard_enabled"].(bool); ok {
		attrs["wildcard_enabled"] = v
		switch {
		case !v:
			attrs["wildcard"] = nil
		case attrs["wildcard"] == nil:
			attrs["wildcard"] = subdomainOf(attrs, "wildcard", "pending")
		}
	}
	if v, ok := patch["verification_method"]; ok {
		attrs["downtime"] = v != "pre_verification"
	}
}

// checkDomain answers POST /domains/{id}/verify, which checks a domain's DNS
// records. Every new domain verifies on its third check and a subdomain added
// to a verified domain on its first, except those of a domain named never.*,
// whose records are never created. A root_to_www redirect waiting for them is
// on by the check after that, except on a domain named stuck.*.
func (f *fakeCloud) checkDomain(spec crudSpec) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		id := r.PathValue("id")
		attrs, ok := f.objects["domain"][id]
		if !ok {
			writeError(w, http.StatusNotFound, fmt.Errorf("domain not found"))
			return
		}
		name, _ := attrs["name"].(string)
		switch {
		case f.busy[id] > 0:
			f.busy[id]--
		case strings.HasPrefix(name, "never."):
		case !domainFullyVerified(attrs) || strings.HasPrefix(name, "stuck."):
			verifyHostnames(attrs)
		default:
			verifyDomain(attrs)
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": f.dataWithParent(spec, id, attrs)})
	}
}
