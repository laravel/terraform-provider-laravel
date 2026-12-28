package provider

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// TestAccOrganizationSubdomain_basic has an environment serve a subdomain of a
// domain whose DNS Laravel Cloud hosts, makes it the primary domain in the same
// apply, and redirects another subdomain to it. Turning its wildcard on gives
// it another domain, which the redirect and the primary domain follow. Once it
// is no longer primary it moves to another environment, which keeps its domain,
// and the other subdomain is served by the environment it left.
func TestAccOrganizationSubdomain_basic(t *testing.T) {
	zone := testAccFixture(t, "LARAVEL_CLOUD_TEST_ORGANIZATION_DOMAIN")
	name := testAccName()
	const (
		app, redirect = "laravel_cloud_organization_subdomain.app", "laravel_cloud_organization_subdomain.redirect"
		primaryAddr   = "laravel_cloud_environment_primary_domain.test"
		primary       = `
resource "laravel_cloud_environment_primary_domain" "test" {
  environment_id = laravel_cloud_environment.test.id
  domain_id      = laravel_cloud_organization_subdomain.app.domain_id
}
`
		onTest, onOther = "environment_id = laravel_cloud_environment.test.id", "environment_id = laravel_cloud_environment.other.id"
		toApp           = "redirect_domain_id = laravel_cloud_organization_subdomain.app.domain_id"
	)
	importID := func(addr string) resource.ImportStateIdFunc {
		return func(s *terraform.State) (string, error) {
			r := s.RootModule().Resources[addr].Primary
			return r.Attributes["organization_domain_id"] + ":" + r.ID, nil
		}
	}
	var domainID string
	// verified checks that Laravel Cloud verified the subdomain and serves it
	// from the environment, with another domain_id than before or the same one.
	verified := func(environment string, wildcard, newDomain bool) resource.TestCheckFunc {
		return func(s *terraform.State) error {
			attrs := s.RootModule().Resources[app].Primary.Attributes
			if (attrs["domain_id"] != domainID) != newDomain {
				return fmt.Errorf("domain_id went from %q to %q, want it to change: %t", domainID, attrs["domain_id"], newDomain)
			}
			domainID = attrs["domain_id"]
			d, err := testAccClient().GetDomain(context.Background(), domainID)
			if err != nil {
				return err
			}
			if d.Attributes.HostnameStatus != "verified" || d.Attributes.WildcardEnabled != wildcard || d.Attributes.Name != name+"."+zone {
				return fmt.Errorf("the API reports %+v, want it verified, with wildcard %t", d.Attributes, wildcard)
			}
			return resource.TestCheckResourceAttrPair(app, "environment_id", environment, "id")(s)
		}
	}
	isPrimary := func(s *terraform.State) error {
		envID := s.RootModule().Resources["laravel_cloud_environment.test"].Primary.ID
		got, err := testAccClient().GetPrimaryDomain(context.Background(), envID)
		if err != nil {
			return err
		}
		if got.RelatedID() != domainID {
			return fmt.Errorf("the primary domain is %q, want %q", got.RelatedID(), domainID)
		}
		return nil
	}
	follows := resource.ComposeAggregateTestCheckFunc(
		resource.TestCheckResourceAttrPair(redirect, "redirect_domain_id", app, "domain_id"),
		resource.TestCheckNoResourceAttr(redirect, "domain_id"),
	)

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccOrganizationSubdomainConfig(name, zone, onTest, toApp) + primary,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(app, "name", name+"."+zone),
					verified("laravel_cloud_environment.test", false, true), isPrimary, follows,
				),
			},
			{
				ResourceName:            app,
				ImportState:             true,
				ImportStateIdFunc:       importID(app),
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"wait_for_verification", "verification_timeout"},
			},
			{
				ResourceName:      redirect,
				ImportState:       true,
				ImportStateIdFunc: importID(redirect),
				ImportStateVerify: true,
			},
			{
				Config: testAccOrganizationSubdomainConfig(name, zone, onTest+"\n  wildcard = true", toApp) + primary,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(app, plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction(redirect, plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction(primaryAddr, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					verified("laravel_cloud_environment.test", true, true), isPrimary, follows,
				),
			},
			{
				// Clears the primary domain, which the next step needs.
				Config: testAccOrganizationSubdomainConfig(name, zone, onTest+"\n  wildcard = true", toApp),
			},
			{
				Config: testAccOrganizationSubdomainConfig(name, zone, onOther+"\n  wildcard = true", onTest),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(app, plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction(redirect, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					verified("laravel_cloud_environment.other", true, false),
					resource.TestCheckResourceAttrPair(redirect, "environment_id", "laravel_cloud_environment.test", "id"),
					resource.TestCheckResourceAttrSet(redirect, "domain_id"),
				),
			},
		},
	})
}

func testAccOrganizationSubdomainConfig(name, zone, app, redirect string) string {
	return testAccApplicationConfig(name) + fmt.Sprintf(`
# Not "production": the API refuses to delete an application's production
# environment.
resource "laravel_cloud_environment" "test" {
  application_id = laravel_cloud_application.test.id
  name           = "staging"
  branch         = %[3]q
}

resource "laravel_cloud_environment" "other" {
  application_id = laravel_cloud_application.test.id
  name           = "other"
  branch         = %[3]q
}

data "laravel_cloud_organization_domains" "test" {
  name = %[2]q
}

locals {
  domain_id = one([for d in data.laravel_cloud_organization_domains.test.domains : d.id if d.name == %[2]q])
}

resource "laravel_cloud_organization_subdomain" "app" {
  organization_domain_id = local.domain_id
  subdomain              = %[1]q
  wait_for_verification  = true
  verification_timeout   = 15
  %[4]s
}

resource "laravel_cloud_organization_subdomain" "redirect" {
  organization_domain_id = local.domain_id
  subdomain              = "%[1]s-old"
  %[5]s
}
`, name, zone, testAccBranch(), app, redirect)
}
