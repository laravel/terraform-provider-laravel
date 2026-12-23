package provider

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

// TestDomainDNSRecordsPlan asserts the domain surfaces the records an operator
// needs to actually finish setting the domain up.
//
// dns_records is required in the API response but was not modelled at all, so
// there was no way to learn the CNAME/TXT records the domain needs -- which
// made the domain workflow impossible to complete from Terraform. The single
// records come back as {type, name, value} objects, or null when not needed.
func TestDomainDNSRecordsPlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	config := domainConfig(baseURL, "")

	const addr = "laravel_cloud_domain.site"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr,
						tfjsonpath.New("dns_records").AtMapKey("origin_cname"),
						knownvalue.ObjectExact(map[string]knownvalue.Check{
							"type":  knownvalue.StringExact("CNAME"),
							"name":  knownvalue.StringExact("example.com"),
							"value": knownvalue.StringExact("origin.example.net"),
						})),
					statecheck.ExpectKnownValue(addr,
						tfjsonpath.New("dns_records").AtMapKey("pre_verification").AtMapKey("value"),
						knownvalue.StringExact("verify-token")),
					statecheck.ExpectKnownValue(addr,
						tfjsonpath.New("dns_records").AtMapKey("origin"),
						knownvalue.Null()),
					statecheck.ExpectKnownValue(addr,
						tfjsonpath.New("dns_records").AtMapKey("ssl").AtSliceIndex(0).AtMapKey("type"),
						knownvalue.StringExact("TXT")),
					statecheck.ExpectKnownValue(addr,
						tfjsonpath.New("action_required"),
						knownvalue.StringExact("add_txt_records")),
					statecheck.ExpectKnownValue(addr,
						tfjsonpath.New("stage"),
						knownvalue.StringExact("pre_verification")),
				},
			},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

func domainConfig(baseURL, extra string) string {
	return domainConfigNamed(baseURL, "example.com", extra)
}

func domainConfigNamed(baseURL, name, extra string) string {
	return fmt.Sprintf(`
provider "laravel" {
  token    = "test-token"
  base_url = %[1]q
}

resource "laravel_cloud_application" "app" {
  name       = "domain-app"
  repository = "laravel/laravel"
  region     = "us-east-2"
}

resource "laravel_cloud_environment" "env" {
  application_id = laravel_cloud_application.app.id
  name           = "production"
  branch         = "main"
}

resource "laravel_cloud_domain" "site" {
  environment_id = laravel_cloud_environment.env.id
  name           = %[2]q
  %[3]s
}
`, baseURL, name, extra)
}

// TestDomainSubdomainDNSRecordsPlan: the records of the www. and wildcard
// subdomains follow those subdomains, whether they come with the domain or are
// added to it later.
func TestDomainSubdomainDNSRecordsPlan(t *testing.T) {
	const addr = "laravel_cloud_domain.site"
	records := func(www, wildcard knownvalue.Check) []statecheck.StateCheck {
		return []statecheck.StateCheck{
			statecheck.ExpectKnownValue(addr, tfjsonpath.New("www_dns_records"), www),
			statecheck.ExpectKnownValue(addr, tfjsonpath.New("wildcard_dns_records"), wildcard),
		}
	}
	record := func(kind, name, value string) knownvalue.Check {
		return knownvalue.ObjectExact(map[string]knownvalue.Check{
			"type": knownvalue.StringExact(kind), "name": knownvalue.StringExact(name), "value": knownvalue.StringExact(value),
		})
	}
	hostname := func(preVerification, origin knownvalue.Check) knownvalue.Check {
		return knownvalue.ObjectExact(map[string]knownvalue.Check{
			"ssl": knownvalue.ListSizeExact(0), "pre_verification": preVerification, "origin": origin,
			"origin_cname": knownvalue.Null(), "dcv": knownvalue.Null(),
		})
	}
	www := hostname(record("TXT", "_cf-custom-hostname.www.example.com", "www-token"), record("A", "www.example.com", "192.0.2.10"))
	wildcard := hostname(knownvalue.Null(), record("A", "*.example.com", "192.0.2.10"))
	const both = `
  www_redirect     = "www_to_root"
  wildcard_enabled = true`

	_, baseURL := newFakeCloud(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps:                    []resource.TestStep{{Config: domainConfig(baseURL, both), ConfigStateChecks: records(www, wildcard)}},
	})

	f, baseURL := newFakeCloud(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: domainConfig(baseURL, ""), ConfigStateChecks: records(knownvalue.Null(), knownvalue.Null())},
			{
				PreConfig: changeDomain(f, verifyDomain),
				Config:    domainConfig(baseURL, both),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					plancheck.ExpectUnknownValue(addr, tfjsonpath.New("www_dns_records")),
					plancheck.ExpectUnknownValue(addr, tfjsonpath.New("wildcard_dns_records")),
				}},
				ConfigStateChecks: records(www, wildcard),
			},
			{
				PreConfig: changeDomain(f, verifyDomain),
				Config: domainConfig(baseURL, `
  www_redirect     = "none"
  wildcard_enabled = true`),
				ConfigStateChecks: records(knownvalue.Null(), wildcard),
			},
		},
	})
}

