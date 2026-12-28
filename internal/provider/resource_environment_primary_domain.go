package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

var (
	_ resource.Resource                = &EnvironmentPrimaryDomainResource{}
	_ resource.ResourceWithImportState = &EnvironmentPrimaryDomainResource{}
)

// EnvironmentPrimaryDomainResource is separate from the environment because a
// domain needs its environment first: as an environment attribute, each would
// wait for the other.
type EnvironmentPrimaryDomainResource struct {
	client *client.Client
}

type EnvironmentPrimaryDomainResourceModel struct {
	ID            types.String `tfsdk:"id"`
	EnvironmentID types.String `tfsdk:"environment_id"`
	DomainID      types.String `tfsdk:"domain_id"`
}

func NewEnvironmentPrimaryDomainResource() resource.Resource {
	return &EnvironmentPrimaryDomainResource{}
}

func (r *EnvironmentPrimaryDomainResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cloud_environment_primary_domain"
}

func (r *EnvironmentPrimaryDomainResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Sets an environment's primary domain, the custom domain that the environment treats as its main " +
			"address and uses as the application's URL from the next deployment. An environment has at most one, so " +
			"declare this resource once per environment: creating it replaces a primary domain set elsewhere. " +
			"Destroying it leaves the environment without a primary domain and keeps the domain.",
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
			"domain_id": schema.StringAttribute{
				Required: true,
				Description: "ID of a domain of the same environment: the id of a laravel_cloud_domain, or the " +
					"domain_id of a laravel_cloud_organization_subdomain. It must be verified already: set " +
					"wait_for_verification on either to have apply wait for that. A domain that " +
					"redirects to another domain cannot be primary, but its own www_redirect can have any value: with " +
					"root_to_www, the www. address is the one used. Another primary domain set outside Terraform shows " +
					"in the next plan.",
			},
		},
	}
}

func (r *EnvironmentPrimaryDomainResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *EnvironmentPrimaryDomainResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan EnvironmentPrimaryDomainResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.SetPrimaryDomain(ctx, plan.EnvironmentID.ValueString(), plan.DomainID.ValueString()); err != nil {
		resp.Diagnostics.AddError("Error setting the primary domain", err.Error())
		return
	}
	plan.ID = plan.EnvironmentID
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *EnvironmentPrimaryDomainResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state EnvironmentPrimaryDomainResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	primary, err := r.client.GetPrimaryDomain(ctx, state.EnvironmentID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading the primary domain", err.Error())
		return
	}
	// A response that leaves the primary domain out says nothing about it, so
	// the recorded one stays. An import has none recorded.
	if !primary.Reported {
		if state.DomainID.IsNull() {
			resp.Diagnostics.AddError("Primary domain not imported", "Laravel Cloud did not report the primary domain of "+
				"environment "+state.EnvironmentID.ValueString()+", so there is nothing to record. Try again later.")
		}
		return
	}
	// Cleared outside Terraform, or its domain was deleted: plan to set it
	// again.
	if primary.RelatedID() == "" {
		resp.State.RemoveResource(ctx)
		return
	}
	state.DomainID = types.StringValue(primary.RelatedID())
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *EnvironmentPrimaryDomainResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan EnvironmentPrimaryDomainResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.SetPrimaryDomain(ctx, plan.EnvironmentID.ValueString(), plan.DomainID.ValueString()); err != nil {
		resp.Diagnostics.AddError("Error changing the primary domain", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *EnvironmentPrimaryDomainResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state EnvironmentPrimaryDomainResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.EnvironmentID.ValueString()
	if err := r.client.ClearPrimaryDomain(ctx, id); err != nil {
		// A write to an environment that is gone is answered with a 302 to
		// the dashboard rather than a 404, so ask for it to tell.
		if _, getErr := r.client.GetPrimaryDomain(ctx, id); client.IsNotFound(getErr) {
			return
		}
		resp.Diagnostics.AddError("Error clearing the primary domain", err.Error())
	}
}

func (r *EnvironmentPrimaryDomainResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("environment_id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
}
