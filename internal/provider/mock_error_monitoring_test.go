package provider

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/laravel/terraform-provider-laravel/internal/client"
)

var (
	fakeRedactedFields  = []string{"_token", "password", "password_confirmation", "current_password"}
	fakeRedactedHeaders = []string{"Authorization", "Cookie", "Proxy-Authorization", "X-CSRF-TOKEN", "X-XSRF-TOKEN"}
	fakeRedactedInput   = []string{"token", "password", "key", "secret"}
)

// newErrorMonitoring is the error monitoring of a new environment: on, with
// the default settings. The caller holds f.mu.
func (f *fakeCloud) newErrorMonitoring() *client.EnvironmentErrorMonitoring {
	return &client.EnvironmentErrorMonitoring{
		Enabled:                    true,
		RedactRequestPayloadFields: slices.Clone(fakeRedactedFields),
		RedactHeaders:              slices.Clone(f.alwaysRedactedHeaders),
		RedactCommandInputFields:   slices.Clone(fakeRedactedInput),
	}
}

// registerErrorMonitoringRoutes serves /environments/{id}/error-monitoring the
// way the API does: POST turns it on, or changes the settings of an environment
// that has it, and puts the default redactions before the ones it is sent.
// DELETE turns it off and keeps the settings. An environment without
// ErrorMonitoring stands for a framework that does not have it. A write to a
// missing environment is answered with a 302 to the dashboard.
func (f *fakeCloud) registerErrorMonitoringRoutes(mux *http.ServeMux) {
	const route = "/environments/{id}/error-monitoring"
	f.alwaysRedactedHeaders = fakeRedactedHeaders

	find := func(w http.ResponseWriter, r *http.Request) *client.EnvironmentErrorMonitoring {
		env, ok := f.envs[r.PathValue("id")]
		if !ok {
			w.Header().Set("Location", "https://cloud.laravel.com")
			w.WriteHeader(http.StatusFound)
			return nil
		}
		if env.Attributes.ErrorMonitoring == nil {
			writeError(w, http.StatusUnprocessableEntity, fmt.Errorf("Error monitoring is not available for Express applications."))
			return nil
		}
		return env.Attributes.ErrorMonitoring
	}

	mux.HandleFunc("POST "+route, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req client.ErrorMonitoringRequest
		if err := json.Unmarshal(body, &req); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.errorMonitoringWrites = append(f.errorMonitoringWrites, "POST "+strings.TrimSpace(string(body)))
		settings := find(w, r)
		if settings == nil {
			return
		}
		settings.Enabled = true
		if req.CaptureRequestPayload != nil {
			settings.CaptureRequestPayload = *req.CaptureRequestPayload
		}
		if req.RedactRequestPayloadFields != nil {
			settings.RedactRequestPayloadFields = f.withDefaultRedactions(fakeRedactedFields, *req.RedactRequestPayloadFields, false)
		}
		if req.RedactHeaders != nil {
			settings.RedactHeaders = f.withDefaultRedactions(f.alwaysRedactedHeaders, *req.RedactHeaders, true)
		}
		if req.RedactCommandInputFields != nil {
			settings.RedactCommandInputFields = f.withDefaultRedactions(fakeRedactedInput, *req.RedactCommandInputFields, false)
		}
		writeJSON(w, http.StatusOK, client.Document[client.EnvironmentErrorMonitoring]{Data: *settings})
	})

	mux.HandleFunc("DELETE "+route, func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.errorMonitoringWrites = append(f.errorMonitoringWrites, "DELETE")
		if settings := find(w, r); settings != nil {
			settings.Enabled = false
			w.WriteHeader(http.StatusNoContent)
		}
	})
}

func (f *fakeCloud) withDefaultRedactions(defaults, added []string, ignoreCase bool) []string {
	var all []string
	for _, name := range slices.Concat(defaults, added) {
		if name != f.dropRedaction && !slices.ContainsFunc(all, func(n string) bool { return n == name || ignoreCase && strings.EqualFold(n, name) }) {
			all = append(all, name)
		}
	}
	return all
}
