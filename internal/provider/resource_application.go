package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

var (
	_ resource.Resource                = &ApplicationResource{}
	_ resource.ResourceWithImportState = &ApplicationResource{}
	_ resource.ResourceWithModifyPlan  = &ApplicationResource{}
)

type ApplicationResource struct {
	client *client.Client
}

type ApplicationResourceModel struct {
	ID                        types.String `tfsdk:"id"`
	Name                      types.String `tfsdk:"name"`
	Repository                types.String `tfsdk:"repository"`
	Region                    types.String `tfsdk:"region"`
	Slug                      types.String `tfsdk:"slug"`
	ClusterID                 types.String `tfsdk:"cluster_id"`
	SourceControlProviderType types.String `tfsdk:"source_control_provider_type"`
	SlackChannel              types.String `tfsdk:"slack_channel"`
	AvatarURL                 types.String `tfsdk:"avatar_url"`
	CreatedAt                 types.String `tfsdk:"created_at"`
	StarterKit                types.String `tfsdk:"starter_kit"`
	RootDirectory             types.String `tfsdk:"root_directory"`
	DefaultEnvironmentID      types.String `tfsdk:"default_environment_id"`
	ServingMode               types.String `tfsdk:"serving_mode"`
	ServingRoot               types.String `tfsdk:"serving_root"`
	BuildCommand              types.String `tfsdk:"build_command"`
	Entrypoint                types.String `tfsdk:"entrypoint"`
	Framework                 types.String `tfsdk:"framework"`
	Language                  types.String `tfsdk:"language"`
	Notes                     types.String `tfsdk:"notes"`
	RepositoryDefaultBranch   types.String `tfsdk:"repository_default_branch"`
}

func NewApplicationResource() resource.Resource {
	return &ApplicationResource{}
}

func (r *ApplicationResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cloud_application"
}

