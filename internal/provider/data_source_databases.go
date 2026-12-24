package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

var _ datasource.DataSource = &DatabasesDataSource{}

type DatabasesDataSource struct {
	client *client.Client
}

type DatabasesDataSourceModel struct {
	ID        types.String        `tfsdk:"id"`
	ClusterID types.String        `tfsdk:"cluster_id"`
	Name      types.String        `tfsdk:"name"`
	Databases []DatabaseItemModel `tfsdk:"databases"`
}

type DatabaseItemModel struct {
	ID        types.String `tfsdk:"id"`
	Name      types.String `tfsdk:"name"`
	Status    types.String `tfsdk:"status"`
	CreatedAt types.String `tfsdk:"created_at"`
}

func NewDatabasesDataSource() datasource.DataSource {
	return &DatabasesDataSource{}
}

func (d *DatabasesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cloud_databases"
}

func (d *DatabasesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists the databases of a database cluster, optionally filtered by name. " +
			"Use it to reference a database that is not managed in this configuration, such as one created in " +
			"the dashboard or by another Terraform workspace.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Identifier for this data source: the database cluster ID.",
			},
			"cluster_id": schema.StringAttribute{
				Required: true,
				Description: "ID of the database cluster whose databases to list. The laravel_cloud_database_clusters " +
					"data source finds a cluster that is not managed in this configuration.",
			},
			"name": schema.StringAttribute{
				Optional:    true,
				Description: "Only list databases whose name contains this value.",
			},
			"databases": schema.ListNestedAttribute{
				Computed:    true,
				Description: "Matching databases, oldest first.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id": schema.StringAttribute{
							Computed:    true,
							Description: "Database ID, which is what `database_id` of laravel_cloud_environment takes.",
						},
						"name": schema.StringAttribute{
							Computed:    true,
							Description: "Database name. Names are unique within a cluster.",
						},
						"status": schema.StringAttribute{
							Computed:    true,
							Description: "Database status, such as `available`.",
						},
						"created_at": schema.StringAttribute{
							Computed:    true,
							Description: "When the database was created.",
						},
					},
				},
			},
		},
	}
}

func (d *DatabasesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *DatabasesDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var state DatabasesDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	databases, err := d.client.ListDatabases(ctx, state.ClusterID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Unable to read databases", err.Error())
		return
	}
	sortByCreation(databases, func(db client.DatabaseData) (*string, string, string) {
		return db.Attributes.CreatedAt, db.ID, db.Attributes.Name
	})

	state.ID = state.ClusterID
	// An empty result must be an empty list, not a null one: a nil
	// slice decodes to null and makes length()/for_each error.
	state.Databases = []DatabaseItemModel{}
	for _, db := range databases {
		// The API has no name filter for databases.
		if !nameContains(db.Attributes.Name, state.Name.ValueString()) {
			continue
		}
		state.Databases = append(state.Databases, DatabaseItemModel{
			ID:        types.StringValue(db.ID),
			Name:      types.StringValue(db.Attributes.Name),
			Status:    types.StringValue(db.Attributes.Status),
			CreatedAt: types.StringPointerValue(db.Attributes.CreatedAt),
		})
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
