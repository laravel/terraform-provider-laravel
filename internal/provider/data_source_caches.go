package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

var _ datasource.DataSource = &CachesDataSource{}

type CachesDataSource struct {
	client *client.Client
}

type CachesDataSourceModel struct {
	ID     types.String     `tfsdk:"id"`
	Name   types.String     `tfsdk:"name"`
	Type   types.String     `tfsdk:"type"`
	Region types.String     `tfsdk:"region"`
	Status types.String     `tfsdk:"status"`
	Caches []CacheItemModel `tfsdk:"caches"`
}

type CacheItemModel struct {
	ID        types.String `tfsdk:"id"`
	Name      types.String `tfsdk:"name"`
	Type      types.String `tfsdk:"type"`
	Size      types.String `tfsdk:"size"`
	Status    types.String `tfsdk:"status"`
	Region    types.String `tfsdk:"region"`
	ClusterID types.String `tfsdk:"cluster_id"`
	IsPublic  types.Bool   `tfsdk:"is_public"`
	Hostname  types.String `tfsdk:"hostname"`
	Port      types.Int64  `tfsdk:"port"`
	CreatedAt types.String `tfsdk:"created_at"`
}

func NewCachesDataSource() datasource.DataSource {
	return &CachesDataSource{}
}

func (d *CachesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cloud_caches"
}

func (d *CachesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists the organization's caches, optionally filtered by name, type, region and status. " +
			"Use it to reference a cache that is not managed in this configuration, such as one created in the " +
			"dashboard or by another Terraform workspace. The username and password are not included.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Placeholder identifier.",
			},
			"name": schema.StringAttribute{
				Optional:    true,
				Description: "Only list caches whose name contains this value.",
			},
			"type": schema.StringAttribute{
				Optional: true,
				Description: "Only list caches whose type contains this value, such as `laravel_valkey` or " +
					"`aws_elasticache_redis`. The API matches it as a substring.",
			},
			"region": schema.StringAttribute{
				Optional:    true,
				Description: "Only list caches whose region contains this value, such as `us-east-2`. The API matches it as a substring.",
			},
			"status": schema.StringAttribute{
				Optional:    true,
				Description: "Only list caches whose status contains this value, such as `available`. The API matches it as a substring.",
			},
			"caches": schema.ListNestedAttribute{
				Computed:    true,
				Description: "Matching caches, oldest first.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id": schema.StringAttribute{
							Computed:    true,
							Description: "Cache ID.",
						},
						"name": schema.StringAttribute{
							Computed:    true,
							Description: "Cache name. Names are unique within an organization.",
						},
						"type": schema.StringAttribute{
							Computed:    true,
							Description: "Cache type (such as laravel_valkey, aws_elasticache_valkey, aws_elasticache_redis).",
						},
						"size": schema.StringAttribute{
							Computed:    true,
							Description: "Cache size, such as `valkey-pro.250mb`.",
						},
						"status": schema.StringAttribute{
							Computed:    true,
							Description: "Cache status, such as `available`.",
						},
						"region": schema.StringAttribute{
							Computed:    true,
							Description: "Cloud region (such as us-east-2).",
						},
						"cluster_id": schema.StringAttribute{
							Computed:    true,
							Description: "ID of the dedicated cluster the cache runs on. Null on shared infrastructure.",
						},
						"is_public": schema.BoolAttribute{
							Computed:    true,
							Description: "Whether the cache is publicly accessible.",
						},
						"hostname": schema.StringAttribute{
							Computed:    true,
							Description: "Hostname to connect to. Null when the API reports none.",
						},
						"port": schema.Int64Attribute{
							Computed:    true,
							Description: "Port to connect to. Null when the API reports none.",
						},
						"created_at": schema.StringAttribute{
							Computed:    true,
							Description: "When the cache was created.",
						},
					},
				},
			},
		},
	}
}

func (d *CachesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *CachesDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var state CachesDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	caches, err := d.client.ListCaches(ctx, map[string]string{
		"type":   state.Type.ValueString(),
		"region": state.Region.ValueString(),
		"status": state.Status.ValueString(),
	})
	if err != nil {
		resp.Diagnostics.AddError("Unable to read caches", err.Error())
		return
	}
	sortByCreation(caches, func(c client.CacheData) (*string, string, string) {
		return c.Attributes.CreatedAt, c.ID, c.Attributes.Name
	})

	state.ID = types.StringValue("caches")
	// An empty result must be an empty list, not a null one: a nil
	// slice decodes to null and makes length()/for_each error.
	state.Caches = []CacheItemModel{}
	for _, c := range caches {
		// The API has no name filter for caches.
		if !nameContains(c.Attributes.Name, state.Name.ValueString()) {
			continue
		}
		item := CacheItemModel{
			ID:        types.StringValue(c.ID),
			Name:      types.StringValue(c.Attributes.Name),
			Type:      types.StringValue(c.Attributes.CacheType),
			Size:      types.StringValue(c.Attributes.Size),
			Status:    types.StringValue(c.Attributes.Status),
			Region:    types.StringValue(c.Attributes.Region),
			ClusterID: types.StringPointerValue(c.Attributes.ClusterID),
			IsPublic:  types.BoolValue(c.Attributes.IsPublic),
			Hostname:  types.StringNull(),
			Port:      types.Int64Null(),
			CreatedAt: types.StringPointerValue(c.Attributes.CreatedAt),
		}
		if conn := c.Attributes.Connection; conn != nil {
			item.Hostname = types.StringPointerValue(conn.Hostname)
			item.Port = types.Int64PointerValue(conn.Port)
		}
		state.Caches = append(state.Caches, item)
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
