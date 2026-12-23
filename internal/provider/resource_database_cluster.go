package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

var (
	_ resource.Resource                 = &DatabaseClusterResource{}
	_ resource.ResourceWithUpgradeState = &DatabaseClusterResource{}
	_ resource.ResourceWithImportState  = &DatabaseClusterResource{}
)

type DatabaseClusterResource struct {
	client *client.Client
}

type DatabaseClusterResourceModel struct {
	ID           types.String `tfsdk:"id"`
	Name         types.String `tfsdk:"name"`
	Type         types.String `tfsdk:"type"`
	Region       types.String `tfsdk:"region"`
	Status       types.String `tfsdk:"status"`
	ClusterID    types.String `tfsdk:"cluster_id"`
	Version      types.String `tfsdk:"version"`
	Config       types.String `tfsdk:"config"`
	Connection   types.Object `tfsdk:"connection_details"`
	CreatedAt    types.String `tfsdk:"created_at"`
	ForceDestroy types.Bool   `tfsdk:"force_destroy"`
	// CreateDefaultDatabase is create-only and never reported back.
	CreateDefaultDatabase types.Bool `tfsdk:"create_default_database"`
}

// databaseConnectionAttrTypes describes the connection_details object shared by
// the database cluster and database restore resources. It is modeled as a
// types.Object (not a Go pointer-struct) so the framework can represent the
// value as unknown during the create plan — a pointer-struct cannot hold
// unknown, which otherwise fails Create's Plan.Get.
var databaseConnectionAttrTypes = map[string]attr.Type{
	"hostname": types.StringType,
	"port":     types.Int64Type,
	"protocol": types.StringType,
	"driver":   types.StringType,
	"username": types.StringType,
	"password": types.StringType,
}

func mapDatabaseConnection(c *client.DatabaseConnection) types.Object {
	if c == nil {
		return types.ObjectNull(databaseConnectionAttrTypes)
	}
	obj, _ := types.ObjectValue(databaseConnectionAttrTypes, map[string]attr.Value{
		"hostname": types.StringValue(c.Hostname),
		"port":     types.Int64Value(int64(c.Port)),
		"protocol": types.StringValue(c.Protocol),
		"driver":   types.StringValue(c.Driver),
		"username": types.StringValue(c.Username),
		"password": types.StringValue(c.Password),
	})
	return obj
}

func NewDatabaseClusterResource() resource.Resource {
	return &DatabaseClusterResource{}
}

func (r *DatabaseClusterResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cloud_database_cluster"
}

