package provider

import (
	"fmt"
	"net/http"
	"net/netip"
	"regexp"
	"sort"
	"strings"
)

// The organization domains the fake hosts DNS for. They can't be created
// through the API, so the fake starts with them.
const (
	// fakeOrgDomainID is acme-demo.dev, bought through Laravel Cloud.
	fakeOrgDomainID   = "orgdom-0001"
	fakeOrgDomainName = "acme-demo.dev"
	// fakeExternalDomainID is example-external.com, registered elsewhere and
	// not pointed at Laravel Cloud's nameservers yet.
	fakeExternalDomainID = "orgdom-0002"
)

type fakeOrgDomain struct {
	id, name, source      string
	nameserversVerifiedAt any
	registration          any
}

type fakeDNSRecord struct {
	domainID         string
	typ, name, value string
	// ttl and priority are nil or an int64, as the API reports them.
	ttl, priority any
}

// fakeOrgDomains models the organization domains and the DNS records added
// to them.
type fakeOrgDomains struct {
	domains []fakeOrgDomain
	records map[string]*fakeDNSRecord
	// unavailable makes every domain route answer 404, as Laravel Cloud does
	// for an organization that cannot manage domains through the API.
	unavailable bool
	// deletesNotFound makes that many of the next record deletes answer 404
	// while the record stays.
	deletesNotFound int
	// writes records the method and body of every POST and PUT.
	writes []fakeDNSWrite
}

type fakeDNSWrite struct {
	method string
	body   map[string]any
}

