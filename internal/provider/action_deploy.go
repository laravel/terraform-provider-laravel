package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/laravel/terraform-provider-laravel/internal/client"
)

var (
	_ action.Action              = &DeployAction{}
	_ action.ActionWithConfigure = &DeployAction{}
)

// DeployAction requests a deployment of an environment. It does not wait for
// the result: Laravel Cloud runs one deployment of an environment at a time
// and cancels one that is still waiting when a newer one is requested, by a
// push for example, so waiting would fail applies whose deployment was only
// replaced.
type DeployAction struct {
	client *client.Client
}

type DeployActionModel struct {
	EnvironmentID types.String `tfsdk:"environment_id"`
}

func NewDeployAction() action.Action {
	return &DeployAction{}
}

func (a *DeployAction) Metadata(_ context.Context, req action.MetadataRequest, resp *action.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cloud_deploy"
}

func (a *DeployAction) Schema(_ context.Context, _ action.SchemaRequest, resp *action.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Deploys a Laravel Cloud environment. Needs Terraform 1.14 or later; in earlier versions, use the " +
			"laravel_cloud_deployment resource. The action requests the deployment and does not wait for it, so the " +
			"apply succeeds even if the deployment fails later. While the environment's resources (such as a cache or " +
			"database) are still provisioning, Laravel Cloud queues the deployment and starts it once they are ready. " +
			"It runs one deployment of an environment at a time, and of those still waiting it keeps only the newest. " +
			"If Laravel Cloud refuses the deployment, the apply fails, but what triggered the action was already " +
			"applied, so the next apply does not trigger it again: run it with terraform apply -invoke.",
		Attributes: map[string]schema.Attribute{
			"environment_id": schema.StringAttribute{
				Required:    true,
				Description: "Environment ID to deploy.",
			},
		},
	}
}

func (a *DeployAction) Configure(_ context.Context, req action.ConfigureRequest, resp *action.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected action configure type", fmt.Sprintf("Expected *client.Client, got: %T", req.ProviderData))
		return
	}
	a.client = c
}

func (a *DeployAction) Invoke(ctx context.Context, req action.InvokeRequest, resp *action.InvokeResponse) {
	var config DeployActionModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	deployment, queued, err := a.client.CreateDeployment(ctx, config.EnvironmentID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Error requesting deployment", err.Error())
		return
	}
	message := "Queued: it starts once the environment's resources are ready"
	if queued == nil {
		message = fmt.Sprintf("Requested deployment %s", deployment.ID)
	}
	resp.SendProgress(action.InvokeProgressEvent{Message: message})
}
