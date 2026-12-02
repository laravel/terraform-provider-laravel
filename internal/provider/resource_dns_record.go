package provider

import (
	"context"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

var (
	_ resource.Resource                   = &DNSRecordResource{}
	_ resource.ResourceWithImportState    = &DNSRecordResource{}
	_ resource.ResourceWithValidateConfig = &DNSRecordResource{}
	_ resource.ResourceWithModifyPlan     = &DNSRecordResource{}
)

// defaultDNSRecordTTL is the TTL Laravel Cloud gives a record that has none.
const defaultDNSRecordTTL = 300

type DNSRecordResource struct {
	client *client.Client
}

type DNSRecordResourceModel struct {
	ID       types.String `tfsdk:"id"`
	DomainID types.String `tfsdk:"domain_id"`
	Type     types.String `tfsdk:"type"`
	Name     types.String `tfsdk:"name"`
	Value    types.String `tfsdk:"value"`
	TTL      types.Int64  `tfsdk:"ttl"`
	Priority types.Int64  `tfsdk:"priority"`
	Weight   types.Int64  `tfsdk:"weight"`
	Port     types.Int64  `tfsdk:"port"`
	Tag      types.String `tfsdk:"tag"`
	Flags    types.Int64  `tfsdk:"flags"`
	FQDN     types.String `tfsdk:"fqdn"`
}

func NewDNSRecordResource() resource.Resource {
	return &DNSRecordResource{}
}

func (r *DNSRecordResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cloud_dns_record"
}

func (r *DNSRecordResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	port := []validator.Int64{int64validator.Between(0, 65535)}
	resp.Schema = schema.Schema{
		Description: "Manages a DNS record on a domain whose DNS Laravel Cloud hosts, such as a domain bought through " +
			"Laravel Cloud. Laravel Cloud publishes the record to the domain's zone in the background, so it can take " +
			"a moment to resolve. A record cannot clash with the records Laravel Cloud publishes for the environment " +
			"hostnames connected to the domain, and a CNAME record cannot share its name with another record. NS and " +
			"SOA records are managed by Laravel Cloud.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "DNS record ID.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"domain_id": schema.StringAttribute{
				Required: true,
				Description: "ID of the domain the record belongs to, such as one from " +
					"`laravel_cloud_organization_domains`. Changing it replaces the record.",
				Validators: []validator.String{
					pathIDValidator{},
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"type": schema.StringAttribute{
				Required:    true,
				Description: "Record type: `A`, `AAAA`, `CNAME`, `TXT`, `MX`, `SRV` or `CAA`.",
				Validators: []validator.String{
					stringvalidator.OneOf("A", "AAAA", "CNAME", "TXT", "MX", "SRV", "CAA"),
				},
			},
			"name": schema.StringAttribute{
				Required: true,
				Description: "Record name: `@` for the domain itself, a name relative to the domain such as `www` or " +
					"`_dmarc`, or a fully qualified name such as `www.example.com`. A trailing dot marks a name " +
					"absolute. Laravel Cloud stores it lowercase and fully qualified, as `fqdn` shows, while the name keeps " +
					"the way the configuration writes it, so a refresh shows no change. Rewriting it another way that " +
					"means the same name updates the record in place, which changes nothing in DNS. An imported " +
					"record's name is relative to the domain, " +
					"unless that would read as fully qualified (as `mail.example.com.example.com` would in `example.com`).",
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 253),
				},
			},
			"value": schema.StringAttribute{
				Required: true,
				Description: "Record value: an IPv4 address for `A`, an IPv6 address for `AAAA`, a hostname for " +
					"`CNAME` and `MX`, and text for `TXT`. For `SRV` it is the target hostname, with `weight` and " +
					"`port` set on their own; for `CAA` it is the value without quotes, such as `letsencrypt.org`, " +
					"with `tag` and `flags` set on their own. Laravel Cloud lowercases hostnames and IPv6 addresses " +
					"and drops a hostname's trailing dot, while the value keeps the way the configuration writes it, " +
					"so a refresh shows no change. Rewriting it another way that means the same value updates the " +
					"record in place, which changes nothing in DNS.",
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 4000),
				},
			},
			"ttl": schema.Int64Attribute{
				Optional: true,
				Computed: true,
				Default:  int64default.StaticInt64(defaultDNSRecordTTL),
				Description: "Time to live in seconds that the record asks for. Defaults to `300`. Laravel Cloud " +
					"serves the records that share a name and type as one set, with the lowest TTL among them, so DNS " +
					"can serve a lower TTL than this.",
				Validators: []validator.Int64{
					int64validator.Between(0, 2147483647),
				},
			},
			"priority": schema.Int64Attribute{
				Optional:    true,
				Description: "Priority, 0 to 65535. Required for `MX` and `SRV` records, and not allowed for other types.",
				Validators:  port,
			},
			"weight": schema.Int64Attribute{
				Optional:    true,
				Description: "Weight of an `SRV` record, 0 to 65535. Required for `SRV` records, and not allowed for other types.",
				Validators:  port,
			},
			"port": schema.Int64Attribute{
				Optional:    true,
				Description: "Port of an `SRV` record, 0 to 65535. Required for `SRV` records, and not allowed for other types.",
				Validators:  port,
			},
			"tag": schema.StringAttribute{
				Optional: true,
				Description: "Tag of a `CAA` record: `issue`, `issuewild` or `iodef`. Required for `CAA` records, and " +
					"not allowed for other types.",
				Validators: []validator.String{
					stringvalidator.OneOf("issue", "issuewild", "iodef"),
				},
			},
			"flags": schema.Int64Attribute{
				Optional: true,
				Description: "Flags of a `CAA` record: `0`, or `128` for critical. Leaving it unset means `0`. Not " +
					"allowed for other types. Laravel Cloud's API writes only `0` or `128`, but a record imported " +
					"from a zone file may have other flags, up to `255`: write them here to keep such a record as it " +
					"is, and set `0` or `128` to change it.",
				Validators: []validator.Int64{
					int64validator.Between(0, 255),
				},
			},
			"fqdn": schema.StringAttribute{
				Computed:    true,
				Description: "The record's fully qualified name, lowercase and without a trailing dot.",
				PlanModifiers: []planmodifier.String{
					followsAttributes{"name", "domain_id"},
				},
			},
		},
	}
}

