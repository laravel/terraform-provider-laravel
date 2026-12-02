package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

// dnsRecordsConfig writes every record type, each name and value in a way
// Laravel Cloud stores differently: relative, absolute and fully qualified
// names in mixed case, values with spaces, capitals and trailing dots, and
// split SRV and CAA fields. mx, sip and caaCritical are substituted.
func dnsRecordsConfig(baseURL, mx, sip, caaCritical, www string) string {
	return providerCfg(baseURL) + fmt.Sprintf(`
data "laravel_cloud_organization_domains" "acme" {
  name = "acme-demo"
}

locals {
  domain_id = one([for d in data.laravel_cloud_organization_domains.acme.domains : d if d.name == "acme-demo.dev"]).id
}

resource "laravel_cloud_dns_record" "spf" {
  domain_id = local.domain_id
  type      = "TXT"
  name      = "@"
  value     = "v=spf1 -all"
}

resource "laravel_cloud_dns_record" "www" {
  domain_id = local.domain_id
  type      = "CNAME"
  name      = "WWW"
  value     = %[5]q
}

resource "laravel_cloud_dns_record" "api" {
  domain_id = local.domain_id
  type      = "A"
  name      = "api.acme-demo.dev."
  value     = " 192.0.2.10 "
}

resource "laravel_cloud_dns_record" "api_v6" {
  domain_id = local.domain_id
  type      = "AAAA"
  name      = "API.Acme-Demo.dev"
  value     = "2001:DB8::10"
}

resource "laravel_cloud_dns_record" "mx" {
  domain_id = local.domain_id
  type      = "MX"
  name      = "@"
  value     = "Mail.Example.net."
  priority  = 10
  %[2]s
}

resource "laravel_cloud_dns_record" "sip" {
  domain_id = local.domain_id
  type      = "SRV"
  name      = "_sip._tcp"
  value     = "SIP.example.net."
  priority  = 10
  weight    = 5
  %[3]s
}

resource "laravel_cloud_dns_record" "caa" {
  domain_id = local.domain_id
  type      = "CAA"
  name      = "@"
  value     = "letsencrypt.org"
  tag       = "issue"
}

resource "laravel_cloud_dns_record" "caa_critical" {
  domain_id = local.domain_id
  type      = "CAA"
  name      = "@"
  value     = "pki.example.net"
  tag       = "issuewild"
  %[4]s
}
`, baseURL, mx, sip, caaCritical, www)
}

