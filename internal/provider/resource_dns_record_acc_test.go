package provider

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// TestAccDNSRecord_basic adds a record of every type to a domain whose DNS
// Laravel Cloud hosts, changes two in place, imports two and deletes them
// all. Every record is named with the test prefix, which is what the sweeper
// deletes.
func TestAccDNSRecord_basic(t *testing.T) {
	domain := testAccFixture(t, "LARAVEL_CLOUD_TEST_ORGANIZATION_DOMAIN")
	name := testAccName()
	const txt, srv, aaaa = "laravel_cloud_dns_record.txt", "laravel_cloud_dns_record.srv", "laravel_cloud_dns_record.aaaa"
	importID := func(addr string) resource.ImportStateIdFunc {
		return func(s *terraform.State) (string, error) {
			r := s.RootModule().Resources[addr].Primary
			return r.Attributes["domain_id"] + ":" + r.ID, nil
		}
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccDNSRecordConfig(domain, name, "first", 5060),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(txt, "fqdn", name+"."+domain),
					resource.TestCheckResourceAttr(txt, "ttl", "300"),
					resource.TestCheckResourceAttr(srv, "fqdn", name+"-srv."+domain),
					resource.TestCheckResourceAttr(aaaa, "fqdn", name+"."+domain),
					resource.TestCheckResourceAttr("laravel_cloud_dns_record.cname", "fqdn", name+"-alias."+domain),
					resource.TestCheckNoResourceAttr("laravel_cloud_dns_record.caa", "flags"),
				),
			},
			{
				Config: testAccDNSRecordConfig(domain, name, "second", 5061),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(txt, plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction(srv, plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction("laravel_cloud_dns_record.mx", plancheck.ResourceActionNoop),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(txt, "value", "second"),
					resource.TestCheckResourceAttr(srv, "port", "5061"),
					resource.TestCheckResourceAttr(srv, "weight", "5"),
				),
			},
			{
				ResourceName:      srv,
				ImportState:       true,
				ImportStateIdFunc: importID(srv),
				ImportStateVerify: true,
			},
			{
				// Written fully qualified with capitals, so it imports
				// relative to the domain and lowercase.
				ResourceName:            aaaa,
				ImportState:             true,
				ImportStateIdFunc:       importID(aaaa),
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"name", "value"},
			},
		},
	})
}

func testAccDNSRecordConfig(domain, name, text string, port int) string {
	return fmt.Sprintf(`
data "laravel_cloud_organization_domains" "test" {
  name = %[1]q
}

locals {
  domain_id = one([for d in data.laravel_cloud_organization_domains.test.domains : d if d.name == %[1]q]).id
}

resource "laravel_cloud_dns_record" "txt" {
  domain_id = local.domain_id
  type      = "TXT"
  name      = %[2]q
  value     = %[3]q
}

resource "laravel_cloud_dns_record" "a" {
  domain_id = local.domain_id
  type      = "A"
  name      = %[2]q
  value     = "192.0.2.10"
}

resource "laravel_cloud_dns_record" "aaaa" {
  domain_id = local.domain_id
  type      = "AAAA"
  name      = "%[2]s.%[1]s"
  value     = "2001:DB8::10"
}

resource "laravel_cloud_dns_record" "mx" {
  domain_id = local.domain_id
  type      = "MX"
  name      = %[2]q
  value     = "Mail.Example.net."
  priority  = 10
  ttl       = 3600
}

resource "laravel_cloud_dns_record" "caa" {
  domain_id = local.domain_id
  type      = "CAA"
  name      = %[2]q
  value     = "letsencrypt.org"
  tag       = "issue"
}

resource "laravel_cloud_dns_record" "cname" {
  domain_id = local.domain_id
  type      = "CNAME"
  name      = "%[2]s-alias"
  value     = "%[2]s.%[1]s."
}

resource "laravel_cloud_dns_record" "srv" {
  domain_id = local.domain_id
  type      = "SRV"
  name      = "%[2]s-srv"
  value     = "sip.example.net"
  priority  = 10
  weight    = 5
  port      = %[4]d
}
`, domain, name, text, port)
}
