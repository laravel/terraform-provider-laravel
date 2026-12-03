package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

var (
	_ resource.Resource                   = &EnvironmentVariableResource{}
	_ resource.ResourceWithValidateConfig = &EnvironmentVariableResource{}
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
		Description: "Manages environment variables for a Laravel Cloud environment. Keys in this map are written on every apply, and a key removed from the map is deleted from the environment. Variables set outside Terraform are left alone: they are neither read into state nor removed. Detecting changes made outside Terraform needs a token with the \"View environment variables\" permission; without it, Terraform keeps the values from its state and warns on each refresh.",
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
	sort.Strings(nulls)
	for _, key := range nulls {
		// The key stays out of the message: the map is sensitive, so Terraform
		// hides its keys too, and a key can come from a sensitive input. The
		// path still lets Terraform point at the value in the configuration.
		resp.Diagnostics.AddAttributeError(
			path.Root("variables").AtMapKey(key),
			"Environment variable is null",
			"A value in variables is null. Laravel Cloud stores a variable without a value as an empty string, "+
				"so a null would show a change on every plan. Set it to \"\" for an empty value, or leave the key out, "+
				"for example with a for expression: { for k, v in local.variables : k => v if v != null }.",
		)
	}
	if n := len(vars.Elements()); n > maxEnvironmentVariables {
		resp.Diagnostics.AddAttributeError(
			path.Root("variables"),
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

	remote := make(map[string]string, len(*env.Attributes.EnvironmentVariables))
	for _, v := range *env.Attributes.EnvironmentVariables {
		remote[v.Key] = v.Value
	}

	// Only the keys already in state are refreshed. The environment also holds
	// variables this resource never set -- from the dashboard, another tool, or
	// the platform itself -- and adopting those would be actively destructive:
	// they would enter state, the next plan would see them missing from the
	// configuration, and Update would delete them. Reading is not a licence to
	// take ownership of things Terraform did not create.
	refreshed := make(map[string]types.String, len(state.Variables))
	for key := range state.Variables {
		if value, ok := remote[key]; ok {
			refreshed[key] = types.StringValue(value)
		}
		// A key that is no longer there is dropped, which is what makes an
		// external deletion show up as a diff that puts it back.
	}
	state.Variables = refreshed

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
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
	for k, v := range vars {
		list = append(list, client.EnvironmentVariable{Key: k, Value: v.ValueString()})
	}
	_, err := r.client.SetEnvironmentVariables(ctx, envID, client.AddEnvironmentVariablesRequest{
		Method:    "set",
		Variables: list,
	})
	return err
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
