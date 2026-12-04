package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func sourceControlProviderConfig(baseURL, provider string) string {
	return providerCfg(baseURL) + fmt.Sprintf(`
resource "laravel_cloud_application" "app" {
  name                         = "enterprise-app"
  repository                   = "acme/app"
  region                       = "us-east-2"
  source_control_provider_type = %q
}
`, provider)
}

// TestApplicationSourceControlProviderPlan leaves the list of source control
// providers to Laravel Cloud: a provider it accepts, such as
// github_enterprise, plans and applies, and one it does not know fails the
// apply with its message. An empty or blank value is refused at plan time.
func TestApplicationSourceControlProviderPlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	addr := "laravel_cloud_application.app"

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
			{
				Config:      sourceControlProviderConfig(baseURL, ""),
				ExpectError: regexp.MustCompile(`(?s)source_control_provider_type.*must name a source control provider`),
			},
			{
				Config:      sourceControlProviderConfig(baseURL, "   "),
				ExpectError: regexp.MustCompile(`(?s)source_control_provider_type.*must name a source control provider`),
			},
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