func (r *DatabaseClusterResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Version:     readBackSchemaVersion,
		Description: "Manages a Laravel Cloud database cluster.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed: true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Required:    true,
				Description: "Cluster name (3-40 characters, lowercase alphanumeric).",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"type": schema.StringAttribute{
				Required:    true,
				Description: "Database type (such as laravel_mysql, aws_rds_mysql, aws_rds_postgres, neon_serverless_postgres). These take a separate \"version\"; the retired identifiers that bake the version into the type, such as laravel_mysql_84, are still accepted but should not be used for new clusters. List the available types with the laravel_cloud_database_types data source.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"region": schema.StringAttribute{
				Required:    true,
				Description: "Cloud region.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"status": schema.StringAttribute{
				Computed:    true,
				Description: "Cluster status.",
				PlanModifiers: []planmodifier.String{
					keepStatusUnlessConfigChanges{},
				},
			},
			"cluster_id": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Description: "Dedicated cluster ID, from the laravel_cloud_dedicated_clusters data source " +
					"(type rds-databases for the AWS RDS types, mysql-databases for Laravel MySQL; Neon " +
					"Serverless Postgres does not accept one). The cluster must be active and in this " +
					"cluster's region. When omitted, an AWS RDS type is placed on one of the " +
					"organization's dedicated RDS clusters in the region, in no defined order, so set it " +
					"when the organization has more than one there; Laravel MySQL goes to the shared, " +
					"least-loaded infrastructure. Null on shared infrastructure. Changing it, or adding one " +
					"to a cluster on shared infrastructure, forces a new, empty cluster, because the API's " +
					"update endpoint accepts config and nothing else; removing it keeps the cluster where it is.",
				PlanModifiers: []planmodifier.String{
					replaceIfConfigurationChanges(),
				},
			},
			"version": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Description: "Database engine version (see the versions attribute of the " +
					"laravel_cloud_database_types data source). Required by the API for the " +
					"current type identifiers such as \"laravel_mysql\"; omit it only when " +
					"using a retired identifier that bakes the version into the type, " +
					"such as \"laravel_mysql_84\". Changing it forces a new, empty cluster, because the " +
					"API cannot change it. A cluster upgraded in the dashboard is not replaced: the plan " +
					"warns until version is set to the new one.",
				PlanModifiers: []planmodifier.String{
					replaceIfConfigurationChanges(),
				},
			},
			"create_default_database": schema.BoolAttribute{
				Optional: true,
				Description: "Whether the platform creates a default database inside the new cluster. The API defaults " +
					"to true, and rejects false for Neon Serverless Postgres. Create-only: the API never reports it " +
					"back, so an imported cluster leaves it null.",
				PlanModifiers: []planmodifier.Bool{
					boolRequiresReplaceUnlessImported(),
				},
			},
			"force_destroy": schema.BoolAttribute{
				Optional: true,
				Description: "Allow destroying this cluster even though it still contains " +
					"databases. The API refuses to delete a cluster while any database is " +
					"attached, and a cluster carries at least the one the platform creates " +
					"with it (unless create_default_database is false), so destroying is " +
					"usually impossible without this. Setting it " +
					"true DELETES EVERY DATABASE IN THE CLUSTER, including ones Terraform " +
					"did not create and does not manage. Defaults to false, in which case " +
					"destroy fails and names the databases that are in the way.",
			},
			"config": schema.StringAttribute{
				Required: true,
				Description: "JSON-encoded configuration specific to the database type (required by the API). " +
					"For Laravel MySQL, storage_autoscale_max_gb turns on automatic storage upsizing up to that many GiB; " +
					"the API leaves it off unless it is set. While it is on, storage is a minimum: storage the platform " +
					"has grown past it is not a change, and is never sent back. To turn upsizing off, set " +
					"storage_autoscale_max_gb = null; removing the key leaves the cluster's setting as it is.",
				PlanModifiers: []planmodifier.String{
					keepEquivalentConfig{},
				},
			},
			"connection_details": schema.SingleNestedAttribute{
				Computed:    true,
				Description: "Read-only connection details for the cluster.",
				PlanModifiers: []planmodifier.Object{
					keepConnectionUnlessConfigChanges{},
				},
				Attributes: map[string]schema.Attribute{
					"hostname": schema.StringAttribute{Computed: true},
					"port":     schema.Int64Attribute{Computed: true},
					"protocol": schema.StringAttribute{Computed: true},
					"driver":   schema.StringAttribute{Computed: true},
					"username": schema.StringAttribute{Computed: true},
					"password": schema.StringAttribute{Computed: true, Sensitive: true},
				},
			},
			"created_at": schema.StringAttribute{
				Computed: true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
		},
	}
}

