package provider

import (
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/laravel/terraform-provider-laravel/internal/client"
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
				Config: domainConfig(baseURL, ""),
				ConfigStateChecks: append(domainState("wildcard_enabled", knownvalue.Bool(false)),
					domainState("www_redirect", knownvalue.StringExact("none"))...),
				Check: domainInCloud(f, "", "", ""),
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
				PreConfig: settle,
				Config: domainConfig(baseURL, `
  www_redirect     = "none"
  wildcard_enabled = false`),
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
			{
				Config: domainConfig(baseURL, `www_redirect = "none"`),
				Check:  domainInCloud(f, "", "", ""),
			},
			{
				Config:           domainConfig(baseURL, `www_redirect = "root_to_www"`),
				ConfigPlanChecks: plansDomain(plancheck.ResourceActionDestroyBeforeCreate),
			},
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

// TestDomainSettingsUnknownPlan: a setting known only at apply time
// replaces a domain that is not verified and updates one that is. Planning an
// update for the first would fail the apply once the value turned out to
// change the domain.
func TestDomainSettingsUnknownPlan(t *testing.T) {
	// Each value is unknown until the application it depends on is created.
	for setting, tc := range map[string]struct {
		on, off       string
		www, wildcard string
		sent          map[string]any
	}{
		"wildcard_enabled": {
			on:       `laravel_cloud_application.first.id != ""`,
			off:      `laravel_cloud_application.second.id == ""`,
			wildcard: "pending",
			sent:     map[string]any{"wildcard_enabled": false},
		},
		"www_redirect": {
			on:   `"${substr(laravel_cloud_application.first.id, 0, 0)}www_to_root"`,
			off:  `"${substr(laravel_cloud_application.second.id, 0, 0)}none"`,
			www:  "pending",
			sent: map[string]any{"www_redirect": nil},
		},
	} {
		t.Run(setting, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			config := func(app, value string) string {
				return domainConfig(baseURL, setting+" = "+value) + fmt.Sprintf(`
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
						Config:           config("first", tc.on),
						ConfigPlanChecks: plansDomain(plancheck.ResourceActionDestroyBeforeCreate),
						Check:            resource.ComposeAggregateTestCheckFunc(domainInCloud(f, "", tc.www, tc.wildcard), domainPatches(f)),
					},
					{
						PreConfig:        changeDomain(f, verifyDomain),
						Config:           config("second", tc.off),
						ConfigPlanChecks: plansDomain(plancheck.ResourceActionUpdate),
						Check:            resource.ComposeAggregateTestCheckFunc(domainInCloud(f, "", "", ""), domainPatches(f, tc.sent)),
					},
				},
			})
		})
	}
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
				ExpectError: regexp.MustCompile(`(?s)wait until it and its\s+other\s+hostnames\s+are\s+verified`),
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
// is recorded and kept while the configuration doesn't mention it, and removing
// either setting from the configuration keeps what the domain has.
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
						Config:           domainConfig(baseURL, ""),
						ConfigPlanChecks: plansNothing(),
						ConfigStateChecks: append(domainState("wildcard_enabled", knownvalue.Bool(true)),
							domainState("www_redirect", knownvalue.StringExact(redirect))...),
					},
					{
						Config: domainConfig(baseURL, fmt.Sprintf(`
  www_redirect     = %q
  wildcard_enabled = true`, redirect)),
						ConfigPlanChecks: plansNothing(),
					},
					{
						Config:           domainConfig(baseURL, ""),
						ConfigPlanChecks: plansNothing(),
						Check:            domainPatches(f),
					},
					{
						Config: domainConfig(baseURL, "wildcard_enabled = false"),
						ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(domainAddr, plancheck.ResourceActionUpdate),
							plancheck.ExpectKnownValue(domainAddr, tfjsonpath.New("www_redirect"), knownvalue.StringExact(redirect)),
						}},
						Check: domainPatches(f, map[string]any{"wildcard_enabled": false}),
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

// TestDomainSettingsImportLivePlan: importing a live domain into a
// configuration that doesn't mention its redirect plans nothing, so its www.
// subdomain stays. While a subdomain added to it still verifies, the redirect
// can't be told, even with the www. subdomain verified: a root_to_www added
// along with a wildcard waits for both. The next refresh after that records it.
func TestDomainSettingsImportLivePlan(t *testing.T) {
	for _, redirect := range []string{"www_to_root", "root_to_www"} {
		t.Run(redirect, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			config := domainConfig(baseURL, "")
			withoutDomain, _, _ := strings.Cut(config, `resource "laravel_cloud_domain"`)
			var environmentID string
			addLiveDomain := func() {
				f.mu.Lock()
				defer f.mu.Unlock()
				attrs := seedDomain(map[string]any{"name": "example.com"}, "")
				verifyDomain(attrs)
				patchDomain(attrs, map[string]any{"www_redirect": redirect, "wildcard_enabled": true})
				attrs["www"] = subdomainOf(attrs, "www", "verified")
				f.objects["domain"] = map[string]map[string]any{"domain-live": attrs}
				f.parents["domain"] = map[string]string{"domain-live": environmentID}
			}
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config: withoutDomain,
						Check: resource.TestCheckResourceAttrWith("laravel_cloud_environment.env", "id", func(id string) error {
							environmentID = id
							return nil
						}),
					},
					{
						PreConfig:          addLiveDomain,
						Config:             config,
						ResourceName:       domainAddr,
						ImportState:        true,
						ImportStateId:      "domain-live",
						ImportStatePersist: true,
					},
					{
						Config:            config,
						ConfigPlanChecks:  plansNothing(),
						ConfigStateChecks: domainState("www_redirect", knownvalue.Null()),
					},
					{
						PreConfig:         changeDomain(f, verifyDomain),
						Config:            config,
						ConfigPlanChecks:  plansNothing(),
						ConfigStateChecks: domainState("www_redirect", knownvalue.StringExact(redirect)),
						Check:             domainPatches(f),
					},
				},
			})
		})
	}
}

// TestDomainSettingsWaitPlan: with wait_for_verification on, adding a
// subdomain to a verified domain waits for that subdomain to verify, and for a
// root_to_www redirect to be on, which happens after that.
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

// A root_to_www redirect that never turns on ends the wait with a warning of
// its own, since nothing is left to do in DNS.
func TestWaitForDomainVerification_RedirectNotActive(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	attrs := seedDomain(map[string]any{"name": "stuck.example.com"}, "")
	verifyDomain(attrs)
	patchDomain(attrs, map[string]any{"www_redirect": "root_to_www"})
	f.objects["domain"] = map[string]map[string]any{"domain-1": attrs}

	var diags diag.Diagnostics
	plan := DomainResourceModel{WWWRedirect: types.StringValue("root_to_www"), VerificationTimeout: types.Int64Value(2)}
	d := waitForDomainVerification(t.Context(), client.NewClient("test-token", client.WithBaseURL(baseURL)), "domain-1", plan, &diags)
	if d == nil || !d.Attributes.Verified() || d.Attributes.Redirect != nil {
		t.Errorf("domain = %+v, want it verified without a redirect", d)
	}
	if len(diags) != 1 || diags[0].Severity() != diag.SeverityWarning || diags[0].Summary() != "Domain redirect not active" {
		t.Errorf("diagnostics = %v, want one warning that the redirect is not active", diags)
	}
}
