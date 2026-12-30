package provider

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strings"
)

// This file implements a small generic JSON:API store used to mock every
// Laravel Cloud resource other than applications and environments (which have
// bespoke handlers in mock_cloud_test.go).
//
// Each resource is described by a crudSpec: the URL patterns it lives at, how a
// created object's attributes are seeded (computed/default fields the API would
// return), and how a PATCH mutates them. The engine stores attributes as plain
// maps and echoes them back unchanged on every read, so an apply followed by a
// re-plan is a no-op by construction — unless a seed/patch deliberately models
// a transform (e.g. an API that reports a value differently than it was sent),
// which is exactly where real provider round-trip bugs would surface.

// crudSpec describes one resource's mock endpoints.
type crudSpec struct {
	typeName string // JSON:API "type" and store key
	idPrefix string // generated IDs look like "<idPrefix>-<n>"

	// collectionPattern is the path (no method) for create/list, e.g.
	// "/caches" or "/environments/{eid}/instances".
	collectionPattern string
	// itemPattern is the path for get/patch/delete, e.g. "/caches/{id}" or
	// "/buckets/{bid}/keys/{id}".
	itemPattern string
	// parentWildcard names the path value holding the parent ID in the
	// collection/list patterns (e.g. "eid"); empty for top-level resources.
	parentWildcard string

	list  bool // register GET on the collection
	patch bool // register PATCH on the item
	del   bool // register DELETE on the item

	// listFilters, if set, are the filter[...] query parameters the list
	// accepts, matched as substrings of the attribute of the same name. Like
	// the API, the list refuses any other filter with a 400.
	listFilters []string
	// listAlso, if set, returns objects the list reports besides the stored
	// ones. It runs with the fake's lock held.
	listAlso func() []listedObject

	// createRespID, if set, overrides the id returned in the POST response while
	// the object is still stored (and listed) under the generated id. Models an
	// API that returns a different id on create than it stores — e.g.
	// POST /databases/clusters/{cid}/databases returns the cluster id, not the
	// new schema id (see resource_database.go).
	createRespID func(storedID, parentID string) string

	// deletePattern, if set, registers DELETE at this path instead of itemPattern.
	// Models an API where the flat item route does not accept DELETE and the
	// resource must use a parent-nested route — e.g.
	// DELETE /databases/clusters/{cid}/databases/{id} (the flat /databases/{id}
	// route does not accept DELETE). It still deletes by the "{id}" path value.
	deletePattern string

	// seed produces the stored attributes for a newly created object from the
	// decoded request body and parent ID. It owns which computed/default
	// fields the API "returns". If nil, the body is stored verbatim.
	seed func(body map[string]any, parentID string) map[string]any
	// patchFn applies a PATCH body to the stored attributes. If nil, every key
	// present in the body is merged in (overwriting).
	patchFn func(attrs, patch map[string]any)

	// relationshipName, when set, is the JSON:API relationship key under which
	// the parent is reported (e.g. "environment"), and relationshipType is the
	// parent's resource type. The real API always includes these, and they are
	// the only way an imported child can learn its parent id.
	relationshipName string
	relationshipType string

	// afterCreate runs once an object has been stored, with its ID. It models
	// side effects the API performs on create -- notably a database cluster
	// auto-creating a database inside itself.
	afterCreate func(f *fakeCloud, id string)

	// afterPatch runs once a PATCH has been applied, with the object's ID. It
	// models what the API does to an update before storing it.
	afterPatch func(f *fakeCloud, id string)

	// validateCreate, if set, can refuse a POST by returning the message the
	// API answers with a 422.
	validateCreate func(body map[string]any) string

	// beforeCreate, if set, can refuse a POST by returning the message the
	// API answers with a 422 -- a database cluster that is busy, for example.
	beforeCreate func(f *fakeCloud, parentID string) string

	// validatePatch, if set, can refuse a PATCH by returning the message the
	// API answers with a 422, given the stored attributes and the body.
	validatePatch func(attrs, patch map[string]any) string

	// beforeGet, if set, runs before an object is read -- to move a status on,
	// as time passing does on the real API.
	beforeGet func(f *fakeCloud, id string)

	// beforeDelete, if set, can refuse a DELETE by returning the message the
	// API answers with a 422 -- a bucket that still has keys, for example.
	beforeDelete func(f *fakeCloud, id string) string

	// createOnlyAttrs names attributes the API returns when the object is
	// created and omits from every later response -- credentials, typically.
	// They are stripped from GET, PATCH and list responses. Modelling this is
	// what makes it possible to catch a provider that treats their absence as
	// an empty value and overwrites the stored secret.
	createOnlyAttrs []string

	// wrapCreate, if set, wraps the generic POST handler, to answer some
	// requests another way -- a deployment the API queues, for example.
	wrapCreate func(f *fakeCloud, create http.HandlerFunc) http.HandlerFunc
}

