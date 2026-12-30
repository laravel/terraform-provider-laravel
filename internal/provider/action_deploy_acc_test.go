package provider

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// TestAccDeployAction_basic triggers the action as the example in the
// documentation does, and counts the deployments the API then has: one for the
// apply that creates everything, one more for a changed variable, and none for
// an apply without changes.
//
// It does not wait for the deployments to finish, as the action does not.
func TestAccDeployAction_basic(t *testing.T) {
	name := testAccName()
	deployments := func(want int) resource.TestCheckFunc {
		return func(s *terraform.State) error {
			envID := s.RootModule().Resources["laravel_cloud_environment.test"].Primary.ID
			got, err := testAccClient().ListDeployments(context.Background(), envID)
			if err != nil {
				return err
			}
			if len(got) != want {
				return fmt.Errorf("want %d deployments of environment %s, Cloud has %d", want, envID, len(got))
			}
			return nil
		}
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		TerraformVersionChecks:   requireActions,
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: testAccDeployActionConfig(name, "first"), Check: deployments(1)},
			{Config: testAccDeployActionConfig(name, "second"), Check: deployments(2)},
			{
				Config:           testAccDeployActionConfig(name, "second"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            deployments(2),
			},
		},
	})
}

func testAccDeployActionConfig(name, variable string) string {
	return fmt.Sprintf(`
resource "laravel_cloud_application" "test" {
  name       = %[1]q
  repository = %[2]q
  region     = "us-east-2"
}

# Not "production": the API refuses to delete an application's production
# environment. A push to the branch must not add a deployment to the count.
resource "laravel_cloud_environment" "test" {
  application_id      = laravel_cloud_application.test.id
  name                = "staging"
  branch              = %[3]q
  uses_push_to_deploy = false
}

resource "laravel_cloud_environment_variables" "test" {
  environment_id = laravel_cloud_environment.test.id
  variables      = { DEPLOY_ACTION_TEST = %[4]q }
}

resource "terraform_data" "deploy" {
  lifecycle {
    replace_triggered_by = [
      laravel_cloud_environment.test,
      laravel_cloud_environment_variables.test,
    ]

    action_trigger {
      events  = [after_create]
      actions = [action.laravel_cloud_deploy.test]
    }
  }
}

action "laravel_cloud_deploy" "test" {
  config {
    environment_id = laravel_cloud_environment.test.id
  }
}
`, name, testAccRepository(), testAccBranch(), variable)
}
