package provider

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

// ValidateConfig turns the API's rules for HTTP basic authentication into
// plan-time errors. Terraform validates again during apply, so a value that is
// unknown here is still checked before anything is sent.
func (r *EnvironmentResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var uses types.Bool
	var password, passwordWO types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("uses_http_basic_auth"), &uses)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("http_basic_auth_password"), &password)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("http_basic_auth_password_wo"), &passwordWO)...)
	if resp.Diagnostics.HasError() {
		return
	}

	validateHTTPBasicAuthPassword("http_basic_auth_password", password, &resp.Diagnostics)
	validateHTTPBasicAuthPassword("http_basic_auth_password_wo", passwordWO, &resp.Diagnostics)

	if uses.IsUnknown() {
		return
	}
	switch hasPassword := !password.IsNull() || !passwordWO.IsNull(); {
	case uses.ValueBool() && !hasPassword:
		resp.Diagnostics.AddAttributeError(path.Root("uses_http_basic_auth"),
			"Missing HTTP basic authentication password",
			"uses_http_basic_auth = true needs a password: set http_basic_auth_password, or "+
				"http_basic_auth_password_wo with Terraform 1.11 or later. To leave HTTP basic authentication as it is "+
				"in Laravel Cloud, remove uses_http_basic_auth.")
	case !uses.ValueBool() && hasPassword:
		attribute := "http_basic_auth_password"
		if password.IsNull() {
			attribute = "http_basic_auth_password_wo"
		}
		resp.Diagnostics.AddAttributeError(path.Root(attribute),
			"HTTP basic authentication password without uses_http_basic_auth",
			"Laravel Cloud accepts a password only with uses_http_basic_auth = true. Set it, or remove "+attribute+".")
	}
}

// validateHTTPBasicAuthPassword checks what the length validator does not. Its
// messages leave the password out, which a regular expression validator would
// print.
func validateHTTPBasicAuthPassword(attribute string, password types.String, diags *diag.Diagnostics) {
	const summary = "Invalid HTTP basic authentication password"
	if !isSet(password) {
		return
	}
	if strings.Contains(password.ValueString(), ":") {
		diags.AddAttributeError(path.Root(attribute), summary, "The password cannot contain a colon (:).")
	}
	if strings.TrimSpace(password.ValueString()) != password.ValueString() {
		diags.AddAttributeError(path.Root(attribute), summary,
			"The password cannot start or end with whitespace, which Laravel Cloud removes, so visitors could not sign "+
				"in with the configured password. A password read from a file often ends with a newline: use trimspace().")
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
