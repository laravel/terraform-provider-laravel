package provider

import (
	"context"
	"fmt"
	"regexp"
	"slices"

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
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

var (
	_ resource.Resource                = &WebhookEndpointResource{}
	_ resource.ResourceWithImportState = &WebhookEndpointResource{}
)

var (
	// webhookURLRe matches the scheme the API requires.
	webhookURLRe = regexp.MustCompile(`^(?i:https)://`)
	// webhookURLEndRe matches a URL that does not end with whitespace or an
	// invisible character. The API removes those, and the URL it then reports
	// is not the planned one.
	webhookURLEndRe = regexp.MustCompile(`[^\s\p{Z}\p{C}]$`)
)

type WebhookEndpointResource struct {
	client *client.Client
}

type WebhookEndpointResourceModel struct {
	ID            types.String `tfsdk:"id"`
	EnvironmentID types.String `tfsdk:"environment_id"`
	URL           types.String `tfsdk:"url"`
	Events        types.Set    `tfsdk:"events"`
	Enabled       types.Bool   `tfsdk:"enabled"`
	Secret        types.String `tfsdk:"secret"`
}

func NewWebhookEndpointResource() resource.Resource {
	return &WebhookEndpointResource{}
}

func (r *WebhookEndpointResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cloud_webhook_endpoint"
}

func (r *WebhookEndpointResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages a webhook that sends an environment's deployment events to a URL. Laravel Cloud signs " +
			"each request with the webhook's secret: the `X-Cloud-Signature` header is `sha256=` followed by the hex " +
			"HMAC-SHA256 of the `X-Cloud-Timestamp` header, a dot and the request body. An environment can have up " +
			"to 5 webhooks.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "The webhook ID.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"environment_id": schema.StringAttribute{
				Required:    true,
				Description: "ID of the environment whose deployment events the webhook receives. Changing it replaces the resource.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"url": schema.StringAttribute{
				Required: true,
				Description: "The HTTPS URL that receives the events. Its host must resolve to public addresses only, " +
					"and it cannot contain a username or password.",
				Validators: []validator.String{
					stringvalidator.RegexMatches(webhookURLRe, "must start with https://"),
					stringvalidator.RegexMatches(webhookURLEndRe, "cannot end with whitespace, which Laravel Cloud removes; "+
						"use trimspace() on a value read from a file"),
					stringvalidator.UTF8LengthAtMost(2048),
				},
			},
			"events": schema.SetAttribute{
				Required:    true,
				ElementType: types.StringType,
				Description: "The deployment events to send, at least one of: `deployment.live`, when traffic switches " +
					"to the new release; `deployment.succeeded`, when a deployment succeeds, which is when its " +
					"post-deploy commands start; `deployment.failed`, when a build, deployment or rollback fails; and " +
					"`deployment.post_deploy_failed`, when the release is live but its post-deploy commands failed or " +
					"timed out.",
				Validators: []validator.Set{
					setvalidator.SizeAtLeast(1),
					setvalidator.NoNullValues(),
					setvalidator.ValueStringsAre(stringvalidator.OneOf(
						"deployment.live", "deployment.succeeded", "deployment.failed", "deployment.post_deploy_failed",
					)),
				},
			},
			"enabled": schema.BoolAttribute{
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(true),
				Description: "Whether Laravel Cloud sends events to the webhook. Defaults to `true`. Laravel Cloud turns " +
					"a webhook off when its URL answers `410 Gone`, and the next apply turns it on again unless this " +
					"is `false`.",
			},
			"secret": schema.StringAttribute{
				Computed:  true,
				Sensitive: true,
				Description: "The secret the requests are signed with. Laravel Cloud returns it only when the webhook " +
					"is created, so it is not set on an imported webhook, and a secret rotated outside Terraform is " +
					"not read back. Replace the resource to get a new one.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
		},
	}
}

func (r *WebhookEndpointResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *WebhookEndpointResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan WebhookEndpointResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	apiReq := client.CreateWebhookEndpointRequest{
		URL:     plan.URL.ValueString(),
		Enabled: plan.Enabled.ValueBool(),
	}
	resp.Diagnostics.Append(plan.Events.ElementsAs(ctx, &apiReq.Events, false)...)
	if resp.Diagnostics.HasError() {
		return
	}

	webhook, err := r.client.CreateWebhookEndpoint(ctx, plan.EnvironmentID.ValueString(), apiReq)
	if err != nil {
		resp.Diagnostics.AddError("Error creating webhook", err.Error())
		return
	}
	plan.Secret = types.StringPointerValue(webhook.Attributes.Secret)
	resp.Diagnostics.Append(plan.setFromAPI(ctx, webhook)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *WebhookEndpointResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state WebhookEndpointResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	webhook, err := r.client.GetWebhookEndpoint(ctx, state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading webhook", err.Error())
		return
	}
	resp.Diagnostics.Append(state.setFromAPI(ctx, webhook)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *WebhookEndpointResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state WebhookEndpointResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var apiReq client.UpdateWebhookEndpointRequest
	if !plan.URL.Equal(state.URL) {
		apiReq.URL = plan.URL.ValueStringPointer()
	}
	if !plan.Events.Equal(state.Events) {
		resp.Diagnostics.Append(plan.Events.ElementsAs(ctx, &apiReq.Events, false)...)
	}
	if !plan.Enabled.Equal(state.Enabled) {
		apiReq.Enabled = plan.Enabled.ValueBoolPointer()
	}
	if resp.Diagnostics.HasError() {
		return
	}

	webhook, err := r.client.UpdateWebhookEndpoint(ctx, state.ID.ValueString(), apiReq)
	if err != nil {
		resp.Diagnostics.AddError("Error updating webhook", err.Error())
		return
	}
	resp.Diagnostics.Append(plan.setFromAPI(ctx, webhook)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *WebhookEndpointResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state WebhookEndpointResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.ID.ValueString()
	if err := r.client.DeleteWebhookEndpoint(ctx, id); err != nil {
		// A write to a webhook that is gone is answered with a 302 to the
		// dashboard rather than a 404, so ask for it to tell.
		if _, getErr := r.client.GetWebhookEndpoint(ctx, id); client.IsNotFound(getErr) {
			return
		}
		resp.Diagnostics.AddError("Error deleting webhook", err.Error())
	}
}

func (r *WebhookEndpointResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// setFromAPI copies the webhook into the model, except its secret, which only
// the create response has.
func (m *WebhookEndpointResourceModel) setFromAPI(ctx context.Context, webhook *client.WebhookEndpointData) diag.Diagnostics {
	m.ID = types.StringValue(webhook.ID)
	m.URL = types.StringValue(webhook.Attributes.URL)
	m.Enabled = types.BoolValue(webhook.Attributes.Enabled)
	// Only a read reports the environment. The API can report several, so
	// the recorded one is kept while it is among them.
	if ids := webhook.EnvironmentIDs(); len(ids) > 0 && !slices.Contains(ids, m.EnvironmentID.ValueString()) {
		m.EnvironmentID = types.StringValue(ids[0])
	}
	var diags diag.Diagnostics
	m.Events, diags = types.SetValueFrom(ctx, types.StringType, webhook.Attributes.Events)
	return diags
}