func (r *DatabaseClusterResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *DatabaseClusterResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan DatabaseClusterResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	createReq := client.CreateDatabaseClusterRequest{
		Type:    plan.Type.ValueString(),
		Version: plan.Version.ValueString(),
		Name:    plan.Name.ValueString(),
		Region:  plan.Region.ValueString(),
	}
	if isSet(plan.ClusterID) {
		createReq.ClusterID = plan.ClusterID.ValueStringPointer()
	}
	createReq.CreateDefaultDatabase = plan.CreateDefaultDatabase.ValueBoolPointer()
	if !plan.Config.IsNull() {
		var cfg map[string]any
		if err := json.Unmarshal([]byte(plan.Config.ValueString()), &cfg); err != nil {
			resp.Diagnostics.AddError("Invalid config JSON", err.Error())
			return
		}
		createReq.Config = cfg
	}

	cluster, err := r.client.CreateDatabaseCluster(ctx, createReq)
	if err != nil {
		resp.Diagnostics.AddError("Error creating database cluster", err.Error())
		return
	}

	plan.ID = types.StringValue(cluster.ID)
	plan.Status = types.StringValue(cluster.Attributes.Status)
	plan.Connection = mapDatabaseConnection(cluster.Attributes.Connection)
	plan.CreatedAt = types.StringPointerValue(cluster.Attributes.CreatedAt)
	setUnknownStringPtrFromAPI(&plan.Version, cluster.Attributes.Version)
	setUnknownStringPtrFromAPI(&plan.ClusterID, cluster.Attributes.ClusterID)
	resp.Diagnostics.Append(setNoneReported(ctx, resp.Private, "version", cluster.Attributes.Version)...)
	resp.Diagnostics.Append(setNoneReported(ctx, resp.Private, "cluster_id", cluster.Attributes.ClusterID)...)

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *DatabaseClusterResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state DatabaseClusterResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	cluster, err := r.client.GetDatabaseCluster(ctx, state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading database cluster", err.Error())
		return
	}

	state.Name = types.StringValue(cluster.Attributes.Name)
	state.Type = reconcileDatabaseType(state.Type, cluster.Attributes.DBType)
	state.Region = types.StringValue(cluster.Attributes.Region)
	state.Status = types.StringValue(cluster.Attributes.Status)
	state.Connection = mapDatabaseConnection(cluster.Attributes.Connection)
	state.CreatedAt = types.StringPointerValue(cluster.Attributes.CreatedAt)

	state.Config = reconcileDatabaseConfig(state.Config, cluster.Attributes.Config)
	resp.Diagnostics.Append(readCreateOnly(ctx, resp.Private, "version", &state.Version, cluster.Attributes.Version)...)
	resp.Diagnostics.Append(readCreateOnly(ctx, resp.Private, "cluster_id", &state.ClusterID, cluster.Attributes.ClusterID)...)

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *DatabaseClusterResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan DatabaseClusterResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var state DatabaseClusterResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// config is the only thing the API accepts on update. When it asks for
	// nothing new -- the change is to force_destroy, or a cluster_id the API
	// no longer reports is being dropped -- there is nothing to send, and the
	// computed values were planned from state.
	if plan.Config.Equal(state.Config) {
		plan.ID = state.ID
		plan.Status = state.Status
		plan.Connection = state.Connection
		plan.CreatedAt = state.CreatedAt
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
		return
	}

	updateReq := client.UpdateDatabaseClusterRequest{}
	if !plan.Config.IsNull() {
		var cfg map[string]any
		if err := json.Unmarshal([]byte(plan.Config.ValueString()), &cfg); err != nil {
			resp.Diagnostics.AddError("Invalid config JSON", err.Error())
			return
		}
		if _, ok := cfg["storage"]; ok {
			current, err := r.client.GetDatabaseCluster(ctx, state.ID.ValueString())
			if err != nil {
				resp.Diagnostics.AddError("Error reading database cluster", err.Error())
				return
			}
			keepGrownStorage(cfg, current.Attributes.Config)
		}
		updateReq.Config = cfg
	}

	cluster, err := r.client.UpdateDatabaseCluster(ctx, state.ID.ValueString(), updateReq)
	if err != nil {
		resp.Diagnostics.AddError("Error updating database cluster", err.Error())
		return
	}

	plan.ID = state.ID
	plan.Status = types.StringValue(cluster.Attributes.Status)
	// Details kept from state because config did not change stay as planned;
	// anything planned unknown comes from the response.
	if !objectFullyKnown(plan.Connection) {
		plan.Connection = mapDatabaseConnection(cluster.Attributes.Connection)
	}
	if plan.CreatedAt.IsUnknown() {
		plan.CreatedAt = types.StringPointerValue(cluster.Attributes.CreatedAt)
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *DatabaseClusterResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state DatabaseClusterResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(deleteDatabaseCluster(ctx, r.client, state.ID.ValueString(), state.ForceDestroy.ValueBool())...)
}

// deleteDatabaseCluster destroys a database cluster, for this resource and for
// laravel_cloud_database_restore, whose restored cluster is an ordinary one.
//
// The API refuses to delete a cluster while any database is attached, and a
// cluster usually has some: the one the platform creates with it (unless
// create_default_database was false), or the copies a restore makes of the
// source cluster's databases.
//
// Removing them is destructive well beyond what Terraform manages: the cluster
// may also hold databases created in the dashboard or by another tool, and the
// resource's state does not track them. Doing it implicitly would turn a failed
// destroy, which is recoverable, into silent data loss, which is not -- and
// lifecycle.prevent_destroy could not guard it, because those databases are not
// resources in state. So it is opt-in with force_destroy, on the same reasoning
// as force_destroy on a storage bucket.
func deleteDatabaseCluster(ctx context.Context, c *client.Client, id string, forceDestroy bool) diag.Diagnostics {
	var diags diag.Diagnostics

	if !forceDestroy {
		names, err := clusterDatabaseNames(ctx, c, id)
		if err != nil {
			diags.AddError("Error listing databases before deleting cluster", err.Error())
			return diags
		}
		if len(names) > 0 {
			diags.AddError(
				"Database cluster still contains databases",
				fmt.Sprintf(
					"The cluster %q cannot be deleted because it still contains %d database(s): %s.\n\n"+
						"The API refuses to delete a cluster with databases attached. Either remove them "+
						"first, or set force_destroy = true on this resource to have Terraform delete every "+
						"database in the cluster as part of the destroy.\n\n"+
						"force_destroy deletes ALL of them, including any this configuration does not manage.",
					id, len(names), strings.Join(names, ", "),
				),
			)
			return diags
		}
	}

	// Deleting a database starts an update of the cluster, so the next delete,
	// of a database or of the cluster, is refused as busy until it finishes; so
	// is anything while the cluster is still being created or restored. Each
	// attempt deletes whatever databases are left and then the cluster.
	err := client.RetryOnConflict(ctx, databaseBusyAttempts, databaseBusyInterval, func() error {
		if forceDestroy {
			if err := deleteClusterDatabases(ctx, c, id); err != nil {
				return err
			}
		}
		return c.DeleteDatabaseCluster(ctx, id)
	}, func(err error) bool {
		// A database that appeared after the listing, such as one a restore
		// is still copying, is deleted on the next attempt.
		return client.IsBusy(err) || (forceDestroy && client.IsClusterNotEmpty(err))
	})
	if err != nil {
		diags.AddError("Error deleting database cluster", err.Error())
	}
	return diags
}

// deleteClusterDatabases deletes every database in the cluster so the cluster
// itself can be deleted. A database that is already gone is not an error; a
// cluster that is already gone means there is nothing to do.
func deleteClusterDatabases(ctx context.Context, c *client.Client, clusterID string) error {
	databases, err := c.ListDatabases(ctx, clusterID)
	if err != nil {
		if client.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("listing databases before deleting cluster %q: %w", clusterID, err)
	}
	for _, db := range databases {
		if err := c.DeleteDatabase(ctx, clusterID, db.ID); err != nil && !client.IsNotFound(err) {
			return fmt.Errorf("deleting database %q before deleting cluster %q: %w", db.ID, clusterID, err)
		}
	}
	return nil
}

// keepConnectionUnlessConfigChanges plans connection_details for an update.
//
// The attribute is Computed, so by default any in-place update planned the
// whole object as unknown. An unknown object cannot carry the sensitive mark on
// its nested password, and Terraform printed "this attribute value will no
// longer be marked as sensitive" above it -- on every plan after an import,
// which always records version and force_destroy, and on any other update.
//
// Only a config change can move the connection (is_public changes the
// hostname), so otherwise the recorded details are kept -- see configUnchanged.
// When config does change, each detail is planned unknown inside a known
// object, which keeps the password marked sensitive.
type keepConnectionUnlessConfigChanges struct{}

func (keepConnectionUnlessConfigChanges) Description(context.Context) string {
	return "Keeps the recorded connection details unless config changes."
}

func (m keepConnectionUnlessConfigChanges) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (keepConnectionUnlessConfigChanges) PlanModifyObject(ctx context.Context, req planmodifier.ObjectRequest, resp *planmodifier.ObjectResponse) {
	// Create, destroy, nothing recorded yet, or already decided.
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() || req.StateValue.IsNull() || !req.PlanValue.IsUnknown() {
		return
	}

	unchanged, diags := configUnchanged(ctx, req.Plan, req.State)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if unchanged {
		resp.PlanValue = req.StateValue
		return
	}

	unknown := make(map[string]attr.Value, len(databaseConnectionAttrTypes))
	for name, t := range databaseConnectionAttrTypes {
		v, err := t.ValueFromTerraform(ctx, tftypes.NewValue(t.TerraformType(ctx), tftypes.UnknownValue))
		if err != nil {
			resp.Diagnostics.AddError("Error planning connection details", err.Error())
			return
		}
		unknown[name] = v
	}
	obj, diags := types.ObjectValue(databaseConnectionAttrTypes, unknown)
	resp.Diagnostics.Append(diags...)
	resp.PlanValue = obj
}

// keepStatusUnlessConfigChanges keeps the recorded status on an update that
// sends nothing to the API, which is any update that leaves config alone.
type keepStatusUnlessConfigChanges struct{}

func (keepStatusUnlessConfigChanges) Description(context.Context) string {
	return "Keeps the recorded status unless config changes."
}

func (m keepStatusUnlessConfigChanges) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (keepStatusUnlessConfigChanges) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() || req.StateValue.IsNull() || !req.PlanValue.IsUnknown() {
		return
	}
	unchanged, diags := configUnchanged(ctx, req.Plan, req.State)
	resp.Diagnostics.Append(diags...)
	if unchanged {
		resp.PlanValue = req.StateValue
	}
}

