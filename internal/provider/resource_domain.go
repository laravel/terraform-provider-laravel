package provider

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

var (
	_ resource.Resource                 = &DomainResource{}
	_ resource.ResourceWithImportState  = &DomainResource{}
	_ resource.ResourceWithUpgradeState = &DomainResource{}
)

type DomainResource struct {
	client *client.Client
}

type DomainResourceModel struct {
	ID                 types.String `tfsdk:"id"`
	EnvironmentID      types.String `tfsdk:"environment_id"`
	Name               types.String `tfsdk:"name"`
	DomainType         types.String `tfsdk:"type"`
	HostnameStatus     types.String `tfsdk:"hostname_status"`
	SSLStatus          types.String `tfsdk:"ssl_status"`
	OriginStatus       types.String `tfsdk:"origin_status"`
	WWWRedirect        types.String `tfsdk:"www_redirect"`
	WildcardEnabled    types.Bool   `tfsdk:"wildcard_enabled"`
	VerificationMethod types.String `tfsdk:"verification_method"`
	CloudflareStrategy types.String `tfsdk:"cloudflare_strategy"`
	AllowDowntime      types.Bool   `tfsdk:"allow_downtime"`
	Downtime           types.Bool   `tfsdk:"downtime"`
	Stage              types.String `tfsdk:"stage"`
	ActionRequired     types.String `tfsdk:"action_required"`
	LastVerifiedAt     types.String `tfsdk:"last_verified_at"`
	DNSRecords         types.Object `tfsdk:"dns_records"`
	WWWDNSRecords      types.Object `tfsdk:"www_dns_records"`
	WildcardDNSRecords types.Object `tfsdk:"wildcard_dns_records"`
	CreatedAt          types.String `tfsdk:"created_at"`

	WaitForVerification types.Bool  `tfsdk:"wait_for_verification"`
	VerificationTimeout types.Int64 `tfsdk:"verification_timeout"`
}

func NewDomainResource() resource.Resource {
	return &DomainResource{}
}

func (r *DomainResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cloud_domain"
}

