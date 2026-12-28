package provider

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// fakeSubdomain is a subdomain of an organization domain. Where it points is a
// domain of an environment, as the API models it: domain is that domain's ID, or
// empty when the subdomain is not connected.
type fakeSubdomain struct {
	parentID, name string
	domain         string
}

// fakeSubdomains models the subdomains added to the organization domains.
type fakeSubdomains struct {
	items map[string]*fakeSubdomain
	// redirects maps a domain that redirects to the one it redirects to.
	redirects map[string]string
	// hideTargets makes the API leave out what subdomains point at, and answer
	// 404 for it, as it does for a token that cannot view it.
	hideTargets bool
	// forbidLists makes that many of the next lists of an environment's domains
	// answer 403.
	forbidLists int
	// deletesNotFound makes that many of the next deletes answer 404 while the
	// subdomain stays.
	deletesNotFound int
	// writes records the method and body of every POST and PUT.
	writes []fakeDNSWrite
}

var fakeSubdomainLabelRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

// registerOrganizationSubdomainRoutes serves the subdomain routes the way the
// API answers them:
//   - what a subdomain points at is reported only when it is included, and not
//     its wildcard, which only the domain itself reports;
//   - an environment's list of domains leaves out the wildcard too;
//   - turning the wildcard on or off gives the subdomain another domain, which
//     has to verify, and the subdomains redirecting to it follow;
//   - a subdomain whose domain is deleted stays, pointing at nothing, and so do
//     the ones redirecting to it. An update connects it again;
//   - a subdomain that is its environment's primary domain can be neither moved
//     nor deleted.
func (f *fakeCloud) registerOrganizationSubdomainRoutes(mux *http.ServeMux) {
	const subdomains = "/organization-domains/{domain}/subdomains"
	f.subdomains = &fakeSubdomains{items: map[string]*fakeSubdomain{}, redirects: map[string]string{}}
	notFound := func(w http.ResponseWriter) { writeError(w, http.StatusNotFound, fmt.Errorf("Not Found")) }
	refuse := func(w http.ResponseWriter, msg string) {
		writeError(w, http.StatusUnprocessableEntity, fmt.Errorf("%s", msg))
	}
	// apex wraps a handler with the lock and the lookup of the parent domain.
	apex := func(next func(w http.ResponseWriter, r *http.Request, d fakeOrgDomain)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			f.mu.Lock()
			defer f.mu.Unlock()
			i := slices.IndexFunc(f.orgDomains.domains, func(d fakeOrgDomain) bool { return d.id == r.PathValue("domain") })
			if i < 0 || f.orgDomains.unavailable {
				notFound(w)
				return
			}
			next(w, r, f.orgDomains.domains[i])
		}
	}
	one := func(next func(w http.ResponseWriter, r *http.Request, s *fakeSubdomain)) http.HandlerFunc {
		return apex(func(w http.ResponseWriter, r *http.Request, d fakeOrgDomain) {
			s, ok := f.subdomains.items[r.PathValue("id")]
			if !ok || s.parentID != d.id {
				notFound(w)
				return
			}
			next(w, r, s)
		})
	}

	mux.HandleFunc("GET "+subdomains, apex(func(w http.ResponseWriter, r *http.Request, d fakeOrgDomain) {
		var ids []string
		for id, s := range f.subdomains.items {
			if s.parentID == d.id {
				ids = append(ids, id)
			}
		}
		sort.Slice(ids, func(i, j int) bool { return f.subdomains.items[ids[i]].name < f.subdomains.items[ids[j]].name })
		out := []any{}
		for _, id := range ids {
			out = append(out, f.subdomainView(r, id))
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": out})
	}))
	mux.HandleFunc("POST "+subdomains, apex(func(w http.ResponseWriter, r *http.Request, d fakeOrgDomain) {
		body := decodeBody(r)
		f.subdomains.writes = append(f.subdomains.writes, fakeDNSWrite{"POST", body})
		label, _ := body["subdomain"].(string)
		name := label + "." + d.name
		switch {
		case !fakeSubdomainLabelRe.MatchString(label) || len(label) > 63:
			refuse(w, "The subdomain may only contain lowercase letters, numbers, and hyphens.")
			return
		case label == "www":
			refuse(w, "Laravel Cloud sets up the www subdomain when the domain itself is connected.")
			return
		case f.subdomainNameTaken(name):
			refuse(w, name+" is already in use.")
			return
		}
		for _, rec := range f.orgDomains.records {
			if rec.domainID == d.id && (rec.name == name || strings.HasSuffix(rec.name, "."+name)) {
				refuse(w, fmt.Sprintf("Delete the %s record on %s first.", rec.typ, rec.name))
				return
			}
		}
		s := &fakeSubdomain{parentID: d.id, name: name}
		if msg := f.connectSubdomain(s, body); msg != "" {
			refuse(w, msg)
			return
		}
		f.seq++
		id := fmt.Sprintf("orgdom-%d", f.seq)
		f.subdomains.items[id] = s
		writeJSON(w, http.StatusCreated, map[string]any{"data": f.subdomainView(r, id)})
	}))
	mux.HandleFunc("GET "+subdomains+"/{id}", one(func(w http.ResponseWriter, r *http.Request, _ *fakeSubdomain) {
		writeJSON(w, http.StatusOK, map[string]any{"data": f.subdomainView(r, r.PathValue("id"))})
	}))
	mux.HandleFunc("PUT "+subdomains+"/{id}", one(func(w http.ResponseWriter, r *http.Request, s *fakeSubdomain) {
		body := decodeBody(r)
		f.subdomains.writes = append(f.subdomains.writes, fakeDNSWrite{"PUT", body})
		if _, ok := body["subdomain"]; ok {
			refuse(w, "A subdomain cannot be renamed.")
			return
		}
		if env := f.primaryOf(s.domain); env != "" && (body["mode"] != "environment" || body["environment_id"] != env) {
			refuse(w, "This subdomain is its environment's primary domain. Unset it as primary first.")
			return
		}
		if msg := f.connectSubdomain(s, body); msg != "" {
			refuse(w, msg)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": f.subdomainView(r, r.PathValue("id"))})
	}))
	mux.HandleFunc("DELETE "+subdomains+"/{id}", one(func(w http.ResponseWriter, r *http.Request, s *fakeSubdomain) {
		if f.subdomains.deletesNotFound > 0 {
			f.subdomains.deletesNotFound--
			notFound(w)
			return
		}
		if f.primaryOf(s.domain) != "" {
			refuse(w, "This subdomain is its environment's primary domain. Unset it as primary first.")
			return
		}
		f.deleteDomain(s.domain)
		delete(f.subdomains.items, r.PathValue("id"))
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.HandleFunc("GET /environments/{eid}/domains", func(w http.ResponseWriter, r *http.Request) {
		filters, ok := listFilters(w, r, []string{"name"})
		if !ok {
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.subdomains.forbidLists > 0 {
			f.subdomains.forbidLists--
			writeError(w, http.StatusForbidden, fmt.Errorf("This action is unauthorized."))
			return
		}
		out := []any{}
		for _, id := range f.children["domain:"+r.PathValue("eid")] {
			attrs, ok := f.objects["domain"][id]
			if !ok || !matchesFilters(attrs, filters) {
				continue
			}
			attrs = cloneMap(attrs)
			delete(attrs, "wildcard_enabled")
			out = append(out, jsonAPIData(id, "domains", attrs))
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": out})
	})
}

// subdomainNameTaken reports whether a subdomain or a domain has the name.
func (f *fakeCloud) subdomainNameTaken(name string) bool {
	for _, s := range f.subdomains.items {
		if s.name == name {
			return true
		}
	}
	for _, attrs := range f.objects["domain"] {
		if attrs["name"] == name {
			return true
		}
	}
	return false
}

// connectSubdomain points the subdomain where the body says, or returns the
// message of the 422 the API answers. The caller holds f.mu.
func (f *fakeCloud) connectSubdomain(s *fakeSubdomain, body map[string]any) string {
	var env, target string
	wildcard := false
	switch body["mode"] {
	case "environment":
		env, _ = body["environment_id"].(string)
		if _, ok := f.envs[env]; !ok {
			return "Select an environment you can add domains to."
		}
		wildcard = body["wildcard"] == true
	case "redirect":
		target, _ = body["redirect_domain_id"].(string)
		if _, ok := f.objects["domain"][target]; !ok || f.subdomains.redirects[target] != "" || target == s.domain {
			return "Select a hostname served by an environment you can add domains to."
		}
		env = f.parents["domain"][target]
	default:
		return "The selected mode is invalid."
	}

	old := s.domain
	attrs, connected := f.objects["domain"][old]
	switch {
	case !connected:
		s.domain = f.newDomain(env, s.name, wildcard)
	case attrs["wildcard_enabled"] != wildcard:
		// Another domain takes its name, and what pointed at the old one
		// follows while an environment serves it.
		s.domain = f.newDomain(env, s.name, wildcard)
		for from, to := range f.subdomains.redirects {
			if to == old && target == "" {
				f.subdomains.redirects[from] = s.domain
			}
		}
		if primary := f.primaryOf(old); primary != "" {
			f.primaryDomains[primary] = s.domain
		}
		f.deleteDomain(old)
	default:
		if target != "" {
			f.deleteRedirectsTo(old)
		}
		f.moveDomain(old, env)
	}
	delete(f.subdomains.redirects, s.domain)
	if target != "" {
		f.subdomains.redirects[s.domain] = target
	}
	return ""
}

func (f *fakeCloud) newDomain(env, name string, wildcard bool) string {
	f.seq++
	id := fmt.Sprintf("domain-%d", f.seq)
	if f.objects["domain"] == nil {
		f.objects["domain"] = map[string]map[string]any{}
	}
	if f.parents["domain"] == nil {
		f.parents["domain"] = map[string]string{}
	}
	f.objects["domain"][id] = seedDomain(map[string]any{"name": name, "wildcard_enabled": wildcard}, env)
	f.busy[id] = 2
	f.moveDomain(id, env)
	return id
}

func (f *fakeCloud) moveDomain(id, env string) {
	old := "domain:" + f.parents["domain"][id]
	f.children[old] = slices.DeleteFunc(f.children[old], func(child string) bool { return child == id })
	f.children["domain:"+env] = append(f.children["domain:"+env], id)
	f.parents["domain"][id] = env
}

// deleteDomain deletes a domain and the ones redirecting to it.
func (f *fakeCloud) deleteDomain(id string) {
	f.deleteRedirectsTo(id)
	delete(f.subdomains.redirects, id)
	delete(f.objects["domain"], id)
}

func (f *fakeCloud) deleteRedirectsTo(id string) {
	for from, to := range f.subdomains.redirects {
		if to == id {
			delete(f.subdomains.redirects, from)
			delete(f.objects["domain"], from)
		}
	}
}

// primaryOf returns the environment whose primary domain it is, if any.
func (f *fakeCloud) primaryOf(domain string) string {
	for env, primary := range f.primaryDomains {
		if domain != "" && primary == domain {
			return env
		}
	}
	return ""
}

func (f *fakeCloud) subdomainView(r *http.Request, id string) map[string]any {
	s := f.subdomains.items[id]
	data := jsonAPIData(id, "organization_subdomains", map[string]any{
		"name": s.name, "source": "registered", "created_at": "2026-12-01T12:00:00.000000Z",
	})
	_, connected := f.objects["domain"][s.domain]
	target := f.subdomains.redirects[s.domain]
	related := func(set bool, typ, id string) map[string]any {
		if !set || !connected || f.subdomains.hideTargets {
			return map[string]any{"data": nil}
		}
		return map[string]any{"data": map[string]any{"type": typ, "id": id}}
	}
	relationships := map[string]any{}
	for _, include := range strings.Split(r.URL.Query().Get("include"), ",") {
		switch include {
		case "environment":
			relationships[include] = related(target == "", "environments", f.parents["domain"][s.domain])
		case "redirectDomain":
			relationships[include] = related(target != "", "domains", target)
		}
	}
	if len(relationships) > 0 {
		data["relationships"] = relationships
	}
	return data
}