// keepEquivalentConfig plans the recorded config when the configured one asks
// for nothing it does not already hold.
//
// An import records the API's full effective config, including defaults the
// configuration never sets (storage_autoscale_max_gb, suspend_seconds, ...),
// so the first plan after an import proposed removing them, and applying it
// sent a config PATCH to a cluster nothing had changed on. Planning the prior
// value is how a provider tells Terraform two values are equivalent.
type keepEquivalentConfig struct{}

func (keepEquivalentConfig) Description(context.Context) string {
	return "Keeps the recorded config when every configured key already has the same value."
}

func (m keepEquivalentConfig) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (keepEquivalentConfig) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() || req.PlanValue.Equal(req.StateValue) {
		return
	}
	if configEquivalent(req.PlanValue, req.StateValue) {
		resp.PlanValue = req.StateValue
	}
}

// configUnchanged reports whether an update leaves config as recorded. Plan
// modifiers all see the plan as it was before any of them ran, so this cannot
// rely on keepEquivalentConfig having already replaced the planned value.
func configUnchanged(ctx context.Context, plan tfsdk.Plan, state tfsdk.State) (bool, diag.Diagnostics) {
	var planConfig, stateConfig types.String
	diags := plan.GetAttribute(ctx, path.Root("config"), &planConfig)
	diags.Append(state.GetAttribute(ctx, path.Root("config"), &stateConfig)...)
	if diags.HasError() {
		return false, diags
	}
	return configEquivalent(planConfig, stateConfig), diags
}