// TestDNSRecordPlan creates a record of every type and plans nothing more,
// although Laravel Cloud stores names and values its own way and reports SRV
// and CAA values as one. It then changes records in place, sending each
// whole, imports two, and plans the changes made outside Terraform.
func TestDNSRecordPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	const (
		spf, www, api, apiV6  = "laravel_cloud_dns_record.spf", "laravel_cloud_dns_record.www", "laravel_cloud_dns_record.api", "laravel_cloud_dns_record.api_v6"
		mx, sip, caa, caaCrit = "laravel_cloud_dns_record.mx", "laravel_cloud_dns_record.sip", "laravel_cloud_dns_record.caa", "laravel_cloud_dns_record.caa_critical"
	)
	stored := func(addr, want string) resource.TestCheckFunc {
		return func(s *terraform.State) error {
			id := s.RootModule().Resources[addr].Primary.ID
			f.mu.Lock()
			defer f.mu.Unlock()
			if got := f.orgDomains.records[id].value; got != want {
				return fmt.Errorf("%s is stored as %q, want %q", addr, got, want)
			}
			return nil
		}
	}
	importID := func(addr string) resource.ImportStateIdFunc {
		return func(s *terraform.State) (string, error) {
			return fakeOrgDomainID + ":" + s.RootModule().Resources[addr].Primary.ID, nil
		}
	}
	config := dnsRecordsConfig(baseURL, "", "port = 5060", "flags = 128", "Target.Example.NET.")
	changed := dnsRecordsConfig(baseURL, "ttl = 3600", "port = 5061", "flags = 0", "other.example.net")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(spf, "name", "@"),
					resource.TestCheckResourceAttr(spf, "fqdn", "acme-demo.dev"),
					resource.TestCheckResourceAttr(spf, "ttl", "300"),
					resource.TestCheckResourceAttr(www, "name", "WWW"),
					resource.TestCheckResourceAttr(www, "fqdn", "www.acme-demo.dev"),
					resource.TestCheckResourceAttr(www, "value", "Target.Example.NET."),
					stored(www, "target.example.net"),
					resource.TestCheckResourceAttr(api, "fqdn", "api.acme-demo.dev"),
					resource.TestCheckResourceAttr(api, "value", " 192.0.2.10 "),
					stored(api, "192.0.2.10"),
					resource.TestCheckResourceAttr(apiV6, "fqdn", "api.acme-demo.dev"),
					stored(apiV6, "2001:db8::10"),
					stored(mx, "mail.example.net"),
					resource.TestCheckResourceAttr(sip, "fqdn", "_sip._tcp.acme-demo.dev"),
					stored(sip, "5 5060 sip.example.net"),
					resource.TestCheckNoResourceAttr(caa, "flags"),
					stored(caa, `0 issue "letsencrypt.org"`),
					stored(caaCrit, `128 issuewild "pki.example.net"`),
				),
			},
			{
				// Each update sends the whole record: the API clears what an
				// update leaves out.
				Config: changed,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(www, plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction(mx, plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction(sip, plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction(caaCrit, plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction(spf, plancheck.ResourceActionNoop),
					plancheck.ExpectResourceAction(caa, plancheck.ResourceActionNoop),
					plancheck.ExpectKnownValue(sip, tfjsonpath.New("fqdn"), knownvalue.StringExact("_sip._tcp.acme-demo.dev")),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(mx, "ttl", "3600"),
					stored(sip, "5 5061 sip.example.net"),
					stored(caaCrit, `0 issuewild "pki.example.net"`),
					resource.TestCheckResourceAttr(caaCrit, "flags", "0"),
					stored(www, "other.example.net"),
				),
			},
			{
				// A name written relative to the domain, and unset flags,
				// import without a change.
				ResourceName:      caa,
				ImportState:       true,
				ImportStateIdFunc: importID(caa),
				ImportStateVerify: true,
			},
			{
				ResourceName:      sip,
				ImportState:       true,
				ImportStateIdFunc: importID(sip),
				ImportStateVerify: true,
				// Imported as Laravel Cloud stores it.
				ImportStateVerifyIgnore: []string{"value"},
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					a := states[0].Attributes
					if a["name"] != "_sip._tcp" || a["value"] != "sip.example.net" || a["weight"] != "5" || a["port"] != "5061" || a["priority"] != "10" {
						return fmt.Errorf("imported SRV record = %v", a)
					}
					return nil
				},
			},
			{
				// Changed and deleted outside Terraform.
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					for id, rec := range f.orgDomains.records {
						switch {
						case rec.typ == "CAA" && rec.value == `0 issue "letsencrypt.org"`:
							rec.value = `0 issue "pki.example.org"`
						case rec.typ == "TXT":
							rec.name = "old.acme-demo.dev"
						case rec.typ == "CNAME":
							delete(f.orgDomains.records, id)
						}
					}
				},
				Config: changed,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(caa, plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction(spf, plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction(www, plancheck.ResourceActionCreate),
					plancheck.ExpectResourceAction(mx, plancheck.ResourceActionNoop),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					stored(caa, `0 issue "letsencrypt.org"`),
					resource.TestCheckResourceAttr(spf, "fqdn", "acme-demo.dev"),
					stored(www, "other.example.net"),
				),
			},
		},
	})
}

// TestDNSRecordValidationPlan: attributes a record's type does not take, or
// needs and lacks, fail the plan, as do addresses of the wrong kind and a
// quoted CAA value.
func TestDNSRecordValidationPlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	record := func(body string) string {
		return providerCfg(baseURL) + fmt.Sprintf(`
resource "laravel_cloud_dns_record" "r" {
  domain_id = %q
  name      = "r"
  %s
}
`, fakeOrgDomainID, body)
	}
	var steps []resource.TestStep
	for _, tc := range []struct{ body, err string }{
		{`type = "MX"
  value = "mail.example.net"`, `A MX record needs priority`},
		{`type = "SRV"
  value = "sip.example.net"
  priority = 1
  weight = 1`, `A SRV record needs port`},
		{`type = "CAA"
  value = "letsencrypt.org"`, `A CAA record needs tag`},
		{`type = "A"
  value = "192.0.2.1"
  weight = 1`, `weight is only for SRV records`},
		{`type = "TXT"
  value = "x"
  flags = 0`, `flags is only for CAA records`},
		{`type = "CNAME"
  value = "x.example.net"
  priority = 1`, `priority is only for MX and SRV records`},
		{`type = "A"
  value = "2001:db8::1"`, `must be an IPv4 address`},
		{`type = "AAAA"
  value = "192.0.2.1"`, `must be an IPv6 address`},
		{`type = "CAA"
  tag = "issue"
  value = "\"letsencrypt.org\""`, `written without quotes`},
		{`type = "NS"
  value = "ns.example.net"`, `value must be one of`},
	} {
		steps = append(steps, resource.TestStep{
			Config:      record(tc.body),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(tc.err),
		})
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps:                    steps,
	})
}

