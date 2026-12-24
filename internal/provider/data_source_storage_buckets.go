package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

var _ datasource.DataSource = &StorageBucketsDataSource{}

type StorageBucketsDataSource struct {
	client *client.Client
}

type StorageBucketsDataSourceModel struct {
	ID         types.String             `tfsdk:"id"`
	Name       types.String             `tfsdk:"name"`
	Type       types.String             `tfsdk:"type"`
	Status     types.String             `tfsdk:"status"`
	Visibility types.String             `tfsdk:"visibility"`
	Buckets    []StorageBucketItemModel `tfsdk:"buckets"`
}

type StorageBucketItemModel struct {
	ID           types.String `tfsdk:"id"`
	Name         types.String `tfsdk:"name"`
	Type         types.String `tfsdk:"type"`
	Status       types.String `tfsdk:"status"`
	Visibility   types.String `tfsdk:"visibility"`
	Jurisdiction types.String `tfsdk:"jurisdiction"`
	LocationHint types.String `tfsdk:"location_hint"`
	Endpoint     types.String `tfsdk:"endpoint"`
	URL          types.String `tfsdk:"url"`
	CreatedAt    types.String `tfsdk:"created_at"`
}

func NewStorageBucketsDataSource() datasource.DataSource {
	return &StorageBucketsDataSource{}
}

func (d *StorageBucketsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cloud_storage_buckets"
}

func (d *StorageBucketsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists the organization's object storage buckets, optionally filtered by name, type, status and " +
			"visibility. Use it to reference a bucket that is not managed in this configuration, such as one created " +
			"in the dashboard or by another Terraform workspace.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Placeholder identifier.",
			},
			"name": schema.StringAttribute{
				Optional:    true,
				Description: "Only list buckets whose name contains this value.",
			},
			"type": schema.StringAttribute{
				Optional:    true,
				Description: "Only list buckets whose type contains this value, such as `cloudflare_r2`. The API matches it as a substring.",
			},
			"status": schema.StringAttribute{
				Optional:    true,
				Description: "Only list buckets whose status contains this value, such as `available`. The API matches it as a substring.",
			},
			"visibility": schema.StringAttribute{
				Optional:    true,
				Description: "Only list buckets whose visibility contains this value, `private` or `public`. The API matches it as a substring.",
			},
			"buckets": schema.ListNestedAttribute{
				Computed:    true,
				Description: "Matching buckets, oldest first.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id": schema.StringAttribute{
							Computed:    true,
							Description: "Bucket ID.",
						},
						"name": schema.StringAttribute{
							Computed:    true,
							Description: "Bucket name. Names are unique within an organization.",
						},
						"type": schema.StringAttribute{
							Computed:    true,
							Description: "Bucket type (such as cloudflare_r2).",
						},
						"status": schema.StringAttribute{
							Computed:    true,
							Description: "Bucket status, such as `available`.",
						},
						"visibility": schema.StringAttribute{
							Computed:    true,
							Description: "Bucket visibility: private or public.",
						},
						"jurisdiction": schema.StringAttribute{
							Computed:    true,
							Description: "Bucket jurisdiction: default, eu or us.",
						},
						"location_hint": schema.StringAttribute{
							Computed:    true,
							Description: "Where the bucket was asked to be placed, such as automatic or weur (western Europe).",
						},
						"endpoint": schema.StringAttribute{
							Computed:    true,
							Description: "Bucket S3 endpoint URL. Null when the API reports none.",
						},
						"url": schema.StringAttribute{
							Computed:    true,
							Description: "Bucket public URL. Null when the API reports none.",
						},
						"created_at": schema.StringAttribute{
							Computed:    true,
							Description: "When the bucket was created.",
						},
					},
				},
			},
		},
	}
}

func (d *StorageBucketsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *StorageBucketsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var state StorageBucketsDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	buckets, err := d.client.ListStorageBuckets(ctx, map[string]string{
		"type":       state.Type.ValueString(),
		"status":     state.Status.ValueString(),
		"visibility": state.Visibility.ValueString(),
	})
	if err != nil {
		resp.Diagnostics.AddError("Unable to read storage buckets", err.Error())
		return
	}
	sortByCreation(buckets, func(b client.StorageBucketData) (*string, string, string) {
		return b.Attributes.CreatedAt, b.ID, b.Attributes.Name
	})

	state.ID = types.StringValue("storage_buckets")
	// An empty result must be an empty list, not a null one: a nil
	// slice decodes to null and makes length()/for_each error.
	state.Buckets = []StorageBucketItemModel{}
	for _, b := range buckets {
		// The API has no name filter for buckets.
		if !nameContains(b.Attributes.Name, state.Name.ValueString()) {
			continue
		}
		state.Buckets = append(state.Buckets, StorageBucketItemModel{
			ID:           types.StringValue(b.ID),
			Name:         types.StringValue(b.Attributes.Name),
			Type:         types.StringValue(b.Attributes.BucketType),
			Status:       types.StringValue(b.Attributes.Status),
			Visibility:   types.StringValue(b.Attributes.Visibility),
			Jurisdiction: types.StringValue(b.Attributes.Jurisdiction),
			LocationHint: types.StringPointerValue(b.Attributes.LocationHint),
			Endpoint:     types.StringPointerValue(b.Attributes.Endpoint),
			URL:          types.StringPointerValue(b.Attributes.URL),
			CreatedAt:    types.StringPointerValue(b.Attributes.CreatedAt),
		})
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
