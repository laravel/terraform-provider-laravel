package provider

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

// ValidateConfig turns the API's rules for HTTP basic authentication, and for
// the versions of build add-ons, into plan-time errors. A value that is unknown
// here may still turn out null, so it counts neither as set nor as missing.
// Terraform validates again when it applies a change to the environment, before
// anything is sent, and otherwise in the next plan.
//
// Errors about a password are not attached to its attribute: Terraform would
// print that line of the configuration, with a password written inline.
func (r *EnvironmentResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var uses types.Bool
	var password, passwordWO types.String
	var version types.Int64
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("uses_http_basic_auth"), &uses)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("http_basic_auth_password"), &password)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("http_basic_auth_password_wo"), &passwordWO)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("http_basic_auth_password_wo_version"), &version)...)
	if resp.Diagnostics.HasError() {
		return
	}

	validateHTTPBasicAuthPassword("http_basic_auth_password", password, uses, &resp.Diagnostics)
	validateHTTPBasicAuthPassword("http_basic_auth_password_wo", passwordWO, uses, &resp.Diagnostics)
	if isSet(password) && isSet(passwordWO) {
		resp.Diagnostics.AddError("Two HTTP basic authentication passwords",
			"Set either http_basic_auth_password or http_basic_auth_password_wo, not both.")
	}
	if isSet(passwordWO) && version.IsNull() {
		resp.Diagnostics.AddError("Missing http_basic_auth_password_wo_version",
			"http_basic_auth_password_wo needs http_basic_auth_password_wo_version, which tells Terraform when to send "+
				"a new password.")
	}
	if uses.ValueBool() && password.IsNull() && passwordWO.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("uses_http_basic_auth"),
			"Missing HTTP basic authentication password",
			"uses_http_basic_auth = true needs a password: set http_basic_auth_password, or "+
				"http_basic_auth_password_wo with Terraform 1.11 or later. To leave HTTP basic authentication as it is "+
				"in Laravel Cloud, remove uses_http_basic_auth.")
	}
	validateBuildAddonVersions(ctx, req.Config, &resp.Diagnostics)
}

// validateHTTPBasicAuthPassword checks one of the two password attributes. The
// schema has no validators for them, because those attach their errors to the
// attribute.
func validateHTTPBasicAuthPassword(attribute string, password types.String, uses types.Bool, diags *diag.Diagnostics) {
	if !isSet(password) {
		return
	}
	if !uses.IsUnknown() && !uses.ValueBool() {
		diags.AddError("HTTP basic authentication password without uses_http_basic_auth",
			"Laravel Cloud accepts a password only with uses_http_basic_auth = true. Set it, or remove "+attribute+".")
	}
	const summary = "Invalid HTTP basic authentication password"
	if n := utf8.RuneCountInString(password.ValueString()); n < 5 || n > 32 {
		diags.AddError(summary, attribute+" must have 5 to 32 characters.")
	}
	if strings.Contains(password.ValueString(), ":") {
		diags.AddError(summary, attribute+" cannot contain a colon (:).")
	}
	if strings.TrimSpace(password.ValueString()) != password.ValueString() {
		diags.AddError(summary, attribute+" cannot start or end with whitespace, which Laravel Cloud removes, so "+
			"visitors could not sign in with the configured password. A password read from a file often ends with a "+
			"newline: use trimspace().")
	}
}

// withHTTPBasicAuth adds HTTP basic authentication to an update when plan
// changes it from prior, creating the update when req is nil. The API takes a
// password only next to uses_http_basic_auth = true, which in turn needs one,
// so a change to either sends both. The password is never reported back:
// passwordWO, the write-only one, is in the configuration alone, and its
// version stands in for it.
func withHTTPBasicAuth(req *client.UpdateEnvironmentRequest, plan, prior EnvironmentResourceModel, passwordWO types.String) *client.UpdateEnvironmentRequest {
	if !isSet(plan.UsesHTTPBasicAuth) {
		return req
	}
	password := plan.HTTPBasicAuthPassword
	if !passwordWO.IsNull() {
		password = passwordWO
	}
	newPassword := plan.UsesHTTPBasicAuth.ValueBool() && !password.IsNull() &&
		(!plan.HTTPBasicAuthPassword.Equal(prior.HTTPBasicAuthPassword) ||
			!plan.HTTPBasicAuthPasswordWOVersion.Equal(prior.HTTPBasicAuthPasswordWOVersion))
	if plan.UsesHTTPBasicAuth.Equal(prior.UsesHTTPBasicAuth) && !newPassword {
		return req
	}
	if req == nil {
		req = &client.UpdateEnvironmentRequest{}
	}
	req.UsesHTTPBasicAuth = plan.UsesHTTPBasicAuth.ValueBoolPointer()
	if plan.UsesHTTPBasicAuth.ValueBool() {
		req.HTTPBasicAuthPassword = password.ValueStringPointer()
	}
	return req
}