func (r *ApplicationResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages a Laravel Cloud application.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Application ID.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Required:    true,
				Description: "Application name (3-40 characters).",
			},
			"repository": schema.StringAttribute{
				Required: true,
				Description: "Source code repository (such as laravel/laravel). " +
					"Use the owner/name form the platform reports: after an import, a URL or different casing shows as a change, and applying it updates the application's repository. " +
					"Moving to another repository, or to one of the same name on another provider, makes Laravel Cloud detach " +
					"every environment's branch; the next plan sets each laravel_cloud_environment's branch again.",
			},
			"region": schema.StringAttribute{
				Required:    true,
				Description: "Cloud region (such as us-east-1).",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"slug": schema.StringAttribute{
				Computed:    true,
				Optional:    true,
				Description: "URL-friendly slug.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"cluster_id": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Description: "ID of the dedicated cluster to create the application's default environment on. Used only " +
					"when the application is created: changing it afterwards only records the new value, so move an " +
					"environment with cluster_id on laravel_cloud_environment. An import reads it from the default environment.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"source_control_provider_type": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Description: "Source control provider of the application's repository: github, github_enterprise, gitlab, " +
					"gitlab_self_hosted or bitbucket. Laravel Cloud checks the value, so a provider it does not accept fails " +
					"the apply, not the plan. Set, it goes with every repository change, " +
					"and the API token's creator must have connected that provider. Leave unset to let Laravel Cloud find the " +
					"repository through the organization's connections and record the provider it reports. " +
					"Changing it points the application at the repository of the same name on the other provider. " +
					"It cannot change in a plan that replaces the application, such as a new region, -replace or " +
					"replace_triggered_by, and lifecycle ignore_changes does not hide it there, because Terraform creates a " +
					"replacement from the configuration as written: apply it on its own first, with it out of lifecycle " +
					"ignore_changes for that apply. Terraform plans the replacement of " +
					"a tainted application as a new application, so that check cannot see it.",
				Validators: []validator.String{
					// No fixed list: Laravel Cloud adds providers, and one kept
					// here refused them until the next release. Laravel Cloud
					// trims the value and reports it trimmed, so padding would
					// show a change on every plan.
					stringvalidator.RegexMatches(regexp.MustCompile(`^\S+$`), "must name a source control provider, with no whitespace"),
				},
				PlanModifiers: []planmodifier.String{
					// Unset, it is the reported provider, which a new repository
					// may change.
					followsAttributes{"repository"},
					providerChangeOnReplacePlanModifier{},
				},
			},
			"starter_kit": schema.StringAttribute{
				Optional: true,
				Description: "Create the repository from a starter kit instead of using an existing one, for example " +
					"laravel, laravel-react, nextjs or laravel-go. Laravel Cloud checks the value when it creates the " +
					"application, so a starter kit it does not offer fails the apply, not the plan. repository then names a new GitHub " +
					"repository (owner/name) to create, which must not exist yet, and source_control_provider_type must be github. " +
					"It cannot be combined with root_directory, and the plan refuses serving_mode, build_command or entrypoint next to it " +
					"on a new application, as Laravel Cloud would. " +
					"It is used only when the application is created: on an existing application, a different starter kit is refused, " +
					"and removing it only records the change. A plan that replaces the application, such as a new region, -replace or " +
					"replace_triggered_by, is refused while it is set, because the new application would be created from the starter kit " +
					"into a repository that already exists: remove it in the same change, and the new application is created from the " +
					"repository. lifecycle ignore_changes does not hide it, because Terraform creates a replacement from the configuration " +
					"as written. Terraform plans the replacement of a tainted application as a new application, so remove it before " +
					"replacing a tainted one. " +
					"The API never reports it back, so the first plan after an import shows it being added; applying that plan only records the value.",
				Validators: []validator.String{
					// No fixed list: Laravel Cloud adds starter kits often, and
					// one kept here refused new kits until the next release.
					// Laravel Cloud trims the value and reads an empty one as no
					// starter kit at all.
					stringvalidator.RegexMatches(regexp.MustCompile(`\S`), "must name a starter kit, not be empty or only whitespace"),
					stringvalidator.ConflictsWith(path.MatchRoot("root_directory")),
				},
				PlanModifiers: []planmodifier.String{
					starterKitPlanModifier{},
					warnIfNotReported(),
				},
			},
			"root_directory": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Description: "Subdirectory of the repository the application lives in, for a repository that holds " +
					"more than one project (max 255 chars). Leave unset for the repository root. " +
					"It cannot be changed after creation, so changing it forces a new application. " +
					"Laravel Cloud clears it when repository changes to one without that directory; " +
					"the apply then fails and asks for it to be removed from the configuration, rather than " +
					"replacing the application.",
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 255),
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
					rootDirectoryPlanModifier{},
				},
			},
			"slack_channel": schema.StringAttribute{
				Optional: true,
				Description: "Slack channel for application notifications. The organization must have Slack connected. " +
					"Removing it turns Slack notifications off.",
			},
			"default_environment_id": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Description: "ID of the application's default (production) environment, which Laravel Cloud cannot delete. " +
					"Leave unset to keep the one the application was created with. It must be an environment of this " +
					"application that is not a preview. A laravel_cloud_environment of this application cannot be referenced " +
					"here, because the environment depends on the application; use its ID instead.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"serving_mode": schema.StringAttribute{
				Optional: true,
				Description: "How the default environment is served: \"process\" (an application server) or \"static\" " +
					"(files served directly, for a static site). Leave unset to let Laravel Cloud detect it. It cannot be " +
					"changed after creation, so changing it forces a new application. New environments of an application " +
					"with a static environment are static too. " +
					"The API never reports it back, so the first plan after an import shows it being added; applying that plan only records the value.",
				Validators: []validator.String{
					stringvalidator.OneOf("process", "static"),
				},
				PlanModifiers: []planmodifier.String{
					requiresReplaceUnlessImported(),
					warnIfNotReported(),
				},
			},
			"serving_root": schema.StringAttribute{
				Optional: true,
				Description: "Directory a static default environment serves, relative to the repository (\".\" for the " +
					"top level). Requires serving_mode = \"static\". Used only when the application is created: change it " +
					"afterwards with serving_root on laravel_cloud_environment. Changing it here only records the new value. " +
					"The API never reports it back, so the first plan after an import shows it being added; applying that plan only records the value.",
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 255),
					stringvalidator.AlsoRequires(path.MatchRoot("serving_mode")),
				},
				PlanModifiers: []planmodifier.String{
					warnIfNotReported(),
				},
			},
			"build_command": schema.StringAttribute{
				Optional: true,
				Description: "Build command of a static default environment (max 2000 chars). Leave unset to build nothing. " +
					"Laravel Cloud uses it only with serving_mode = \"static\"; other applications get a build command " +
					"for their framework. Used only when the application is created: change it afterwards with " +
					"build_command on laravel_cloud_environment. Changing it here only records the new value. " +
					"The API never reports it back, so the first plan after an import shows it being added; applying that plan only records the value.",
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 2000),
				},
				PlanModifiers: []planmodifier.String{
					warnIfNotReported(),
				},
			},
			"entrypoint": schema.StringAttribute{
				Optional: true,
				Description: "What the default environment runs, relative to root_directory: for example ./cmd/server for a Go " +
					"package or public/index.php for a PHP application (max 255 chars). Leave unset to let Laravel Cloud detect " +
					"it. Creating the application fails without it when Laravel Cloud cannot, as for a Go module with several " +
					"main packages or none, or a PHP application without a framework it recognizes; the error lists the " +
					"entrypoints it found. Leave it unset for a static site: it has no effect with serving_mode = \"static\", and " +
					"Laravel Cloud refuses it for a framework that only builds static sites, such as Jigsaw or Hugo. " +
					"Used only when the application is created: change what an application that is not PHP builds and runs " +
					"afterwards with build_command and start_command on laravel_cloud_environment; a PHP application keeps its " +
					"entrypoint. Changing it here only records the new value. " +
					"The API never reports it back, so the first plan after an import shows it being added; applying that plan only records the value.",
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 255),
					// Laravel Cloud trims the value, reads an empty one as none,
					// and accepts no entrypoint with whitespace in it.
					stringvalidator.RegexMatches(regexp.MustCompile(`^[^\s\p{Z}\p{C}]+$`), "must name an entrypoint, with no whitespace"),
				},
				PlanModifiers: []planmodifier.String{
					warnIfNotReported(),
					entrypointChangeWarning{},
				},
			},
			"framework": schema.StringAttribute{
				Computed:    true,
				Description: "Framework of the default environment, as Laravel Cloud detected it (such as laravel, nextjs).",
				PlanModifiers: []planmodifier.String{
					followsAttributes{"repository", "source_control_provider_type", "default_environment_id"},
				},
			},
			"language": schema.StringAttribute{
				Computed:    true,
				Description: "Language of the default environment (such as php, javascript).",
				PlanModifiers: []planmodifier.String{
					followsAttributes{"repository", "source_control_provider_type", "default_environment_id"},
				},
			},
			"notes": schema.StringAttribute{
				Computed:    true,
				Description: "Notes on the application, set in the dashboard. Null when there are none or the API token cannot view them.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"repository_default_branch": schema.StringAttribute{
				Computed:    true,
				Description: "Default branch of the repository.",
				PlanModifiers: []planmodifier.String{
					repositorySource,
				},
			},
			"avatar_url": schema.StringAttribute{
				Computed:    true,
				Description: "Application avatar URL.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"created_at": schema.StringAttribute{
				Computed:    true,
				Description: "Creation timestamp.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
		},
	}
}

