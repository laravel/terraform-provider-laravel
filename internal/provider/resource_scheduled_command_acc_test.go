package provider

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

// TestAccScheduledCommand_basic creates a scheduled command on an instance,
// changes its schedule in place, clears its name and imports it.
func TestAccScheduledCommand_basic(t *testing.T) {
	name := testAccName()
	const addr = "laravel_cloud_scheduled_command.test"
	var commandID string

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			if commandID == "" {
				return nil
			}
			_, err := testAccClient().GetScheduledCommand(context.Background(), commandID)
			if client.IsNotFound(err) {
				return nil
			}
			return fmt.Errorf("scheduled command %s still exists after destroy (err: %v)", commandID, err)
		},
		Steps: []resource.TestStep{
			{
				Config: testAccScheduledCommandConfig(name, `name = "Nightly reports"`, "0 3 * * *"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "name", "Nightly reports"),
					resource.TestCheckResourceAttr(addr, "command", "php artisan inspire"),
					resource.TestCheckResourceAttr(addr, "schedule", "0 3 * * *"),
					resource.TestCheckResourceAttrSet(addr, "created_at"),
					func(s *terraform.State) error {
						commandID = s.RootModule().Resources[addr].Primary.ID
						return nil
					},
				),
			},
			{
				Config: testAccScheduledCommandConfig(name, `name = "Nightly reports"`, "@hourly"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "schedule", "@hourly"),
					resource.TestCheckResourceAttrPtr(addr, "id", &commandID),
				),
			},
			{
				Config: testAccScheduledCommandConfig(name, "", "@hourly"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(addr, "name"),
					func(*terraform.State) error {
						cmd, err := testAccClient().GetScheduledCommand(context.Background(), commandID)
						if err != nil {
							return err
						}
						if cmd.Attributes.Name != nil && *cmd.Attributes.Name != "" {
							return fmt.Errorf("the name was not cleared: Laravel Cloud reports %q", *cmd.Attributes.Name)
						}
						return nil
					},
				),
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

func testAccScheduledCommandConfig(name, nameLine, schedule string) string {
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
}

resource "laravel_cloud_instance" "test" {
  environment_id = laravel_cloud_environment.test.id
  name           = %[1]q
  size           = "flex-512mb"
  scaling_type   = "none"
  min_replicas   = 1
  max_replicas   = 1
  # Laravel Cloud refuses scheduled commands on a service instance that
  # scales to zero with the app.
  sleep_with_app = false
}
`, name, testAccRepository(), testAccBranch()) + fmt.Sprintf(`
resource "laravel_cloud_scheduled_command" "test" {
  instance_id = laravel_cloud_instance.test.id
  %s
  command     = "php artisan inspire"
  schedule    = %q
}
`, nameLine, schedule)
}
