package provider

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/laravel/terraform-provider-laravel/internal/client"
)

// TestRunCommandAction: the action waits for the command, reports how it ended,
// and never shows what it printed.
func TestRunCommandAction(t *testing.T) {
	const output = "printed by the command"
	for name, tc := range map[string]struct {
		cannotView bool           // the token can't view the environment
		result     map[string]any // what the finished command reports
		refuse     string
		timeout    time.Duration
		// wantError holds what the error must say; empty means no error.
		wantError    []string
		wantProgress []string
	}{
		"succeeds": {
			result:       map[string]any{"status": "command.success", "exit_code": 0, "output": output},
			wantProgress: []string{"Running command command-1", "Command command-1 succeeded"},
		},
		"prints more than a response can hold": {
			result:       map[string]any{"status": "command.success", "exit_code": 0, "output": strings.Repeat(output, 500_000)},
			wantProgress: []string{"Running command command-1", "Command command-1 succeeded"},
		},
		"fails": {
			result:       map[string]any{"status": "command.success", "exit_code": 1, "output": output},
			wantError:    []string{"Command failed", "command-1 failed.", "cloud command:get command-1"},
			wantProgress: []string{"Running command command-1"},
		},
		"takes too long": {
			result:       map[string]any{"status": "command.failure", "failure_reason": "Command took longer than 30 minutes", "output": output},
			wantError:    []string{"Command failed", "command-1 failed: Command took longer than 30 minutes."},
			wantProgress: []string{"Running command command-1"},
		},
		"cannot be followed": {
			cannotView: true,
			result:     map[string]any{"status": "command.success", "exit_code": 0},
			wantError:  []string{"Error reading environment", "The command was not run", "needs access to environment env-1"},
		},
		"refused": {
			refuse:    "The environment has no active deployment.",
			wantError: []string{"Error running command", "The environment has no active deployment."},
		},
		"interrupted": {
			timeout:      100 * time.Millisecond, // stays pending
			wantError:    []string{"Could not confirm that the command finished", "accepted the command as command-1", "may still be running", "cloud command:get command-1"},
			wantProgress: []string{"Running command command-1"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			f.commandResult, f.refuseCommand = tc.result, tc.refuse
			if !tc.cannotView {
				f.envs["env-1"] = &client.EnvironmentData{ID: "env-1"}
			}

			ctx := context.Background()
			if tc.timeout > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, tc.timeout)
				defer cancel()
			}

			a := &RunCommandAction{client: client.NewClient("test-token", client.WithBaseURL(baseURL))}
			var schema action.SchemaResponse
			a.Schema(ctx, action.SchemaRequest{}, &schema)
			req := action.InvokeRequest{Config: tfsdk.Config{
				Schema: schema.Schema,
				Raw: tftypes.NewValue(schema.Schema.Type().TerraformType(ctx), map[string]tftypes.Value{
					"environment_id": tftypes.NewValue(tftypes.String, "env-1"),
					"command":        tftypes.NewValue(tftypes.String, "php artisan about"),
				}),
			}}
			var progress []string
			resp := action.InvokeResponse{SendProgress: func(e action.InvokeProgressEvent) { progress = append(progress, e.Message) }}
			a.Invoke(ctx, req, &resp)

			var said strings.Builder
			for _, d := range resp.Diagnostics {
				said.WriteString(d.Summary() + "\n" + d.Detail() + "\n")
			}
			if got := resp.Diagnostics.HasError(); got != (len(tc.wantError) > 0) {
				t.Fatalf("error = %v, want %v:\n%s", got, !got, said.String())
			}
			for _, want := range tc.wantError {
				if !strings.Contains(said.String(), want) {
					t.Errorf("error does not say %q:\n%s", want, said.String())
				}
			}
			if got, want := strings.Join(progress, "\n"), strings.Join(tc.wantProgress, "\n"); got != want {
				t.Errorf("progress:\n%s\nwant:\n%s", got, want)
			}
			if ran := len(f.objects["command"]) > 0; ran != (len(tc.wantProgress) > 0) {
				t.Errorf("ran the command = %v", ran)
			}
			if strings.Contains(said.String()+strings.Join(progress, "\n"), output) {
				t.Errorf("the command's output is shown:\n%s", said.String())
			}
		})
	}
}