func (r *ApplicationResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *ApplicationResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan ApplicationResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	createReq := client.CreateApplicationRequest{
		Name:       plan.Name.ValueString(),
		Repository: plan.Repository.ValueString(),
		Region:     plan.Region.ValueString(),
	}
	if isSet(plan.ClusterID) {
		createReq.ClusterID = plan.ClusterID.ValueStringPointer()
	}
	if isSet(plan.SourceControlProviderType) {
		createReq.SourceControlProviderType = plan.SourceControlProviderType.ValueStringPointer()
	}
	createReq.StarterKit = plan.StarterKit.ValueStringPointer()
	if isSet(plan.RootDirectory) {
		createReq.RootDirectory = plan.RootDirectory.ValueStringPointer()
	}
	if !plan.ServingMode.IsNull() {
		createReq.Serving = &client.ServingRequest{Mode: plan.ServingMode.ValueString(), Root: *nullableStringRequest(plan.ServingRoot)}
	}
	createReq.BuildCommand = plan.BuildCommand.ValueStringPointer()
	createReq.Entrypoint = plan.Entrypoint.ValueStringPointer()

	app, err := r.client.CreateApplication(ctx, createReq)
	if err != nil {
		resp.Diagnostics.AddError("Error creating application", err.Error())
		return
	}

	// The create endpoint takes no slug, Slack channel or default environment,
	// so configured ones are set by an update straight after. The application
	// exists by then, so a failure is a warning: state keeps the configured
	// values, and the next refresh shows the real ones and plans the change
	// again.
	var followUp client.UpdateApplicationRequest
	if isSet(plan.Slug) && plan.Slug.ValueString() != app.Attributes.Slug {
		followUp.Slug = plan.Slug.ValueStringPointer()
	}
	if !plan.SlackChannel.IsNull() {
		followUp.SlackChannel = nullableStringRequest(plan.SlackChannel)
	}
	if isSet(plan.DefaultEnvironmentID) {
		followUp.DefaultEnvironmentID = plan.DefaultEnvironmentID.ValueStringPointer()
	}
	if followUp != (client.UpdateApplicationRequest{}) {
		updated, err := r.client.UpdateApplication(ctx, app.ID, followUp)
		if err != nil {
			resp.Diagnostics.AddWarning("Could not apply all settings after creating the application",
				"The application was created, but setting its slug, slack_channel or default_environment_id failed: "+
					err.Error()+". Run 'terraform apply' again to retry.")
		} else {
			app = updated
		}
	}
	// The create and update responses carry no relationships, so the default
	// environment, and the cluster it runs on, come from a read.
	if plan.DefaultEnvironmentID.IsUnknown() || plan.ClusterID.IsUnknown() {
		withEnv, err := r.client.GetApplication(ctx, app.ID)
		if err != nil {
			withEnv = &client.ApplicationData{}
			resp.Diagnostics.AddAttributeWarning(path.Root("default_environment_id"), "Could not read the default environment",
				"The application was created, but reading it back failed: "+err.Error()+". The next refresh records it.")
		}
		if plan.DefaultEnvironmentID.IsUnknown() {
			plan.DefaultEnvironmentID = defaultEnvironmentFromAPI(withEnv)
		}
		if plan.ClusterID.IsUnknown() {
			plan.ClusterID = types.StringPointerValue(withEnv.DefaultEnvironmentClusterID)
		}
	}

	plan.ID = types.StringValue(app.ID)
	rememberAppRepository(app.ID, plan.Repository)
	if !isSet(plan.Slug) {
		plan.Slug = types.StringValue(app.Attributes.Slug)
	}
	plan.AvatarURL = types.StringPointerValue(app.Attributes.AvatarURL)
	plan.CreatedAt = types.StringPointerValue(app.Attributes.CreatedAt)
	plan.RootDirectory = types.StringPointerValue(app.Attributes.RootDirectory)
	setUnknownApplicationDetails(&plan, app)

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *ApplicationResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state ApplicationResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	app, err := r.client.GetApplication(ctx, state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading application", err.Error())
		return
	}

	// Read keeps the configured repository string, which may differ from the
	// reported one in form, but records a lost one: Laravel Cloud can leave an
	// application with no repository, and the next apply sets it again.
	rememberAppRepository(state.ID.ValueString(), state.Repository)
	if app.Attributes.Repository == nil {
		state.Repository = types.StringNull()
	}
	state.Name = types.StringValue(app.Attributes.Name)
	state.Slug = types.StringValue(app.Attributes.Slug)
	state.Region = types.StringValue(app.Attributes.Region)
	state.SlackChannel = types.StringPointerValue(app.Attributes.SlackChannel)
	state.AvatarURL = types.StringPointerValue(app.Attributes.AvatarURL)
	state.CreatedAt = types.StringPointerValue(app.Attributes.CreatedAt)
	state.DefaultEnvironmentID = defaultEnvironmentFromAPI(app)
	state.Framework = types.StringPointerValue(app.Attributes.Framework)
	state.Language = types.StringPointerValue(app.Attributes.Language)
	state.Notes = types.StringPointerValue(app.Attributes.Notes)
	state.RepositoryDefaultBranch = repositoryDefaultBranch(app)
	state.SourceControlProviderType = types.StringPointerValue(app.Attributes.SourceControlProviderType)
	// cluster_id only placed the default environment at creation, so a
	// recorded value stands. With none, as after an import, it is the default
	// environment's.
	if state.ClusterID.IsNull() {
		state.ClusterID = types.StringPointerValue(app.DefaultEnvironmentClusterID)
	}
	if app.Attributes.RootDirectory == nil && isSet(state.RootDirectory) {
		resp.Diagnostics.Append(setRootDirectoryCleared(ctx, resp.Private, state.RootDirectory.ValueString())...)
	}
	state.RootDirectory = types.StringPointerValue(app.Attributes.RootDirectory)

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *ApplicationResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan ApplicationResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var state ApplicationResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// The plan's replacement marker is for planning only; an update is no
	// replacement, so state doesn't keep it.
	if resp.Private != nil {
		resp.Diagnostics.Append(resp.Private.SetKey(ctx, replacementKey, nil)...)
	}

	updateReq := client.UpdateApplicationRequest{}
	if !plan.Name.Equal(state.Name) {
		v := plan.Name.ValueString()
		updateReq.Name = &v
	}
	if !plan.Slug.IsUnknown() && !plan.Slug.Equal(state.Slug) {
		v := plan.Slug.ValueString()
		updateReq.Slug = &v
	}
	if !plan.Repository.Equal(state.Repository) {
		v := plan.Repository.ValueString()
		updateReq.Repository = &v
	}
	if !plan.SlackChannel.Equal(state.SlackChannel) {
		updateReq.SlackChannel = nullableStringRequest(plan.SlackChannel)
	}
	if isSet(plan.DefaultEnvironmentID) && !plan.DefaultEnvironmentID.Equal(state.DefaultEnvironmentID) {
		updateReq.DefaultEnvironmentID = plan.DefaultEnvironmentID.ValueStringPointer()
	}
	// The API reads source_control_provider_type only to resolve a repository
	// being changed, and discards it otherwise. So a new provider type goes out
	// with the repository, which the API then looks up on that provider. Sent,
	// it also makes the API use the token creator's connection to that provider
	// rather than the organization's, so it goes only when configured: unset,
	// it plans unknown whenever the repository changes, and is read back.
	if isSet(plan.SourceControlProviderType) && !plan.SourceControlProviderType.Equal(state.SourceControlProviderType) &&
		updateReq.Repository == nil && isSet(plan.Repository) {
		updateReq.Repository = plan.Repository.ValueStringPointer()
	}
	if updateReq.Repository != nil && isSet(plan.SourceControlProviderType) {
		updateReq.SourceControlProviderType = plan.SourceControlProviderType.ValueStringPointer()
	}

	// A value that is only recorded, such as a new entrypoint, leaves nothing to
	// send, and an API token that cannot update the application can record it.
	var app *client.ApplicationData
	var err error
	if updateReq == (client.UpdateApplicationRequest{}) {
		app, err = r.client.GetApplication(ctx, state.ID.ValueString())
	} else {
		app, err = r.client.UpdateApplication(ctx, state.ID.ValueString(), updateReq)
	}
	if err != nil {
		resp.Diagnostics.AddError("Error updating application", err.Error())
		return
	}

	plan.ID = state.ID
	rememberAppRepository(plan.ID.ValueString(), plan.Repository)
	plan.Slug = types.StringValue(app.Attributes.Slug)
	setUnknownApplicationDetails(&plan, app)
	// The update response doesn't include the default environment. Unknown
	// means none was recorded or configured; the next refresh fills it in.
	if plan.ClusterID.IsUnknown() {
		plan.ClusterID = types.StringNull()
	}
	if plan.DefaultEnvironmentID.IsUnknown() {
		plan.DefaultEnvironmentID = defaultEnvironmentFromAPI(app)
	}
	plan.AvatarURL = types.StringPointerValue(app.Attributes.AvatarURL)
	plan.CreatedAt = types.StringPointerValue(app.Attributes.CreatedAt)
	// root_directory cannot be set in place, but Laravel Cloud clears it when
	// the new repository lacks that directory.
	switch {
	case plan.RootDirectory.IsUnknown():
		// Unset in the configuration and the repository changed.
		plan.RootDirectory = types.StringPointerValue(app.Attributes.RootDirectory)
	case isSet(plan.RootDirectory) && app.Attributes.RootDirectory == nil:
		// The configured directory can no longer hold, and replacing the
		// application would delete its environments. State records what Cloud
		// did, and the next plan refuses to replace over it.
		dir := plan.RootDirectory.ValueString()
		plan.RootDirectory = types.StringNull()
		resp.Diagnostics.Append(setRootDirectoryCleared(ctx, resp.Private, dir)...)
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
		resp.Diagnostics.AddAttributeError(path.Root("root_directory"), "Laravel Cloud cleared root_directory",
			rootDirectoryClearedDetail(dir))
		return
	}
	// Otherwise the planned value stands: after an upgrade it is planned as its
	// null prior state, and the next refresh records the reported value.

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *ApplicationResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state ApplicationResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := r.client.DeleteApplication(ctx, state.ID.ValueString()); err != nil {
		resp.Diagnostics.AddError("Error deleting application", err.Error())
	}
}

