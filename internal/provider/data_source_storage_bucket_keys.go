package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

var _ datasource.DataSource = &StorageBucketKeysDataSource{}

type StorageBucketKeysDataSource struct {
	client *client.Client
}

type StorageBucketKeysDataSourceModel struct {
	ID       types.String                `tfsdk:"id"`
	BucketID types.String                `tfsdk:"bucket_id"`
	Name     types.String                `tfsdk:"name"`
	Keys     []StorageBucketKeyItemModel `tfsdk:"keys"`
}

type StorageBucketKeyItemModel struct {
	ID         types.String `tfsdk:"id"`
	Name       types.String `tfsdk:"name"`
	Permission types.String `tfsdk:"permission"`
	CreatedAt  types.String `tfsdk:"created_at"`
}

func NewStorageBucketKeysDataSource() datasource.DataSource {
	return &StorageBucketKeysDataSource{}
}

func (d *StorageBucketKeysDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cloud_storage_bucket_keys"
}

func (d *StorageBucketKeysDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists the access keys of an object storage bucket, optionally filtered by name. " +
			"Use it to attach a bucket to an environment through a key that is not managed in this configuration, " +
			"such as one created in the dashboard or by another Terraform workspace. The access key ID and secret " +
			"are not included.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Identifier for this data source: the bucket ID.",
			},
			"bucket_id": schema.StringAttribute{
				Required: true,
				Description: "ID of the bucket whose keys to list. The laravel_cloud_storage_buckets data source finds " +
					"a bucket that is not managed in this configuration.",
			},
			"name": schema.StringAttribute{
				Optional:    true,
				Description: "Only list keys whose name contains this value.",
			},
			"keys": schema.ListNestedAttribute{
				Computed:    true,
				Description: "Matching keys, oldest first.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id": schema.StringAttribute{
							Computed:    true,
							Description: "Key ID, which is what `key_id` in `filesystem_keys` of laravel_cloud_environment takes.",
						},
						"name": schema.StringAttribute{
							Computed:    true,
							Description: "Key name. Several keys of a bucket can have the same name.",
						},
						"permission": schema.StringAttribute{
							Computed:    true,
							Description: "Key permission: read_write or read_only.",
						},
						"created_at": schema.StringAttribute{
							Computed:    true,
							Description: "When the key was created.",
						},
					},
				},
			},
		},
	}
}

func (d *StorageBucketKeysDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *StorageBucketKeysDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var state StorageBucketKeysDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	keys, err := d.client.ListStorageBucketKeys(ctx, state.BucketID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Unable to read storage bucket keys", err.Error())
		return
	}
	sortByCreation(keys, func(k client.StorageBucketKeyData) (*string, string, string) {
		return k.Attributes.CreatedAt, k.ID, k.Attributes.Name
	})

	state.ID = state.BucketID
	// An empty result must be an empty list, not a null one: a nil
	// slice decodes to null and makes length()/for_each error.
	state.Keys = []StorageBucketKeyItemModel{}
	for _, k := range keys {
		// The API has no name filter for keys.
		if !nameContains(k.Attributes.Name, state.Name.ValueString()) {
			continue
		}
		state.Keys = append(state.Keys, StorageBucketKeyItemModel{
			ID:         types.StringValue(k.ID),
			Name:       types.StringValue(k.Attributes.Name),
			Permission: types.StringValue(k.Attributes.Permission),
			CreatedAt:  types.StringPointerValue(k.Attributes.CreatedAt),
		})
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