func (r *DNSRecordResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

// ValidateConfig checks the attributes that only some record types take, so
// a record the API would refuse fails the plan instead of the apply. A value
// not known yet is checked once it is: Terraform validates the configuration
// again before it applies it.
func (r *DNSRecordResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m DNSRecordResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() || !isSet(m.Type) {
		return
	}
	recordType := m.Type.ValueString()

	type optional interface {
		IsNull() bool
		IsUnknown() bool
	}
	// takes reports whether this record's type takes the attribute, and
	// refuses the attribute when it does not.
	takes := func(attr string, v optional, recordTypes ...string) bool {
		if slices.Contains(recordTypes, recordType) {
			return true
		}
		if isSet(v) {
			resp.Diagnostics.AddAttributeError(path.Root(attr), "Unexpected "+attr,
				fmt.Sprintf("%s is only for %s records, and this is a %s record.", attr, strings.Join(recordTypes, " and "), recordType))
		}
		return false
	}
	need := func(attr string, v optional) {
		if v.IsNull() {
			resp.Diagnostics.AddAttributeError(path.Root(attr), "Missing "+attr,
				fmt.Sprintf("A %s record needs %s.", recordType, attr))
		}
	}
	if takes("priority", m.Priority, "MX", "SRV") {
		need("priority", m.Priority)
	}
	if takes("weight", m.Weight, "SRV") {
		need("weight", m.Weight)
	}
	if takes("port", m.Port, "SRV") {
		need("port", m.Port)
	}
	if takes("tag", m.Tag, "CAA") {
		need("tag", m.Tag)
	}
	takes("flags", m.Flags, "CAA")

	if !isSet(m.Value) {
		return
	}
	value := strings.TrimSpace(m.Value.ValueString())
	switch recordType {
	case "A":
		if addr, err := netip.ParseAddr(value); err != nil || !addr.Is4() {
			resp.Diagnostics.AddAttributeError(path.Root("value"), "Invalid IPv4 address",
				fmt.Sprintf("The value of an A record must be an IPv4 address, such as 192.0.2.1, got %q.", value))
		}
	case "AAAA":
		if addr, err := netip.ParseAddr(value); err != nil || !addr.Is6() || addr.Zone() != "" {
			resp.Diagnostics.AddAttributeError(path.Root("value"), "Invalid IPv6 address",
				fmt.Sprintf("The value of an AAAA record must be an IPv6 address, such as 2001:db8::1, got %q.", value))
		}
	case "CAA":
		if strings.Contains(value, `"`) {
			resp.Diagnostics.AddAttributeError(path.Root("value"), "Invalid CAA value",
				"The value of a CAA record is written without quotes, such as letsencrypt.org; Laravel Cloud adds them.")
		}
	}
}

// ModifyPlan refuses a change that would write CAA flags the API can't. A
// record imported from a zone file can have any flags from 0 to 255, while
// the API writes only 0 or 128: such a record can be kept as it is, with its
// flags written in the configuration, but changing it needs 0 or 128, and
// leaving flags unset would set them to 0.
func (r *DNSRecordResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || !req.State.Raw.IsNull() && req.Plan.Raw.Equal(req.State.Raw) {
		return
	}
	var planned types.Int64
	var recordType types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("flags"), &planned)...)
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("type"), &recordType)...)
	if resp.Diagnostics.HasError() || recordType.ValueString() != "CAA" {
		return
	}
	if isSet(planned) {
		if f := planned.ValueInt64(); f != 0 && f != 128 {
			resp.Diagnostics.AddAttributeError(path.Root("flags"), "CAA flags the API can't write",
				fmt.Sprintf("Laravel Cloud's API writes CAA flags 0 or 128 only, so a record with flags %d can be "+
					"kept as it is but not created or changed. Set flags to 0 or 128 to change it.", f))
		}
		return
	}
	if req.State.Raw.IsNull() || !planned.IsNull() {
		return
	}
	var prior types.Int64
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("flags"), &prior)...)
	if f := prior.ValueInt64(); isSet(prior) && f != 0 && f != 128 {
		resp.Diagnostics.AddAttributeError(path.Root("flags"), "CAA flags the API can't write",
			fmt.Sprintf("This CAA record's flags are %d, and Laravel Cloud's API writes only 0 or 128, so this change "+
				"would set them to 0. Set flags to %d to keep the record as it is, or to 0 or 128 to change it.", f, f))
	}
}

