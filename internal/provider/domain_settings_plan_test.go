package provider

import (
	"fmt"
	"reflect"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

const domainAddr = "laravel_cloud_domain.site"

// changeDomain runs change on the only domain, as the dashboard or the passing
// of time would.
func changeDomain(f *fakeCloud, change func(attrs map[string]any)) func() {
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, attrs := range f.objects["domain"] {
			change(attrs)
		}
	}
}

// domainInCloud checks the only domain as Laravel Cloud holds it: its reported
// redirect, and the status of its www. and wildcard subdomains ("" when it has
// none).
func domainInCloud(f *fakeCloud, redirect, www, wildcard string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		if len(f.objects["domain"]) != 1 {
			return fmt.Errorf("Laravel Cloud has %d domains, want 1", len(f.objects["domain"]))
		}
		var attrs map[string]any
		for _, attrs = range f.objects["domain"] {
		}
		status := func(host string) string {
			h, _ := attrs[host].(map[string]any)
			s, _ := h["hostname_status"].(string)
			return s
		}
		gotRedirect, _ := attrs["redirect"].(string)
		got := []string{gotRedirect, status("www"), status("wildcard")}
		if want := []string{redirect, www, wildcard}; !reflect.DeepEqual(got, want) {
			return fmt.Errorf("Laravel Cloud has redirect, www and wildcard %q, want %q", got, want)
		}
		return nil
	}
}

// domainPatches checks every update sent for a domain.
func domainPatches(f *fakeCloud, want ...map[string]any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		if got := f.patches["domain"]; len(got) != len(want) || (len(want) > 0 && !reflect.DeepEqual(got, want)) {
			return fmt.Errorf("updates sent = %v, want %v", got, want)
		}
		return nil
	}
}

func plansDomain(action plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(domainAddr, action)}}
}

func plansNothing() resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}
}

func domainState(attr string, want knownvalue.Check) []statecheck.StateCheck {
	return []statecheck.StateCheck{statecheck.ExpectKnownValue(domainAddr, tfjsonpath.New(attr), want)}
}

// TestDomainSettingsInPlacePlan: on a verified domain, www_redirect and
// wildcard_enabled change in place, sending only what changed. Each step also
// ends with the framework's own check that the next plan is empty.
func TestDomainSettingsInPlacePlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	settle := changeDomain(f, verifyDomain)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:            domainConfig(baseURL, ""),
				ConfigStateChecks: domainState("wildcard_enabled", knownvalue.Bool(false)),
				Check:             domainInCloud(f, "", "", ""),
			},
			{
				PreConfig:        settle,
				Config:           domainConfig(baseURL, `www_redirect = "root_to_www"`),
				ConfigPlanChecks: plansDomain(plancheck.ResourceActionUpdate),
				// The redirect waits for the new www. subdomain to verify.
				Check: domainInCloud(f, "", "pending", ""),
			},
			{
				PreConfig:        settle,
				Config:           domainConfig(baseURL, `www_redirect = "root_to_www"`),
				ConfigPlanChecks: plansNothing(),
				Check:            domainInCloud(f, "root_to_www", "verified", ""),
			},
			{
				Config:           domainConfig(baseURL, `www_redirect = "www_to_root"`),
				ConfigPlanChecks: plansDomain(plancheck.ResourceActionUpdate),
				Check:            domainInCloud(f, "", "verified", ""),
			},
			{
				Config: domainConfig(baseURL, `
  www_redirect     = "www_to_root"
  wildcard_enabled = true`),
				ConfigPlanChecks: plansDomain(plancheck.ResourceActionUpdate),
				Check:            domainInCloud(f, "", "verified", "pending"),
			},
			{
				PreConfig:        settle,
				Config:           domainConfig(baseURL, `wildcard_enabled = false`),
				ConfigPlanChecks: plansDomain(plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(
					domainInCloud(f, "", "", ""),
					domainPatches(f,
						map[string]any{"www_redirect": "root_to_www"},
						map[string]any{"www_redirect": "www_to_root"},
						map[string]any{"wildcard_enabled": true},
						map[string]any{"www_redirect": nil, "wildcard_enabled": false},
					),
				),
			},
		},
	})
}

// TestDomainSettingsUnverifiedPlan: Laravel Cloud refuses these changes until
// the domain verifies, so until then they replace it.
func TestDomainSettingsUnverifiedPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: domainConfig(baseURL, `www_redirect = "root_to_www"`)},
			{
				Config:           domainConfig(baseURL, `www_redirect = "www_to_root"`),
				ConfigPlanChecks: plansDomain(plancheck.ResourceActionDestroyBeforeCreate),
			},
			{
				Config: domainConfig(baseURL, `
  www_redirect     = "www_to_root"
  wildcard_enabled = true`),
				ConfigPlanChecks: plansDomain(plancheck.ResourceActionDestroyBeforeCreate),
				Check:            domainPatches(f),
			},
		},
	})
}