// registerOrganizationDomainRoutes serves the domain and DNS record routes
// the way the API answers them:
//   - only apex domains are listed, sorted by name, filtered by a substring
//     of the name;
//   - a record's name may be "@", relative or fully qualified (a trailing dot
//     makes it absolute) and is stored lowercase and fully qualified;
//   - values are trimmed, CNAME, MX and SRV targets are lowercased without a
//     trailing dot, and AAAA addresses lowercased;
//   - an SRV record takes its weight and port, and a CAA record its tag and
//     flags, as fields of their own, but reports a single value: "weight port
//     target" and `flags tag "value"`;
//   - a TTL left out is reported as null, meaning 300;
//   - PUT replaces the whole record: fields left out are cleared;
//   - a record that repeats another, or a CNAME that shares its name, is
//     refused with a 422 on name.
func (f *fakeCloud) registerOrganizationDomainRoutes(mux *http.ServeMux) {
	const records = "/organization-domains/{domain}/dns-records"
	f.orgDomains = &fakeOrgDomains{
		domains: []fakeOrgDomain{
			{
				id: fakeOrgDomainID, name: fakeOrgDomainName, source: "registered",
				nameserversVerifiedAt: "2026-11-30T12:00:00.000000Z",
				registration: map[string]any{
					"status": "registered", "autorenew_enabled": true, "expires_at": "2027-11-30T12:00:00.000000Z",
				},
			},
			{id: fakeExternalDomainID, name: "example-external.com", source: "external"},
		},
		records: map[string]*fakeDNSRecord{},
	}
	notFound := func(w http.ResponseWriter) {
		writeError(w, http.StatusNotFound, fmt.Errorf("Not Found"))
	}
	domain := func(w http.ResponseWriter, r *http.Request) (*fakeOrgDomain, bool) {
		if f.orgDomains.unavailable {
			notFound(w)
			return nil, false
		}
		for i := range f.orgDomains.domains {
			if d := &f.orgDomains.domains[i]; d.id == r.PathValue("domain") {
				return d, true
			}
		}
		notFound(w)
		return nil, false
	}
	record := func(w http.ResponseWriter, r *http.Request, d *fakeOrgDomain) (*fakeDNSRecord, bool) {
		rec, ok := f.orgDomains.records[r.PathValue("id")]
		if !ok || rec.domainID != d.id {
			notFound(w)
			return nil, false
		}
		return rec, true
	}

	mux.HandleFunc("GET /organization-domains", func(w http.ResponseWriter, r *http.Request) {
		filters, ok := listFilters(w, r, []string{"name"})
		if !ok {
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.orgDomains.unavailable {
			notFound(w)
			return
		}
		out := []any{}
		for _, d := range f.orgDomains.domains {
			if strings.Contains(d.name, filters["name"]) {
				out = append(out, d.view())
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": out})
	})
	mux.HandleFunc("GET /organization-domains/{domain}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if d, ok := domain(w, r); ok {
			writeJSON(w, http.StatusOK, map[string]any{"data": d.view()})
		}
	})
	mux.HandleFunc("GET "+records, func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		d, ok := domain(w, r)
		if !ok {
			return
		}
		var ids []string
		for id, rec := range f.orgDomains.records {
			if rec.domainID == d.id {
				ids = append(ids, id)
			}
		}
		sort.Slice(ids, func(i, j int) bool {
			a, b := f.orgDomains.records[ids[i]], f.orgDomains.records[ids[j]]
			if a.name != b.name {
				return a.name < b.name
			}
			if a.typ != b.typ {
				return a.typ < b.typ
			}
			return fakeSeq(ids[i]) < fakeSeq(ids[j])
		})
		out := []any{}
		for _, id := range ids {
			out = append(out, f.dnsRecordView(id))
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": out})
	})
	mux.HandleFunc("POST "+records, func(w http.ResponseWriter, r *http.Request) {
		body := decodeBody(r)
		f.mu.Lock()
		defer f.mu.Unlock()
		d, ok := domain(w, r)
		if !ok {
			return
		}
		f.orgDomains.writes = append(f.orgDomains.writes, fakeDNSWrite{"POST", body})
		rec, msg := f.dnsRecordFromBody(d, body, "")
		if msg != "" {
			writeError(w, http.StatusUnprocessableEntity, fmt.Errorf("%s", msg))
			return
		}
		f.seq++
		id := fmt.Sprintf("dnsrec-%d", f.seq)
		f.orgDomains.records[id] = rec
		writeJSON(w, http.StatusCreated, map[string]any{"data": f.dnsRecordView(id)})
	})
	mux.HandleFunc("GET "+records+"/{id}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		d, ok := domain(w, r)
		if !ok {
			return
		}
		if _, ok := record(w, r, d); !ok {
			return
		}
		doc := map[string]any{"data": f.dnsRecordView(r.PathValue("id"))}
		if r.URL.Query().Get("include") == "domain" {
			doc["data"].(map[string]any)["relationships"] = relationshipTo("domain", "organization_domains", d.id)
			doc["included"] = []any{d.view()}
		}
		writeJSON(w, http.StatusOK, doc)
	})
	mux.HandleFunc("PUT "+records+"/{id}", func(w http.ResponseWriter, r *http.Request) {
		body := decodeBody(r)
		f.mu.Lock()
		defer f.mu.Unlock()
		d, ok := domain(w, r)
		if !ok {
			return
		}
		if _, ok := record(w, r, d); !ok {
			return
		}
		f.orgDomains.writes = append(f.orgDomains.writes, fakeDNSWrite{"PUT", body})
		rec, msg := f.dnsRecordFromBody(d, body, r.PathValue("id"))
		if msg != "" {
			writeError(w, http.StatusUnprocessableEntity, fmt.Errorf("%s", msg))
			return
		}
		f.orgDomains.records[r.PathValue("id")] = rec
		writeJSON(w, http.StatusOK, map[string]any{"data": f.dnsRecordView(r.PathValue("id"))})
	})
	mux.HandleFunc("DELETE "+records+"/{id}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		d, ok := domain(w, r)
		if !ok {
			return
		}
		if _, ok := record(w, r, d); !ok {
			return
		}
		if f.orgDomains.deletesNotFound > 0 {
			f.orgDomains.deletesNotFound--
			notFound(w)
			return
		}
		delete(f.orgDomains.records, r.PathValue("id"))
		w.WriteHeader(http.StatusNoContent)
	})
}

func (d fakeOrgDomain) view() map[string]any {
	return jsonAPIData(d.id, "organization_domains", map[string]any{
		"name":                    d.name,
		"source":                  d.source,
		"nameservers_verified_at": d.nameserversVerifiedAt,
		"registration":            d.registration,
		"created_at":              "2026-11-30T12:00:00.000000Z",
	})
}