func (r *DomainResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Version:     1,
		Description: "Manages a domain attached to a Laravel Cloud environment.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed: true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"environment_id": schema.StringAttribute{
				Required:    true,
				Description: "Parent environment ID.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"name": schema.StringAttribute{
				Required:    true,
				Description: "Domain name (3-255 characters).",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"type": schema.StringAttribute{
				Computed:    true,
				Description: "Domain type (root, www, wildcard).",
			},
			"hostname_status": schema.StringAttribute{
				Computed:    true,
				Description: "Hostname verification status.",
			},
			"ssl_status": schema.StringAttribute{
				Computed:    true,
				Description: "SSL certificate status.",
			},
			"origin_status": schema.StringAttribute{
				Computed:    true,
				Description: "Origin verification status.",
			},
			"www_redirect": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Description: "WWW redirect (none, root_to_www, www_to_root). Either redirect adds a www. subdomain. Set it " +
					"to none to remove that subdomain; leaving it out keeps the domain's current setting. Changing it " +
					"updates a verified domain in place, and forces a new domain while the domain is not verified. " +
					"Laravel Cloud removes a www. subdomain added to a verified domain if it doesn't verify within 12 hours.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
					stringplanmodifier.RequiresReplaceIf(
						func(ctx context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
							changes := req.ConfigValue.IsUnknown() || redirectChanges(req.StateValue, req.PlanValue)
							resp.RequiresReplace = changes && !rootVerifiedInState(ctx, req.State, &resp.Diagnostics)
						},
						replaceUnverifiedDomain, replaceUnverifiedDomain,
					),
				},
			},
			"wildcard_enabled": schema.BoolAttribute{
				Optional: true,
				Computed: true,
				Description: "Enable wildcard subdomain. Set it to false to remove the wildcard; leaving it out keeps " +
					"the domain's current setting. Changing it updates a verified domain in place, and forces a new " +
					"domain while the domain is not verified. Laravel Cloud removes a wildcard added to a verified " +
					"domain if it doesn't verify within 12 hours.",
				PlanModifiers: []planmodifier.Bool{
					boolplanmodifier.UseStateForUnknown(),
					boolplanmodifier.RequiresReplaceIf(
						func(ctx context.Context, req planmodifier.BoolRequest, resp *boolplanmodifier.RequiresReplaceIfFuncResponse) {
							// A value known only at apply time may be a change, and
							// Terraform refuses to turn an update into a
							// replacement once it knows.
							changes := req.ConfigValue.IsUnknown() || wildcardChanges(req.StateValue, req.PlanValue)
							resp.RequiresReplace = changes && !rootVerifiedInState(ctx, req.State, &resp.Diagnostics)
						},
						replaceUnverifiedDomain, replaceUnverifiedDomain,
					),
				},
			},
			"verification_method": schema.StringAttribute{
				Optional:    true,
				Description: "Verification method (pre_verification, real_time). Changing it updates the domain in place.",
			},
			"cloudflare_strategy": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Description: "Cloudflare integration strategy (none, dns, dns_proxy). " +
					"Create-time only; changing this forces a new domain.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
					stringplanmodifier.RequiresReplace(),
				},
			},
			"allow_downtime": schema.BoolAttribute{
				Optional: true,
				Description: "Whether to allow downtime while attaching the domain. " +
					"Create-time only; changing this forces a new domain.",
				PlanModifiers: []planmodifier.Bool{
					boolplanmodifier.RequiresReplace(),
				},
			},
			"stage": schema.StringAttribute{
				Computed:    true,
				Description: "Verification stage (pre_verification, origin).",
			},
			"action_required": schema.StringAttribute{
				Computed: true,
				Description: "What still has to be done before the domain verifies " +
					"(add_txt_records, add_dns_records, failed), or null when nothing is pending.",
			},
			"last_verified_at": schema.StringAttribute{
				Computed:    true,
				Description: "When the domain was last successfully verified.",
			},
			"dns_records": domainDNSRecordsAttribute("The DNS records that must exist for this domain to verify and " +
				"serve traffic. Use these to create the records at your DNS provider."),
			"www_dns_records": domainDNSRecordsAttribute("The DNS records that must exist for the domain's www. subdomain " +
				"to verify and serve traffic. Null when the domain has no www. subdomain."),
			"wildcard_dns_records": domainDNSRecordsAttribute("The DNS records that must exist for the domain's wildcard " +
				"subdomain to serve traffic. Its certificate also needs the dcv record in dns_records, when there is one. " +
				"Null when the domain has no wildcard."),
			"downtime": schema.BoolAttribute{
				Computed:    true,
				Description: "Whether attaching the domain incurs downtime.",
			},
			"created_at": schema.StringAttribute{
				Computed: true,
			},
			"wait_for_verification": schema.BoolAttribute{
				Optional: true,
				Description: "Whether apply waits for the domain to verify, asking Laravel Cloud to check its DNS " +
					"records once a minute, for up to verification_timeout minutes. Create the records in dns_records, " +
					"www_dns_records and wildcard_dns_records first, for example from a previous apply. A domain that does not verify in time is kept, with a " +
					"warning. Setting it on an existing domain waits on the next apply, and so does changing www_redirect or " +
					"wildcard_enabled while it is set.",
			},
			"verification_timeout": schema.Int64Attribute{
				Optional:    true,
				Description: "Minutes to wait for the domain to verify when wait_for_verification is true. Defaults to 30.",
				Validators:  []validator.Int64{int64validator.Between(1, 720)},
			},
		},
	}
}