// TestDomainSettingsUnknownPlan: a wildcard_enabled known only at apply time
// replaces a domain that is not verified and updates one that is. Planning an
// update for the first would fail the apply once the value turned out to
// change the wildcard.
func TestDomainSettingsUnknownPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	// The value is unknown until the application it depends on is created.
	config := func(app, condition string) string {
		return domainConfig(baseURL, fmt.Sprintf("wildcard_enabled = laravel_cloud_application.%s.id %s", app, condition)) + fmt.Sprintf(`
resource "laravel_cloud_application" %[1]q {
  name       = %[1]q
  repository = "acme/other"
  region     = "us-east-2"
}
`, app)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: domainConfig(baseURL, "")},
			{
				Config:           config("first", `!= ""`),
				ConfigPlanChecks: plansDomain(plancheck.ResourceActionDestroyBeforeCreate),
				Check:            resource.ComposeAggregateTestCheckFunc(domainInCloud(f, "", "", "pending"), domainPatches(f)),
			},
			{
				PreConfig:        changeDomain(f, verifyDomain),
				Config:           config("second", `== ""`),
				ConfigPlanChecks: plansDomain(plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(
					domainInCloud(f, "", "", ""),
					domainPatches(f, map[string]any{"wildcard_enabled": false}),
				),
			},
		},
	})
}

// TestDomainSettingsRefusedPlan: while a subdomain added to a live domain
// still verifies, Laravel Cloud refuses another change. The apply fails and
// the domain stays, because replacing it would take it offline.
func TestDomainSettingsRefusedPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: domainConfig(baseURL, "")},
			{
				PreConfig: changeDomain(f, verifyDomain),
				Config:    domainConfig(baseURL, `www_redirect = "www_to_root"`),
				Check:     domainInCloud(f, "", "pending", ""),
			},
			{
				Config:      domainConfig(baseURL, `www_redirect = "root_to_www"`),
				ExpectError: regexp.MustCompile(`(?s)wait until it and its\s+other\s+hostnames\s+are\s+verified.*-replace=ADDRESS`),
			},
			{
				Config:            domainConfig(baseURL, `www_redirect = "www_to_root"`),
				ConfigPlanChecks:  plansNothing(),
				ConfigStateChecks: domainState("www_redirect", knownvalue.StringExact("www_to_root")),
				Check:             domainInCloud(f, "", "pending", ""),
			},
		},
	})
}

// TestDomainSettingsDriftPlan: a change made outside Terraform to a setting
// the configuration has shows in the plan, and the apply puts it back.
func TestDomainSettingsDriftPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	config := domainConfig(baseURL, `
  www_redirect     = "www_to_root"
  wildcard_enabled = true`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig:        changeDomain(f, verifyDomain),
				Config:           config,
				ConfigPlanChecks: plansNothing(),
			},
			{
				PreConfig: changeDomain(f, func(attrs map[string]any) {
					patchDomain(attrs, map[string]any{"www_redirect": nil, "wildcard_enabled": false})
				}),
				Config:           config,
				ConfigPlanChecks: plansDomain(plancheck.ResourceActionUpdate),
				Check:            domainInCloud(f, "", "pending", "pending"),
			},
			{
				PreConfig: changeDomain(f, func(attrs map[string]any) {
					verifyDomain(attrs)
					patchDomain(attrs, map[string]any{"www_redirect": "root_to_www"})
				}),
				Config:           config,
				ConfigPlanChecks: plansDomain(plancheck.ResourceActionUpdate),
				Check:            domainInCloud(f, "", "verified", "verified"),
			},
		},
	})
}

// TestDomainSettingsUnsetPlan: a redirect or wildcard added outside Terraform
// is left alone while the configuration doesn't mention it, and removing
// wildcard_enabled keeps the wildcard.
func TestDomainSettingsUnsetPlan(t *testing.T) {
	for _, redirect := range []string{"www_to_root", "root_to_www"} {
		t.Run(redirect, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: domainConfig(baseURL, "")},
					{
						PreConfig: changeDomain(f, func(attrs map[string]any) {
							verifyDomain(attrs)
							patchDomain(attrs, map[string]any{"www_redirect": redirect, "wildcard_enabled": true})
							verifyDomain(attrs)
						}),
						Config:            domainConfig(baseURL, ""),
						ConfigPlanChecks:  plansNothing(),
						ConfigStateChecks: domainState("wildcard_enabled", knownvalue.Bool(true)),
					},
					{Config: domainConfig(baseURL, "wildcard_enabled = true"), ConfigPlanChecks: plansNothing()},
					{
						Config:           domainConfig(baseURL, ""),
						ConfigPlanChecks: plansNothing(),
						Check:            domainPatches(f),
					},
				},
			})
		})
	}
}