func (f *fakeCloud) dnsRecordView(id string) map[string]any {
	rec := f.orgDomains.records[id]
	return jsonAPIData(id, "dns_records", map[string]any{
		"type":       rec.typ,
		"name":       rec.name,
		"value":      rec.value,
		"ttl":        rec.ttl,
		"priority":   rec.priority,
		"created_at": "2026-12-01T12:00:00.000000Z",
		"updated_at": "2026-12-01T12:00:00.000000Z",
	})
}

// fakeDNSLabel is one label of a record name, as the API accepts it.
const fakeDNSLabel = `[a-z0-9_](?:[a-z0-9_-]{0,61}[a-z0-9_])?`

var (
	fakeDNSNameRe     = regexp.MustCompile(`^(?:\*\.)?` + fakeDNSLabel + `(?:\.` + fakeDNSLabel + `)*$`)
	fakeDNSHostnameRe = regexp.MustCompile(`^` + fakeDNSLabel + `(?:\.` + fakeDNSLabel + `)+$`)
	fakeSRVRe         = regexp.MustCompile(`^(\d{1,5}) (\d{1,5}) (\S+)$`)
	fakeCAARe         = regexp.MustCompile(`(?i)^(\d{1,3}) (issue|issuewild|iodef) "[^"]*"$`)
	fakeSpacesRe      = regexp.MustCompile(`\s+`)
)

// dnsRecordFromBody validates a POST or PUT body the way the API does and
// returns the record it stores, or the message of the 422 it answers.
// replacing is the ID of the record a PUT replaces.
func (f *fakeCloud) dnsRecordFromBody(d *fakeOrgDomain, body map[string]any, replacing string) (*fakeDNSRecord, string) {
	typ, _ := body["type"].(string)
	switch typ {
	case "A", "AAAA", "CNAME", "TXT", "MX", "SRV", "CAA":
	default:
		return nil, "Select a supported record type."
	}
	name, _ := body["name"].(string)
	if name == "" || len(name) > 253 {
		return nil, "Enter a valid record name."
	}
	value, _ := body["value"].(string)
	if value == "" || len(value) > 4000 {
		return nil, "Enter a value."
	}
	ttl, bad := fakeInt(body, "ttl", 0, 2147483647)
	if bad {
		return nil, "The TTL must be a whole number of seconds."
	}
	priority, bad := fakeInt(body, "priority", 0, 65535)
	if bad {
		return nil, "The priority must be a number between 0 and 65535."
	}
	weight, bad := fakeInt(body, "weight", 0, 65535)
	if bad || typ == "SRV" && weight == nil {
		return nil, "The weight must be a number between 0 and 65535."
	}
	port, bad := fakeInt(body, "port", 0, 65535)
	if bad || typ == "SRV" && port == nil {
		return nil, "The port must be a number between 0 and 65535."
	}
	tag, _ := body["tag"].(string)
	if body["tag"] != nil && tag != "issue" && tag != "issuewild" && tag != "iodef" || typ == "CAA" && tag == "" {
		return nil, "Select a supported tag."
	}
	flags, bad := fakeInt(body, "flags", 0, 128)
	if bad || flags != nil && *flags != 0 && *flags != 128 {
		return nil, "The flags must be 0 or 128."
	}
	if typ == "CAA" && strings.Contains(value, `"`) {
		return nil, "The value may not contain quotes."
	}

	value = strings.TrimSpace(value)
	switch typ {
	case "SRV":
		value = fmt.Sprintf("%d %d %s", *weight, *port, value)
	case "CAA":
		var fl int64
		if flags != nil {
			fl = *flags
		}
		value = fmt.Sprintf(`%d %s "%s"`, fl, tag, value)
	}

	rec := &fakeDNSRecord{domainID: d.id, typ: typ, name: fakeQualify(name, d.name), value: fakeNormalizeValue(typ, value)}
	if ttl != nil {
		rec.ttl = *ttl
	}
	if priority != nil {
		rec.priority = *priority
	}
	if msg := rec.validate(d.name, priority != nil); msg != "" {
		return nil, msg
	}
	for id, other := range f.orgDomains.records {
		if id == replacing || other.domainID != d.id || other.name != rec.name {
			continue
		}
		if other.typ == rec.typ && other.value == rec.value {
			return nil, "This record already exists."
		}
		if other.typ == "CNAME" || rec.typ == "CNAME" {
			return nil, "A CNAME record cannot share its name with another record."
		}
	}
	return rec, ""
}

