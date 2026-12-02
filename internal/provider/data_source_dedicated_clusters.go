package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

var _ datasource.DataSource = &DedicatedClustersDataSource{}

type DedicatedClustersDataSource struct {
	client *client.Client
}

type DedicatedClustersDataSourceModel struct {
	ID       types.String                `tfsdk:"id"`
	Region   types.String                `tfsdk:"region"`
	Type     types.String                `tfsdk:"type"`
	Status   types.String                `tfsdk:"status"`
	Clusters []DedicatedClusterItemModel `tfsdk:"clusters"`
}

type DedicatedClusterItemModel struct {
	ID          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	Region      types.String `tfsdk:"region"`
	ClusterType types.String `tfsdk:"type"`
	TenancyType types.String `tfsdk:"tenancy_type"`
	Status      types.String `tfsdk:"status"`
	CreatedAt   types.String `tfsdk:"created_at"`
}

func NewDedicatedClustersDataSource() datasource.DataSource {
	return &DedicatedClustersDataSource{}
}

func (d *DedicatedClustersDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cloud_dedicated_clusters"
}

func (d *DedicatedClustersDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists dedicated clusters available to your organization, optionally filtered by region, type and status.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Placeholder identifier.",
			},
			"region": schema.StringAttribute{
				Optional:    true,
				Description: "Only list clusters whose region contains this value, such as `us-east-2`. The API matches it as a substring.",
			},
			"type": schema.StringAttribute{
				Optional: true,
				Description: "Only list clusters whose type contains this value, such as `applications`, `rds-databases` or " +
					"`elasticache-clusters`. The API matches it as a substring.",
			},
			"status": schema.StringAttribute{
				Optional:    true,
				Description: "Only list clusters whose status contains this value, such as `active`. The API matches it as a substring.",
			},
			"clusters": schema.ListNestedAttribute{
				Computed:    true,
				Description: "Available dedicated clusters, oldest first.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id": schema.StringAttribute{
							Computed:    true,
							Description: "Cluster ID.",
						},
						"name": schema.StringAttribute{
							Computed:    true,
							Description: "Cluster name.",
						},
						"region": schema.StringAttribute{
							Computed:    true,
							Description: "Cluster region.",
						},
						"type": schema.StringAttribute{
							Computed:    true,
							Description: "Cluster type.",
						},
						"tenancy_type": schema.StringAttribute{
							Computed:    true,
							Description: "Tenancy type (shared, dedicated).",
						},
						"status": schema.StringAttribute{
							Computed:    true,
							Description: "Cluster status.",
						},
						"created_at": schema.StringAttribute{
							Computed:    true,
							Description: "Creation timestamp.",
						},
					},
				},
			},
		},
	}
}

func (d *DedicatedClustersDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected data source configure type", fmt.Sprintf("Expected *client.Client, got: %T", req.ProviderData))
		return
	}
	d.client = c
}

func (d *DedicatedClustersDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var state DedicatedClustersDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	clusters, err := d.client.ListDedicatedClusters(ctx, map[string]string{
		"region": state.Region.ValueString(),
		"type":   state.Type.ValueString(),
		"status": state.Status.ValueString(),
	})
	if err != nil {
		resp.Diagnostics.AddError("Unable to read dedicated clusters", err.Error())
		return
	}
	sortByCreation(clusters, func(c client.DedicatedClusterData) (*string, string, string) {
		return c.Attributes.CreatedAt, c.ID, c.Attributes.Name
	})

	state.ID = types.StringValue("dedicated_clusters")
	// An empty result must be an empty list, not a null one: a nil
	// slice decodes to null and makes length()/for_each error.
	state.Clusters = []DedicatedClusterItemModel{}

	for _, c := range clusters {
		state.Clusters = append(state.Clusters, DedicatedClusterItemModel{
			ID:          types.StringValue(c.ID),
			Name:        types.StringValue(c.Attributes.Name),
			Region:      types.StringValue(c.Attributes.Region),
			ClusterType: types.StringValue(c.Attributes.ClusterType),
			TenancyType: types.StringValue(c.Attributes.TenancyType),
			Status:      types.StringValue(c.Attributes.Status),
			CreatedAt:   types.StringPointerValue(c.Attributes.CreatedAt),
		})
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