func (r *ApplicationResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
	if resp.Diagnostics.HasError() {
		return
	}

	// Read never rewrites repository, so an import would leave it null and the
	// first plan would propose adding it. It is seeded here instead. The API
	// reports it as an object, not the "owner/name" string sent on create.
	app, err := r.client.GetApplication(ctx, req.ID)
	if err != nil {
		if client.IsNotFound(err) {
			return // Read reports the missing application.
		}
		resp.Diagnostics.AddError("Error importing application", err.Error())
		return
	}
	if repo := app.Attributes.Repository; repo != nil && repo.FullName != "" {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("repository"), repo.FullName)...)
	}
}

// rootDirectoryClearedKey is the private state key holding the root_directory
// Laravel Cloud cleared after a repository change, as a JSON string.
const rootDirectoryClearedKey = "root_directory_cleared"

// privateSetter is the private state of a Read or Update response.
type privateSetter interface {
	SetKey(context.Context, string, []byte) diag.Diagnostics
}

func setRootDirectoryCleared(ctx context.Context, p privateSetter, dir string) diag.Diagnostics {
	if p == nil {
		return nil
	}
	b, _ := json.Marshal(dir)
	return p.SetKey(ctx, rootDirectoryClearedKey, b)
}

func rootDirectoryClearedDetail(dir string) string {
	return fmt.Sprintf("The repository has no %q directory, so Laravel Cloud cleared root_directory and the application "+
		"now builds from the repository root. root_directory cannot be set in place, and replacing the application "+
		"would delete its environments, so Terraform will not do either. Remove root_directory from the "+
		"configuration to accept the repository root.", dir)
}