func (r *DomainResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *DomainResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan DomainResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	createReq := client.CreateDomainRequest{
		Name: plan.Name.ValueString(),
	}
	if redirectChanges(types.StringNull(), plan.WWWRedirect) {
		v := plan.WWWRedirect.ValueString()
		createReq.WWWRedirect = &v
	}
	if !plan.WildcardEnabled.IsNull() && !plan.WildcardEnabled.IsUnknown() {
		v := plan.WildcardEnabled.ValueBool()
		createReq.WildcardEnabled = &v
	}
	if !plan.VerificationMethod.IsNull() {
		v := plan.VerificationMethod.ValueString()
		createReq.VerificationMethod = &v
	}
	if !plan.CloudflareStrategy.IsNull() && !plan.CloudflareStrategy.IsUnknown() {
		v := plan.CloudflareStrategy.ValueString()
		createReq.CloudflareStrategy = &v
	}
	if !plan.AllowDowntime.IsNull() {
		v := plan.AllowDowntime.ValueBool()
		createReq.AllowDowntime = &v
	}

	domain, err := r.client.CreateDomain(ctx, plan.EnvironmentID.ValueString(), createReq)
	if err != nil {
		resp.Diagnostics.AddError("Error creating domain", err.Error())
		return
	}
	if plan.WaitForVerification.ValueBool() {
		if d := waitForDomainVerification(ctx, r.client, domain.ID, plan, &resp.Diagnostics); d != nil {
			domain = d
		}
	}

	mapDomainToState(domain, &plan)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *DomainResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state DomainResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	domain, err := r.client.GetDomain(ctx, state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading domain", err.Error())
		return
	}

	mapDomainToState(domain, &state)
	state.WWWRedirect = readWWWRedirect(domain.Attributes, state.WWWRedirect)
	state.WildcardEnabled = types.BoolValue(domain.Attributes.WildcardEnabled)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *DomainResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan DomainResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var state DomainResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Only what changed is sent: the API refuses www_redirect and
	// wildcard_enabled while a hostname of the domain is still verifying, even
	// when they match what the domain already has.
	var updateReq client.UpdateDomainRequest
	if !plan.VerificationMethod.Equal(state.VerificationMethod) {
		updateReq.VerificationMethod = plan.VerificationMethod.ValueString()
	}
	if redirectChanges(state.WWWRedirect, plan.WWWRedirect) {
		updateReq.WWWRedirect = &client.NullableString{Value: plan.WWWRedirect.ValueString()}
		if plan.WWWRedirect.ValueString() == noRedirect {
			updateReq.WWWRedirect = &client.NullableString{Null: true}
		}
	}
	if wildcardChanges(state.WildcardEnabled, plan.WildcardEnabled) {
		updateReq.WildcardEnabled = plan.WildcardEnabled.ValueBoolPointer()
	}
	changesHostnames := updateReq.WWWRedirect != nil || updateReq.WildcardEnabled != nil

	var domain *client.DomainData
	var err error
	if updateReq == (client.UpdateDomainRequest{}) {
		// The API refuses an empty update. Nothing on the domain changes when
		// verification_method is removed or only the wait settings do.
		domain, err = r.client.GetDomain(ctx, state.ID.ValueString())
	} else {
		domain, err = r.client.UpdateDomain(ctx, state.ID.ValueString(), updateReq)
	}
	if err != nil {
		resp.Diagnostics.AddError("Error updating domain", err.Error())
		return
	}

	plan.EnvironmentID = state.EnvironmentID
	mapDomainToState(domain, &plan)
	if plan.WaitForVerification.ValueBool() && (changesHostnames || !state.WaitForVerification.ValueBool()) {
		if d := waitForDomainVerification(ctx, r.client, state.ID.ValueString(), plan, &resp.Diagnostics); d != nil {
			mapDomainToState(d, &plan)
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

const replaceUnverifiedDomain = "Requires replacement while the domain is not verified."

// rootVerifiedInState reports whether the domain itself is verified, whatever
// the state of its www. and wildcard subdomains. Until it is, Laravel Cloud
// refuses to change its redirect or wildcard, and replacing it interrupts
// nothing. Once it is, replacing it would take a live domain offline.
func rootVerifiedInState(ctx context.Context, state tfsdk.State, diags *diag.Diagnostics) bool {
	var hostname, ssl, origin types.String
	diags.Append(state.GetAttribute(ctx, path.Root("hostname_status"), &hostname)...)
	diags.Append(state.GetAttribute(ctx, path.Root("ssl_status"), &ssl)...)
	diags.Append(state.GetAttribute(ctx, path.Root("origin_status"), &origin)...)
	return client.DomainHostStatus{
		HostnameStatus: hostname.ValueString(),
		SSLStatus:      ssl.ValueString(),
		OriginStatus:   origin.ValueString(),
	}.Verified()
}

// wildcardChanges reports whether the plan turns the wildcard on or off. State
// written before the provider read wildcard_enabled back has null for off.
func wildcardChanges(state, plan types.Bool) bool {
	return !plan.IsNull() && !plan.IsUnknown() && plan.ValueBool() != state.ValueBool()
}

// noRedirect is how www_redirect says the domain has no www. subdomain. The API
// uses null, which can't be told apart from leaving the setting out.
const noRedirect = "none"

// redirectChanges reports whether the plan changes the redirect. State written
// before the provider read www_redirect back has null for no redirect.
func redirectChanges(state, plan types.String) bool {
	current := noRedirect
	if !state.IsNull() {
		current = state.ValueString()
	}
	return !plan.IsNull() && !plan.IsUnknown() && plan.ValueString() != current
}

// readWWWRedirect works out www_redirect from what the API reports. Its
// redirect field only ever says root_to_www; www_to_root shows as a www.
// subdomain with no redirect reported.
func readWWWRedirect(a client.DomainAttributes, prior types.String) types.String {
	switch {
	case a.Redirect != nil:
		return types.StringValue(*a.Redirect)
	case a.WWW == nil:
		return types.StringValue(noRedirect)
	case a.RootVerified() && !a.Verified():
		// A root_to_www added to a verified domain is not reported until every
		// subdomain that is still pending verifies, so until then it looks like
		// www_to_root, even when the www. subdomain itself is verified. A later
		// read records it.
		return prior
	default:
		return types.StringValue("www_to_root")
	}
}

func (r *DomainResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state DomainResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := r.client.DeleteDomain(ctx, state.ID.ValueString()); err != nil {
		resp.Diagnostics.AddError("Error deleting domain", err.Error())
	}
}

// UpgradeState moves version 0 state, where the single records in dns_records
// were strings, to version 1, where they are objects. The old values can't be
// carried over (the strings never held a record name), so dns_records is
// dropped and the next read fills it in from the API.
func (r *DomainResource) UpgradeState(_ context.Context) map[int64]resource.StateUpgrader {
	return map[int64]resource.StateUpgrader{
		0: {
			StateUpgrader: func(_ context.Context, req resource.UpgradeStateRequest, resp *resource.UpgradeStateResponse) {
				var raw map[string]any
				if err := json.Unmarshal(req.RawState.JSON, &raw); err != nil {
					resp.Diagnostics.AddError("Error upgrading domain state", err.Error())
					return
				}
				raw["dns_records"] = nil
				upgraded, err := json.Marshal(raw)
				if err != nil {
					resp.Diagnostics.AddError("Error upgrading domain state", err.Error())
					return
				}
				resp.DynamicValue = &tfprotov6.DynamicValue{JSON: upgraded}
			},
		},
	}
}

func (r *DomainResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func mapDomainToState(d *client.DomainData, state *DomainResourceModel) {
	if envID := d.Relationships.Environment.RelatedID(); envID != "" {
		state.EnvironmentID = types.StringValue(envID)
	}
	state.ID = types.StringValue(d.ID)
	state.Name = types.StringValue(d.Attributes.Name)
	state.DomainType = types.StringValue(d.Attributes.DomainType)
	state.HostnameStatus = types.StringValue(d.Attributes.HostnameStatus)
	state.SSLStatus = types.StringValue(d.Attributes.SSLStatus)
	state.OriginStatus = types.StringValue(d.Attributes.OriginStatus)
	state.CloudflareStrategy = types.StringPointerValue(d.Attributes.CloudflareStrategy)
	state.Downtime = types.BoolPointerValue(d.Attributes.Downtime)
	state.Stage = types.StringValue(d.Attributes.Stage)
	state.ActionRequired = types.StringPointerValue(d.Attributes.ActionRequired)
	state.LastVerifiedAt = types.StringPointerValue(d.Attributes.LastVerifiedAt)
	state.DNSRecords = domainDNSRecordsObject(d.Attributes.DNSRecords)
	state.WWWDNSRecords = subdomainDNSRecordsObject(d.Attributes.WWW)
	state.WildcardDNSRecords = subdomainDNSRecordsObject(d.Attributes.Wildcard)
	state.CreatedAt = types.StringPointerValue(d.Attributes.CreatedAt)
	if state.WWWRedirect.IsUnknown() {
		state.WWWRedirect = readWWWRedirect(d.Attributes, types.StringNull())
	}
	if state.WildcardEnabled.IsUnknown() {
		state.WildcardEnabled = types.BoolValue(d.Attributes.WildcardEnabled)
	}
}

var domainSSLRecordAttrTypes = map[string]attr.Type{
	"type":  types.StringType,
	"name":  types.StringType,
	"value": types.StringType,
}

var domainDNSRecordAttrTypes = map[string]attr.Type{
	"type":  types.StringType,
	"name":  types.StringType,
	"value": types.StringType,
}

var domainDNSRecordsAttrTypes = map[string]attr.Type{
	"ssl":              types.ListType{ElemType: types.ObjectType{AttrTypes: domainSSLRecordAttrTypes}},
	"pre_verification": types.ObjectType{AttrTypes: domainDNSRecordAttrTypes},
	"origin":           types.ObjectType{AttrTypes: domainDNSRecordAttrTypes},
	"origin_cname":     types.ObjectType{AttrTypes: domainDNSRecordAttrTypes},
	"dcv":              types.ObjectType{AttrTypes: domainDNSRecordAttrTypes},
}

// domainDNSRecordsAttribute is the schema for the records one hostname needs.
func domainDNSRecordsAttribute(description string) schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		Computed:    true,
		Description: description,
		Attributes: map[string]schema.Attribute{
			"ssl": schema.ListNestedAttribute{
				Computed:    true,
				Description: "Records required for SSL certificate issuance.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"type": schema.StringAttribute{
							Computed:    true,
							Description: "Record type (CNAME or TXT).",
						},
						"name": schema.StringAttribute{
							Computed:    true,
							Description: "Record name.",
						},
						"value": schema.StringAttribute{
							Computed:    true,
							Description: "Record value.",
						},
					},
				},
			},
			"pre_verification": domainDNSRecordAttribute("TXT record used for pre-verification."),
			"origin":           domainDNSRecordAttribute("A record pointing the domain at its origin."),
			"origin_cname":     domainDNSRecordAttribute("CNAME record pointing the domain at its origin."),
			"dcv":              domainDNSRecordAttribute("CNAME record for domain control validation."),
		},
	}
}