// TestDNSRecordRefusedPlan: what only Laravel Cloud can check, such as a
// CNAME at the domain itself or one sharing its name, fails the apply with
// its message; a malformed import ID is refused; and a domain the API answers
// 404 for says why it may have.
func TestDNSRecordRefusedPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	record := func(label, name, typ, value, domainID string) string {
		return fmt.Sprintf(`
resource "laravel_cloud_dns_record" %[1]q {
  domain_id = %[5]q
  type      = %[3]q
  name      = %[2]q
  value     = %[4]q
}
`, label, name, typ, value, domainID)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      providerCfg(baseURL) + record("apex", "@", "CNAME", "x.example.net", fakeOrgDomainID),
				ExpectError: regexp.MustCompile(`cannot\s+be\s+added\s+at\s+the\s+root\s+of\s+the\s+domain`),
			},
			{
				Config: providerCfg(baseURL) + record("app", "app", "A", "192.0.2.1", fakeOrgDomainID) +
					`
resource "laravel_cloud_dns_record" "alias" {
  domain_id  = "` + fakeOrgDomainID + `"
  type       = "CNAME"
  name       = "app"
  value      = "x.example.net"
  depends_on = [laravel_cloud_dns_record.app]
}
`,
				ExpectError: regexp.MustCompile(`cannot\s+share\s+its\s+name`),
			},
			{
				Config:        providerCfg(baseURL) + record("app", "app", "A", "192.0.2.1", fakeOrgDomainID),
				ResourceName:  "laravel_cloud_dns_record.app",
				ImportState:   true,
				ImportStateId: "dnsrec-1",
				ExpectError:   regexp.MustCompile(`Expected\s+import\s+ID\s+in\s+the\s+form\s+"domain_id:record_id"`),
			},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.orgDomains.unavailable = true
				},
				Config:      providerCfg(baseURL) + record("other", "other", "A", "192.0.2.2", "orgdom-404"),
				ExpectError: regexp.MustCompile(`domain\s+management\s+through\s+the\s+API\s+is\s+not\s+available`),
			},
			{
				// Reachable again, so the records can be destroyed.
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.orgDomains.unavailable = false
				},
				Config: providerCfg(baseURL) + record("app", "app", "A", "192.0.2.1", fakeOrgDomainID),
			},
		},
	})
}

