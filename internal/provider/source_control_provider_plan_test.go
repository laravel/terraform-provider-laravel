package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

func sourceControlProviderConfig(baseURL, provider string) string {
	return sourceControlProviderAppConfig(baseURL, "us-east-2", provider, "")
}

func sourceControlProviderAppConfig(baseURL, region, provider, extra string) string {
	return providerCfg(baseURL) + fmt.Sprintf(`
resource "laravel_cloud_application" "app" {
  name                         = "enterprise-app"
  repository                   = "acme/app"
  region                       = %q
  source_control_provider_type = %q
%s
}
`, region, provider, extra)
}

// TestApplicationSourceControlProviderPlan leaves the list of source control
// providers to Laravel Cloud: a provider it accepts, such as
// github_enterprise, plans and applies, and one it does not know fails the
// apply with its message. An empty value, or one with whitespace, is refused
// at plan time: Laravel Cloud trims the value and reports it trimmed, so a
// padded one would show a change on every plan.
func TestApplicationSourceControlProviderPlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	addr := "laravel_cloud_application.app"
	refused := regexp.MustCompile(`(?s)source_control_provider_type.*must name a source control provider`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: sourceControlProviderConfig(baseURL, "github_enterprise"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "source_control_provider_type", "github_enterprise"),
					resource.TestCheckResourceAttr(addr, "repository", "acme/app"),
				),
			},
			{
				Config:   sourceControlProviderConfig(baseURL, "github_enterprise"),
				PlanOnly: true,
			},
			{Config: sourceControlProviderConfig(baseURL, ""), ExpectError: refused},
			{Config: sourceControlProviderConfig(baseURL, "   "), ExpectError: refused},
			{Config: sourceControlProviderConfig(baseURL, " github_enterprise "), ExpectError: refused},
			{
				Config:      sourceControlProviderConfig(baseURL, "subversion"),
				ExpectError: regexp.MustCompile(`(?s)status 422.*The\s+selected\s+source\s+control\s+provider\s+type\s+is\s+invalid`),
			},
			// The refused change left the application as it was.
			{
				Config:   sourceControlProviderConfig(baseURL, "github_enterprise"),
				PlanOnly: true,
			},
		},
	})
}

// TestApplicationSourceControlProviderReplacementPlan refuses a new source
// control provider in the same plan as a change that replaces the
// application. Terraform deletes the application before it creates the
// replacement, and Laravel Cloud checks the provider only then, so one it does
// not accept would leave no application at all.
func TestApplicationSourceControlProviderReplacementPlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	addr := "laravel_cloud_application.app"
	process := `  serving_mode = "process"`
	refused := func(attr string) *regexp.Regexp {
		return regexp.MustCompile(`(?s)Source control provider cannot change.*Changing\s+` + attr + `\s+replaces`)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: sourceControlProviderAppConfig(baseURL, "us-east-2", "github", process)},
			{
				Config:      sourceControlProviderAppConfig(baseURL, "eu-west-1", "subversion", process),
				ExpectError: refused("region"),
			},
			{
				Config:      sourceControlProviderAppConfig(baseURL, "us-east-2", "gitlab", `  serving_mode = "static"`),
				ExpectError: refused("serving_mode"),
			},
			{
				Config:      sourceControlProviderAppConfig(baseURL, "us-east-2", "gitlab", process+"\n  root_directory = \"apps/web\""),
				ExpectError: refused("root_directory"),
			},
			// Nothing was deleted.
			{
				Config:           sourceControlProviderAppConfig(baseURL, "us-east-2", "github", process),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			// On its own, the provider changes in place, where a value Laravel
			// Cloud refuses leaves the application as it was.
			{
				Config: sourceControlProviderAppConfig(baseURL, "us-east-2", "gitlab", process),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
				}},
			},
			// A replacement that keeps the provider goes ahead.
			{
				Config: sourceControlProviderAppConfig(baseURL, "eu-west-1", "gitlab", process),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroyBeforeCreate),
				}},
			},
			{
				Config:           sourceControlProviderAppConfig(baseURL, "eu-west-1", "gitlab", process),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
	})
}