// domainDNSRecordAttribute is the schema for one of the single records in
// dns_records. It is null when the domain does not need that record.
func domainDNSRecordAttribute(description string) schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		Computed:    true,
		Description: description + " Null when the domain does not need it.",
		Attributes: map[string]schema.Attribute{
			"type": schema.StringAttribute{
				Computed:    true,
				Description: "Record type.",
			},
			"name": schema.StringAttribute{
				Computed:    true,
				Description: "Record name.",
			},
			"value": schema.StringAttribute{
				Computed:    true,
				Description: "Record value.",
			},
		},
	}
}

func domainDNSRecordObject(r *client.DomainDNSRecord) types.Object {
	if r == nil {
		return types.ObjectNull(domainDNSRecordAttrTypes)
	}
	obj, diags := types.ObjectValue(domainDNSRecordAttrTypes, map[string]attr.Value{
		"type":  types.StringValue(r.Type),
		"name":  types.StringValue(r.Name),
		"value": types.StringValue(r.Value),
	})
	if diags.HasError() {
		return types.ObjectNull(domainDNSRecordAttrTypes)
	}
	return obj
}

// subdomainDNSRecordsObject is null when the domain has no such subdomain.
func subdomainDNSRecordsObject(h *client.DomainHostStatus) types.Object {
	if h == nil {
		return types.ObjectNull(domainDNSRecordsAttrTypes)
	}
	return domainDNSRecordsObject(h.DNSRecords)
}