// TestOrganizationDomainsDataSourcePlan lists the domains sorted by name, a
// bought one with its registration and an external one without, and filters
// them by name.
func TestOrganizationDomainsDataSourcePlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	const all, some = "data.laravel_cloud_organization_domains.all", "data.laravel_cloud_organization_domains.some"
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerCfg(baseURL) + `
data "laravel_cloud_organization_domains" "all" {}

data "laravel_cloud_organization_domains" "some" {
  name = "external"
}

data "laravel_cloud_organization_domains" "none" {
  name = "nothing-matches"
}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(all, "domains.#", "2"),
				resource.TestCheckResourceAttr(all, "domains.0.id", fakeOrgDomainID),
				resource.TestCheckResourceAttr(all, "domains.0.name", fakeOrgDomainName),
				resource.TestCheckResourceAttr(all, "domains.0.source", "registered"),
				resource.TestCheckResourceAttr(all, "domains.0.registration.status", "registered"),
				resource.TestCheckResourceAttr(all, "domains.0.registration.autorenew_enabled", "true"),
				resource.TestCheckResourceAttrSet(all, "domains.0.nameservers_verified_at"),
				resource.TestCheckResourceAttr(all, "domains.1.source", "external"),
				resource.TestCheckNoResourceAttr(all, "domains.1.registration"),
				resource.TestCheckNoResourceAttr(all, "domains.1.nameservers_verified_at"),
				resource.TestCheckResourceAttr(some, "domains.#", "1"),
				resource.TestCheckResourceAttr(some, "domains.0.id", fakeExternalDomainID),
				resource.TestCheckResourceAttr("data.laravel_cloud_organization_domains.none", "domains.#", "0"),
			),
		}},
	})
}

// TestDNSRecordImportPlan imports a record made outside Terraform without a
// TTL, which Laravel Cloud reports as null: it has the default TTL of 300, a
// name relative to the domain and unset CAA flags, as a configuration would.
func TestDNSRecordImportPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	f.mu.Lock()
	f.orgDomains.records["dnsrec-900"] = &fakeDNSRecord{
		domainID: fakeOrgDomainID, typ: "CAA", name: "shop." + fakeOrgDomainName, value: `0 issue "letsencrypt.org"`,
	}
	f.mu.Unlock()
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerCfg(baseURL) + `
resource "laravel_cloud_dns_record" "shop" {
  domain_id = "` + fakeOrgDomainID + `"
  type      = "CAA"
  name      = "shop"
  value     = "letsencrypt.org"
  tag       = "issue"
}
`,
			ResourceName:  "laravel_cloud_dns_record.shop",
			ImportState:   true,
			ImportStateId: fakeOrgDomainID + ":dnsrec-900",
			ImportStateCheck: func(states []*terraform.InstanceState) error {
				a := states[0].Attributes
				want := map[string]string{
					"domain_id": fakeOrgDomainID, "type": "CAA", "name": "shop", "fqdn": "shop." + fakeOrgDomainName,
					"value": "letsencrypt.org", "tag": "issue", "ttl": "300",
				}
				for k, v := range want {
					if a[k] != v {
						return fmt.Errorf("imported %s = %q, want %q (%v)", k, a[k], v, a)
					}
				}
				if _, ok := a["flags"]; ok {
					return fmt.Errorf("imported flags = %q, want unset", a["flags"])
				}
				return nil
			},
		}},
	})
}

// TestDNSRecordUnknownValuesPlan: an attribute whose value is not known at
// plan time is checked once it is. One that turns out null for a type that
// doesn't take it applies; one that turns out set fails before anything is
// sent.
func TestDNSRecordUnknownValuesPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	config := func(extra string) string {
		return providerCfg(baseURL) + `
resource "laravel_cloud_dns_record" "anchor" {
  domain_id = "` + fakeOrgDomainID + `"
  type      = "TXT"
  name      = "anchor"
  value     = "x"
}

resource "laravel_cloud_dns_record" "a" {
  domain_id = "` + fakeOrgDomainID + `"
  type      = "A"
  name      = "a"
  value     = "192.0.2.1"
  weight    = laravel_cloud_dns_record.anchor.id == "" ? 1 : null
}
` + extra
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config(""),
				Check:  resource.TestCheckNoResourceAttr("laravel_cloud_dns_record.a", "weight"),
			},
			{
				// b's weight depends on a record this apply creates, so it is
				// unknown when the plan is validated and known only at apply.
				Config: config(`
resource "laravel_cloud_dns_record" "anchor2" {
  domain_id = "` + fakeOrgDomainID + `"
  type      = "TXT"
  name      = "anchor2"
  value     = "x"
}

resource "laravel_cloud_dns_record" "b" {
  domain_id = "` + fakeOrgDomainID + `"
  type      = "A"
  name      = "b"
  value     = "192.0.2.2"
  weight    = laravel_cloud_dns_record.anchor2.id != "" ? 1 : null
}
`),
				ExpectError: regexp.MustCompile(`weight is only for SRV records`),
			},
			{
				Config: config(""),
				Check: func(*terraform.State) error {
					f.mu.Lock()
					defer f.mu.Unlock()
					for _, w := range f.orgDomains.writes {
						if w.body["name"] == "b" {
							return fmt.Errorf("b was sent: %v", w.body)
						}
					}
					return nil
				},
			},
		},
	})
}

// TestDNSRecordUnreachableDomainPlan: a 404 is not taken to mean a record is
// gone unless its domain's records, listed, leave it out. A refresh while the
// domain can't be reached fails and keeps the record, and so does a delete
// answered 404 for a record that is still listed.
func TestDNSRecordUnreachableDomainPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	config := providerCfg(baseURL) + `
resource "laravel_cloud_dns_record" "r" {
  domain_id = "` + fakeOrgDomainID + `"
  type      = "TXT"
  name      = "r"
  value     = "x"
}
`
	records := func(want int) resource.TestCheckFunc {
		return func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if got := len(f.orgDomains.records); got != want {
				return fmt.Errorf("the domain has %d records, want %d", got, want)
			}
			return nil
		}
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config, Check: records(1)},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.orgDomains.unavailable = true
				},
				Config:      config,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`could\s+not\s+be\s+listed\s+to\s+confirm\s+it\s+is\s+gone`),
			},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.orgDomains.unavailable = false
					f.orgDomains.deletesNotFound = 1
				},
				Config:      providerCfg(baseURL),
				ExpectError: regexp.MustCompile(`Error deleting DNS record`),
			},
			{Config: providerCfg(baseURL), Check: records(0)},
		},
	})
}

// TestDNSRecordUnwritableFlagsPlan: a CAA record imported with flags the API
// can't write (a zone file may give any from 0 to 255) plans no change once
// the configuration writes them. Changing it with those flags, or with flags
// unset, is refused rather than sent; changing it with 0 or 128 applies. A
// new record with such flags is refused too.
func TestDNSRecordUnwritableFlagsPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	f.mu.Lock()
	f.orgDomains.records["dnsrec-901"] = &fakeDNSRecord{
		domainID: fakeOrgDomainID, typ: "CAA", name: fakeOrgDomainName, value: `129 issue "letsencrypt.org"`,
	}
	f.mu.Unlock()
	const addr = "laravel_cloud_dns_record.caa"
	config := func(extra string) string {
		return providerCfg(baseURL) + `
