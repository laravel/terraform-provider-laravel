package provider

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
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
	_ resource.Resource                   = &OrganizationSubdomainResource{}
	_ resource.ResourceWithImportState    = &OrganizationSubdomainResource{}
	_ resource.ResourceWithValidateConfig = &OrganizationSubdomainResource{}
	_ resource.ResourceWithModifyPlan     = &OrganizationSubdomainResource{}
)

type OrganizationSubdomainResource struct {
	client *client.Client
}

type OrganizationSubdomainResourceModel struct {
	ID                   types.String `tfsdk:"id"`
	OrganizationDomainID types.String `tfsdk:"organization_domain_id"`
	Subdomain            types.String `tfsdk:"subdomain"`
	EnvironmentID        types.String `tfsdk:"environment_id"`
	Wildcard             types.Bool   `tfsdk:"wildcard"`
	RedirectDomainID     types.String `tfsdk:"redirect_domain_id"`
	Name                 types.String `tfsdk:"name"`
	DomainID             types.String `tfsdk:"domain_id"`
	WaitForVerification  types.Bool   `tfsdk:"wait_for_verification"`
	VerificationTimeout  types.Int64  `tfsdk:"verification_timeout"`
}

func NewOrganizationSubdomainResource() resource.Resource {
	return &OrganizationSubdomainResource{}
}

func (r *OrganizationSubdomainResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cloud_organization_subdomain"
}

