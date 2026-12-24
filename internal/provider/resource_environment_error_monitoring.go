package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

var (
	_ resource.Resource                = &EnvironmentErrorMonitoringResource{}
	_ resource.ResourceWithImportState = &EnvironmentErrorMonitoringResource{}
	_ resource.ResourceWithModifyPlan  = &EnvironmentErrorMonitoringResource{}
)

type EnvironmentErrorMonitoringResource struct {
	client *client.Client
}

type EnvironmentErrorMonitoringResourceModel struct {
	ID                         types.String `tfsdk:"id"`
	EnvironmentID              types.String `tfsdk:"environment_id"`
	Enabled                    types.Bool   `tfsdk:"enabled"`
	CaptureRequestPayload      types.Bool   `tfsdk:"capture_request_payload"`
	RedactRequestPayloadFields types.Set    `tfsdk:"redact_request_payload_fields"`
	RedactHeaders              types.Set    `tfsdk:"redact_headers"`
	RedactCommandInputFields   types.Set    `tfsdk:"redact_command_input_fields"`
}

func NewEnvironmentErrorMonitoringResource() resource.Resource {
	return &EnvironmentErrorMonitoringResource{}
}

func (r *EnvironmentErrorMonitoringResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cloud_environment_error_monitoring"
}

func (r *EnvironmentErrorMonitoringResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages an environment's error monitoring, which captures the errors its application reports as " +
			"issues in Laravel Cloud. It is on by default in new applications, so use this resource to turn it off or " +
			"to change what error reports include. It is not available for every framework, or for a static site. Changes " +
			"take effect on the environment's next deployment. Declare this resource once per environment. Destroying " +
			"it turns error monitoring off, and Laravel Cloud keeps the settings.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "The environment ID.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"environment_id": schema.StringAttribute{
				Required:    true,
				Description: "ID of the environment. Changing it replaces the resource.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"enabled": schema.BoolAttribute{
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(true),
				Description: "Whether error monitoring is on. Defaults to `true`. While it is `false`, the other " +
					"arguments are not sent to Laravel Cloud: they apply when it is turned on again.",
			},
			"capture_request_payload": schema.BoolAttribute{
				Optional: true,
				Computed: true,
				Description: "Whether errors from HTTP requests include the request's input, which can contain personal " +
					"data. Leave it out to keep what the environment has, which is `false` unless it was changed.",
			},
			"redact_request_payload_fields": redactionAttribute("Request payload fields", "fields, such as passwords,",
				" Use exact names, also for nested fields: a parent field alone leaves its nested values visible."),
			"redact_headers": redactionAttribute("Request headers", "headers, such as `Authorization`,",
				" Upper and lower case are the same."),
			"redact_command_input_fields": redactionAttribute("Artisan command arguments and options",
				"arguments and options, such as `password`,", ""),
		},
	}
}

// redactedNameRe matches a name with no whitespace or invisible character at
// either end. The API removes those, and the name it then reports is not the
// planned one.
var redactedNameRe = regexp.MustCompile(`^[^\s\p{Z}\p{C}](?s:.*[^\s\p{Z}\p{C}])?$`)

func redactionAttribute(what, defaults, note string) schema.SetAttribute {
	return schema.SetAttribute{
		Optional:    true,
		Computed:    true,
		ElementType: types.StringType,
		Description: what + " whose values are redacted from error reports, on top of the default " + defaults +
			" which Laravel Cloud always redacts." + note + " Leave it out to keep the ones the environment has, or " +
			"set it to `[]` to remove them.",
		Validators: []validator.Set{
			setvalidator.NoNullValues(),
			setvalidator.ValueStringsAre(
				stringvalidator.RegexMatches(redactedNameRe, "cannot be empty, or start or end with whitespace"),
				stringvalidator.UTF8LengthAtMost(255),
			),
		},
	}
}

func (r *EnvironmentErrorMonitoringResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

// ModifyPlan keeps the recorded value of the settings the configuration leaves
// out. While error monitoring is off they are not read, so when it is turned
// on again they are known only after the apply.
func (r *EnvironmentErrorMonitoringResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var config, state, plan EnvironmentErrorMonitoringResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !state.Enabled.ValueBool() && !plan.Enabled.Equal(types.BoolValue(false)) {
		return
	}
	plan.fillLeftOut(&config, &state)
	resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
}

func (r *EnvironmentErrorMonitoringResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan EnvironmentErrorMonitoringResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(r.write(ctx, req.Config, resp.Private, &plan, &resp.State)...)
}

func (r *EnvironmentErrorMonitoringResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state EnvironmentErrorMonitoringResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.EnvironmentID.ValueString()
	env, err := r.client.GetEnvironment(ctx, id)
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading environment", err.Error())
		return
	}
	// An import has recorded nothing yet.
	importing := state.Enabled.IsNull()
	reported := env.Attributes.ErrorMonitoring
	if reported == nil {
		if importing {
			resp.Diagnostics.AddError(errorMonitoringUnavailable, errorMonitoringUnavailableDetail(id))
			return
		}
		// Laravel Cloud keeps error monitoring for when it is available again,
		// so the resource stays too.
		resp.Diagnostics.AddWarning(errorMonitoringUnavailable, errorMonitoringUnavailableDetail(id)+
			" Terraform keeps the settings it recorded, and cannot change them until it is available again.")
		return
	}
	state.Enabled = types.BoolValue(reported.Enabled)
	// While error monitoring is off, the recorded settings are the ones that
	// apply when it is turned on, not the ones Laravel Cloud has.
	if reported.Enabled || importing {
		always, d := alwaysRedacted(ctx, req.Private)
		resp.Diagnostics.Append(d...)
		resp.Diagnostics.Append(state.setSettings(ctx, reported, always)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *EnvironmentErrorMonitoringResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan EnvironmentErrorMonitoringResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(r.write(ctx, req.Config, resp.Private, &plan, &resp.State)...)
}

func (r *EnvironmentErrorMonitoringResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state EnvironmentErrorMonitoringResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.EnvironmentID.ValueString()
	err := r.client.DisableDeletedErrorMonitoring(ctx, id)
	if err == nil {
		return
	}
	// A write to an environment that is gone is answered with a 302 to the
	// dashboard rather than a 404, so ask for it to tell.
	env, getErr := r.client.GetEnvironment(ctx, id)
	switch {
	case client.IsNotFound(getErr):
	case getErr == nil && env.Attributes.ErrorMonitoring == nil:
		// An error here would also keep Terraform from deleting the
		// environment.
		if state.Enabled.ValueBool() {
			resp.Diagnostics.AddWarning(errorMonitoringUnavailable, errorMonitoringUnavailableDetail(id)+
				" It could not be turned off, so it is on if it becomes available again.")
		}
	default:
		resp.Diagnostics.AddError("Error turning error monitoring off", err.Error())
	}
}

func (r *EnvironmentErrorMonitoringResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("environment_id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
}

const errorMonitoringUnavailable = "Error monitoring not available"

func errorMonitoringUnavailableDetail(environmentID string) string {
	return "Laravel Cloud reports no error monitoring for environment " + environmentID +
		". It is not available for every framework, or for a static site."
}

// write turns error monitoring on with the planned settings, or off, and
// records the plan, completed with the settings the configuration leaves out.
func (r *EnvironmentErrorMonitoringResource) write(ctx context.Context, rawConfig tfsdk.Config, private privateState, plan *EnvironmentErrorMonitoringResourceModel, state *tfsdk.State) diag.Diagnostics {
	var config EnvironmentErrorMonitoringResourceModel
	diags := rawConfig.Get(ctx, &config)
	if diags.HasError() {
		return diags
	}
	id := plan.EnvironmentID.ValueString()
	plan.ID = plan.EnvironmentID

	var reported *client.EnvironmentErrorMonitoring
	var dropped diag.Diagnostics
	if plan.Enabled.ValueBool() {
		// The configuration only tells which settings are left out: under
		// ignore_changes, its values are not the planned ones.
		sent := plan.without(&config)
		req, d := sent.toAPI(ctx)
		diags.Append(d...)
		if diags.HasError() {
			return diags
		}
		var err error
		if reported, err = r.client.EnableErrorMonitoring(ctx, id, req); err != nil {
			diags.AddError("Error turning error monitoring on", err.Error())
			return diags
		}
		dropped = sent.checkRedacted(ctx, reported)
		diags.Append(rememberAlwaysRedacted(ctx, private, &sent, reported)...)
	} else {
		if err := r.client.DisableErrorMonitoring(ctx, id); err != nil {
			diags.AddError("Error turning error monitoring off", err.Error())
			return diags
		}
		env, err := r.client.GetEnvironment(ctx, id)
		if err != nil {
			diags.AddError("Error reading environment", err.Error())
			return diags
		}
		if reported = env.Attributes.ErrorMonitoring; reported == nil {
			diags.AddError(errorMonitoringUnavailable, errorMonitoringUnavailableDetail(id))
			return diags
		}
	}

	always, d := alwaysRedacted(ctx, private)
	diags.Append(d...)
	var settings EnvironmentErrorMonitoringResourceModel
	diags.Append(settings.setSettings(ctx, reported, always)...)
	if diags.HasError() {
		return diags
	}
	if dropped.HasError() {
		// Error monitoring is on, so record what it has. Otherwise a create
		// that fails here would leave it on without a resource to turn it off.
		settings.ID, settings.EnvironmentID, settings.Enabled = plan.ID, plan.EnvironmentID, plan.Enabled
		diags.Append(state.Set(ctx, &settings)...)
		diags.Append(dropped...)
		return diags
	}
	plan.fillLeftOut(&config, &settings)
	diags.Append(state.Set(ctx, plan)...)
	return diags
}

// without returns the model without the settings that the configuration leaves
// out.
func (m *EnvironmentErrorMonitoringResourceModel) without(config *EnvironmentErrorMonitoringResourceModel) EnvironmentErrorMonitoringResourceModel {
	set := *m
	if config.CaptureRequestPayload.IsNull() {
		set.CaptureRequestPayload = types.BoolNull()
	}
	configured := config.redactions()
	for i, l := range set.redactions() {
		if configured[i].value.IsNull() {
			*l.value = types.SetNull(types.StringType)
		}
	}
	return set
}

// checkRedacted fails when Laravel Cloud does not report an entry that the
// model asks to redact: its values would be in error reports.
func (m *EnvironmentErrorMonitoringResourceModel) checkRedacted(ctx context.Context, reported *client.EnvironmentErrorMonitoring) diag.Diagnostics {
	var diags diag.Diagnostics
	for _, l := range m.redactions() {
		if l.value.IsNull() {
			continue
		}
		var asked []string
		diags.Append(l.value.ElementsAs(ctx, &asked, false)...)
		for _, name := range asked {
			if !l.contains(l.reported(reported), name) {
				diags.AddAttributeError(path.Root(l.attribute), "Redaction not applied", fmt.Sprintf(
					"Laravel Cloud changed the other settings but does not redact %q, so error reports can include its values.", name))
			}
		}
	}
	return diags
}

func (m *EnvironmentErrorMonitoringResourceModel) toAPI(ctx context.Context) (client.ErrorMonitoringRequest, diag.Diagnostics) {
	req := client.ErrorMonitoringRequest{CaptureRequestPayload: m.CaptureRequestPayload.ValueBoolPointer()}
	var diags diag.Diagnostics
	for _, l := range []struct {
		value types.Set
		field **[]string
	}{
		{m.RedactRequestPayloadFields, &req.RedactRequestPayloadFields},
		{m.RedactHeaders, &req.RedactHeaders},
		{m.RedactCommandInputFields, &req.RedactCommandInputFields},
	} {
		if l.value.IsNull() {
			continue
		}
		names := []string{}
		diags.Append(l.value.ElementsAs(ctx, &names, false)...)
		*l.field = &names
	}
	return req, diags
}

// setSettings copies the reported settings into the model. The redaction lists
// leave out the entries Laravel Cloud always redacts, except those the model
// already has.
func (m *EnvironmentErrorMonitoringResourceModel) setSettings(ctx context.Context, reported *client.EnvironmentErrorMonitoring, always map[string][]string) diag.Diagnostics {
	m.CaptureRequestPayload = types.BoolValue(reported.CaptureRequestPayload)
	var diags diag.Diagnostics
	for _, l := range m.redactions() {
		var recorded []string
		if !l.value.IsNull() {
			diags.Append(l.value.ElementsAs(ctx, &recorded, false)...)
		}
		added := []string{}
		for _, name := range recorded {
			if l.contains(l.reported(reported), name) {
				added = append(added, name)
			}
		}
		for _, name := range l.reported(reported) {
			if !l.contains(added, name) && !l.contains(always[l.attribute], name) {
				added = append(added, name)
			}
		}
		var d diag.Diagnostics
		*l.value, d = types.SetValueFrom(ctx, types.StringType, added)
		diags.Append(d...)
	}
	return diags
}

// fillLeftOut takes the settings that the configuration leaves out, and that
// are still unknown, from another model.
func (m *EnvironmentErrorMonitoringResourceModel) fillLeftOut(config, from *EnvironmentErrorMonitoringResourceModel) {
	if config.CaptureRequestPayload.IsNull() && m.CaptureRequestPayload.IsUnknown() {
		m.CaptureRequestPayload = from.CaptureRequestPayload
	}
	configured, source := config.redactions(), from.redactions()
	for i, l := range m.redactions() {
		if configured[i].value.IsNull() && l.value.IsUnknown() {
			*l.value = *source[i].value
		}
	}
}

// redactionList is one of a model's lists of values to redact.
type redactionList struct {
	attribute string
	value     *types.Set
	reported  func(*client.EnvironmentErrorMonitoring) []string
	// ignoreCase is set for headers, which the API compares that way.
	ignoreCase bool
}

func (m *EnvironmentErrorMonitoringResourceModel) redactions() []redactionList {
	return []redactionList{
		{
			attribute: "redact_request_payload_fields",
			value:     &m.RedactRequestPayloadFields,
			reported:  func(e *client.EnvironmentErrorMonitoring) []string { return e.RedactRequestPayloadFields },
		},
		{
			attribute:  "redact_headers",
			value:      &m.RedactHeaders,
			reported:   func(e *client.EnvironmentErrorMonitoring) []string { return e.RedactHeaders },
			ignoreCase: true,
		},
		{
			attribute: "redact_command_input_fields",
			value:     &m.RedactCommandInputFields,
			reported:  func(e *client.EnvironmentErrorMonitoring) []string { return e.RedactCommandInputFields },
		},
	}
}

func (l redactionList) contains(names []string, name string) bool {
	return slices.ContainsFunc(names, func(n string) bool {
		return n == name || l.ignoreCase && strings.EqualFold(n, name)
	})
}

// defaultRedactions are the entries that Laravel Cloud always redacts, by
// attribute. The API reports them together with the added ones, and recording
// them would plan their removal on every run. Entries that Laravel Cloud adds
// to its defaults later are found by rememberAlwaysRedacted.
var defaultRedactions = map[string][]string{
	"redact_request_payload_fields": {"_token", "password", "password_confirmation", "current_password"},
	"redact_headers":                {"Authorization", "Cookie", "Proxy-Authorization", "X-CSRF-TOKEN", "X-XSRF-TOKEN"},
	"redact_command_input_fields":   {"token", "password", "key", "secret"},
}

// alwaysRedactedKey is the private state key that holds, by attribute, the
// entries that Laravel Cloud added to the list it was last sent.
const alwaysRedactedKey = "always_redacted"

// alwaysRedacted returns, by attribute, the entries Laravel Cloud always
// redacts.
func alwaysRedacted(ctx context.Context, private privateGetter) (map[string][]string, diag.Diagnostics) {
	seen, diags := seenRedactions(ctx, private)
	always := map[string][]string{}
	for attribute, names := range defaultRedactions {
		always[attribute] = slices.Concat(names, seen[attribute])
	}
	return always, diags
}

func seenRedactions(ctx context.Context, private privateGetter) (map[string][]string, diag.Diagnostics) {
	raw, diags := private.GetKey(ctx, alwaysRedactedKey)
	seen := map[string][]string{}
	if diags.HasError() || len(raw) == 0 {
		return seen, diags
	}
	if err := json.Unmarshal(raw, &seen); err != nil {
		diags.AddError("Error reading the default redactions", err.Error())
	}
	return seen, diags
}

// rememberAlwaysRedacted records the entries that the API answered a list with
// and that were not sent. Sending a list replaces every added entry, so those
// are Laravel Cloud's own.
func rememberAlwaysRedacted(ctx context.Context, private privateState, sent *EnvironmentErrorMonitoringResourceModel, reported *client.EnvironmentErrorMonitoring) diag.Diagnostics {
	seen, diags := seenRedactions(ctx, private)
	for _, l := range sent.redactions() {
		if l.value.IsNull() {
			continue
		}
		var added []string
		diags.Append(l.value.ElementsAs(ctx, &added, false)...)
		seen[l.attribute] = slices.DeleteFunc(slices.Clone(l.reported(reported)), func(name string) bool {
			return l.contains(added, name)
		})
	}
	if diags.HasError() {
		return diags
	}
	raw, err := json.Marshal(seen)
	if err != nil {
		diags.AddError("Error recording the default redactions", err.Error())
		return diags
	}
	diags.Append(private.SetKey(ctx, alwaysRedactedKey, raw)...)
	return diags
}