resource "laravel_cloud_dns_record" "caa" {
  domain_id = "` + fakeOrgDomainID + `"
  type      = "CAA"
  name      = "@"
  value     = "letsencrypt.org"
  tag       = "issue"
  ` + extra + `
}
`
	}
	writes := func(want int) resource.TestCheckFunc {
		return func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if got := len(f.orgDomains.writes); got != want {
				return fmt.Errorf("%d writes were sent, want %d", got, want)
			}
			return nil
		}
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:             config("flags = 129"),
				ResourceName:       addr,
				ImportState:        true,
				ImportStateId:      fakeOrgDomainID + ":dnsrec-901",
				ImportStatePersist: true,
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if got := states[0].Attributes["flags"]; got != "129" {
						return fmt.Errorf("imported flags = %q, want 129", got)
					}
					return nil
				},
			},
			{
				Config:           config("flags = 129"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            writes(0),
			},
			{
				Config:      config(""),
				ExpectError: regexp.MustCompile(`would\s+set\s+them\s+to\s+0`),
			},
			{
				Config:      config("flags = 129\n  ttl = 600"),
				ExpectError: regexp.MustCompile(`writes\s+CAA\s+flags\s+0\s+or\s+128\s+only`),
			},
			{
				Config: config("flags = 128\n  ttl = 600"),
				Check: resource.ComposeAggregateTestCheckFunc(
					writes(1),
					func(*terraform.State) error {
						f.mu.Lock()
						defer f.mu.Unlock()
						if got := f.orgDomains.records["dnsrec-901"].value; got != `128 issue "letsencrypt.org"` {
							return fmt.Errorf("stored as %q", got)
						}
						return nil
					},
				),
			},
			{
				Config: config("flags = 128\n  ttl = 600") + `
resource "laravel_cloud_dns_record" "new" {
  domain_id = "` + fakeOrgDomainID + `"
  type      = "CAA"
  name      = "new"
  value     = "letsencrypt.org"
  tag       = "issue"
  flags     = 1
}
`,
				ExpectError: regexp.MustCompile(`writes\s+CAA\s+flags\s+0\s+or\s+128\s+only`),
			},
		},
	})
}

// TestDNSRecordPathIDsPlan: an ID that could change which route a request
// reaches fails the plan, or the import, before anything is sent.
func TestDNSRecordPathIDsPlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	config := providerCfg(baseURL) + `
resource "laravel_cloud_dns_record" "r" {
  domain_id = "orgdom-1/../../environments/env-1"
  type      = "TXT"
  name      = "r"
  value     = "x"
}
`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      config,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`is\s+not\s+a\s+valid\s+ID`),
			},
			{
				Config: providerCfg(baseURL) + `
resource "laravel_cloud_dns_record" "r" {
  domain_id = "` + fakeOrgDomainID + `"
  type      = "TXT"
  name      = "r"
  value     = "x"
}
`,
				ResourceName:  "laravel_cloud_dns_record.r",
				ImportState:   true,
				ImportStateId: fakeOrgDomainID + ":../../../environments/env-1",
				ExpectError:   regexp.MustCompile(`is\s+not\s+a\s+valid\s+ID`),
			},
		},
	})
}