// configEquivalent reports whether a planned config asks for nothing the
// recorded one does not already hold: every key it sets has the same value in
// the recorded config, which may carry more.
func configEquivalent(planned, recorded types.String) bool {
	if planned.Equal(recorded) {
		return true
	}
	if planned.IsNull() || planned.IsUnknown() || recorded.IsNull() || recorded.IsUnknown() {
		return false
	}
	var want, have map[string]any
	if json.Unmarshal([]byte(planned.ValueString()), &want) != nil ||
		json.Unmarshal([]byte(recorded.ValueString()), &have) != nil {
		return false
	}
	for k, v := range want {
		actual, ok := have[k]
		if !ok || !configValueSatisfied(k, v, actual, have) {
			return false
		}
	}
	return true
}

// configValueSatisfied reports whether a config key's value, as reported back
// in have, satisfies the configured one.
//
// With automatic storage scaling on (storage_autoscale_max_gb is not null),
// the platform grows storage by itself as the disk fills, and the API refuses
// to shrink it. The configured storage is then a minimum: a larger value read
// back is the autoscaler's work, not drift, and planning the configured value
// back would be a diff no apply can make.
func configValueSatisfied(key string, want, actual any, have map[string]any) bool {
	if jsonEqual(want, actual) {
		return true
	}
	if key != "storage" || have["storage_autoscale_max_gb"] == nil {
		return false
	}
	w, wok := want.(float64)
	a, aok := actual.(float64)
	return wok && aok && a >= w
}

// keepGrownStorage drops storage from an update when automatic storage scaling
// has already grown the cluster past the configured value.
//
// The API refuses storage below the current value, and any storage change
// within six hours of the last one, so sending the configured minimum back
// would fail every update -- even one that only changes another key. When the
// update turns autoscaling off (an explicit null), storage is sent as
// configured, so a value below the current one fails rather than leaving a
// diff that never converges.
func keepGrownStorage(cfg, current map[string]any) {
	want, ok := cfg["storage"].(float64)
	if !ok {
		return
	}
	ceiling := current["storage_autoscale_max_gb"]
	if v, set := cfg["storage_autoscale_max_gb"]; set {
		ceiling = v
	}
	if have, ok := current["storage"].(float64); ok && ceiling != nil && want < have {
		delete(cfg, "storage")
	}
}