// repositorySource names the attributes that pick the repository Laravel Cloud
// resolves: changing source_control_provider_type alone sends the current
// repository with it, which then names the same-named repository on the new
// provider. Whatever Cloud reads from the repository follows them.
var repositorySource = followsAttributes{"repository", "source_control_provider_type"}

// replacementKey is the private state key through which the plan for an
// existing application tells the plan for its replacement that it is one.
// Terraform plans a replacement in a second pass, from a null prior state, with
// the configuration as written rather than with lifecycle ignore_changes
// applied, and hands it the first pass's private state. Only that second pass
// sees what the create will send.
const replacementKey = "replacement"

// replacement is the value of replacementKey. ReplacedBy names the attribute
// whose change replaces the application, or is empty when something the
// provider cannot see replaces it, such as -replace or replace_triggered_by.
// SourceControlProviderType is the existing application's.
type replacement struct {
	ReplacedBy                string  `json:"replaced_by"`
	SourceControlProviderType *string `json:"source_control_provider_type"`
}

// reason says what replaces the application, to open an error.
func (r replacement) reason() string {
	if r.ReplacedBy == "" {
		return "This plan replaces the application"
	}
	return fmt.Sprintf("Changing %s replaces the application", r.ReplacedBy)
}

// privateGetter is the private state of a plan request.
type privateGetter interface {
	GetKey(context.Context, string) ([]byte, diag.Diagnostics)
}

