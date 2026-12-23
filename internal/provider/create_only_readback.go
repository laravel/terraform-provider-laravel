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

// noneReportedKey is the private state key that says the API reports no value
// for an attribute, as for a database cluster on shared infrastructure. Without
// it, a null in state may only mean that no version of the provider read the
// attribute back yet.
func noneReportedKey(attribute string) string { return "none_" + attribute }

func noneReported(ctx context.Context, private privateState, attribute string) (bool, diag.Diagnostics) {
	raw, diags := private.GetKey(ctx, noneReportedKey(attribute))
	return len(raw) > 0, diags
}

// setNoneReported records whether the API reports a value. Create calls it as
// well as Read, because the next plan can skip the refresh.
func setNoneReported(ctx context.Context, private privateState, attribute string, reported *string) diag.Diagnostics {
	var none []byte
	if reported == nil || *reported == "" {
		none = []byte("true")
	}
	return private.SetKey(ctx, noneReportedKey(attribute), none)
}

// readCreateOnly records the value the API reports for a create-only
// attribute, and remembers the one it replaces. When the API reports none, a
// recorded value stays: Terraform does not let a plan keep a null in place of
// a configured value, so dropping it would plan a change on every run.
func readCreateOnly(ctx context.Context, private privateState, attribute string, recorded *types.String, reported *string) diag.Diagnostics {
	diags := setNoneReported(ctx, private, attribute, reported)
	if diags.HasError() || reported == nil || *reported == "" || recorded.ValueString() == *reported {
		return diags
	}
	former := recorded.ValueString()
	*recorded = types.StringValue(*reported)
	if former == "" {
		return diags
	}

	values, d := formerValues(ctx, private, attribute)
	diags.Append(d...)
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

// leftUnset says whether a create-only attribute has no value. An empty string,
// as from a variable that defaults to one, is no value either: the API reads
// it as null and picks one itself.
func leftUnset(v types.String) bool {
	return v.IsNull() || v.Equal(types.StringValue(""))
}

// replaceIfConfigurationChanges plans a create-only attribute that Read
// refreshes with readCreateOnly. Left unset, it keeps the recorded value. A
// configured value that differs replaces the resource, unless it is one that
// was recorded before, in which case the configuration did not change and the
// recorded value is kept with a warning.
func replaceIfConfigurationChanges() planmodifier.String {
	return createOnlyReadBack{}
}

// replaceEnvironmentIfConfigurationChanges is replaceIfConfigurationChanges for
// an environment, which Terraform cannot always replace.
func replaceEnvironmentIfConfigurationChanges() planmodifier.String {
	return createOnlyReadBack{replaceNote: " This does not work for an application's default environment, which Laravel " +
		"Cloud cannot delete: make another environment the default first."}
}

type createOnlyReadBack struct {
	// replaceNote follows the advice to use -replace.
	replaceNote string
}

func (createOnlyReadBack) Description(context.Context) string {
	return "Requires replacement when the configured value changes, but not when the value changed outside Terraform."
}

func (m createOnlyReadBack) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (m createOnlyReadBack) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	attribute := req.Path.String()
	none, diags := noneReported(ctx, req.Private, attribute)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if leftUnset(req.ConfigValue) {
		resp.PlanValue = req.ConfigValue
		if !none && !leftUnset(req.StateValue) {
			resp.PlanValue = req.StateValue
		}
		return
	}
	same := req.PlanValue.Equal(req.StateValue)
	if same && !none {
		return
	}
	// No value in state is one like any other once the API has reported none.
	// Until then the configured value may well be the real one.
	if leftUnset(req.StateValue) && !none {
		resp.Diagnostics.AddAttributeWarning(req.Path,
			fmt.Sprintf("%s has not been read from Laravel Cloud yet", attribute),
			fmt.Sprintf("The state was last refreshed by a version of this provider that did not read %[1]s back. "+
				"Applying records the configured value and leaves the resource as it is. Plan with a refresh to compare "+
				"it with the real one.", attribute),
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
	// Without a recorded value there is nothing to keep, whatever it was before.
	if leftUnset(req.StateValue) || (!same && !slices.Contains(values, req.ConfigValue.ValueString())) {
		resp.RequiresReplace = true
		return
	}

	resp.PlanValue = req.StateValue
	resp.Diagnostics.AddAttributeWarning(req.Path,
		fmt.Sprintf("%s does not match the configuration", attribute),
		m.mismatch(attribute, req.ConfigValue.ValueString(), req.StateValue.ValueString(), none))
}

// mismatch explains why a configured value that differs is not applied.
func (m createOnlyReadBack) mismatch(attribute, configured, recorded string, none bool) string {
	reported := fmt.Sprintf("%q", recorded)
	accept := fmt.Sprintf("set %[1]s = %[2]s or remove %[1]s", attribute, reported)
	if none {
		reported, accept = "none", "remove "+attribute
	}
	return fmt.Sprintf("The configuration sets %[1]s = %[2]q, but Laravel Cloud reports %[3]s. Either it was changed "+
		"outside Terraform, or an earlier version of this provider recorded the configured value without being able "+
		"to check it.\n\nTerraform keeps the resource as it is, because applying the configured value would replace "+
		"it. To accept the current value, %[4]s. To replace the resource with one that has the configured value, use "+
		"the -replace option.%[5]s",
		attribute, configured, reported, accept, m.replaceNote)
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
