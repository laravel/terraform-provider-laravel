package provider

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/laravel/terraform-provider-laravel/internal/client"
)

// onGitHub reports whether an application's repository is on GitHub. The
// caller holds f.mu.
func (f *fakeCloud) onGitHub(appID string) bool {
	app := f.apps[appID]
	return app != nil && ptrValue(app.Attributes.SourceControlProviderType) == "github"
}

// accessSettingsError applies the API's rules for the read-only build token,
// which only GitHub repositories have, and for HTTP basic authentication: a
// password is required to turn it on and refused otherwise, and turning it on
// needs a plan that has it. body is the update as sent, which still says which
// fields it carries.
func (f *fakeCloud) accessSettingsError(env *client.EnvironmentData, body map[string]any) error {
	if _, sent := body["uses_read_only_build_token"]; sent && !f.onGitHub(env.Relationships.Application.RelatedID()) {
		return fmt.Errorf("Read-only repository access is available only for GitHub repositories.")
	}
	on, _ := body["uses_http_basic_auth"].(bool)
	password, _ := body["http_basic_auth_password"].(string)
	switch n := utf8.RuneCountInString(strings.TrimSpace(password)); {
	case on && password == "":
		return fmt.Errorf("The password is required.")
	case !on && password != "":
		return fmt.Errorf("The password can be set only when enabling HTTP basic authentication.")
	case on && (n < 5 || n > 32):
		return fmt.Errorf("The password must have 5 to 32 characters.")
	case on && strings.Contains(password, ":"):
		return fmt.Errorf("The password cannot contain the : character.")
	case on && f.noBasicAuth && !*env.Attributes.UsesHTTPBasicAuth:
		return fmt.Errorf("HTTP basic authentication is not available on your plan.")
	}
	return nil
}

// applyAccessSettings stores what accessSettingsError let through. Like the
// API, it trims the password and never reports it.
func (f *fakeCloud) applyAccessSettings(env *client.EnvironmentData, req client.UpdateEnvironmentRequest) {
	if req.UsesReadOnlyBuildToken != nil {
		env.Attributes.UsesReadOnlyBuildToken = ptr(*req.UsesReadOnlyBuildToken)
	}
	if req.UsesHTTPBasicAuth != nil {
		env.Attributes.UsesHTTPBasicAuth = ptr(*req.UsesHTTPBasicAuth)
		delete(f.basicAuthPasswords, env.ID)
		if *req.UsesHTTPBasicAuth {
			f.basicAuthPasswords[env.ID] = strings.TrimSpace(*req.HTTPBasicAuthPassword)
		}
	}
}