// TestDomainStateUpgradeV0 covers state written before the single records in
// dns_records became objects. Version 0 stored them as strings, which no
// longer fit the schema, so the upgrade must drop dns_records (the next read
// refills it) and keep everything else.
func TestDomainStateUpgradeV0(t *testing.T) {
	server, err := providerserver.NewProtocol6WithError(New("test")())()
	if err != nil {
		t.Fatal(err)
	}

	const v0 = `{
		"id": "domain-1",
		"environment_id": "env-1",
		"name": "example.com",
		"type": "root",
		"hostname_status": "verified",
		"ssl_status": "verified",
		"origin_status": "verified",
		"www_redirect": null,
		"wildcard_enabled": null,
		"verification_method": null,
		"cloudflare_strategy": null,
		"allow_downtime": null,
		"downtime": null,
		"stage": "origin",
		"action_required": null,
		"last_verified_at": null,
		"dns_records": {"ssl": [], "pre_verification": "", "origin": "", "origin_cname": "", "dcv": ""},
		"created_at": null
	}`

	resp, err := server.UpgradeResourceState(context.Background(), &tfprotov6.UpgradeResourceStateRequest{
		TypeName: "laravel_cloud_domain",
		Version:  0,
		RawState: &tfprotov6.RawState{JSON: []byte(v0)},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range resp.Diagnostics {
		t.Errorf("diagnostic: %s: %s", d.Summary, d.Detail)
	}
	if resp.UpgradedState == nil {
		t.Fatal("no upgraded state")
	}

	schemaResp, err := server.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	val, err := resp.UpgradedState.Unmarshal(schemaResp.ResourceSchemas["laravel_cloud_domain"].ValueType())
	if err != nil {
		t.Fatal(err)
	}
	var attrs map[string]tftypes.Value
	if err := val.As(&attrs); err != nil {
		t.Fatal(err)
	}
	for _, records := range []string{"dns_records", "www_dns_records", "wildcard_dns_records"} {
		if !attrs[records].IsNull() {
			t.Errorf("%s = %v, want null", records, attrs[records])
		}
	}
	var name string
	if err := attrs["name"].As(&name); err != nil || name != "example.com" {
		t.Errorf("name = %q (%v), want example.com", name, err)
	}
}

// TestDomainWaitForVerificationPlan: with
// wait_for_verification the apply asks Cloud to check the domain's records
// until it verifies, and records the verified statuses; turning it on for an
// existing domain waits on that apply. A domain that does not verify in time
// is kept, with its last statuses, and the next plan is empty.
func TestDomainWaitForVerificationPlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	const addr = "laravel_cloud_domain.site"
	verified := []statecheck.StateCheck{
		statecheck.ExpectKnownValue(addr, tfjsonpath.New("hostname_status"), knownvalue.StringExact("verified")),
		statecheck.ExpectKnownValue(addr, tfjsonpath.New("ssl_status"), knownvalue.StringExact("verified")),
		statecheck.ExpectKnownValue(addr, tfjsonpath.New("origin_status"), knownvalue.StringExact("verified")),
		statecheck.ExpectKnownValue(addr, tfjsonpath.New("action_required"), knownvalue.Null()),
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: domainConfig(baseURL, "wait_for_verification = true"), ConfigStateChecks: verified},
			{
				Config:           domainConfig(baseURL, "wait_for_verification = true"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
	})

	_, baseURL = newFakeCloud(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: domainConfig(baseURL, ""),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("hostname_status"), knownvalue.StringExact("pending")),
				},
			},
			{
				Config: domainConfig(baseURL, "wait_for_verification = true"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
				}},
				ConfigStateChecks: verified,
			},
		},
	})

	_, baseURL = newFakeCloud(t)
	never := domainConfigNamed(baseURL, "never.example.com", "wait_for_verification = true\n  verification_timeout = 2")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: never,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("hostname_status"), knownvalue.StringExact("pending")),
				},
			},
			{
				Config:           never,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
	})
}
