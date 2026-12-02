package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

var _ datasource.DataSource = &DatabaseClustersDataSource{}

type DatabaseClustersDataSource struct {
	client *client.Client
}

type DatabaseClustersDataSourceModel struct {
	ID       types.String               `tfsdk:"id"`
	Name     types.String               `tfsdk:"name"`
	Type     types.String               `tfsdk:"type"`
	Region   types.String               `tfsdk:"region"`
	Status   types.String               `tfsdk:"status"`
	Clusters []DatabaseClusterItemModel `tfsdk:"clusters"`
}

type DatabaseClusterItemModel struct {
	ID        types.String `tfsdk:"id"`
	Name      types.String `tfsdk:"name"`
	Type      types.String `tfsdk:"type"`
	Version   types.String `tfsdk:"version"`
	Status    types.String `tfsdk:"status"`
	Region    types.String `tfsdk:"region"`
	ClusterID types.String `tfsdk:"cluster_id"`
	Hostname  types.String `tfsdk:"hostname"`
	Port      types.Int64  `tfsdk:"port"`
	CreatedAt types.String `tfsdk:"created_at"`
}

func NewDatabaseClustersDataSource() datasource.DataSource {
	return &DatabaseClustersDataSource{}
}

func (d *DatabaseClustersDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cloud_database_clusters"
}

func (d *DatabaseClustersDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists the organization's database clusters, optionally filtered by name, type, region and status. " +
			"Use it to reference a cluster that is not managed in this configuration, such as one created in the " +
			"dashboard or by another Terraform workspace.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Placeholder identifier.",
			},
			"name": schema.StringAttribute{
				Optional:    true,
				Description: "Only list clusters whose name contains this value. The API matches it as a substring.",
			},
			"type": schema.StringAttribute{
				Optional: true,
				Description: "Only list clusters whose type contains this value, such as `laravel_mysql` or " +
					"`neon_serverless_postgres`. The API matches it as a substring.",
			},
			"region": schema.StringAttribute{
				Optional:    true,
				Description: "Only list clusters whose region contains this value, such as `us-east-2`. The API matches it as a substring.",
			},
			"status": schema.StringAttribute{
				Optional:    true,
				Description: "Only list clusters whose status contains this value, such as `available`. The API matches it as a substring.",
			},
			"clusters": schema.ListNestedAttribute{
				Computed:    true,
				Description: "Matching database clusters.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id": schema.StringAttribute{
							Computed:    true,
							Description: "Database cluster ID.",
						},
						"name": schema.StringAttribute{
							Computed:    true,
							Description: "Cluster name. Names are unique within an organization.",
						},
						"type": schema.StringAttribute{
							Computed:    true,
							Description: "Database type (such as laravel_mysql, aws_rds_mysql, aws_rds_postgres, neon_serverless_postgres).",
						},
						"version": schema.StringAttribute{
							Computed:    true,
							Description: "Database engine version, such as `8.4`.",
						},
						"status": schema.StringAttribute{
							Computed:    true,
							Description: "Cluster status, such as `available`.",
						},
						"region": schema.StringAttribute{
							Computed:    true,
							Description: "Cloud region (such as us-east-2).",
						},
						"cluster_id": schema.StringAttribute{
							Computed:    true,
							Description: "ID of the dedicated cluster the database runs on. Null on shared infrastructure.",
						},
						"hostname": schema.StringAttribute{
							Computed:    true,
							Description: "Hostname to connect to.",
						},
						"port": schema.Int64Attribute{
							Computed:    true,
							Description: "Port to connect to.",
						},
						"created_at": schema.StringAttribute{
							Computed:    true,
							Description: "When the cluster was created.",
						},
					},
				},
			},
		},
	}
}

func (d *DatabaseClustersDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *DatabaseClustersDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var state DatabaseClustersDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	clusters, err := d.client.ListDatabaseClusters(ctx, map[string]string{
		"name":   state.Name.ValueString(),
		"type":   state.Type.ValueString(),
		"region": state.Region.ValueString(),
		"status": state.Status.ValueString(),
	})
	if err != nil {
		resp.Diagnostics.AddError("Unable to read database clusters", err.Error())
		return
	}

	state.ID = types.StringValue("database_clusters")
	// An empty result must be an empty list, not a null one: a nil
	// slice decodes to null and makes length()/for_each error.
	state.Clusters = []DatabaseClusterItemModel{}
	for _, c := range clusters {
		item := DatabaseClusterItemModel{
			ID:        types.StringValue(c.ID),
			Name:      types.StringValue(c.Attributes.Name),
			Type:      types.StringValue(c.Attributes.DBType),
			Version:   types.StringPointerValue(c.Attributes.Version),
			Status:    types.StringValue(c.Attributes.Status),
			Region:    types.StringValue(c.Attributes.Region),
			ClusterID: types.StringPointerValue(c.Attributes.ClusterID),
			Hostname:  types.StringNull(),
			Port:      types.Int64Null(),
			CreatedAt: types.StringPointerValue(c.Attributes.CreatedAt),
		}
		if conn := c.Attributes.Connection; conn != nil {
			item.Hostname = types.StringValue(conn.Hostname)
			item.Port = types.Int64Value(int64(conn.Port))
		}
		state.Clusters = append(state.Clusters, item)
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
