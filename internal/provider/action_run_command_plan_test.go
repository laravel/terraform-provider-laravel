package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func runCommandActionConfig(baseURL, value string) string {
	return providerCfg(baseURL) + appEnvStack + fmt.Sprintf(`
resource "terraform_data" "trigger" {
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
    environment_id = laravel_cloud_environment.env.id
    command        = "php artisan app:sync %[1]s"
  }
}
`, value)
}

// TestRunCommandActionPlan: a trigger runs the command once. When the command
// fails so does the apply, but the change that triggered it is kept, so the
// next apply has nothing to do and does not run it again.
func TestRunCommandActionPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	exitWith := func(code int) func() {
		return func() {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.commandResult = map[string]any{"status": "command.success", "exit_code": code}
		}
	}
	ran := func(want ...string) resource.TestCheckFunc {
		return func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			got := map[string]int{}
			for _, c := range f.objects["command"] {
				got[c["command"].(string)]++
			}
			for _, c := range want {
				if got[c] != 1 {
					return fmt.Errorf("commands run: %v, want each of %q once", got, want)
				}
			}
			if len(got) != len(want) {
				return fmt.Errorf("commands run: %v, want only %q", got, want)
			}
			return nil
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		TerraformVersionChecks:   requireActions,
		Steps: []resource.TestStep{
			{
				PreConfig: exitWith(0),
				Config:    runCommandActionConfig(baseURL, "one"),
				Check:     ran("php artisan app:sync one"),
			},
			{
				Config:           runCommandActionConfig(baseURL, "one"),
				ConfigPlanChecks: planNothing(),
				Check:            ran("php artisan app:sync one"),
			},
			{
				PreConfig:   exitWith(1),
				Config:      runCommandActionConfig(baseURL, "two"),
				ExpectError: regexp.MustCompile(`Command failed`),
			},
			{
				Config:           runCommandActionConfig(baseURL, "two"),
				ConfigPlanChecks: planNothing(),
				Check:            ran("php artisan app:sync one", "php artisan app:sync two"),
			},
		},
	})
}
