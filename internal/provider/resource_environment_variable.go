package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

var (
	_ resource.Resource                   = &EnvironmentVariableResource{}
	_ resource.ResourceWithValidateConfig = &EnvironmentVariableResource{}
	_ resource.ResourceWithModifyPlan     = &EnvironmentVariableResource{}
)

// maxEnvironmentVariables is the most variables Laravel Cloud stores in one
// environment, counting variables set outside Terraform. Its store endpoint
// takes the same number per request, so batching cannot get past it.
const maxEnvironmentVariables = 210

type EnvironmentVariableResource struct {
	client *client.Client
}

type EnvironmentVariableResourceModel struct {
	ID            types.String            `tfsdk:"id"`
	EnvironmentID types.String            `tfsdk:"environment_id"`
	Variables     map[string]types.String `tfsdk:"variables"`
}

func NewEnvironmentVariableResource() resource.Resource {
	return &EnvironmentVariableResource{}
}

func (r *EnvironmentVariableResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cloud_environment_variables"
}

func (r *EnvironmentVariableResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages environment variables for a Laravel Cloud environment. Keys in this map are written on every apply, and a key removed from the map is deleted from the environment. Variables set outside Terraform are left alone: they are neither read into state nor removed. Detecting changes made outside Terraform needs a token with the \"View environment variables\" permission; without it, Terraform keeps the values from its state and warns on each refresh.\n\n" +
			"A value may reference another variable as ${NAME}, written $${NAME} in Terraform so that Terraform does not interpolate it. " +
			"Laravel Cloud resolves a reference to a custom variable only when that variable is defined above it " +
			"(see https://laravel.com/cloud/docs/environments#referencing-other-variables). " +
			"Keys this resource adds are sent after the keys they reference in the same map, but a key that already exists keeps its place, " +
			"so a reference from an existing key to a key added later does not resolve to it. " +
			"Terraform warns on each refresh while a value managed here references a variable defined below it: in JavaScript, Go, Python, " +
			"Ruby and Rust applications, such a reference gets the value of a variable Laravel Cloud injects under that name, if there is one, " +
			"and an empty string otherwise. " +
			"Terraform compares the value as written, so a resolved reference does not show as a change. " +
			"When a value with references changes outside Terraform, state records a placeholder rather than the value Laravel Cloud reports, " +
			"which can hold the values of other variables; the plan still shows the change, and the apply writes the configured value again. " +
			"If the environment defines a variable more than once, which the API's append method allows, " +
			"a value that references it can show a change on every plan: remove the extra definition. " +
			"To build a value from other values in this map, it is simpler to build it in Terraform, for example with a local value.\n\n" +
			"The variables are sensitive, so a plan shows only that the map changes, and the provider's warnings and errors about them " +
			"give counts, not keys. With TF_LOG_PROVIDER=DEBUG, the provider also logs how many keys differ between state and the plan, " +
			"by kind (added, removed, changed, or only known during the apply), and how many a refresh finds changed outside Terraform. " +
			"To have the warnings, errors and logs name the keys as well, set LARAVEL_CLOUD_SHOW_VARIABLE_KEYS=true. " +
			"Only do that where the output stays private: a key name can be sensitive, for example when it is computed from a sensitive input. " +
			"Values are never shown.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Computed identifier (same as environment_id).",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"environment_id": schema.StringAttribute{
				Required:    true,
				Description: "Environment ID.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"variables": schema.MapAttribute{
				Required:    true,
				ElementType: types.StringType,
				Sensitive:   true,
				Description: "Map of environment variable key-value pairs. Removing a key deletes that variable from the environment. Laravel Cloud stores at most 210 variables per environment, including variables set outside Terraform. A value cannot be null: use \"\" for an empty value, or leave the key out.",
			},
		},
	}
}

