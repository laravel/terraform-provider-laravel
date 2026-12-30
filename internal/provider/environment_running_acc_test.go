package provider

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// running stops and starts an environment. Starting deploys it, and
// the environment reports itself running only once that deployment succeeds,
// so the apply waits for it and the next plan is empty. Once it runs again, a
// command runs on it, which reuses the deployed environment rather than
// deploying another.
func TestAccEnvironment_running(t *testing.T) {
	name := testAccName()
	const env = "laravel_cloud_environment.test"
	const command = "laravel_cloud_command.test"
	var envID, deploymentID, commandID string

	// A command runs after the create returns, so the test waits for it to
	// finish, and requires it to succeed with the version in its output.
	waitForCommand := func(id string) error {
		for start := time.Now(); ; time.Sleep(5 * time.Second) {
			c, err := testAccClient().GetCommand(context.Background(), id)
			if err != nil {
				return err
			}
			switch c.Attributes.Status {
			case "command.success":
				if c.Attributes.Output == nil || !strings.Contains(*c.Attributes.Output, "Laravel Framework") {
					return fmt.Errorf("command %s succeeded without the version in its output: %v", id, c.Attributes.Output)
				}
				return nil
			case "command.failure":
				return fmt.Errorf("command %s failed: %+v", id, c.Attributes)
			}
			if time.Since(start) > 5*time.Minute {
				return fmt.Errorf("command %s did not finish in 5 minutes: status %q", id, c.Attributes.Status)
			}
		}
	}

	// The first deployment must be done before the environment is stopped:
	// stopping cancels a deployment in progress, or refuses once it is too
	// far along.
	waitForDeployment := func() {
		for start := time.Now(); ; time.Sleep(15 * time.Second) {
			d, err := testAccClient().GetDeployment(context.Background(), deploymentID)
			if err == nil && (d.Attributes.Status == "deployment.succeeded" || strings.HasSuffix(d.Attributes.Status, "failed")) {
				return
			}
			if time.Since(start) > 20*time.Minute {
				t.Fatalf("deployment %s did not finish in 20 minutes (err: %v)", deploymentID, err)
			}
		}
	}
	apiStatus := func(want string) resource.TestCheckFunc {
		return func(*terraform.State) error {
			e, err := testAccClient().GetEnvironment(context.Background(), envID)
			if err != nil {
				return err
			}
			if e.Attributes.Status != want {
				return fmt.Errorf("API status = %q, want %q", e.Attributes.Status, want)
			}
			return nil
		}
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		TerraformVersionChecks:   requireActions,
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccEnvironmentRunningConfig(name, ""),
				Check: func(s *terraform.State) error {
					envID = s.RootModule().Resources[env].Primary.ID
					deploymentID = s.RootModule().Resources["laravel_cloud_deployment.test"].Primary.ID
					return nil
				},
			},
			{
				PreConfig: waitForDeployment,
				Config:    testAccEnvironmentRunningConfig(name, "running = false"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(env, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(env, "running", "false"),
					resource.TestCheckResourceAttr(env, "status", "stopped"),
					apiStatus("stopped"),
				),
			},
			{
				Config: testAccEnvironmentRunningConfig(name, "running = true"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(env, "running", "true"),
					apiStatus("running"),
				),
			},
			{
				Config:           testAccEnvironmentRunningConfig(name, "running = true"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			// The running environment also takes a command, which runs on
			// its own after the create.
			{
				Config: testAccEnvironmentRunningConfig(name, "running = true") + testAccCommandConfig,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(command, "command", "php artisan --version"),
					resource.TestCheckResourceAttrSet(command, "status"),
					func(s *terraform.State) error {
						commandID = s.RootModule().Resources[command].Primary.ID
						return waitForCommand(commandID)
					},
				),
			},
			// The next plan refreshes the finished command and runs nothing
			// again.
			{
				Config:           testAccEnvironmentRunningConfig(name, "running = true") + testAccCommandConfig,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPtr(command, "id", &commandID),
					resource.TestCheckResourceAttr(command, "status", "command.success"),
					resource.TestCheckResourceAttr(command, "exit_code", "0"),
					resource.TestMatchResourceAttr(command, "output", regexp.MustCompile(`Laravel Framework`)),
				),
			},
			// The action waits for its command, and fails when the command does.
			{
				Config: testAccEnvironmentRunningConfig(name, "running = true") + testAccCommandConfig +
					testAccRunCommandActionConfig("php artisan about"),
				Check: func(*terraform.State) error {
					commands, err := testAccClient().ListCommands(context.Background(), envID)
					if err != nil {
						return err
					}
					for _, c := range commands {
						if c.Attributes.Command != "php artisan about" || c.Attributes.Status != "command.success" || c.Attributes.Output == nil {
							continue
						}
						// What the action reads leaves the output out.
						result, err := testAccClient().GetCommandResult(context.Background(), c.ID)
						if err != nil {
							return err
						}
						if a := result.Attributes; a.Output != nil || a.Status != "command.success" || a.ExitCode == nil {
							return fmt.Errorf("result of command %s: status %q, exit code %v, has output: %v", c.ID, a.Status, a.ExitCode, a.Output != nil)
						}
						return nil
					}
					return fmt.Errorf("no finished command of the action among the %d of environment %s", len(commands), envID)
				},
			},
			{
				Config: testAccEnvironmentRunningConfig(name, "running = true") + testAccCommandConfig +
					testAccRunCommandActionConfig("exit 3"),
				ExpectError: regexp.MustCompile(`Command failed`),
			},
		},
	})
}

// testAccCommandConfig runs a command on the test environment.
const testAccCommandConfig = `
resource "laravel_cloud_command" "test" {
  environment_id = laravel_cloud_environment.test.id
  command        = "php artisan --version"
}
`

func testAccEnvironmentRunningConfig(name, running string) string {
	return fmt.Sprintf(`
resource "laravel_cloud_application" "test" {
  name       = %[1]q
  repository = %[2]q
  region     = "us-east-2"
}

# Not "production": the API refuses to delete an application's production
# environment.
resource "laravel_cloud_environment" "test" {
  application_id = laravel_cloud_application.test.id
  name           = "staging"
  branch         = %[3]q
  %[4]s
}

# Only a deployed environment can be stopped.
resource "laravel_cloud_deployment" "test" {
  environment_id = laravel_cloud_environment.test.id
}
`, name, testAccRepository(), testAccBranch(), running)
}

// testAccRunCommandActionConfig runs a command through the action, again
// whenever the command changes.
func testAccRunCommandActionConfig(command string) string {
	return fmt.Sprintf(`
resource "terraform_data" "run" {
  input = %[1]q

  lifecycle {
    action_trigger {
      events  = [after_create, after_update]
      actions = [action.laravel_cloud_run_command.test]
    }
  }
}

action "laravel_cloud_run_command" "test" {
  config {
    environment_id = laravel_cloud_environment.test.id
    command        = %[1]q
  }
}
`, command)
}