// ModifyPlan records, in the plan for an existing application, what would
// replace it and the source control provider it has, for the second pass that
// plans the replacement. The plan modifiers of starter_kit and
// source_control_provider_type check the replacement there.
func (r *ApplicationResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() || resp.Private == nil {
		return
	}
	resp.Diagnostics.Append(markReplacement(ctx, req.Config, req.State, resp.Private)...)
}

// markReplacement records what would replace the application in state, and
// its source control provider.
func markReplacement(ctx context.Context, config tfsdk.Config, state tfsdk.State, p privateSetter) diag.Diagnostics {
	attr, diags := applicationReplacedBy(ctx, config, state)
	var provider types.String
	diags.Append(state.GetAttribute(ctx, path.Root("source_control_provider_type"), &provider)...)
	b, _ := json.Marshal(replacement{ReplacedBy: attr, SourceControlProviderType: provider.ValueStringPointer()})
	return append(diags, p.SetKey(ctx, replacementKey, b)...)
}

// replacementOf reads what replaces the application that a create replaces,
// and reports false for a new application.
func replacementOf(ctx context.Context, p privateGetter) (replacement, bool, diag.Diagnostics) {
	var r replacement
	b, diags := p.GetKey(ctx, replacementKey)
	if len(b) == 0 {
		return r, false, diags
	}
	// The value is always written by markReplacement; one that doesn't parse
	// still marks a replacement, for a reason unknown.
	_ = json.Unmarshal(b, &r)
	return r, true, diags
}

// starterKitPlanModifier refuses a different starter kit on an existing
// application, and a starter kit on the application that replaces it. A
// different starter kit used to replace the application, which destroyed it
// and its environments before Laravel Cloud checked the new kit. A
// replacement sends its starter kit when it creates the new application, and a
// starter kit needs a repository that does not exist yet, while the old
// application's repository stays, so the create fails, by default after the
// delete.
// Removing the starter kit, or setting one after an import, only records the
// value.
type starterKitPlanModifier struct{}

func (starterKitPlanModifier) Description(context.Context) string {
	return "Refuses a different starter kit on an existing application, and a starter kit on the application that replaces it."
}

func (m starterKitPlanModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (starterKitPlanModifier) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	if req.State.Raw.IsNull() {
		refuseStarterKitOnCreate(ctx, req, resp)
		return
	}
	// The plan for an existing application. Its starter kit can be the state's
	// under ignore_changes, so only the plan for a replacement checks the one
	// the create would send.
	if req.StateValue.IsNull() || req.PlanValue.IsNull() || req.PlanValue.IsUnknown() || req.PlanValue.Equal(req.StateValue) {
		return
	}
	resp.Diagnostics.AddAttributeError(req.Path, "Starter kit cannot change",
		fmt.Sprintf("This application was created from the %q starter kit, and a starter kit is used only when an application "+
			"is created. To create an application from %q, add a new laravel_cloud_application with a new repository. "+
			"To stop recording the starter kit here, remove starter_kit from the configuration.",
			req.StateValue.ValueString(), req.PlanValue.ValueString()))
}