// withoutCreateOnly returns a copy of attrs with the create-only attributes
// removed, or attrs itself when there are none.
func (s crudSpec) withoutCreateOnly(attrs map[string]any) map[string]any {
	if len(s.createOnlyAttrs) == 0 {
		return attrs
	}
	out := cloneMap(attrs)
	for _, k := range s.createOnlyAttrs {
		delete(out, k)
	}
	return out
}

// reported returns attrs without the attributes hideCreateOnly leaves out.
func (f *fakeCloud) reported(s crudSpec, attrs map[string]any) map[string]any {
	if !f.hideCreateOnly || (s.typeName != "cache" && s.typeName != clusterType) {
		return attrs
	}
	out := cloneMap(attrs)
	delete(out, "cluster_id")
	delete(out, "version")
	return out
}

// registerCRUD wires a crudSpec's handlers onto the mux.
func (f *fakeCloud) registerCRUD(mux *http.ServeMux, s crudSpec) {
	create := f.genCreate(s)
	if s.wrapCreate != nil {
		create = s.wrapCreate(f, create)
	}
	mux.HandleFunc("POST "+s.collectionPattern, create)
	mux.HandleFunc("GET "+s.itemPattern, f.genGet(s))
	if s.list {
		mux.HandleFunc("GET "+s.collectionPattern, f.genList(s))
	}
	if s.patch {
		mux.HandleFunc("PATCH "+s.itemPattern, f.genPatch(s))
	}
	if s.del {
		deletePattern := s.itemPattern
		if s.deletePattern != "" {
			deletePattern = s.deletePattern
		}
		mux.HandleFunc("DELETE "+deletePattern, f.genDelete(s))
	}
}

func (f *fakeCloud) genCreate(s crudSpec) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body := decodeBody(r)
		if s.validateCreate != nil {
			if msg := s.validateCreate(body); msg != "" {
				writeError(w, http.StatusUnprocessableEntity, errors.New(msg))
				return
			}
		}

		f.mu.Lock()
		defer f.mu.Unlock()

		parentID := ""
		if s.parentWildcard != "" {
			parentID = r.PathValue(s.parentWildcard)
		}

		if s.beforeCreate != nil {
			if msg := s.beforeCreate(f, parentID); msg != "" {
				writeError(w, http.StatusUnprocessableEntity, errors.New(msg))
				return
			}
		}

		f.seq++
		id := fmt.Sprintf("%s-%d", s.idPrefix, f.seq)

		var attrs map[string]any
		if s.seed != nil {
			attrs = s.seed(body, parentID)
		} else {
			attrs = body
		}

		if f.objects[s.typeName] == nil {
			f.objects[s.typeName] = map[string]map[string]any{}
		}
		f.objects[s.typeName][id] = attrs
		if s.parentWildcard != "" {
			key := s.typeName + ":" + parentID
			f.children[key] = append(f.children[key], id)
			if f.parents[s.typeName] == nil {
				f.parents[s.typeName] = map[string]string{}
			}
			f.parents[s.typeName][id] = parentID
		}

		if s.afterCreate != nil {
			s.afterCreate(f, id)
		}

		respID := id
		if s.createRespID != nil {
			respID = s.createRespID(id, parentID)
		}
		writeJSON(w, http.StatusCreated, jsonAPIObject(respID, s.typeName, f.reported(s, attrs)))
	}
}

func (f *fakeCloud) genGet(s crudSpec) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()

		id := r.PathValue("id")
		attrs, ok := f.objects[s.typeName][id]
		if !ok || (s.typeName == "domain" && f.subdomains.hideTargets) {
			writeError(w, http.StatusNotFound, fmt.Errorf("%s not found", s.typeName))
			return
		}
		if s.beforeGet != nil {
			s.beforeGet(f, id)
		}
		attrs = s.withoutCreateOnly(attrs)
		// A request can name the attributes it wants, by the plural type.
		if fields := r.URL.Query().Get("fields[" + s.typeName + "s]"); fields != "" {
			attrs = maps.Clone(attrs)
			maps.DeleteFunc(attrs, func(name string, _ any) bool { return !slices.Contains(strings.Split(fields, ","), name) })
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": f.dataWithParent(s, id, attrs)})
	}
}