// TestDomainSettingsImportPlan: an import records both settings, so the
// configuration that created the domain plans nothing after it.
func TestDomainSettingsImportPlan(t *testing.T) {
	for _, redirect := range []string{"www_to_root", "root_to_www"} {
		t.Run(redirect, func(t *testing.T) {
			_, baseURL := newFakeCloud(t)
			config := domainConfig(baseURL, fmt.Sprintf(`
  www_redirect     = %q
  wildcard_enabled = true`, redirect))
			runImportRecoversParent(t, config, domainAddr)
		})
	}
}

// TestDomainSettingsImportUnsettledPlan: while a subdomain added to a live
// domain still verifies, its redirect can't be told, so an import is refused
// instead of recording none. That holds for a wildcard too, even with the www.
// subdomain verified: a root_to_www added along with it waits for both.
func TestDomainSettingsImportUnsettledPlan(t *testing.T) {
	refused := regexp.MustCompile(`(?s)still\s+verifying.*Import\s+the\s+domain\s+again`)
	verifyWWW := func(attrs map[string]any) { attrs["www"] = hostStatuses("verified") }
	for _, redirect := range []string{"www_to_root", "root_to_www"} {
		t.Run(redirect, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: domainConfig(baseURL, "")},
					{
						PreConfig: changeDomain(f, func(attrs map[string]any) {
							verifyDomain(attrs)
							patchDomain(attrs, map[string]any{"www_redirect": redirect, "wildcard_enabled": true})
						}),
						ResourceName: domainAddr,
						ImportState:  true,
						ExpectError:  refused,
					},
					{
						PreConfig:    changeDomain(f, verifyWWW),
						ResourceName: domainAddr,
						ImportState:  true,
						ExpectError:  refused,
					},
					{
						PreConfig:    changeDomain(f, verifyDomain),
						ResourceName: domainAddr,
						ImportState:  true,
						ImportStateCheck: func(states []*terraform.InstanceState) error {
							if len(states) != 1 || states[0].Attributes["www_redirect"] != redirect {
								return fmt.Errorf("imported %v, want one domain with www_redirect %s", states, redirect)
							}
							return nil
						},
					},
				},
			})
		})
	}
}

// TestDomainSettingsWaitPlan: with wait_for_verification on, adding a
// subdomain to a verified domain waits for that subdomain to verify.
func TestDomainSettingsWaitPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: domainConfig(baseURL, "wait_for_verification = true")},
			{
				Config: domainConfig(baseURL, `
  wait_for_verification = true
  www_redirect          = "root_to_www"`),
				ConfigPlanChecks: plansDomain(plancheck.ResourceActionUpdate),
				Check:            domainInCloud(f, "root_to_www", "verified", ""),
			},
			{
				Config: domainConfig(baseURL, `
  wait_for_verification = true
  www_redirect          = "root_to_www"
  wildcard_enabled      = true`),
				ConfigPlanChecks: plansDomain(plancheck.ResourceActionUpdate),
				Check:            domainInCloud(f, "root_to_www", "verified", "verified"),
			},
		},
	})
}

// TestDomainVerificationMethodPlan: changing verification_method updates the
// domain in place, along with the downtime that follows from it. Removing it,
// or changing only how the apply waits, sends nothing.
func TestDomainVerificationMethodPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	sent := domainPatches(f, map[string]any{"verification_method": "pre_verification"})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:            domainConfig(baseURL, `verification_method = "real_time"`),
				ConfigStateChecks: domainState("downtime", knownvalue.Bool(true)),
			},
			{
				Config:            domainConfig(baseURL, `verification_method = "pre_verification"`),
				ConfigPlanChecks:  plansDomain(plancheck.ResourceActionUpdate),
				ConfigStateChecks: domainState("downtime", knownvalue.Bool(false)),
				Check:             sent,
			},
			{
				Config: domainConfig(baseURL, `
  verification_method  = "pre_verification"
  verification_timeout = 5`),
				ConfigPlanChecks: plansDomain(plancheck.ResourceActionUpdate),
				Check:            sent,
			},
			{
				Config:           domainConfig(baseURL, ""),
				ConfigPlanChecks: plansDomain(plancheck.ResourceActionUpdate),
				Check:            sent,
			},
		},
	})
}
