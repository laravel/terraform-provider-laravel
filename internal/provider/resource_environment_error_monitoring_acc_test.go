package provider

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

func testAccErrorMonitoringConfig(name, settings string) string {
	return fmt.Sprintf(`
resource "laravel_cloud_application" "test" {
  name       = %[1]q
  repository = %[2]q
  region     = "us-east-2"
}

resource "laravel_cloud_environment" "test" {
  application_id = laravel_cloud_application.test.id
  name           = "staging"
  branch         = %[3]q
}

resource "laravel_cloud_environment_error_monitoring" "test" {
  environment_id = laravel_cloud_environment.test.id
  %[4]s
}
`, name, testAccRepository(), testAccBranch(), settings)
}

// TestAccEnvironmentErrorMonitoring_basic changes what error reports redact.
// Each step also checks that the redactions Laravel Cloud adds plan no change.
// It then imports the settings, turns error monitoring off with one changed,
// and turns it on again. Nothing is deployed.
func TestAccEnvironmentErrorMonitoring_basic(t *testing.T) {
	name := testAccName()
	const addr = "laravel_cloud_environment_error_monitoring.test"
	update := func(checks ...plancheck.PlanCheck) resource.ConfigPlanChecks {
		return resource.ConfigPlanChecks{PreApply: append([]plancheck.PlanCheck{
			plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
		}, checks...)}
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccErrorMonitoringConfig(name, `redact_headers = ["authorization", "X-Api-Key"]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(addr, "id", "laravel_cloud_environment.test", "id"),
					resource.TestCheckResourceAttr(addr, "enabled", "true"),
					resource.TestCheckResourceAttr(addr, "capture_request_payload", "false"),
					resource.TestCheckResourceAttr(addr, "redact_headers.#", "2"),
					resource.TestCheckResourceAttr(addr, "redact_request_payload_fields.#", "0"),
					resource.TestCheckResourceAttr(addr, "redact_command_input_fields.#", "0"),
				),
			},
			{
				Config: testAccErrorMonitoringConfig(name, `capture_request_payload = true
  redact_request_payload_fields = ["tax_id"]
  redact_headers                = []
  redact_command_input_fields   = ["license"]`),
				ConfigPlanChecks: update(),
				Check:            resource.TestCheckResourceAttr(addr, "redact_headers.#", "0"),
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				Config: testAccErrorMonitoringConfig(name, `enabled = false
  redact_headers = ["X-Signature"]`),
				ConfigPlanChecks: update(plancheck.ExpectKnownValue(addr, tfjsonpath.New("capture_request_payload"), knownvalue.Bool(true))),
				Check:            resource.TestCheckResourceAttr(addr, "enabled", "false"),
			},
			{
				Config:           testAccErrorMonitoringConfig(name, `redact_headers = ["X-Signature"]`),
				ConfigPlanChecks: update(),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "enabled", "true"),
					resource.TestCheckResourceAttr(addr, "capture_request_payload", "true"),
					resource.TestCheckTypeSetElemAttr(addr, "redact_headers.*", "X-Signature"),
					resource.TestCheckTypeSetElemAttr(addr, "redact_request_payload_fields.*", "tax_id"),
					resource.TestCheckTypeSetElemAttr(addr, "redact_command_input_fields.*", "license"),
				),
			},
		},
	})
}