func (f *fakeCloud) genPatch(s crudSpec) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		patch := decodeBody(r)

		f.mu.Lock()
		defer f.mu.Unlock()

		id := r.PathValue("id")
		attrs, ok := f.objects[s.typeName][id]
		if !ok {
			writeError(w, http.StatusNotFound, fmt.Errorf("%s not found", s.typeName))
			return
		}
		if f.patches == nil {
			f.patches = map[string][]map[string]any{}
		}
		f.patches[s.typeName] = append(f.patches[s.typeName], patch)
		if s.validatePatch != nil {
			if msg := s.validatePatch(attrs, patch); msg != "" {
				writeError(w, http.StatusUnprocessableEntity, errors.New(msg))
				return
			}
		}
		if s.patchFn != nil {
			s.patchFn(attrs, patch)
		} else {
			for k, v := range patch {
				attrs[k] = v
			}
		}
		if s.afterPatch != nil {
			s.afterPatch(f, id)
		}
		writeJSON(w, http.StatusOK, jsonAPIObject(id, s.typeName, f.reported(s, attrs)))
	}
}

func (f *fakeCloud) genDelete(s crudSpec) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()

		if f.forbidDeletes[s.typeName] > 0 {
			f.forbidDeletes[s.typeName]--
			writeError(w, http.StatusForbidden, errors.New("This action is unauthorized."))
			return
		}
		if s.beforeDelete != nil {
			if msg := s.beforeDelete(f, r.PathValue("id")); msg != "" {
				writeError(w, http.StatusUnprocessableEntity, errors.New(msg))
				return
			}
		}
		delete(f.objects[s.typeName], r.PathValue("id"))
		w.WriteHeader(http.StatusNoContent)
	}
}

func (f *fakeCloud) genList(s crudSpec) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		filters := map[string]string{}
		if s.listFilters != nil {
			var ok bool
			if filters, ok = listFilters(w, r, s.listFilters); !ok {
				return
			}
		}

		f.mu.Lock()
		defer f.mu.Unlock()

		parentID := ""
		if s.parentWildcard != "" {
			parentID = r.PathValue(s.parentWildcard)
		}

		var ids []string
		if s.parentWildcard != "" {
			ids = f.children[s.typeName+":"+parentID]
		} else {
			for id := range f.objects[s.typeName] {
				ids = append(ids, id)
			}
			sort.Slice(ids, func(i, j int) bool { return fakeSeq(ids[i]) < fakeSeq(ids[j]) })
		}

		out := []any{}
		for _, id := range ids {
			attrs, ok := f.objects[s.typeName][id]
			if !ok || !matchesFilters(attrs, filters) {
				continue
			}
			out = append(out, f.dataWithParent(s, id, s.withoutCreateOnly(attrs)))
		}
		if s.listAlso != nil {
			for _, o := range s.listAlso() {
				if matchesFilters(o.attrs, filters) {
					out = append(out, f.dataWithParent(s, o.id, s.withoutCreateOnly(o.attrs)))
				}
			}
		}
		if f.listReversed {
			slices.Reverse(out)
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": out})
	}
}

// listedObject is an object a list reports, under the ID it reports it with.
type listedObject struct {
	id    string
	attrs map[string]any
}

// matchesFilters reports whether each filtered attribute contains its value.
func matchesFilters(attrs map[string]any, filters map[string]string) bool {
	for name, value := range filters {
		got, _ := attrs[name].(string)
		if !strings.Contains(got, value) {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// decodeBody reads a JSON object body, tolerating an empty body (some create
// endpoints, e.g. deployments, send none).
func decodeBody(r *http.Request) map[string]any {
	body := map[string]any{}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	return body
}

func jsonAPIData(id, typeName string, attrs map[string]any) map[string]any {
	return map[string]any{"id": id, "type": typeName, "attributes": attrs}
}

// relationshipTo builds a JSON:API to-one relationship block.
func relationshipTo(name, parentType, parentID string) map[string]any {
	return map[string]any{
		name: map[string]any{
			"data": map[string]any{"type": parentType, "id": parentID},
		},
	}
}

// dataWithParent is jsonAPIData plus the parent relationship the real API
// reports, when the spec declares one.
func (f *fakeCloud) dataWithParent(s crudSpec, id string, attrs map[string]any) map[string]any {
	d := jsonAPIData(id, s.typeName, f.reported(s, attrs))
	if s.relationshipName == "" {
		return d
	}
	if parentID, ok := f.parents[s.typeName][id]; ok && parentID != "" {
		d["relationships"] = relationshipTo(s.relationshipName, s.relationshipType, parentID)
	}
	return d
}

func jsonAPIObject(id, typeName string, attrs map[string]any) map[string]any {
	return map[string]any{"data": jsonAPIData(id, typeName, attrs)}
}