// domainDNSRecordsObject converts the API's dns_records payload into the
// Terraform object exposed on the resource.
// The Must-free construction is deliberate: these values are built from an API
// response, and a provider that panics on an unexpected payload takes the whole
// Terraform run down with a stack trace instead of reporting drift.
func domainDNSRecordsObject(r client.DomainDNSRecords) types.Object {
	sslType := types.ObjectType{AttrTypes: domainSSLRecordAttrTypes}

	ssl := make([]attr.Value, 0, len(r.SSL))
	for _, rec := range r.SSL {
		obj, diags := types.ObjectValue(domainSSLRecordAttrTypes, map[string]attr.Value{
			"type":  types.StringValue(rec.Type),
			"name":  types.StringPointerValue(rec.Name),
			"value": types.StringPointerValue(rec.Value),
		})
		if diags.HasError() {
			obj = types.ObjectNull(domainSSLRecordAttrTypes)
		}
		ssl = append(ssl, obj)
	}
	sslList, diags := types.ListValue(sslType, ssl)
	if diags.HasError() {
		sslList = types.ListNull(sslType)
	}

	records, diags := types.ObjectValue(domainDNSRecordsAttrTypes, map[string]attr.Value{
		"ssl":              sslList,
		"pre_verification": domainDNSRecordObject(r.PreVerification),
		"origin":           domainDNSRecordObject(r.Origin),
		"origin_cname":     domainDNSRecordObject(r.OriginCNAME),
		"dcv":              domainDNSRecordObject(r.DCV),
	})
	if diags.HasError() {
		return types.ObjectNull(domainDNSRecordsAttrTypes)
	}
	return records
}
