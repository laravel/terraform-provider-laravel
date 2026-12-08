package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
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

// replaceTriggeredConfig is an application that replace_triggered_by replaces
// when laravel_cloud_application.other gets a new name.
func replaceTriggeredConfig(baseURL, otherName, provider, extra string) string {
	return providerCfg(baseURL) + fmt.Sprintf(`
resource "laravel_cloud_application" "other" {
  name       = %q
  repository = "acme/other"
  region     = "us-east-2"
}

resource "laravel_cloud_application" "app" {
  name                         = "enterprise-app"
  repository                   = "acme/app"
  region                       = "us-east-2"
  source_control_provider_type = %q
%s

  lifecycle {
    replace_triggered_by = [laravel_cloud_application.other.name]
  }
}
`, otherName, provider, extra)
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

// TestApplicationSourceControlProviderReplacementAsWrittenPlan checks the
// provider a replacement would send. Terraform creates the replacement from
// the configuration as written, so lifecycle ignore_changes does not hide a
// new provider there, and replace_triggered_by, like -replace, replaces the
// application without a change the provider can name.
func TestApplicationSourceControlProviderReplacementAsWrittenPlan(t *testing.T) {
	addr := "laravel_cloud_application.app"
	replaced := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
		plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroyBeforeCreate),
	}}

	t.Run("ignore_changes", func(t *testing.T) {
		f, baseURL := newFakeCloud(t)
		ignored := "  lifecycle {\n    ignore_changes = [source_control_provider_type]\n  }"

		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{Config: sourceControlProviderAppConfig(baseURL, "us-east-2", "github", "")},
				{
					Config: sourceControlProviderAppConfig(baseURL, "eu-west-1", "subversion", ignored),
					// The way out has to work under ignore_changes too.
					ExpectError: regexp.MustCompile(`(?s)Source control provider cannot change.*Changing\s+region\s+replaces.*remove\s+it\s+from\s+there\s+for\s+that\s+apply`),
				},
				// Nothing was deleted.
				{
					Config:           sourceControlProviderAppConfig(baseURL, "us-east-2", "github", ""),
					ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
					Check: func(*terraform.State) error {
						f.mu.Lock()
						defer f.mu.Unlock()
						if len(f.apps) != 1 || len(f.appCreates) != 1 {
							return fmt.Errorf("want 1 application, created once; have %d applications, %d creates", len(f.apps), len(f.appCreates))
						}
						return nil
					},
				},
				// The way out: the new provider on its own, outside
				// ignore_changes, then the replacement with it.
				{
					Config: sourceControlProviderAppConfig(baseURL, "us-east-2", "gitlab", ""),
					ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					}},
				},
				{
					Config:           sourceControlProviderAppConfig(baseURL, "eu-west-1", "gitlab", ignored),
					ConfigPlanChecks: replaced,
				},
			},
		})
	})

	t.Run("replace_triggered_by", func(t *testing.T) {
		_, baseURL := newFakeCloud(t)

		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_2_0)},
			Steps: []resource.TestStep{
				{Config: replaceTriggeredConfig(baseURL, "other-app", "github", "")},
				{
					Config:      replaceTriggeredConfig(baseURL, "renamed-app", "gitlab", ""),
					ExpectError: regexp.MustCompile(`(?s)Source control provider cannot change.*This\s+plan\s+replaces`),
				},
				{
					Config:           replaceTriggeredConfig(baseURL, "renamed-app", "github", ""),
					ConfigPlanChecks: replaced,
				},
			},
		})
	})
}