// ValidateConfig rejects more variables than an environment can hold at plan
// time. Without it the plan looked fine and the apply failed with a 422.
//
// It also rejects null values. A null was sent as an empty string, which
// Laravel Cloud stored, while state kept the null, so every plan showed a
// change. An unknown value is fine: Terraform validates again once it is known.
//
// The variables map is sensitive, so these errors are not attached to it:
// Terraform would print that part of the configuration, which can hold
// values written inline. They name keys only when asked to; see
// showVariableKeysEnv.
func (r *EnvironmentVariableResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var vars types.Map
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("variables"), &vars)...)
	if resp.Diagnostics.HasError() || vars.IsNull() || vars.IsUnknown() {
		return
	}
	var nulls []string
	for key, value := range vars.Elements() {
		if value.IsNull() {
			nulls = append(nulls, key)
		}
	}
	if len(nulls) > 0 {
		resp.Diagnostics.AddError("Environment variables are null", nullVariablesDetail(nulls, showVariableKeyNames()))
	}
	if n := len(vars.Elements()); n > maxEnvironmentVariables {
		resp.Diagnostics.AddError(
			"Too many environment variables",
			fmt.Sprintf("Laravel Cloud allows at most %d variables per environment, and this configuration sets %d. "+
				"Remove at least %d, or move related values into fewer variables. "+
				"Variables set outside Terraform also count toward the limit.",
				maxEnvironmentVariables, n, n-maxEnvironmentVariables),
		)
	}
}

func (r *EnvironmentVariableResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected resource configure type", fmt.Sprintf("Expected *client.Client, got: %T", req.ProviderData))
		return
	}
	r.client = c
}

