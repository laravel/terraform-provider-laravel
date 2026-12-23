package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// This file handles attributes that are chosen on create, cannot be updated,
// and are read back: a different value in the configuration replaces the
// resource.
//
// The value can also change without the configuration changing. A database
// engine or an edge network can be changed in the dashboard, and provider
// versions that did not read these attributes back recorded whatever the
// configuration said, right or wrong. Replacing the resource for that would
// delete a live database or cache on a plan nobody edited anything for. So
// Read remembers the values it replaces in state, and a configuration that
// still holds one of them plans nothing and gets a warning instead.

// privateState is the part of the framework's private state used here.
type privateState interface {
	GetKey(ctx context.Context, key string) ([]byte, diag.Diagnostics)
	SetKey(ctx context.Context, key string, value []byte) diag.Diagnostics
}

// formerValuesKey is the private state key that holds the values an attribute
// had in state before Read found another one.
func formerValuesKey(attribute string) string { return "former_" + attribute }

func formerValues(ctx context.Context, private privateState, attribute string) ([]string, diag.Diagnostics) {
	raw, diags := private.GetKey(ctx, formerValuesKey(attribute))
	if diags.HasError() || len(raw) == 0 {
		return nil, diags
	}
	var values []string
	if err := json.Unmarshal(raw, &values); err != nil {
		diags.AddError("Error reading the former values of "+attribute, err.Error())
	}
	return values, diags
}

// readCreateOnly records the value the API reports for a create-only
// attribute, and remembers the one it replaces. A value the API does not
// report keeps the recorded one.
func readCreateOnly(ctx context.Context, private privateState, attribute string, recorded *types.String, reported *string) diag.Diagnostics {
	if reported == nil || *reported == "" || recorded.ValueString() == *reported {
		return nil
	}
	former := recorded.ValueString()
	*recorded = types.StringValue(*reported)
	if former == "" {
		return nil
	}

	values, diags := formerValues(ctx, private, attribute)
	if diags.HasError() || slices.Contains(values, former) {
		return diags
	}
	raw, err := json.Marshal(append(values, former))
	if err != nil {
		diags.AddError("Error recording the former value of "+attribute, err.Error())
		return diags
	}
	diags.Append(private.SetKey(ctx, formerValuesKey(attribute), raw)...)
	return diags
}

// forgetFormerValues drops what readCreateOnly remembered. Create calls it,
// because a replacement starts with the private state of what it replaces.
func forgetFormerValues(ctx context.Context, private privateState, attributes ...string) diag.Diagnostics {
	var diags diag.Diagnostics
	for _, a := range attributes {
		diags.Append(private.SetKey(ctx, formerValuesKey(a), nil)...)
	}
	return diags
}

// replaceIfConfigurationChanges plans a create-only attribute that Read
// refreshes with readCreateOnly. Left unset, it keeps the recorded value. A
// configured value that differs replaces the resource, unless it is one the
// resource had before, in which case the configuration did not change and the
// recorded value is kept with a warning.
func replaceIfConfigurationChanges() planmodifier.String {
	return createOnlyReadBack{}
}

type createOnlyReadBack struct{}

func (createOnlyReadBack) Description(context.Context) string {
	return "Requires replacement when the configured value changes, but not when the value changed outside Terraform."
}

func (m createOnlyReadBack) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (createOnlyReadBack) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	if req.ConfigValue.IsNull() {
		resp.PlanValue = req.StateValue
		return
	}
	if req.PlanValue.Equal(req.StateValue) {
		return
	}
	attribute := req.Path.String()
	// The API reports no value, as for a resource on shared infrastructure, so
	// applying one only records it.
	if req.StateValue.IsNull() {
		resp.Diagnostics.AddAttributeWarning(req.Path,
			fmt.Sprintf("%s is only used when the resource is created", attribute),
			fmt.Sprintf("Laravel Cloud reports no %[1]s for this resource, and it cannot be set on an existing one. "+
				"Applying records the configured value in state and leaves the resource as it is. To replace the "+
				"resource with one that has it, use the -replace option.", attribute),
		)
		return
	}
	// Known only after apply, it may turn out to be another value, and the
	// replacement has to be planned now.
	if req.ConfigValue.IsUnknown() {
		resp.RequiresReplace = true
		return
	}

	values, diags := formerValues(ctx, req.Private, attribute)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !slices.Contains(values, req.ConfigValue.ValueString()) {
		resp.RequiresReplace = true
		return
	}

	resp.PlanValue = req.StateValue
	resp.Diagnostics.AddAttributeWarning(req.Path,
		fmt.Sprintf("%s does not match the configuration", attribute),
		fmt.Sprintf("The configuration sets %[1]s = %[2]q, but Laravel Cloud reports %[3]q. Either it was changed "+
			"outside Terraform, or an earlier version of this provider recorded the configured value without being able "+
			"to check it.\n\nTerraform keeps the resource as it is, because applying the configured value would replace "+
			"it. To accept the current value, set %[1]s = %[3]q or remove %[1]s. To replace the resource with one that "+
			"has the configured value, use the -replace option.",
			attribute, req.ConfigValue.ValueString(), req.StateValue.ValueString()),
	)
}

// readBackSchemaVersion is the schema version of the resources that record a
// create-only attribute left unset. Earlier provider versions read such a
// value as removed from the configuration, and would replace the resource. The
// higher version makes Terraform refuse to run them on that state instead.
const readBackSchemaVersion = 1

// upgradeUnchangedState takes over state from schema version 0, which has the
// same attributes. The next refresh fills in what it did not record.
func upgradeUnchangedState(ctx context.Context, r resource.Resource) map[int64]resource.StateUpgrader {
	var current resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &current)
	return map[int64]resource.StateUpgrader{
		0: {
			PriorSchema: &current.Schema,
			StateUpgrader: func(_ context.Context, req resource.UpgradeStateRequest, resp *resource.UpgradeStateResponse) {
				resp.State.Raw = req.State.Raw
			},
		},
	}
}
