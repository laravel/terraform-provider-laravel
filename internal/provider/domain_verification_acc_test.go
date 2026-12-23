package provider

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// wait_for_verification asks Cloud to check the domain's records once
// a minute until it verifies. Nothing creates this domain's records, so it
// cannot verify: the apply waits out verification_timeout, keeps the domain
// with its pending statuses, and the next plan is empty. An import then reads
// www_redirect and wildcard_enabled back, and verification_method, which an
// unverified domain can change too, updates it in place.
func TestAccDomain_waitForVerification(t *testing.T) {
	name := testAccName()
	// Cloud answers a domain under example.com with a 302 instead of creating
	// it, so the test needs a real zone. Nothing verifies records under it.
	zone := testAccFixture(t, "LARAVEL_CLOUD_TEST_DOMAIN_ZONE")
	const addr = "laravel_cloud_domain.test"
	var started time.Time

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				PreConfig: func() { started = time.Now() },
				Config:    testAccDomainWaitConfig(name, zone, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "hostname_status", "pending"),
					resource.TestCheckResourceAttrSet(addr, "action_required"),
					resource.TestCheckResourceAttr(addr, "www_dns_records.origin.name", "www."+name+"."+zone),
					resource.TestCheckResourceAttr(addr, "wildcard_dns_records.origin.name", "*."+name+"."+zone),
					// One check right away and one a minute later.
					func(*terraform.State) error {
						if d := time.Since(started); d < time.Minute {
							return fmt.Errorf("apply took %s; it should have waited a minute for the domain to verify", d)
						}
						return nil
					},
				),
			},
			{
				Config:           testAccDomainWaitConfig(name, zone, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			{
				ResourceName:            addr,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"wait_for_verification", "verification_timeout", "last_verified_at"},
			},
			{
				Config:           testAccDomainWaitConfig(name, zone, `verification_method = "pre_verification"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)}},
				Check:            resource.TestCheckResourceAttr(addr, "downtime", "false"),
			},
		},
	})
}

// A domain that verifies, with its A record made from dns_records, becomes its
// environment's primary domain, again after it is cleared outside Terraform,
// and stays when that resource is destroyed. It then gains a wildcard in place
// and stays verified. The wildcard's own records are never made, so it stays
// pending, and the test can't change the domain again: Laravel Cloud refuses
// that until the wildcard verifies.
func TestAccDomain_verified(t *testing.T) {
	name := testAccName()
	zone := testAccFixture(t, "LARAVEL_CLOUD_TEST_ORGANIZATION_DOMAIN")
	const addr = "laravel_cloud_domain.test"
	config := func(settings string) string {
		return testAccDomainConfig(name, zone, settings) + fmt.Sprintf(`
data "laravel_cloud_organization_domains" "test" {
  name = %[1]q
}

resource "laravel_cloud_dns_record" "test" {
  domain_id = one([for d in data.laravel_cloud_organization_domains.test.domains : d.id if d.name == %[1]q])
  type      = "A"
  name      = %[2]q
  value     = laravel_cloud_domain.test.dns_records.origin.value
}
`, zone, name)
	}

	const primaryAddr = "laravel_cloud_environment_primary_domain.test"
	withPrimary := config("") + `
resource "laravel_cloud_environment_primary_domain" "test" {
  environment_id = laravel_cloud_environment.test.id
  domain_id      = laravel_cloud_domain.test.id
}
`
	var envID string
	primaryIs := func(set bool) resource.TestCheckFunc {
		return func(s *terraform.State) error {
			domain := s.RootModule().Resources[addr].Primary
			envID = domain.Attributes["environment_id"]
			want := ""
			if set {
				want = domain.ID
			}
			primary, err := testAccClient().GetPrimaryDomain(context.Background(), envID)
			if err != nil {
				return err
			}
			if !primary.Reported || primary.RelatedID() != want {
				return fmt.Errorf("the API reports the primary domain %+v, want %q", primary, want)
			}
			return nil
		}
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config(""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "wildcard_enabled", "false"),
					resource.TestCheckResourceAttr(addr, "www_redirect", "none"),
				),
			},
			{
				Config: config(`
  wait_for_verification = true
  verification_timeout  = 15`),
				Check: resource.ComposeAggregateTestCheckFunc(testAccCheckDomainVerified(addr), primaryIs(false)),
			},
			{
				Config: withPrimary,
				Check:  primaryIs(true),
			},
			{
				ResourceName:      primaryAddr,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				PreConfig: func() {
					if err := testAccClient().ClearPrimaryDomain(context.Background(), envID); err != nil {
						t.Fatalf("clearing the primary domain outside Terraform: %v", err)
					}
				},
				Config: withPrimary,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(primaryAddr, plancheck.ResourceActionCreate),
				}},
				Check: primaryIs(true),
			},
			{
				Config: config(""),
				Check:  resource.ComposeAggregateTestCheckFunc(testAccCheckDomainVerified(addr), primaryIs(false)),
			},
			{
				Config: config("wildcard_enabled = true"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccCheckDomainVerified(addr),
					resource.TestCheckResourceAttr(addr, "wildcard_enabled", "true"),
					resource.TestCheckResourceAttr(addr, "wildcard_dns_records.origin.name", "*."+name+"."+zone),
					resource.TestCheckResourceAttrSet(addr, "dns_records.dcv.name"),
				),
			},
		},
	})
}

func testAccCheckDomainVerified(addr string) resource.TestCheckFunc {
	return resource.ComposeAggregateTestCheckFunc(
		resource.TestCheckResourceAttr(addr, "hostname_status", "verified"),
		resource.TestCheckResourceAttr(addr, "ssl_status", "verified"),
		resource.TestCheckResourceAttr(addr, "origin_status", "verified"),
	)
}

func testAccDomainWaitConfig(name, zone, extra string) string {
	return testAccDomainConfig(name, zone, `
  wait_for_verification = true
  verification_timeout  = 1
  www_redirect          = "www_to_root"
  wildcard_enabled      = true
  `+extra)
}

func testAccDomainConfig(name, zone, extra string) string {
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

resource "laravel_cloud_domain" "test" {
  environment_id        = laravel_cloud_environment.test.id
  name                  = "%[1]s.%[4]s"
  %[5]s
}
`, name, testAccRepository(), testAccBranch(), zone, extra)
}