func (r *DNSRecordResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan DNSRecordResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	rec, err := r.client.CreateDNSRecord(ctx, plan.DomainID.ValueString(), plan.request())
	if err != nil {
		resp.Diagnostics.AddError("Error creating DNS record", organizationDomainsError(err))
		return
	}
	// The API stored the record as it was sent, written its own way, so the
	// configuration's way of writing it is kept.
	plan.ID = types.StringValue(rec.ID)
	plan.FQDN = types.StringValue(rec.Attributes.Name)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *DNSRecordResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state DNSRecordResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	rec, err := r.client.GetDNSRecord(ctx, state.DomainID.ValueString(), state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			if gone, detail := r.recordGone(ctx, state, err); gone {
				resp.State.RemoveResource(ctx)
			} else {
				resp.Diagnostics.AddError("Error reading DNS record", detail)
			}
			return
		}
		resp.Diagnostics.AddError("Error reading DNS record", err.Error())
		return
	}

	// An imported record has no name yet: it is written relative to the
	// domain, which takes the domain's name.
	origin := ""
	if state.Name.IsNull() {
		domain, err := r.client.GetOrganizationDomain(ctx, state.DomainID.ValueString())
		if err != nil {
			resp.Diagnostics.AddError("Error reading the DNS record's domain", organizationDomainsError(err))
			return
		}
		origin = domain.Attributes.Name
	}

	setDNSRecordFromAPI(&state, rec, origin)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *DNSRecordResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state DNSRecordResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// The update replaces the whole record, so every field is sent.
	rec, err := r.client.UpdateDNSRecord(ctx, state.DomainID.ValueString(), state.ID.ValueString(), plan.request())
	if err != nil {
		resp.Diagnostics.AddError("Error updating DNS record", organizationDomainsError(err))
		return
	}
	plan.ID = state.ID
	plan.FQDN = types.StringValue(rec.Attributes.Name)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *DNSRecordResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state DNSRecordResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	err := r.client.DeleteDNSRecord(ctx, state.DomainID.ValueString(), state.ID.ValueString())
	if err == nil {
		return
	}
	if client.IsNotFound(err) {
		if gone, detail := r.recordGone(ctx, state, err); !gone {
			resp.Diagnostics.AddError("Error deleting DNS record", detail)
		}
		return
	}
	resp.Diagnostics.AddError("Error deleting DNS record", err.Error())
}

