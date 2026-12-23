package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.ResourceWithConfigValidators = &EnvironmentResource{}
	_ resource.ResourceWithConfigValidators = &SecretResource{}
)

// secretValidator checks a secret with two attributes: attribute, which state
// keeps, and the write-only attribute_wo, which needs attribute_wo_version. A
// value that is unknown here may still turn out null, so it counts neither as
// set nor as missing. Terraform validates again when it applies a change to the
// resource, before anything is sent, and otherwise in the next plan.
//
// The errors are not attached to an attribute: Terraform would print that line
// of the configuration, with a secret written inline. Schema validators always
// attach theirs, so the two attributes have none. Terraform prints the first
// line of the resource instead, which still holds the secret in a .tf.json file
// written on one line.
type secretValidator struct {
	attribute string
	// required refuses a configuration that sets neither attribute.
	required bool
	// length is the only length the API accepts, or 0 for any.
	length int
}

func (v secretValidator) Description(context.Context) string {
	return fmt.Sprintf("%[1]s and %[1]s_wo cannot both be set, and %[1]s_wo needs %[1]s_wo_version", v.attribute)
}

func (v secretValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v secretValidator) ValidateResource(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	writeOnly := v.attribute + "_wo"
	version := writeOnly + "_version"
	var stored, wo types.String
	var woVersion types.Int64
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root(v.attribute), &stored)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root(writeOnly), &wo)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root(version), &woVersion)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if isSet(stored) && isSet(wo) {
		resp.Diagnostics.AddError(fmt.Sprintf("Both %s and %s are set", v.attribute, writeOnly),
			fmt.Sprintf("Set either %s or %s, not both.", v.attribute, writeOnly))
	}
	if v.required && stored.IsNull() && wo.IsNull() {
		resp.Diagnostics.AddError("Missing "+v.attribute,
			fmt.Sprintf("Set %s, or %s with %s.", v.attribute, writeOnly, version))
	}
	if isSet(wo) && woVersion.IsNull() {
		resp.Diagnostics.AddError("Missing "+version,
			fmt.Sprintf("%s needs %s, which tells Terraform when to send a new value.", writeOnly, version))
	}
	v.validateLength(v.attribute, stored, &resp.Diagnostics)
	v.validateLength(writeOnly, wo, &resp.Diagnostics)
}

func (v secretValidator) validateLength(attribute string, value types.String, diags *diag.Diagnostics) {
	if n := len(value.ValueString()); v.length > 0 && isSet(value) && n != v.length {
		diags.AddError("Invalid "+attribute,
			fmt.Sprintf("%s must have %d characters, not %d.", attribute, v.length, n))
	}
}