// refuseStarterKitOnCreate refuses, in the plan for a create, a starter kit
// that Laravel Cloud would refuse: on an application that replaces an existing
// one, or with serving_mode, build_command or entrypoint.
func refuseStarterKitOnCreate(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.PlanValue.IsNull() {
		return
	}
	if req.Private == nil {
		refuseStarterKitConflicts(ctx, req, resp)
		return
	}
	r, replacing, diags := replacementOf(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	if !replacing {
		refuseStarterKitConflicts(ctx, req, resp)
		return
	}
	resp.Diagnostics.AddAttributeError(req.Path, "Starter kit cannot be set while the application is replaced",
		fmt.Sprintf("%s, and the new one would be created from the starter kit. A starter kit always creates a new "+
			"repository, and Laravel Cloud refuses one that already exists, so the create could fail. By default, "+
			"Terraform deletes the application, with its environments, before it creates the new one, so no "+
			"application would be left; with create_before_destroy, the create fails first. Remove starter_kit "+
			"from the configuration, in this change or before it, and the new application is created from the "+
			"repository instead. To create an application from a starter kit, add a new laravel_cloud_application "+
			"with a new repository.", r.reason()))
}

// refuseStarterKitConflicts refuses serving_mode, build_command and entrypoint
// next to a starter kit on a new application, which Laravel Cloud refuses when
// it creates the application. Only the create is refused: on an existing
// application each value, like the starter kit itself, may only be recorded.
// Laravel Cloud ignores a blank build_command, so only a nonblank one is
// refused. A value known only at apply passes the first plan; Terraform plans
// again with it before the create, and the check refuses it then, before
// anything is sent.
func refuseStarterKitConflicts(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.PlanValue.IsUnknown() {
		return
	}
	var conflicts []string
	for _, name := range []string{"serving_mode", "build_command", "entrypoint"} {
		var v types.String
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root(name), &v)...)
		if !v.IsNull() && !v.IsUnknown() && strings.TrimSpace(v.ValueString()) != "" {
			conflicts = append(conflicts, name)
		}
	}
	if len(conflicts) == 0 {
		return
	}
	names := strings.Join(conflicts, " and ")
	resp.Diagnostics.AddAttributeError(req.Path, "Starter kit cannot be combined with "+names,
		fmt.Sprintf("Laravel Cloud refuses %[1]s when it creates an application from a starter kit. Remove %[1]s, "+
			"or remove starter_kit to create the application from an existing repository.", names))
}

// entrypointChangeWarning warns that a new entrypoint on an existing
// application is only recorded: Laravel Cloud reads it when it creates the
// application and cannot change it afterwards. It does not replace the
// application, because that deletes its environments before Laravel Cloud checks
// the new entrypoint, so a typo would leave no application.
type entrypointChangeWarning struct{}

func (entrypointChangeWarning) Description(context.Context) string {
	return "Warns that a new entrypoint on an existing application is only recorded."
}

func (m entrypointChangeWarning) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (entrypointChangeWarning) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	// warnIfNotReported covers a value added to an existing application.
	if req.StateValue.IsNull() || req.PlanValue.IsNull() || req.PlanValue.Equal(req.StateValue) {
		return
	}
	resp.Diagnostics.AddAttributeWarning(req.Path, "New entrypoint is only recorded",
		"Laravel Cloud uses the entrypoint only when it creates an application. Unless something else in this plan replaces "+
			"the application, applying records the new entrypoint in state and changes nothing in Laravel Cloud. To change what "+
			"an application that is not PHP builds and runs, set build_command and start_command on its "+
			"laravel_cloud_environment. A PHP application keeps the entrypoint it was created with.")
}

// providerChangeOnReplacePlanModifier refuses a new source_control_provider_type
// on the application that replaces an existing one. By default, Terraform
// deletes the application before it creates the replacement, and Laravel Cloud
// checks the provider only then, so one it does not accept would leave no
// application. On its own, the provider goes with an update, which Laravel
// Cloud checks without deleting anything. Only the plan for the replacement
// sees the provider the create would send: under ignore_changes, the first pass
// has the state's.
type providerChangeOnReplacePlanModifier struct{}

func (providerChangeOnReplacePlanModifier) Description(context.Context) string {
	return "Refuses a new source control provider on the application that replaces an existing one."
}

func (m providerChangeOnReplacePlanModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (providerChangeOnReplacePlanModifier) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if !req.State.Raw.IsNull() || req.Plan.Raw.IsNull() || req.Private == nil || req.ConfigValue.IsNull() {
		return
	}
	r, replacing, diags := replacementOf(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	if !replacing {
		return
	}
	if prior := r.SourceControlProviderType; prior != nil && req.ConfigValue.Equal(types.StringValue(*prior)) {
		return
	}
	resp.Diagnostics.AddAttributeError(req.Path, "Source control provider cannot change while the application is replaced",
		fmt.Sprintf("%s, and Laravel Cloud checks source_control_provider_type only when it creates the new one. By "+
			"default, Terraform deletes the application, with its environments, before it creates the new one, so a "+
			"value Laravel Cloud does not accept would leave no application; with create_before_destroy, the create "+
			"fails first. Apply the new source_control_provider_type on its own first, which Laravel Cloud checks "+
			"without deleting anything, then replace the application. If source_control_provider_type is in "+
			"lifecycle ignore_changes, remove it from there for that apply, or the apply changes nothing.", r.reason()))
}

// applicationReplacedBy names the attribute whose change in this plan replaces
// the application, following the plan modifiers of region, serving_mode and
// root_directory, or returns "" when there is none.
func applicationReplacedBy(ctx context.Context, config tfsdk.Config, state tfsdk.State) (string, diag.Diagnostics) {
	var diags diag.Diagnostics
	values := func(name string) (configured, prior types.String) {
		diags.Append(config.GetAttribute(ctx, path.Root(name), &configured)...)
		diags.Append(state.GetAttribute(ctx, path.Root(name), &prior)...)
		return configured, prior
	}
	if configured, prior := values("region"); !configured.Equal(prior) {
		return "region", diags
	}
	if configured, prior := values("serving_mode"); !prior.IsNull() && !configured.Equal(prior) {
		return "serving_mode", diags
	}
	if configured, prior := values("root_directory"); !configured.IsNull() && !configured.IsUnknown() && !configured.Equal(prior) {
		return "root_directory", diags
	}
	return "", diags
}

// rootDirectoryPlanModifier replaces the application when root_directory is
// changed, except over a directory Laravel Cloud itself cleared, and reads it
// back when a repository change may clear it.
type rootDirectoryPlanModifier struct{}

func (rootDirectoryPlanModifier) Description(context.Context) string {
	return "Requires replacement when changed, unless Laravel Cloud cleared the configured value."
}

func (m rootDirectoryPlanModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (rootDirectoryPlanModifier) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if req.ConfigValue.IsNull() {
		// Kept from state, but a new repository may clear it, and so may a new
		// provider type, which points at the same-named repository there.
		if !req.StateValue.IsNull() && !repositorySource.keep(ctx, req.State, req.Plan, req.Config, req.ConfigValue) {
			resp.PlanValue = types.StringUnknown()
		}
		return
	}
	if req.PlanValue.Equal(req.StateValue) {
		return
	}
	if req.StateValue.IsNull() && req.Private != nil {
		b, d := req.Private.GetKey(ctx, rootDirectoryClearedKey)
		resp.Diagnostics.Append(d...)
		var cleared string
		if len(b) > 0 && json.Unmarshal(b, &cleared) == nil && cleared == req.ConfigValue.ValueString() {
			resp.Diagnostics.AddAttributeError(req.Path, "Laravel Cloud cleared root_directory", rootDirectoryClearedDetail(cleared))
			return
		}
	}
	resp.RequiresReplace = true
}

// defaultEnvironmentFromAPI is the application's default environment, which
// the API reports only when the request includes defaultEnvironment.
func defaultEnvironmentFromAPI(app *client.ApplicationData) types.String {
	if id := app.Relationships.DefaultEnvironment.RelatedID(); id != "" {
		return types.StringValue(id)
	}
	return types.StringNull()
}

func repositoryDefaultBranch(app *client.ApplicationData) types.String {
	if app.Attributes.Repository == nil {
		return types.StringNull()
	}
	return types.StringPointerValue(app.Attributes.Repository.DefaultBranch)
}

// setUnknownApplicationDetails fills in the read-only details the plan left
// unknown from an API response.
func setUnknownApplicationDetails(plan *ApplicationResourceModel, app *client.ApplicationData) {
	setUnknownStringPtrFromAPI(&plan.Framework, app.Attributes.Framework)
	setUnknownStringPtrFromAPI(&plan.Language, app.Attributes.Language)
	setUnknownStringPtrFromAPI(&plan.Notes, app.Attributes.Notes)
	setUnknownStringPtrFromAPI(&plan.SourceControlProviderType, app.Attributes.SourceControlProviderType)
	if plan.RepositoryDefaultBranch.IsUnknown() {
		plan.RepositoryDefaultBranch = repositoryDefaultBranch(app)
	}
}