func (r *EnvironmentVariableResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan EnvironmentVariableResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := r.setVariables(ctx, plan.EnvironmentID.ValueString(), plan.Variables); err != nil {
		resp.Diagnostics.AddError("Error setting environment variables", err.Error())
		return
	}

	plan.ID = plan.EnvironmentID
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *EnvironmentVariableResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state EnvironmentVariableResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// GET /environments/{id}/variables answers 405 -- that route takes POST
	// only -- but the environment payload carries the variables, keys and
	// values both, so drift is detectable after all.
	env, err := r.client.GetEnvironment(ctx, state.EnvironmentID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			// The environment is gone, and with it the variables.
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading environment variables", err.Error())
		return
	}

	// Without the "View environment variables" permission the API leaves the
	// key out of the response. Reading that as an empty list made every
	// variable look deleted, so every apply rewrote them all. The values are
	// unknown, not gone: keep what state says and say why drift is invisible.
	if env.Attributes.EnvironmentVariables == nil {
		resp.Diagnostics.AddWarning(
			"Environment variables are not visible to this API token",
			"The Laravel Cloud API did not return the variables of environment "+state.EnvironmentID.ValueString()+
				", which it does when the token lacks the \"View environment variables\" permission. "+
				"Terraform keeps the values from its state and cannot detect changes made outside Terraform. "+
				"Grant the token that permission so Terraform can detect those changes.",
		)
		return
	}

	// Laravel Cloud stores a ${NAME} reference as written but reports the value
	// with it resolved. Recording the resolved value showed a change on every
	// plan, so the value as written stays while it still resolves to what
	// Laravel Cloud reports. A reference resolves only to a variable defined
	// above it, and the API lists the variables in that order, so each value is
	// resolved against the variables listed before it.
	remote := make(map[string]string, len(*env.Attributes.EnvironmentVariables))
	keepWritten := make(map[string]bool, len(state.Variables))
	for _, v := range *env.Attributes.EnvironmentVariables {
		if prior, ok := state.Variables[v.Key]; ok && !prior.IsNull() && !prior.IsUnknown() {
			keepWritten[v.Key] = resolveVariableReferences(prior.ValueString(), remote) == v.Value
		}
		remote[v.Key] = v.Value
	}

	// Only the keys already in state are refreshed. The environment also holds
	// variables this resource never set -- from the dashboard, another tool, or
	// the platform itself -- and adopting those would be actively destructive:
	// they would enter state, the next plan would see them missing from the
	// configuration, and Update would delete them. Reading is not a licence to
	// take ownership of things Terraform did not create.
	refreshed := make(map[string]types.String, len(state.Variables))
	for key, prior := range state.Variables {
		value, ok := remote[key]
		if !ok {
			// A key that is no longer there is dropped, which is what makes an
			// external deletion show up as a diff that puts it back.
			continue
		}
		if keepWritten[key] {
			refreshed[key] = prior
			continue
		}
		// The value as written references other variables but no longer
		// resolves to what Laravel Cloud reports. The reported value can hold
		// another variable's value, such as a secret set outside Terraform,
		// so it stays out of state and saved plans. The placeholder still
		// shows the change, and the next apply writes the configured value.
		if variableReference.MatchString(prior.ValueString()) {
			refreshed[key] = types.StringValue(unrecordedReferencesPlaceholder)
			continue
		}
		refreshed[key] = types.StringValue(value)
	}
	// One warning for the resource, not attached to the variables: Terraform
	// would print that part of the configuration, which can hold values
	// written inline, and it points at the configuration while this checks
	// the values Laravel Cloud stores.
	if below := referencesBelow(*env.Attributes.EnvironmentVariables, state.Variables); len(below) > 0 {
		resp.Diagnostics.AddWarning("Environment variables reference variables defined below them",
			unresolvedReferencesDetail(below, showVariableKeyNames()))
	}

	logVariableKeyChanges(ctx, tflog.Debug, "Environment variables changed outside Terraform",
		state.EnvironmentID.ValueString(), compareVariableKeys(state.Variables, refreshed), showVariableKeyNames())
	state.Variables = refreshed

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// referencesBelow finds the ${NAME} references Laravel Cloud does not resolve
// to the variable NAME, because NAME is defined below the variable that
// references it, or is that variable. listed is in the order the API reports,
// which is the order the variables are defined in. It returns, for each key in
// written whose value as written has such references, the names they
// reference. A name the API does not list, such as a variable Laravel Cloud
// injects, is left alone. An injected variable of a listed name can still
// serve the reference when the application runs, so the warning says so.
func referencesBelow(listed []client.EnvironmentVariable, written map[string]types.String) map[string][]string {
	position := make(map[string]int, len(listed))
	for i, v := range listed {
		if _, ok := position[v.Key]; !ok {
			position[v.Key] = i
		}
	}
	below := map[string][]string{}
	for key, value := range written {
		at, ok := position[key]
		if !ok || value.IsNull() || value.IsUnknown() {
			continue
		}
		var names []string
		for _, m := range variableReference.FindAllStringSubmatch(value.ValueString(), -1) {
			if p, ok := position[m[1]]; ok && p >= at && !slices.Contains(names, m[1]) {
				names = append(names, m[1])
			}
		}
		if len(names) > 0 {
			sort.Strings(names)
			below[key] = names
		}
	}
	return below
}

// unresolvedReferencesDetail explains the references referencesBelow found. It
// names the keys and what they reference only when names is set.
func unresolvedReferencesDetail(below map[string][]string, names bool) string {
	detail := fmt.Sprintf("%d values managed here, as Laravel Cloud stores them now, reference variables defined below them "+
		"in the environment, or themselves, so Laravel Cloud does not resolve those references to the variables they name. ", len(below))
	if len(below) == 1 {
		detail = "One value managed here, as Laravel Cloud stores it now, references a variable defined below it in the environment, " +
			"or the variable itself, so Laravel Cloud does not resolve that reference to the variable it names. "
	}
	detail += "In JavaScript, Go, Python, Ruby and Rust applications, such a reference gets the value of a variable Laravel Cloud " +
		"injects under that name, such as APP_URL, if there is one, and an empty string otherwise " +
		"(see https://laravel.com/cloud/docs/environments#referencing-other-variables). " +
		"If a reference is meant to use the variable defined in this environment, build the value in Terraform instead, " +
		"or remove its key in one apply and add it back in the next, so that it is added below the variables it references. " +
		"If this plan already changes those values, check again after the apply."
	if !names {
		return detail + " " + showVariableKeysHint
	}
	keys := make([]string, 0, len(below))
	for key := range below {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	lines := make([]string, 0, len(keys))
	for _, key := range keys {
		lines = append(lines, fmt.Sprintf("  - %s references %s", key, strings.Join(below[key], ", ")))
	}
	return detail + "\n\n" + strings.Join(lines, "\n")
}

// nullVariablesDetail explains the error for null values. It names the keys
// only when names is set.
func nullVariablesDetail(nulls []string, names bool) string {
	detail := fmt.Sprintf("%d values in variables are null. ", len(nulls))
	if len(nulls) == 1 {
		detail = "One value in variables is null. "
	}
	detail += "Laravel Cloud stores a variable without a value as an empty string, so a null would show a change on every plan. " +
		"Set it to \"\" for an empty value, or leave the key out, " +
		"for example with a for expression: { for k, v in local.variables : k => v if v != null }."
	if !names {
		return detail + " " + showVariableKeysHint
	}
	sorted := slices.Sorted(slices.Values(nulls))
	return detail + " The keys: " + strings.Join(sorted, ", ") + "."
}

// ModifyPlan logs how the planned variables differ from state: the keys
// added, removed, changed, or only known during the apply. The variables are
// sensitive, so the plan shows only that the map changes, not which keys do.
func (r *EnvironmentVariableResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	resp.Diagnostics.Append(logPlannedVariableKeys(ctx, req, tflog.Debug, showVariableKeyNames())...)
}

// logPlannedVariableKeys does ModifyPlan's logging with log, which is
// tflog.Debug outside tests, and with key names only if names is set.
// Creating, destroying and replacing write or delete every key, which the
// plan already says, so they log nothing. A new environment_id replaces the
// resource; the framework does not pass that attribute's replacement to this
// hook, so the IDs are compared. A replacement Terraform decides on its own,
// such as with -replace or replace_triggered_by, is not visible here at all,
// so the message only claims to compare the two maps.
func logPlannedVariableKeys(ctx context.Context, req resource.ModifyPlanRequest, log func(context.Context, string, ...map[string]any), names bool) diag.Diagnostics {
	var diags diag.Diagnostics
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return diags
	}
	var envID, plannedEnvID types.String
	var prior map[string]types.String
	var planned types.Map
	diags.Append(req.State.GetAttribute(ctx, path.Root("environment_id"), &envID)...)
	diags.Append(req.Plan.GetAttribute(ctx, path.Root("environment_id"), &plannedEnvID)...)
	diags.Append(req.State.GetAttribute(ctx, path.Root("variables"), &prior)...)
	diags.Append(req.Plan.GetAttribute(ctx, path.Root("variables"), &planned)...)
	if diags.HasError() || !plannedEnvID.Equal(envID) {
		return diags
	}
	if planned.IsUnknown() {
		log(ctx, "Environment variables are only known during the apply, so which keys change is not known yet",
			map[string]any{"environment_id": envID.ValueString()})
		return diags
	}
	var next map[string]types.String
	diags.Append(planned.ElementsAs(ctx, &next, false)...)
	if diags.HasError() {
		return diags
	}
	logVariableKeyChanges(ctx, log, "Environment variables that differ between state and the plan (if Terraform replaces the resource, it writes every key)",
		envID.ValueString(), compareVariableKeys(prior, next), names)
	return diags
}

// variableKeyChanges names the keys that differ between two sets of
// variables. It holds names only, because the values are sensitive.
type variableKeyChanges struct {
	added, removed, changed, unknown []string
}

// compareVariableKeys compares next with prior. A key only in next is added,
// whatever its value; a key in both whose next value is unknown is unknown.
func compareVariableKeys(prior, next map[string]types.String) variableKeyChanges {
	var c variableKeyChanges
	for key, value := range next {
		before, ok := prior[key]
		switch {
		case !ok:
			c.added = append(c.added, key)
		case value.IsUnknown():
			c.unknown = append(c.unknown, key)
		case !value.Equal(before):
			c.changed = append(c.changed, key)
		}
	}
	for key := range prior {
		if _, ok := next[key]; !ok {
			c.removed = append(c.removed, key)
		}
	}
	for _, keys := range [][]string{c.added, c.removed, c.changed, c.unknown} {
		sort.Strings(keys)
	}
	return c
}

// showVariableKeysEnv makes the provider name the variables in its warnings,
// errors and debug logs. The variables map is sensitive, and a key name can
// be too, for example when it is computed from a sensitive input, so without
// it they carry only counts.
const showVariableKeysEnv = "LARAVEL_CLOUD_SHOW_VARIABLE_KEYS"

// showVariableKeysHint tells how to see the keys a message leaves out.
const showVariableKeysHint = "To see which keys, run Terraform again with " + showVariableKeysEnv + "=true. " +
	"Only do that where the output stays private: a key name can be sensitive, for example when it is computed from a sensitive input."

// showVariableKeyNames reports whether showVariableKeysEnv is set to true.
func showVariableKeyNames() bool {
	on, err := strconv.ParseBool(os.Getenv(showVariableKeysEnv))
	return err == nil && on
}

// logVariableKeyChanges logs, with log, which is tflog.Debug outside tests,
// how many keys of each kind c holds, and with names also the keys. It never
// logs a value, and logs nothing when c is empty.
func logVariableKeyChanges(ctx context.Context, log func(context.Context, string, ...map[string]any), msg, envID string, c variableKeyChanges, names bool) {
	fields := map[string]any{}
	for kind, keys := range map[string][]string{
		"added": c.added, "removed": c.removed, "changed": c.changed, "unknown_until_apply": c.unknown,
	} {
		if len(keys) == 0 {
			continue
		}
		fields[kind] = len(keys)
		if names {
			fields[kind+"_keys"] = keys
		}
	}
	if len(fields) == 0 {
		return
	}
	fields["environment_id"] = envID
	if !names {
		msg += "; set " + showVariableKeysEnv + "=true to log the key names"
	}
	log(ctx, msg, fields)
}

func (r *EnvironmentVariableResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan EnvironmentVariableResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var state EnvironmentVariableResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	envID := plan.EnvironmentID.ValueString()

	// A key dropped from the configuration is not mentioned by the "set" call
	// below, so it has to be deleted by name. The API keeps a separate delete
	// route precisely because "set" writes the keys it is given rather than
	// replacing the whole set -- without this, removing a variable took it out
	// of state while leaving it live in the environment, which is the wrong
	// direction to be wrong in for something that holds credentials.
	if err := r.deleteVariables(ctx, envID, removedVariableKeys(plan.Variables, state.Variables)); err != nil {
		resp.Diagnostics.AddError("Error removing environment variables", err.Error())
		return
	}

	if err := r.setVariables(ctx, envID, plan.Variables); err != nil {
		resp.Diagnostics.AddError("Error replacing environment variables", err.Error())
		return
	}

	plan.ID = plan.EnvironmentID
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// removedVariableKeys returns the keys present in state but no longer in plan.
func removedVariableKeys(plan, state map[string]types.String) []string {
	var removed []string
	for k := range state {
		if _, ok := plan[k]; !ok {
			removed = append(removed, k)
		}
	}
	sort.Strings(removed)
	return removed
}

func (r *EnvironmentVariableResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state EnvironmentVariableResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	keys := make([]string, 0, len(state.Variables))
	for k := range state.Variables {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	if err := r.deleteVariables(ctx, state.EnvironmentID.ValueString(), keys); err != nil {
		resp.Diagnostics.AddError("Error deleting environment variables", err.Error())
	}
}

// setVariables writes vars to the environment. The API takes 1 to 210
// variables per call and rejects an empty list, so an empty map sends nothing.
// ValidateConfig keeps vars within one call.
func (r *EnvironmentVariableResource) setVariables(ctx context.Context, envID string, vars map[string]types.String) error {
	if len(vars) == 0 {
		return nil
	}
	list := make([]client.EnvironmentVariable, 0, len(vars))
	for _, k := range variablesInReferenceOrder(vars) {
		list = append(list, client.EnvironmentVariable{Key: k, Value: vars[k].ValueString()})
	}
	_, err := r.client.SetEnvironmentVariables(ctx, envID, client.AddEnvironmentVariablesRequest{
		Method:    "set",
		Variables: list,
	})
	return err
}

// unrecordedReferencesPlaceholder is what state records for a value with
// references that changed outside Terraform, instead of the value Laravel
// Cloud reports. It has no reference, so it never equals a configured value
// that has one.
const unrecordedReferencesPlaceholder = "(changed outside Terraform; not recorded because the value references other variables)"

// variableReference matches a ${NAME} reference to another variable.
var variableReference = regexp.MustCompile(`\$\{([A-Za-z0-9_.]+)\}`)

// resolveVariableReferences replaces each ${NAME} in value with vars[NAME]. A
// name vars does not hold stays as written, as it does in Laravel Cloud.
func resolveVariableReferences(value string, vars map[string]string) string {
	if !strings.Contains(value, "${") {
		return value
	}
	return variableReference.ReplaceAllStringFunc(value, func(ref string) string {
		if resolved, ok := vars[ref[2:len(ref)-1]]; ok {
			return resolved
		}
		return ref
	})
}

// variablesInReferenceOrder returns the keys of vars sorted, except that each
// key comes after the keys it references. Laravel Cloud resolves a reference
// only to a variable defined above it and adds new keys in the order they are
// sent. A loop of keys that reference each other cannot all resolve; it is
// broken at the key the sorted walk reaches first.
func variablesInReferenceOrder(vars map[string]types.String) []string {
	keys := make([]string, 0, len(vars))
	for k := range vars {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	// A key is marked when the walk reaches it, so a loop ends where it began.
	seen := make(map[string]bool, len(keys))
	ordered := make([]string, 0, len(keys))
	var visit func(key string)
	visit = func(key string) {
		if seen[key] {
			return
		}
		seen[key] = true
		var refs []string
		for _, m := range variableReference.FindAllStringSubmatch(vars[key].ValueString(), -1) {
			if _, ok := vars[m[1]]; ok {
				refs = append(refs, m[1])
			}
		}
		sort.Strings(refs)
		for _, ref := range refs {
			visit(ref)
		}
		ordered = append(ordered, key)
	}
	for _, k := range keys {
		visit(k)
	}
	return ordered
}

// deleteVariables deletes keys from the environment, skipping keys that are
// already gone. The API's delete is atomic: one missing key fails the whole
// request with a 422 and deletes nothing. A key can be gone because someone
// removed it outside Terraform and the run did not refresh, or because the
// token cannot view variables, so Read could not notice. On that 422 the keys
// are deleted one at a time and the missing ones are skipped.
func (r *EnvironmentVariableResource) deleteVariables(ctx context.Context, envID string, keys []string) error {
	if len(keys) == 0 {
		return nil
	}
	err := r.client.DeleteEnvironmentVariables(ctx, envID, client.DeleteEnvironmentVariablesRequest{Keys: keys})
	if err == nil || client.IsNotFound(err) {
		return nil
	}
	if !isMissingVariableKeys(err) {
		return err
	}
	if len(keys) == 1 {
		return nil
	}
	for _, key := range keys {
		if err := r.deleteVariables(ctx, envID, []string{key}); err != nil {
			return err
		}
	}
	return nil
}

// isMissingVariableKeys reports the 422 the delete route answers when a key
// does not exist: {"message":"The following keys were not found: KEY", ...}.
func isMissingVariableKeys(err error) bool {
	var apiErr *client.APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusUnprocessableEntity &&
		strings.Contains(apiErr.Body, "keys were not found")
}
