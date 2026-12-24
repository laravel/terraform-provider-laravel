package provider

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
)

// fakeWebhookLimit is how many webhooks an environment can have.
const fakeWebhookLimit = 5

type fakeWebhook struct {
	environmentID string
	url           string
	events        []string
	enabled       bool
	secret        string
}

type fakeWebhooks struct {
	byID map[string]*fakeWebhook
	// created is how many webhooks were created, which numbers their IDs.
	created int
	// patches is the body of every PATCH, as it was sent.
	patches []string
	// goneOnDelete makes each webhook disappear just before it is deleted.
	goneOnDelete bool
}

// registerWebhookEndpointRoutes serves an environment's webhooks the way the
// API documents them:
//   - only the create response has the secret, and only a GET with
//     include=subscribables reports the environment;
//   - PATCH changes the fields it is sent;
//   - whitespace around the URL is removed;
//   - an environment takes at most five webhooks;
//   - PATCH and DELETE of a missing webhook answer with a 302 to the
//     dashboard, while GET answers 404. A webhook goes with its environment.
func (f *fakeCloud) registerWebhookEndpointRoutes(mux *http.ServeMux) {
	const item = "/webhook-endpoints/{id}"
	f.webhooks = &fakeWebhooks{byID: map[string]*fakeWebhook{}}

	type body struct {
		URL     *string   `json:"url"`
		Events  *[]string `json:"events"`
		Enabled *bool     `json:"enabled"`
	}
	refuse := func(w http.ResponseWriter, b body) bool {
		if b.URL != nil {
			*b.URL = strings.TrimSpace(*b.URL)
		}
		allowed := []string{"deployment.live", "deployment.succeeded", "deployment.failed", "deployment.post_deploy_failed"}
		switch {
		case b.URL != nil && !strings.HasPrefix(*b.URL, "https://"):
			writeError(w, http.StatusUnprocessableEntity, fmt.Errorf("The endpoint URL must be a valid HTTPS URL."))
		case b.Events != nil && len(*b.Events) == 0:
			writeError(w, http.StatusUnprocessableEntity, fmt.Errorf("Select at least one event."))
		case b.Events != nil && slices.ContainsFunc(*b.Events, func(e string) bool { return !slices.Contains(allowed, e) }):
			writeError(w, http.StatusUnprocessableEntity, fmt.Errorf("The selected event is invalid."))
		default:
			return false
		}
		return true
	}
	find := func(id string) *fakeWebhook {
		hook := f.webhooks.byID[id]
		if hook == nil || f.envs[hook.environmentID] == nil {
			return nil
		}
		return hook
	}
	redirect := func(w http.ResponseWriter) {
		w.Header().Set("Location", "https://cloud.laravel.com")
		w.WriteHeader(http.StatusFound)
	}
	doc := func(id string, hook *fakeWebhook) map[string]any {
		return jsonAPIData(id, "webhook_endpoints", map[string]any{
			"url": hook.url, "events": hook.events, "enabled": hook.enabled,
			"last_delivery_at": nil, "last_outcome": nil, "created_at": "2026-01-01T00:00:00.000000Z",
		})
	}

	mux.HandleFunc("POST /environments/{id}/webhook-endpoints", func(w http.ResponseWriter, r *http.Request) {
		var b body
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		envID := r.PathValue("id")
		if f.envs[envID] == nil {
			redirect(w)
			return
		}
		if b.URL == nil || b.Events == nil {
			writeError(w, http.StatusUnprocessableEntity, fmt.Errorf("The endpoint URL and events are required."))
			return
		}
		if refuse(w, b) {
			return
		}
		count := 0
		for _, hook := range f.webhooks.byID {
			if hook.environmentID == envID {
				count++
			}
		}
		if count >= fakeWebhookLimit {
			writeError(w, http.StatusUnprocessableEntity, fmt.Errorf("An environment can have up to %d webhooks.", fakeWebhookLimit))
			return
		}
		f.webhooks.created++
		id := fmt.Sprintf("webhook-%d", f.webhooks.created)
		hook := &fakeWebhook{
			environmentID: envID, url: *b.URL, events: *b.Events,
			enabled: b.Enabled == nil || *b.Enabled,
			secret:  fmt.Sprintf("secret-%d", f.webhooks.created),
		}
		f.webhooks.byID[id] = hook
		data := doc(id, hook)
		data["attributes"].(map[string]any)["secret"] = hook.secret
		writeJSON(w, http.StatusCreated, map[string]any{"data": data})
	})

	mux.HandleFunc("GET "+item, func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		id := r.PathValue("id")
		hook := find(id)
		if hook == nil {
			writeError(w, http.StatusNotFound, fmt.Errorf("not found"))
			return
		}
		data := doc(id, hook)
		if r.URL.Query().Get("include") == "subscribables" {
			data["relationships"] = map[string]any{"subscribables": map[string]any{
				"data": []map[string]any{{"type": "environments", "id": hook.environmentID}},
			}}
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": data})
	})

	mux.HandleFunc("PATCH "+item, func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		var b body
		if err == nil {
			err = json.Unmarshal(raw, &b)
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		id := r.PathValue("id")
		hook := find(id)
		if hook == nil {
			redirect(w)
			return
		}
		f.webhooks.patches = append(f.webhooks.patches, string(raw))
		if refuse(w, b) {
			return
		}
		if b.URL != nil {
			hook.url = *b.URL
		}
		if b.Events != nil {
			hook.events = *b.Events
		}
		if b.Enabled != nil {
			hook.enabled = *b.Enabled
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": doc(id, hook)})
	})

	mux.HandleFunc("DELETE "+item, func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		id := r.PathValue("id")
		if f.webhooks.goneOnDelete {
			delete(f.webhooks.byID, id)
		}
		if find(id) == nil {
			redirect(w)
			return
		}
		delete(f.webhooks.byID, id)
		w.WriteHeader(http.StatusNoContent)
	})
}
