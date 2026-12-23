package provider

import (
	"fmt"
	"net/http"

	"github.com/laravel/terraform-provider-laravel/internal/client"
)

// registerPrimaryDomainRoutes serves an environment's primary domain. Like the
// API, it takes only a verified domain of the same environment, and an
// environment whose primary domain was deleted has none. A write to a missing
// environment is answered with a 302 to the dashboard. The API also refuses a
// domain that redirects to another domain, which the fake has none of: the
// redirect attribute is between a domain and its own www., and does not count.
func (f *fakeCloud) registerPrimaryDomainRoutes(mux *http.ServeMux) {
	mux.HandleFunc("PUT /environments/{id}/primary-domain", func(w http.ResponseWriter, r *http.Request) {
		domainID, _ := decodeBody(r)["domain_id"].(string)
		id := r.PathValue("id")
		f.mu.Lock()
		defer f.mu.Unlock()
		env, ok := f.envs[id]
		if !ok {
			w.Header().Set("Location", "https://cloud.laravel.com")
			w.WriteHeader(http.StatusFound)
			return
		}
		domain, ok := f.objects["domain"][domainID]
		if !ok || f.parents["domain"][domainID] != id || domain["hostname_status"] != "verified" ||
			domain["ssl_status"] != "verified" || domain["origin_status"] != "verified" {
			writeError(w, http.StatusUnprocessableEntity, fmt.Errorf("Only verified root domains that belong to this "+
				"environment and do not redirect can be set as the primary domain."))
			return
		}
		f.primaryDomains[id] = domainID
		f.primaryDomainWrites++
		writeJSON(w, http.StatusOK, f.environmentDoc(env))
	})
	mux.HandleFunc("DELETE /environments/{id}/primary-domain", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		id := r.PathValue("id")
		if _, ok := f.envs[id]; !ok {
			w.Header().Set("Location", "https://cloud.laravel.com")
			w.WriteHeader(http.StatusFound)
			return
		}
		delete(f.primaryDomains, id)
		f.primaryDomainWrites++
		w.WriteHeader(http.StatusNoContent)
	})
}

// primaryDomain is an environment's primary domain as the API reports it. The
// caller holds f.mu.
func (f *fakeCloud) primaryDomain(envID string) *client.Relationship {
	id := f.primaryDomains[envID]
	if _, ok := f.objects["domain"][id]; !ok {
		return &client.Relationship{}
	}
	return &client.Relationship{Data: &client.ResourceIdentifier{Type: "domains", ID: id}}
}