// recordGone reports whether a record the API answered 404 for is really
// gone: whether its domain's records, listed, leave it out. The 404 alone
// does not say so, since Laravel Cloud also answers 404 for every route of a
// domain the token can't reach, and dropping the record from the state then
// would forget a record that still exists. When it isn't gone, detail says
// why.
func (r *DNSRecordResource) recordGone(ctx context.Context, state DNSRecordResourceModel, notFound error) (gone bool, detail string) {
	records, err := r.client.ListDNSRecords(ctx, state.DomainID.ValueString())
	if err != nil {
		return false, fmt.Sprintf("Laravel Cloud answered 404 for DNS record %s, and the records of its domain %s "+
			"could not be listed to confirm it is gone, so it is kept in the state: %s\n\nIf the domain was "+
			"removed from the organization, remove the record from the state with terraform state rm.",
			state.ID.ValueString(), state.DomainID.ValueString(), organizationDomainsError(err))
	}
	for _, rec := range records {
		if rec.ID == state.ID.ValueString() {
			return false, notFound.Error()
		}
	}
	return true, ""
}

func (r *DNSRecordResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	domainID, id, ok := strings.Cut(req.ID, ":")
	if !ok || domainID == "" || id == "" || strings.Contains(id, ":") {
		resp.Diagnostics.AddError(
			"Invalid import ID",
			fmt.Sprintf("Expected import ID in the form \"domain_id:record_id\", such as \"orgdom-...:dnsrec-...\", got %q.", req.ID),
		)
		return
	}
	for _, part := range []string{domainID, id} {
		if err := client.CheckPathID(part); err != nil {
			resp.Diagnostics.AddError("Invalid import ID", err.Error())
			return
		}
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("domain_id"), domainID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
}

// request is the record as the API takes it.
func (m DNSRecordResourceModel) request() client.DNSRecordRequest {
	return client.DNSRecordRequest{
		Type:     m.Type.ValueString(),
		Name:     m.Name.ValueString(),
		Value:    m.Value.ValueString(),
		TTL:      m.TTL.ValueInt64Pointer(),
		Priority: m.Priority.ValueInt64Pointer(),
		Weight:   m.Weight.ValueInt64Pointer(),
		Port:     m.Port.ValueInt64Pointer(),
		Tag:      m.Tag.ValueStringPointer(),
		Flags:    m.Flags.ValueInt64Pointer(),
	}
}

// setDNSRecordFromAPI copies the record the API reports into the model. The
// model's name and value are kept while they still mean what the API reports,
// since the API stores both its own way. origin is the domain's name, needed
// only when the model has no name yet.
func setDNSRecordFromAPI(m *DNSRecordResourceModel, rec *client.DNSRecordData, origin string) {
	a := rec.Attributes
	m.Type = types.StringValue(a.Type)

	switch {
	case m.Name.IsNull() || m.Name.IsUnknown():
		m.Name = types.StringValue(relativeDNSName(a.Name, origin))
	case m.FQDN.ValueString() != a.Name:
		// Renamed outside Terraform.
		m.Name = types.StringValue(a.Name)
	}
	m.FQDN = types.StringValue(a.Name)

	ttl := int64(defaultDNSRecordTTL)
	if a.TTL != nil {
		ttl = *a.TTL
	}
	m.TTL = types.Int64Value(ttl)
	m.Priority = types.Int64PointerValue(a.Priority)

	value := a.Value
	weight, port, tag, flags := types.Int64Null(), types.Int64Null(), types.StringNull(), types.Int64Null()
	switch a.Type {
	case "SRV":
		if w, p, target, ok := parseSRVValue(a.Value); ok {
			weight, port, value = types.Int64Value(w), types.Int64Value(p), target
		}
	case "CAA":
		if f, t, v, ok := parseCAAValue(a.Value); ok {
			tag, value = types.StringValue(t), v
			// Unset flags mean 0.
			if !m.Flags.IsNull() || f != 0 {
				flags = types.Int64Value(f)
			}
		}
	}
	m.Weight, m.Port, m.Tag, m.Flags = weight, port, tag, flags

	if !isSet(m.Value) || normalizeDNSValue(a.Type, m.Value.ValueString()) != value {
		m.Value = types.StringValue(value)
	}
}

// normalizeDNSValue writes a value the way the API stores it: trimmed, with
// hostnames lowercased and without a trailing dot, and IPv6 addresses
// lowercased. For SRV and CAA records it is the value without the fields set
// on their own.
func normalizeDNSValue(recordType, v string) string {
	v = strings.TrimSpace(v)
	switch recordType {
	case "CNAME", "MX", "SRV":
		return strings.TrimRight(strings.ToLower(v), ".")
	case "AAAA":
		return strings.ToLower(v)
	}
	return v
}

// relativeDNSName writes a fully qualified name relative to its domain: "@"
// for the domain itself. A name whose relative form would itself end in the
// domain stays fully qualified, since the API would read the relative form as
// fully qualified: in example.com, mail.example.com.example.com would
// otherwise become mail.example.com, another record. Without the domain's
// name it is left as it is.
func relativeDNSName(fqdn, origin string) string {
	if origin == "" {
		return fqdn
	}
	if fqdn == origin {
		return "@"
	}
	rel, ok := strings.CutSuffix(fqdn, "."+origin)
	if !ok || rel == origin || strings.HasSuffix(rel, "."+origin) {
		return fqdn
	}
	return rel
}

// parseSRVValue splits an SRV value as the API reports it, "weight port
// target".
func parseSRVValue(v string) (weight, port int64, target string, ok bool) {
	parts := strings.Fields(v)
	if len(parts) != 3 {
		return 0, 0, "", false
	}
	w, err1 := strconv.ParseInt(parts[0], 10, 64)
	p, err2 := strconv.ParseInt(parts[1], 10, 64)
	if err1 != nil || err2 != nil {
		return 0, 0, "", false
	}
	return w, p, parts[2], true
}

var caaValueRe = regexp.MustCompile(`^(\d+)\s+(\S+)\s+"([^"]*)"$`)

// parseCAAValue splits a CAA value as the API reports it, `flags tag
// "value"`.
func parseCAAValue(v string) (flags int64, tag, value string, ok bool) {
	m := caaValueRe.FindStringSubmatch(v)
	if m == nil {
		return 0, "", "", false
	}
	f, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return 0, "", "", false
	}
	return f, strings.ToLower(m[2]), m[3], true
}

// pathIDValidator checks that an ID can be sent as one segment of a request
// path, so it can't change which route a request reaches.
type pathIDValidator struct{}

func (pathIDValidator) Description(context.Context) string {
	return "must be an ID, without /, \\, ?, #, % or spaces"
}

func (v pathIDValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (pathIDValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if !isSet(req.ConfigValue) {
		return
	}
	if err := client.CheckPathID(req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid ID", err.Error())
	}
}