// objectFullyKnown reports whether an object and every attribute in it are
// known.
func objectFullyKnown(o types.Object) bool {
	if o.IsUnknown() {
		return false
	}
	for _, v := range o.Attributes() {
		if v.IsUnknown() {
			return false
		}
	}
	return true
}

func (r *DatabaseClusterResource) UpgradeState(ctx context.Context) map[int64]resource.StateUpgrader {
	return upgradeUnchangedState(ctx, r)
}

func (r *DatabaseClusterResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// reconcileDatabaseType keeps the configured database type when the API answers
// with the equivalent base identifier.
//
// The retired type identifiers (laravel_mysql_84, aws_rds_mysql_8,
// neon_serverless_postgres_18, ...) bake the engine version into the type and
// are still accepted on create, but the API always reports the *base* type
// back: DatabaseType is enum ["laravel_mysql", "aws_rds_mysql",
// "aws_rds_postgres", "neon_serverless_postgres"]. Writing that base value into
// state made it differ from the configured value on every read, and because
// type carries RequiresReplace the next plan proposed destroying and recreating
// a live database cluster.
//
// When the configured value is the returned value plus a version suffix, the
// two denote the same type and the configured spelling is preserved.
func reconcileDatabaseType(configured types.String, returned string) types.String {
	if configured.IsNull() || configured.IsUnknown() || returned == "" {
		return types.StringValue(returned)
	}
	if strings.HasPrefix(configured.ValueString(), returned+"_") {
		return configured
	}
	return types.StringValue(returned)
}

// reconcileDatabaseConfig keeps the configured config JSON when the API has
// merely added its own defaults to it.
//
// config is a Required, user-authored JSON string, but the API echoes back the
// full effective configuration -- including keys the caller never set
// (storage_autoscale_max_gb, suspend_seconds and so on). Writing that whole
// object into state made every subsequent plan propose deleting those keys, a
// diff that could never converge because the API always adds them back.
//
// Only the keys the user actually specified are compared. When all of them
// still match, the configured string is preserved verbatim; when any has
// drifted, the drifted values are written back so the change is visible.
func reconcileDatabaseConfig(configured types.String, apiConfig map[string]any) types.String {
	if apiConfig == nil {
		return configured
	}
	if configured.IsNull() || configured.IsUnknown() {
		b, err := json.Marshal(apiConfig)
		if err != nil {
			return configured
		}
		return types.StringValue(string(b))
	}

	var want map[string]any
	if err := json.Unmarshal([]byte(configured.ValueString()), &want); err != nil {
		// Not an object we can reason about; fall back to the API's view.
		b, err := json.Marshal(apiConfig)
		if err != nil {
			return configured
		}
		return types.StringValue(string(b))
	}

	drifted := false
	merged := make(map[string]any, len(want))
	for k, v := range want {
		actual, present := apiConfig[k]
		if !present || configValueSatisfied(k, v, actual, apiConfig) {
			merged[k] = v
			continue
		}
		merged[k] = actual
		drifted = true
	}
	if !drifted {
		return configured
	}
	b, err := json.Marshal(merged)
	if err != nil {
		return configured
	}
	return types.StringValue(string(b))
}

// jsonEqual compares two decoded JSON values. It exists because numbers decode
// as float64 on one side and may arrive as int on the other.
func jsonEqual(a, b any) bool {
	ab, errA := json.Marshal(a)
	bb, errB := json.Marshal(b)
	if errA != nil || errB != nil {
		return false
	}
	return string(ab) == string(bb)
}

// Anything that changes a database cluster -- creating or deleting a database
// in it, deleting it, restoring it -- is refused while the cluster is busy, and
// provisioning a cluster routinely takes twenty minutes or more. These bound
// how long the provider waits for it. The interval is a variable so the plan
// tests need not wait.
const databaseBusyAttempts = 180

var databaseBusyInterval = 10 * time.Second

// clusterDatabaseNames returns the names of every database in the cluster, so a
// refused destroy can say what is actually in the way. A cluster that is
// already gone has nothing in it.
func clusterDatabaseNames(ctx context.Context, c *client.Client, clusterID string) ([]string, error) {
	schemas, err := c.ListDatabases(ctx, clusterID)
	if err != nil {
		if client.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	names := make([]string, 0, len(schemas))
	for _, s := range schemas {
		name := s.Attributes.Name
		if name == "" {
			name = s.ID
		}
		names = append(names, name)
	}
	return names, nil
}