func (rec *fakeDNSRecord) validate(zone string, hasPriority bool) string {
	if rec.name != zone && !strings.HasSuffix(rec.name, "."+zone) {
		return "The name must be within " + zone + "."
	}
	if len(rec.name) > 253 || !fakeDNSNameRe.MatchString(rec.name) {
		return "The name must be a valid DNS name."
	}
	if rec.typ == "CNAME" && rec.name == zone {
		return "A CNAME record cannot be added at the root of the domain."
	}
	isHostname := func(v string) bool {
		_, err := netip.ParseAddr(v)
		return len(v) <= 253 && err != nil && fakeDNSHostnameRe.MatchString(v)
	}
	switch rec.typ {
	case "A":
		if a, err := netip.ParseAddr(rec.value); err != nil || !a.Is4() {
			return "The value must be a valid IPv4 address."
		}
	case "AAAA":
		if a, err := netip.ParseAddr(rec.value); err != nil || !a.Is6() {
			return "The value must be a valid IPv6 address."
		}
	case "CNAME":
		if !isHostname(rec.value) {
			return "The value must be a valid hostname."
		}
		if rec.value == rec.name {
			return "A CNAME record cannot point to itself."
		}
	case "MX":
		if !isHostname(rec.value) {
			return "The value must be a valid mail server hostname."
		}
	case "SRV":
		m := fakeSRVRe.FindStringSubmatch(rec.value)
		if m == nil {
			return `The value must be the weight, port and target, such as "5 5060 sip.example.com".`
		}
		if !isHostname(m[3]) {
			return "The target must be a valid hostname."
		}
	case "CAA":
		if !fakeCAARe.MatchString(rec.value) {
			return `The value must be the flags, tag and quoted value, such as 0 issue "letsencrypt.org".`
		}
	}
	takesPriority := rec.typ == "MX" || rec.typ == "SRV"
	if takesPriority && !hasPriority {
		return "The priority is required."
	}
	if !takesPriority && hasPriority {
		return rec.typ + " records do not take a priority."
	}
	return ""
}

// fakeQualify writes a record name fully qualified and lowercase.
func fakeQualify(name, origin string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	origin = strings.ToLower(strings.TrimRight(strings.TrimSpace(origin), "."))
	switch {
	case name == "" || name == "@":
		return origin
	case strings.HasSuffix(name, "."):
		return strings.TrimRight(name, ".")
	case name == origin || strings.HasSuffix(name, "."+origin):
		return name
	}
	return name + "." + origin
}

// fakeNormalizeValue stores a value the way the API does.
func fakeNormalizeValue(typ, value string) string {
	value = strings.TrimSpace(value)
	switch typ {
	case "CNAME", "MX":
		return strings.TrimRight(strings.ToLower(value), ".")
	case "SRV":
		parts := strings.Split(fakeSpacesRe.ReplaceAllString(value, " "), " ")
		parts[len(parts)-1] = strings.TrimRight(strings.ToLower(parts[len(parts)-1]), ".")
		return strings.Join(parts, " ")
	case "AAAA":
		return strings.ToLower(value)
	case "CAA":
		return regexp.MustCompile(`^(\d+)\s+(\S+)\s+`).ReplaceAllString(value, "$1 $2 ")
	}
	return value
}

// fakeInt reads an optional whole number from a decoded JSON body. bad is
// true when it is not a whole number between lo and hi.
func fakeInt(body map[string]any, key string, lo, hi int64) (v *int64, bad bool) {
	raw, ok := body[key]
	if !ok || raw == nil {
		return nil, false
	}
	n, ok := raw.(float64)
	if !ok || n != float64(int64(n)) || int64(n) < lo || int64(n) > hi {
		return nil, true
	}
	i := int64(n)
	return &i, false
}