func (r *OrganizationSubdomainResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages a subdomain of a domain whose DNS Laravel Cloud hosts, such as `docs.example.com` on a " +
			"domain bought through Laravel Cloud. An environment serves it, or it redirects to another domain of the " +
			"organization. Laravel Cloud publishes the DNS records it needs in the background, so there are none to " +
			"create. For a domain whose DNS is hosted elsewhere, use `laravel_cloud_domain`. To point a name at " +
			"something outside Laravel Cloud, use `laravel_cloud_dns_record`: a name cannot have both, and a " +
			"subdomain is refused while the domain has DNS records at or under its name.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Subdomain ID.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"organization_domain_id": schema.StringAttribute{
				Required: true,
				Description: "ID of the domain the subdomain belongs to, such as one from " +
					"`laravel_cloud_organization_domains`. Changing it replaces the subdomain.",
				Validators: []validator.String{
					pathIDValidator{},
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"subdomain": schema.StringAttribute{
				Required: true,
				Description: "The subdomain's name without the domain, such as `docs` for `docs.example.com`: lowercase " +
					"letters, numbers and hyphens (max 63 chars). `www` is reserved: Laravel Cloud sets it up with the " +
					"domain itself. Changing it replaces the subdomain.",
				Validators: []validator.String{
					stringvalidator.LengthAtMost(63),
					stringvalidator.RegexMatches(regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`),
						"must be a single name of lowercase letters, numbers and hyphens, such as docs"),
					stringvalidator.NoneOf("www"),
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"environment_id": schema.StringAttribute{
				Optional: true,
				Description: "ID of the environment that serves the subdomain. Set either this or `redirect_domain_id`. " +
					"Changing it updates the subdomain in place, but Laravel Cloud refuses to move one that is its " +
					"environment's primary domain: make another domain primary first, in an apply of its own.",
				Validators: []validator.String{
					pathIDValidator{},
					stringvalidator.ExactlyOneOf(path.MatchRoot("environment_id"), path.MatchRoot("redirect_domain_id")),
				},
			},
			"wildcard": schema.BoolAttribute{
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(false),
				Description: "Whether the environment also serves every name under the subdomain, such as " +
					"`v1.docs.example.com`. Defaults to `false`, and not allowed with `redirect_domain_id`. Changing it " +
					"gives the subdomain a new `domain_id`, which has to verify again.",
			},
			"redirect_domain_id": schema.StringAttribute{
				Optional: true,
				Description: "ID of the domain the subdomain redirects to: the `id` of a `laravel_cloud_domain`, or the " +
					"`domain_id` of another subdomain. An environment has to serve it, so it cannot redirect itself. " +
					"Set either this or `environment_id`. When that domain is deleted, the subdomain stays, pointing " +
					"nowhere until this changes to another domain.",
				Validators: []validator.String{
					pathIDValidator{},
				},
			},
			"name": schema.StringAttribute{
				Computed:    true,
				Description: "The subdomain's full name, such as `docs.example.com`.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"domain_id": schema.StringAttribute{
				Computed: true,
				Description: "ID of the subdomain among its environment's domains. Use it as the `domain_id` of a " +
					"`laravel_cloud_environment_primary_domain`, or as the `redirect_domain_id` of another subdomain. " +
					"Null when the subdomain redirects.",
			},
			"wait_for_verification": schema.BoolAttribute{
				Optional: true,
				Description: "Whether apply waits for Laravel Cloud to verify the subdomain, for up to " +
					"`verification_timeout` minutes. Only a verified subdomain can be its environment's primary domain. " +
					"One that does not verify in time is kept, with a warning. Has no effect on a subdomain that redirects.",
			},
			"verification_timeout": schema.Int64Attribute{
				Optional: true,
				Description: "Minutes to wait for the subdomain to verify when `wait_for_verification` is true. " +
					"Defaults to `30`.",
				Validators: []validator.Int64{int64validator.Between(1, 720)},
			},
		},
	}
}

func (r *OrganizationSubdomainResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

// ValidateConfig refuses a wildcard on a subdomain that redirects, which the
// API ignores. A value not known yet is checked once it is: Terraform validates
// the configuration again before it applies it.
func (r *OrganizationSubdomainResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m OrganizationSubdomainResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if m.Wildcard.ValueBool() && isSet(m.RedirectDomainID) {
		resp.Diagnostics.AddAttributeError(path.Root("wildcard"), "Unexpected wildcard",
			"Only a subdomain that an environment serves can have a wildcard, and this one redirects.")
	}
}

// ModifyPlan refuses a change that ignore_changes makes contradictory, and
// keeps the domain_id of a subdomain that goes on pointing where it does.
// Pointing it somewhere else, or changing its wildcard, can give it another,
// which only the apply knows.
func (r *OrganizationSubdomainResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var plan, state OrganizationSubdomainResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if plan.pointsLike(state) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("domain_id"), state.DomainID)...)
		return
	}
	// Terraform creates a replacement from the configuration as written, which
	// is validated already.
	if plan.OrganizationDomainID.Equal(state.OrganizationDomainID) && plan.Subdomain.Equal(state.Subdomain) {
		plan.refuseIgnoredConflict(&resp.Diagnostics)
	}
}

// refuseIgnoredConflict refuses a planned update to a combination of targets
// and wildcard that the configuration cannot have. ignore_changes makes one by
// keeping a value of the state next to the configured ones, after the
// configuration is validated.
func (m OrganizationSubdomainResourceModel) refuseIgnoredConflict(diags *diag.Diagnostics) {
	const remedy = " Remove environment_id, redirect_domain_id and wildcard from ignore_changes to change where the subdomain points."
	switch {
	case isSet(m.EnvironmentID) && isSet(m.RedirectDomainID):
		diags.AddError("Conflicting targets", "The planned subdomain has both an environment_id and a redirect_domain_id, "+
			"because lifecycle ignore_changes keeps the one in the state."+remedy)
	case m.EnvironmentID.IsNull() && m.RedirectDomainID.IsNull():
		diags.AddError("Missing target", "The planned subdomain has neither an environment_id nor a redirect_domain_id, "+
			"because lifecycle ignore_changes ignores the configured one."+remedy)
	case m.Wildcard.ValueBool() && isSet(m.RedirectDomainID):
		diags.AddAttributeError(path.Root("wildcard"), "Unexpected wildcard", "Only a subdomain that an environment serves can "+
			"have a wildcard, and the planned one redirects: lifecycle ignore_changes keeps a value of the state."+remedy)
	}
}

func (r *OrganizationSubdomainResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan OrganizationSubdomainResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	sub, err := r.client.CreateOrganizationSubdomain(ctx, plan.OrganizationDomainID.ValueString(), client.CreateOrganizationSubdomainRequest{
		Subdomain:           plan.Subdomain.ValueString(),
		SubdomainConnection: plan.connection(),
	})
	if err != nil {
		resp.Diagnostics.AddError("Error creating subdomain", organizationDomainsError(err))
		return
	}
	plan.ID = types.StringValue(sub.ID)
	plan.Name = types.StringValue(sub.Attributes.Name)
	r.settle(ctx, &plan, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *OrganizationSubdomainResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state OrganizationSubdomainResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	sub, err := r.client.GetOrganizationSubdomain(ctx, state.OrganizationDomainID.ValueString(), state.ID.ValueString())
	if err != nil {
		detail := err.Error()
		if client.IsNotFound(err) {
			var gone bool
			if gone, detail = r.subdomainGone(ctx, state, err); gone {
				resp.State.RemoveResource(ctx)
				return
			}
		}
		resp.Diagnostics.AddError("Error reading subdomain", detail)
		return
	}

	state.Name = types.StringValue(sub.Attributes.Name)
	label, _, _ := strings.Cut(sub.Attributes.Name, ".")
	state.Subdomain = types.StringValue(label)
	r.readConnection(ctx, sub, &state, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *OrganizationSubdomainResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state OrganizationSubdomainResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// The wait settings are the provider's own, so changing only them sends
	// nothing.
	if !plan.pointsLike(state) {
		_, err := r.client.UpdateOrganizationSubdomain(ctx, state.OrganizationDomainID.ValueString(), state.ID.ValueString(), plan.connection())
		if err != nil {
			resp.Diagnostics.AddError("Error updating subdomain", organizationDomainsError(err))
			return
		}
	}
	plan.ID, plan.Name = state.ID, state.Name
	r.settle(ctx, &plan, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *OrganizationSubdomainResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state OrganizationSubdomainResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	err := r.client.DeleteOrganizationSubdomain(ctx, state.OrganizationDomainID.ValueString(), state.ID.ValueString())
	if err == nil {
		return
	}
	detail := err.Error()
	if client.IsNotFound(err) {
		var gone bool
		if gone, detail = r.subdomainGone(ctx, state, err); gone {
			return
		}
	}
	resp.Diagnostics.AddError("Error deleting subdomain", detail)
}

func (r *OrganizationSubdomainResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	domainID, id, ok := strings.Cut(req.ID, ":")
	if !ok || domainID == "" || id == "" || strings.Contains(id, ":") {
		resp.Diagnostics.AddError(
			"Invalid import ID",
			fmt.Sprintf("Expected import ID in the form \"organization_domain_id:subdomain_id\", such as \"orgdom-...:orgdom-...\", got %q.", req.ID),
		)
		return
	}
	if !checkImportIDParts(&resp.Diagnostics, domainID, id) {
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("organization_domain_id"), domainID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
}

// pointsLike reports whether both point at the same place in the same way.
func (m OrganizationSubdomainResourceModel) pointsLike(other OrganizationSubdomainResourceModel) bool {
	return m.EnvironmentID.Equal(other.EnvironmentID) && m.RedirectDomainID.Equal(other.RedirectDomainID) &&
		m.Wildcard.Equal(other.Wildcard)
}

// connection is where the subdomain points, as the API takes it.
func (m OrganizationSubdomainResourceModel) connection() client.SubdomainConnection {
	if !m.RedirectDomainID.IsNull() {
		return client.SubdomainConnection{Mode: "redirect", RedirectDomainID: m.RedirectDomainID.ValueStringPointer()}
	}
	return client.SubdomainConnection{
		Mode:          "environment",
		EnvironmentID: m.EnvironmentID.ValueStringPointer(),
		Wildcard:      m.Wildcard.ValueBoolPointer(),
	}
}

// settle fills in the domain_id of a subdomain just written, when the plan did
// not know it, and waits for the subdomain to verify if the plan asks for that.
// What goes wrong is a warning: the subdomain is saved, and an error would
// taint a new one, so the next apply would replace it.
func (r *OrganizationSubdomainResource) settle(ctx context.Context, m *OrganizationSubdomainResourceModel, diags *diag.Diagnostics) {
	if m.DomainID.IsUnknown() {
		m.DomainID = types.StringNull()
		if m.EnvironmentID.IsNull() {
			return
		}
		domain, err := r.client.FindDomain(ctx, m.EnvironmentID.ValueString(), m.Name.ValueString())
		if err == nil && domain == nil {
			err = fmt.Errorf("environment %s does not list it", m.EnvironmentID.ValueString())
		}
		if err != nil {
			diags.AddAttributeWarning(path.Root("domain_id"), "Subdomain's domain_id not known",
				fmt.Sprintf("%s was saved, but its domain_id could not be read, so apply does not wait for it to verify "+
					"either. The next plan reads it again: %s", m.Name.ValueString(), err))
			return
		}
		m.DomainID = types.StringValue(domain.ID)
	}
	if m.DomainID.IsNull() || !m.WaitForVerification.ValueBool() {
		return
	}
	id, timeout := m.DomainID.ValueString(), verificationTimeout(m.VerificationTimeout)
	if _, err := pollDomainVerification(ctx, r.client, id, timeout, false); err != nil {
		diags.AddWarning("Subdomain not verified", verificationProblem(id, timeout, err)+". Laravel Cloud keeps checking "+
			m.Name.ValueString()+", and cannot make it a primary domain until it is verified.")
	}
}

// readConnection copies where the subdomain points into the state.
func (r *OrganizationSubdomainResource) readConnection(ctx context.Context, sub *client.OrganizationSubdomainData, state *OrganizationSubdomainResourceModel, diags *diag.Diagnostics) {
	environment, redirect := sub.Relationships.Environment, sub.Relationships.RedirectDomain
	switch {
	case environment.RelatedID() != "":
		domain, err := r.servedDomain(ctx, environment.RelatedID(), sub.Attributes.Name, state.DomainID)
		if err != nil {
			diags.AddError("Error reading subdomain", err.Error())
			return
		}
		state.EnvironmentID = types.StringValue(environment.RelatedID())
		state.RedirectDomainID = types.StringNull()
		state.DomainID, state.Wildcard = types.StringNull(), types.BoolValue(false)
		if domain != nil {
			state.DomainID = types.StringValue(domain.ID)
			state.Wildcard = types.BoolValue(domain.Attributes.WildcardEnabled)
		}
	case redirect.RelatedID() != "":
		state.RedirectDomainID = types.StringValue(redirect.RelatedID())
		state.EnvironmentID, state.DomainID = types.StringNull(), types.StringNull()
		state.Wildcard = types.BoolValue(false)
	default:
		connected, err := r.mayBeConnected(ctx, *state)
		if err != nil {
			diags.AddError("Error reading subdomain", err.Error())
			return
		}
		if connected {
			diags.AddWarning("Subdomain's target not reported", fmt.Sprintf("Laravel Cloud did not report what %s points at, "+
				"so what is in the state is kept. Either its target was deleted, or the API token cannot view it.",
				sub.Attributes.Name))
			return
		}
		state.EnvironmentID, state.RedirectDomainID, state.DomainID = types.StringNull(), types.StringNull(), types.StringNull()
		state.Wildcard = types.BoolValue(false)
	}
}

// servedDomain returns the environment's domain for a subdomain, which is what
// says whether it has a wildcard. known is its ID in the state: changing the
// wildcard, or the environment, outside Terraform can give it another.
func (r *OrganizationSubdomainResource) servedDomain(ctx context.Context, environmentID, name string, known types.String) (*client.DomainData, error) {
	if isSet(known) {
		domain, err := r.client.GetDomain(ctx, known.ValueString())
		if err == nil || !client.IsNotFound(err) {
			return domain, err
		}
	}
	listed, err := r.client.FindDomain(ctx, environmentID, name)
	if err != nil || listed == nil {
		return nil, err
	}
	return r.client.GetDomain(ctx, listed.ID)
}

// mayBeConnected reports whether a subdomain that Laravel Cloud reports no
// target for can still point at the one in the state. It leaves out a target
// that the token cannot view, so only a target the token can view says that the
// subdomain no longer points at it.
func (r *OrganizationSubdomainResource) mayBeConnected(ctx context.Context, state OrganizationSubdomainResourceModel) (bool, error) {
	var err error
	switch {
	case isSet(state.EnvironmentID):
		_, err = r.client.GetEnvironment(ctx, state.EnvironmentID.ValueString())
	case isSet(state.RedirectDomainID):
		_, err = r.client.GetDomain(ctx, state.RedirectDomainID.ValueString())
	default:
		return false, nil
	}
	if client.IsNotFound(err) || client.IsForbidden(err) {
		return true, nil
	}
	return false, err
}

// subdomainGone reports whether a subdomain the API answered 404 for is really
// gone: whether its domain's subdomains, listed, leave it out. See recordGone.
func (r *OrganizationSubdomainResource) subdomainGone(ctx context.Context, state OrganizationSubdomainResourceModel, notFound error) (gone bool, detail string) {
	subdomains, err := r.client.ListOrganizationSubdomains(ctx, state.OrganizationDomainID.ValueString())
	if err != nil {
		return false, fmt.Sprintf("Laravel Cloud answered 404 for subdomain %s, and the subdomains of its domain %s "+
			"could not be listed to confirm it is gone, so it is kept in the state: %s\n\nIf the domain was "+
			"removed from the organization, remove the subdomain from the state with terraform state rm.",
			state.ID.ValueString(), state.OrganizationDomainID.ValueString(), organizationDomainsError(err))
	}
	for _, sub := range subdomains {
		if sub.ID == state.ID.ValueString() {
			return false, notFound.Error()
		}
	}
	return true, ""
}
