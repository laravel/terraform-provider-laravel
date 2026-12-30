package provider

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/laravel/terraform-provider-laravel/internal/client"
)

var (
	_ action.Action              = &RunCommandAction{}
	_ action.ActionWithConfigure = &RunCommandAction{}
)

// RunCommandAction runs a command on an environment and waits for it to
// finish. It never shows the output, which can contain secrets.
type RunCommandAction struct {
	client *client.Client
}

type RunCommandActionModel struct {
	EnvironmentID types.String `tfsdk:"environment_id"`
	Command       types.String `tfsdk:"command"`
}

func NewRunCommandAction() action.Action {
	return &RunCommandAction{}
}

func (a *RunCommandAction) Metadata(_ context.Context, req action.MetadataRequest, resp *action.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cloud_run_command"
}

func (a *RunCommandAction) Schema(_ context.Context, _ action.SchemaRequest, resp *action.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Runs a command on a Laravel Cloud environment and waits for it to finish. Needs Terraform 1.14 or " +
			"later; in earlier versions, use the laravel_cloud_command resource. If the command fails, or takes longer " +
			"than the 30 minutes Laravel Cloud allows, the apply fails, but what triggered the action was already " +
			"applied, so the next apply does not trigger it again: run it with terraform apply -invoke. The output is " +
			"not shown, because it can contain secrets; read it with cloud command:get in the Laravel Cloud CLI. The " +
			"environment must be deployed and running, and the API token must be able to view it as well as to run " +
			"commands on it. Laravel Cloud refuses a command while a deployment is in " +
			"progress, so do not run one right after laravel_cloud_deploy: for a command that belongs to every " +
			"deployment, such as a migration, set the environment's deploy_command.",
		Attributes: map[string]schema.Attribute{
			"environment_id": schema.StringAttribute{
				Required:    true,
				Description: "Environment ID to run the command on.",
			},
			"command": schema.StringAttribute{
				Required:    true,
				Description: "The command to run. It cannot ask for input.",
				Validators:  []validator.String{stringvalidator.LengthAtLeast(1)},
			},
		},
	}
}

func (a *RunCommandAction) Configure(_ context.Context, req action.ConfigureRequest, resp *action.ConfigureResponse) {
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

func (a *RunCommandAction) Invoke(ctx context.Context, req action.InvokeRequest, resp *action.InvokeResponse) {
	var config RunCommandActionModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Following the command needs permission to view the environment, which is
	// separate from the one to run it. Find out before the command runs.
	environmentID := config.EnvironmentID.ValueString()
	if _, err := a.client.GetEnvironment(ctx, environmentID); err != nil {
		resp.Diagnostics.AddError("Error reading environment",
			fmt.Sprintf("The command was not run, because following it needs access to environment %s, which could not be "+
				"read: %s", environmentID, err))
		return
	}

	started, err := a.client.CreateCommand(ctx, environmentID, client.CreateCommandRequest{
		Command: config.Command.ValueString(),
	})
	if err != nil {
		resp.Diagnostics.AddError("Error running command", err.Error())
		return
	}
	resp.SendProgress(action.InvokeProgressEvent{Message: fmt.Sprintf("Running command %s", started.ID)})

	command, err := waitForCommand(ctx, a.client, started.ID)
	if err != nil {
		resp.Diagnostics.AddError("Could not confirm that the command finished",
			fmt.Sprintf("Laravel Cloud accepted the command as %s, but waiting for it to finish failed: %s. It may still be "+
				"running, so check it with cloud command:get %[1]s before running it again.", started.ID, err))
		return
	}
	// The status says whether the command ran, and the exit code whether it
	// succeeded.
	code := command.Attributes.ExitCode
	if command.Attributes.Status == commandNotRun || code != nil && *code != 0 {
		result := "failed"
		if reason := command.Attributes.FailureReason; reason != nil && *reason != "" {
			result += ": " + *reason
		}
		resp.Diagnostics.AddError("Command failed",
			fmt.Sprintf("Command %s %s. Read its output with cloud command:get %[1]s.", started.ID, result))
		return
	}
	resp.SendProgress(action.InvokeProgressEvent{Message: fmt.Sprintf("Command %s succeeded", started.ID)})
}

// The statuses of a command that has finished: it ran to its end, or it could
// not.
const (
	commandRan    = "command.success"
	commandNotRun = "command.failure"
)

// commandPollInterval is how often waitForCommand checks a command. Tests
// shorten it.
var commandPollInterval = 5 * time.Second

// commandPollAttempts covers the 30 minutes a command may run, and some time
// for it to start.
const commandPollAttempts = 420

var errCommandNotFinished = errors.New("the command has not finished")

func waitForCommand(ctx context.Context, c *client.Client, id string) (*client.CommandData, error) {
	var command *client.CommandData
	err := client.RetryOnConflict(ctx, commandPollAttempts, commandPollInterval, func() error {
		var err error
		if command, err = c.GetCommandResult(ctx, id); err != nil {
			return err
		}
		if s := command.Attributes.Status; s != commandRan && s != commandNotRun {
			return errCommandNotFinished
		}
		return nil
	}, func(err error) bool { return errors.Is(err, errCommandNotFinished) })
	return command, err
}
