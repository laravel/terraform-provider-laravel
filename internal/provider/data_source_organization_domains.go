package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

var _ datasource.DataSource = &OrganizationDomainsDataSource{}

type OrganizationDomainsDataSource struct {
	client *client.Client
}

type OrganizationDomainsDataSourceModel struct {
	ID      types.String                  `tfsdk:"id"`
	Name    types.String                  `tfsdk:"name"`
	Domains []OrganizationDomainItemModel `tfsdk:"domains"`
}

type OrganizationDomainItemModel struct {
	ID                    types.String                         `tfsdk:"id"`
	Name                  types.String                         `tfsdk:"name"`
	Source                types.String                         `tfsdk:"source"`
	NameserversVerifiedAt types.String                         `tfsdk:"nameservers_verified_at"`
	Registration          *OrganizationDomainRegistrationModel `tfsdk:"registration"`
	CreatedAt             types.String                         `tfsdk:"created_at"`
}

type OrganizationDomainRegistrationModel struct {
	Status           types.String `tfsdk:"status"`
	AutorenewEnabled types.Bool   `tfsdk:"autorenew_enabled"`
	ExpiresAt        types.String `tfsdk:"expires_at"`
}

func NewOrganizationDomainsDataSource() datasource.DataSource {
	return &OrganizationDomainsDataSource{}
}

func (d *OrganizationDomainsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cloud_organization_domains"
}

func (d *OrganizationDomainsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists the domains whose DNS Laravel Cloud hosts for the organization: domains bought through " +
			"Laravel Cloud, and domains registered elsewhere that were added to it. Use it to find the `domain_id` " +
			"of a `laravel_cloud_dns_record`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Placeholder identifier.",
			},
			"name": schema.StringAttribute{
				Optional:    true,
				Description: "Only list domains whose name contains this value. The API matches it as a substring.",
			},
			"domains": schema.ListNestedAttribute{
				Computed:    true,
				Description: "Matching domains, sorted by name. Only domains themselves are listed, not their subdomains.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id": schema.StringAttribute{
							Computed:    true,
							Description: "Domain ID.",
						},
						"name": schema.StringAttribute{
							Computed:    true,
							Description: "Domain name, such as `example.com`.",
						},
						"source": schema.StringAttribute{
							Computed: true,
							Description: "`registered` for a domain bought through Laravel Cloud, or `external` for one " +
								"registered elsewhere.",
						},
						"nameservers_verified_at": schema.StringAttribute{
							Computed: true,
							Description: "When Laravel Cloud confirmed that a domain registered elsewhere points at its " +
								"nameservers. Null until then, and always null for a domain bought through Laravel Cloud, " +
								"whose nameservers Laravel Cloud sets itself.",
						},
						"registration": schema.SingleNestedAttribute{
							Computed:    true,
							Description: "The registration of a domain bought through Laravel Cloud. Null for an external domain.",
							Attributes: map[string]schema.Attribute{
								"status": schema.StringAttribute{
									Computed:    true,
									Description: "Registration status, such as `registered`.",
								},
								"autorenew_enabled": schema.BoolAttribute{
									Computed:    true,
									Description: "Whether the registration renews automatically.",
								},
								"expires_at": schema.StringAttribute{
									Computed:    true,
									Description: "When the registration expires.",
								},
							},
						},
						"created_at": schema.StringAttribute{
							Computed:    true,
							Description: "When the domain was added to the organization.",
						},
					},
				},
			},
		},
	}
}

func (d *OrganizationDomainsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected data source configure type",
			fmt.Sprintf("Expected *client.Client, got: %T.", req.ProviderData),
		)
		return
	}
	d.client = c
}

func (d *OrganizationDomainsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var state OrganizationDomainsDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	domains, err := d.client.ListOrganizationDomains(ctx, map[string]string{"name": state.Name.ValueString()})
	if err != nil {
		resp.Diagnostics.AddError("Unable to read organization domains", organizationDomainsError(err))
		return
	}

	state.ID = types.StringValue("organization_domains")
	// An empty result must be an empty list, not a null one: a nil
	// slice decodes to null and makes length()/for_each error.
	state.Domains = []OrganizationDomainItemModel{}
	for _, dom := range domains {
		item := OrganizationDomainItemModel{
			ID:                    types.StringValue(dom.ID),
			Name:                  types.StringValue(dom.Attributes.Name),
			Source:                types.StringValue(dom.Attributes.Source),
			NameserversVerifiedAt: types.StringPointerValue(dom.Attributes.NameserversVerifiedAt),
			CreatedAt:             types.StringPointerValue(dom.Attributes.CreatedAt),
		}
		if reg := dom.Attributes.Registration; reg != nil {
			item.Registration = &OrganizationDomainRegistrationModel{
				Status:           types.StringValue(reg.Status),
				AutorenewEnabled: types.BoolValue(reg.AutorenewEnabled),
				ExpiresAt:        types.StringPointerValue(reg.ExpiresAt),
			}
		}
		state.Domains = append(state.Domains, item)
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// organizationDomainsError explains a 404 from the domain routes, which
// Laravel Cloud also answers for every one of them when the organization
// cannot manage its domains through the API.
func organizationDomainsError(err error) string {
	if client.IsNotFound(err) {
		return err.Error() + "\n\nLaravel Cloud answered 404 Not Found. Check that the domain belongs to the " +
			"organization the API token is for; Laravel Cloud answers the same when domain management through " +
			"the API is not available to the organization."
	}
	return err.Error()
}
