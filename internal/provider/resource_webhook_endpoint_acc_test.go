package provider

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

// TestAccWebhookEndpoint_basic creates a webhook, changes it in place, which
// keeps its secret, and imports it. Nothing is deployed, so nothing is sent
// to its URL.
func TestAccWebhookEndpoint_basic(t *testing.T) {
	name := testAccName()
	const addr = "laravel_cloud_webhook_endpoint.test"
	var secret string

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccWebhookEndpointConfig(name, "first", `["deployment.succeeded", "deployment.failed"]`, true),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(addr, "environment_id", "laravel_cloud_environment.test", "id"),
					resource.TestCheckResourceAttr(addr, "events.#", "2"),
					resource.TestCheckResourceAttr(addr, "enabled", "true"),
					resource.TestCheckResourceAttrWith(addr, "secret", func(value string) error {
						if value == "" {
							return fmt.Errorf("the create returned no secret")
						}
						secret = value
						return nil
					}),
				),
			},
			{
				Config: testAccWebhookEndpointConfig(name, "second", `["deployment.live", "deployment.post_deploy_failed", "deployment.failed"]`, false),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "url", "https://example.com/second"),
					resource.TestCheckResourceAttr(addr, "events.#", "3"),
					resource.TestCheckResourceAttr(addr, "enabled", "false"),
					resource.TestCheckResourceAttrWith(addr, "secret", func(value string) error {
						if value != secret {
							return fmt.Errorf("the update changed the secret in state")
						}
						return nil
					}),
				),
			},
			{
				ResourceName:            addr,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"secret"},
			},
		},
	})
}

func testAccWebhookEndpointConfig(name, path, events string, enabled bool) string {
	return fmt.Sprintf(`
resource "laravel_cloud_application" "test" {
  name       = %[1]q
  repository = %[2]q
  region     = "us-east-2"
}

resource "laravel_cloud_environment" "test" {
  application_id = laravel_cloud_application.test.id
  name           = "production"
  branch         = %[3]q
}

resource "laravel_cloud_webhook_endpoint" "test" {
  environment_id = laravel_cloud_environment.test.id
  url            = "https://example.com/%[4]s"
  events         = %[5]s
  enabled        = %[6]t
}
`, name, testAccRepository(), testAccBranch(), path, events, enabled)
}
