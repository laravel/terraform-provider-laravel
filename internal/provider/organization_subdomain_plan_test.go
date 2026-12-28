package provider

import (
	"fmt"
	"maps"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

const (
	docsSubdomain = "laravel_cloud_organization_subdomain.docs"
	helpSubdomain = "laravel_cloud_organization_subdomain.help"
)

// subdomainsConfig has two environments, env and other, and two subdomains,
// docs and help, with the attributes given besides their domain.
func subdomainsConfig(baseURL, docs, help string) string {
	return providerCfg(baseURL) + appEnvStack + fmt.Sprintf(`
resource "laravel_cloud_environment" "other" {
  application_id = laravel_cloud_application.app.id
  name           = "other"
  branch         = "main"
}

resource "laravel_cloud_organization_subdomain" "docs" {
  organization_domain_id = %[1]q
  %[2]s
}

resource "laravel_cloud_organization_subdomain" "help" {
  organization_domain_id = %[1]q
  subdomain              = "help"
  %[3]s
}
`, fakeOrgDomainID, docs, help)
}

const (
	docsOnEnv   = "subdomain = \"docs\"\n  environment_id = laravel_cloud_environment.env.id"
	docsOnOther = "subdomain = \"docs\"\n  environment_id = laravel_cloud_environment.other.id"
	helpToDocs  = "redirect_domain_id = laravel_cloud_organization_subdomain.docs.domain_id"
	helpOnEnv   = "environment_id = laravel_cloud_environment.env.id"
)

// subdomainImportID is the ID a subdomain is imported with.
func subdomainImportID(addr string) resource.ImportStateIdFunc {
	return func(s *terraform.State) (string, error) {
		return fakeOrgDomainID + ":" + s.RootModule().Resources[addr].Primary.ID, nil
	}
}

func subdomainPlans(docs, help plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
		plancheck.ExpectResourceAction(docsSubdomain, docs),
		plancheck.ExpectResourceAction(helpSubdomain, help),
	}}
}

// subdomainIs checks where a subdomain points, both in the state and in Laravel
// Cloud. target is the address of the environment serving it, or of the
// subdomain it redirects to.
func subdomainIs(f *fakeCloud, addr, target string, wildcard bool) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		resources := s.RootModule().Resources
		attrs, to := resources[addr].Primary.Attributes, resources[target].Primary
		f.mu.Lock()
		defer f.mu.Unlock()
		domain := f.subdomains.items[resources[addr].Primary.ID].domain

		want := map[string]string{"environment_id": to.ID, "domain_id": domain, "redirect_domain_id": ""}
		gotEnv, gotRedirect := f.parents["domain"][domain], f.subdomains.redirects[domain]
		if target == docsSubdomain {
			want = map[string]string{"environment_id": "", "domain_id": "", "redirect_domain_id": to.Attributes["domain_id"]}
			gotEnv = ""
		}
		want["wildcard"] = fmt.Sprint(wildcard)
		for name, value := range want {
			if attrs[name] != value {
				return fmt.Errorf("%s has %s = %q in the state, want %q", addr, name, attrs[name], value)
			}
		}
		if gotEnv != want["environment_id"] || gotRedirect != want["redirect_domain_id"] {
			return fmt.Errorf("Laravel Cloud has %s on environment %q, redirecting to %q; want %v", addr, gotEnv, gotRedirect, want)
		}
		if got := f.objects["domain"][domain]["wildcard_enabled"]; got != wildcard {
			return fmt.Errorf("Laravel Cloud has wildcard %v on %s, want %v", got, addr, wildcard)
		}
		return nil
	}
}

// domainOf returns the ID of the domain Laravel Cloud has under that name. The
// caller holds f.mu.
func (f *fakeCloud) domainOf(name string) string {
	for id, attrs := range f.objects["domain"] {
		if attrs["name"] == name {
			return id
		}
	}
	return ""
}

// TestOrganizationSubdomainPlan points one subdomain at an environment and
// redirects another to it. Every change is made in place and leaves nothing to
// plan, also when it gives a subdomain another domain_id, except a new name.
func TestOrganizationSubdomainPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	config := func(docs, help string) string { return subdomainsConfig(baseURL, docs, help) }
	var first string
	domainChanged := func(s *terraform.State) error {
		id := s.RootModule().Resources[docsSubdomain].Primary.Attributes["domain_id"]
		if id == first {
			return fmt.Errorf("domain_id is still %q", id)
		}
		first = id
		return nil
	}
	const env, other = "laravel_cloud_environment.env", "laravel_cloud_environment.other"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config(docsOnEnv, helpToDocs),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(docsSubdomain, "name", "docs.acme-demo.dev"),
					subdomainIs(f, docsSubdomain, env, false),
					subdomainIs(f, helpSubdomain, docsSubdomain, false),
					domainChanged,
				),
			},
			{Config: config(docsOnEnv, helpToDocs), ConfigPlanChecks: planNothing()},
			{
				// The redirect follows the subdomain's new domain.
				Config:           config(docsOnEnv+"\n  wildcard = true", helpToDocs),
				ConfigPlanChecks: subdomainPlans(plancheck.ResourceActionUpdate, plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(
					subdomainIs(f, docsSubdomain, env, true),
					subdomainIs(f, helpSubdomain, docsSubdomain, false),
					domainChanged,
				),
			},
			{ResourceName: docsSubdomain, ImportState: true, ImportStateIdFunc: subdomainImportID(docsSubdomain), ImportStateVerify: true},
			{ResourceName: helpSubdomain, ImportState: true, ImportStateIdFunc: subdomainImportID(helpSubdomain), ImportStateVerify: true},
			{
				// Leaving the wildcard out turns it off.
				Config:           config(docsOnEnv, helpToDocs),
				ConfigPlanChecks: subdomainPlans(plancheck.ResourceActionUpdate, plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(
					subdomainIs(f, docsSubdomain, env, false),
					domainChanged,
				),
			},
			{
				Config:           config(docsOnOther, helpToDocs),
				ConfigPlanChecks: subdomainPlans(plancheck.ResourceActionUpdate, plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(
					subdomainIs(f, docsSubdomain, other, false),
					subdomainIs(f, helpSubdomain, docsSubdomain, false),
				),
			},
			{
				Config:           config(docsOnOther, helpOnEnv),
				ConfigPlanChecks: subdomainPlans(plancheck.ResourceActionNoop, plancheck.ResourceActionUpdate),
				Check:            subdomainIs(f, helpSubdomain, env, false),
			},
			{
				Config:           config(docsOnOther, helpToDocs),
				ConfigPlanChecks: subdomainPlans(plancheck.ResourceActionNoop, plancheck.ResourceActionUpdate),
				Check:            subdomainIs(f, helpSubdomain, docsSubdomain, false),
			},
			{
				Config:           config("subdomain = \"manual\"\n  environment_id = laravel_cloud_environment.env.id", helpToDocs),
				ConfigPlanChecks: subdomainPlans(plancheck.ResourceActionReplace, plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(docsSubdomain, "name", "manual.acme-demo.dev"),
					subdomainIs(f, docsSubdomain, env, false),
					subdomainIs(f, helpSubdomain, docsSubdomain, false),
				),
			},
		},
	})
}

// TestOrganizationSubdomainRequestsPlan checks what is sent: a wildcard only for
// a subdomain that an environment serves, and nothing when only the wait
// settings change.
func TestOrganizationSubdomainRequestsPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	sent := func(want ...fakeDNSWrite) resource.TestCheckFunc {
		return func(s *terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			got := f.subdomains.writes
			f.subdomains.writes = nil
			if len(got) != len(want) {
				return fmt.Errorf("sent %v, want %v", got, want)
			}
			for i := range want {
				if got[i].method != want[i].method || !maps.Equal(got[i].body, want[i].body) {
					return fmt.Errorf("sent %v, want %v", got, want)
				}
			}
			return nil
		}
	}
	f.envs["env-fixed"] = &client.EnvironmentData{ID: "env-fixed"}
	f.objects["domain"] = map[string]map[string]any{"domain-fixed": seedDomain(map[string]any{"name": "example.com"}, "")}
	f.parents["domain"] = map[string]string{"domain-fixed": "env-fixed"}
	config := func(attrs string) string {
		return providerCfg(baseURL) + fmt.Sprintf(`
resource "laravel_cloud_organization_subdomain" "docs" {
  organization_domain_id = %q
  subdomain              = "docs"
  %s
}
`, fakeOrgDomainID, attrs)
	}
	const served = `environment_id = "env-fixed"`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config(served),
				Check: sent(fakeDNSWrite{"POST", map[string]any{
					"subdomain": "docs", "mode": "environment", "environment_id": "env-fixed", "wildcard": false,
				}}),
			},
			{
				Config: config(served + "\n  wait_for_verification = true\n  verification_timeout = 5"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(docsSubdomain, plancheck.ResourceActionUpdate),
				}},
				Check: sent(),
			},
			{
				Config: config(served + "\n  wildcard = true"),
				Check: sent(fakeDNSWrite{"PUT", map[string]any{
					"mode": "environment", "environment_id": "env-fixed", "wildcard": true,
				}}),
			},
			{
				Config: config(`redirect_domain_id = "domain-fixed"` + "\n  wait_for_verification = true"),
				Check:  sent(fakeDNSWrite{"PUT", map[string]any{"mode": "redirect", "redirect_domain_id": "domain-fixed"}}),
			},
		},
	})
}

// TestOrganizationSubdomainDriftPlan puts back what was changed outside
// Terraform: the wildcard, the domain a subdomain needs, and the subdomain
// itself. A 404 that does not say the subdomain is gone keeps it.
func TestOrganizationSubdomainDriftPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	config := subdomainsConfig(baseURL, docsOnEnv, helpToDocs)
	locked := func(change func()) func() {
		return func() {
			f.mu.Lock()
			defer f.mu.Unlock()
			change()
		}
	}
	docs := func() *fakeSubdomain {
		for _, s := range f.subdomains.items {
			if s.name == "docs.acme-demo.dev" {
				return s
			}
		}
		t.Fatal("no docs subdomain")
		return nil
	}
	both := resource.ComposeAggregateTestCheckFunc(
		subdomainIs(f, docsSubdomain, "laravel_cloud_environment.env", false),
		subdomainIs(f, helpSubdomain, docsSubdomain, false),
	)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config, Check: both},
			{
				PreConfig: locked(func() {
					s := docs()
					f.connectSubdomain(s, map[string]any{"mode": "environment", "environment_id": f.parents["domain"][s.domain], "wildcard": true})
				}),
				Config:           config,
				ConfigPlanChecks: subdomainPlans(plancheck.ResourceActionUpdate, plancheck.ResourceActionUpdate),
				Check:            both,
			},
			{
				// Deleted from the environment's page, which disconnects both.
				PreConfig:        locked(func() { f.deleteDomain(docs().domain) }),
				Config:           config,
				ConfigPlanChecks: subdomainPlans(plancheck.ResourceActionUpdate, plancheck.ResourceActionUpdate),
				Check:            both,
			},
			{
				PreConfig: locked(func() {
					f.deleteDomain(docs().domain)
					maps.DeleteFunc(f.subdomains.items, func(_ string, s *fakeSubdomain) bool { return s.name == "docs.acme-demo.dev" })
				}),
				Config:           config,
				ConfigPlanChecks: subdomainPlans(plancheck.ResourceActionCreate, plancheck.ResourceActionUpdate),
				Check:            both,
			},
			{
				PreConfig:   locked(func() { f.orgDomains.unavailable = true }),
				Config:      config,
				ExpectError: regexp.MustCompile(`(?s)could\s+not\s+be\s+listed\s+to\s+confirm\s+it\s+is\s+gone`),
			},
			{
				PreConfig:        locked(func() { f.orgDomains.unavailable = false }),
				Config:           config,
				ConfigPlanChecks: planNothing(),
			},
			{
				PreConfig:   locked(func() { f.subdomains.deletesNotFound = 1 }),
				Config:      subdomainsConfig(baseURL, docsOnEnv, helpToDocs+"\n  count = 0"),
				ExpectError: regexp.MustCompile(`Error deleting subdomain`),
			},
			{Config: config, ConfigPlanChecks: planNothing()},
		},
	})
}

// TestOrganizationSubdomainHiddenTargetPlan: Laravel Cloud leaves out a target
// that the token cannot view, which says nothing about the subdomain. The state
// is kept, and nothing is planned.
func TestOrganizationSubdomainHiddenTargetPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	f.envs["env-fixed"] = &client.EnvironmentData{ID: "env-fixed"}
	config := providerCfg(baseURL) + fmt.Sprintf(`
resource "laravel_cloud_organization_subdomain" "docs" {
  organization_domain_id = %[1]q
  subdomain              = "docs"
  environment_id         = "env-fixed"
  wildcard               = true
}

resource "laravel_cloud_organization_subdomain" "help" {
  organization_domain_id = %[1]q
  subdomain              = "help"
  redirect_domain_id     = laravel_cloud_organization_subdomain.docs.domain_id
}
`, fakeOrgDomainID)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.subdomains.hideTargets = true
				},
				Config:           config,
				ConfigPlanChecks: planNothing(),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(docsSubdomain, "environment_id", "env-fixed"),
					resource.TestCheckResourceAttr(docsSubdomain, "wildcard", "true"),
					resource.TestCheckResourceAttrPair(helpSubdomain, "redirect_domain_id", docsSubdomain, "domain_id"),
				),
			},
		},
	})
}

// TestOrganizationSubdomainPrimaryPlan makes a new subdomain its environment's
// primary domain in one apply, which takes waiting for it to verify, also after
// its wildcard changes. A primary subdomain cannot be moved. Destroying both
// clears the primary domain first.
func TestOrganizationSubdomainPrimaryPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	config := func(docs string) string {
		return subdomainsConfig(baseURL, docs+"\n  wait_for_verification = true\n  verification_timeout = 5", helpToDocs) + `
resource "laravel_cloud_environment_primary_domain" "env" {
  environment_id = laravel_cloud_environment.env.id
  domain_id      = laravel_cloud_organization_subdomain.docs.domain_id
}
`
	}
	primary := func(s *terraform.State) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		id := s.RootModule().Resources[docsSubdomain].Primary.Attributes["domain_id"]
		if got := f.primaryDomain(s.RootModule().Resources["laravel_cloud_environment.env"].Primary.ID).RelatedID(); id == "" || got != id {
			return fmt.Errorf("primary domain is %q, want %q", got, id)
		}
		return nil
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config(docsOnEnv), Check: primary},
			{Config: config(docsOnEnv), ConfigPlanChecks: planNothing()},
			{Config: config(docsOnEnv + "\n  wildcard = true"), Check: primary},
			{
				Config:      config(docsOnOther + "\n  wildcard = true"),
				ExpectError: regexp.MustCompile(`(?s)environment's\s+primary\s+domain`),
			},
			{Config: config(docsOnEnv + "\n  wildcard = true"), ConfigPlanChecks: planNothing(), Check: primary},
		},
	})
}

// TestOrganizationSubdomainUnreadDomainPlan: a subdomain whose domain_id can't
// be read once it is created is kept, not replaced, and the next plan reads it.
func TestOrganizationSubdomainUnreadDomainPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	f.envs["env-fixed"] = &client.EnvironmentData{ID: "env-fixed"}
	f.subdomains.forbidLists = 1
	config := providerCfg(baseURL) + fmt.Sprintf(`
resource "laravel_cloud_organization_subdomain" "docs" {
  organization_domain_id = %q
  subdomain              = "docs"
  environment_id         = "env-fixed"
  wait_for_verification  = true
}
`, fakeOrgDomainID)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config, Check: resource.TestCheckNoResourceAttr(docsSubdomain, "domain_id")},
			{
				Config:           config,
				ConfigPlanChecks: planNothing(),
				Check: func(s *terraform.State) error {
					f.mu.Lock()
					defer f.mu.Unlock()
					return resource.TestCheckResourceAttr(docsSubdomain, "domain_id", f.domainOf("docs.acme-demo.dev"))(s)
				},
			},
		},
	})
}

// TestOrganizationSubdomainInvalidPlan refuses, before anything is sent, what
// the API would refuse or read another way.
func TestOrganizationSubdomainInvalidPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	const served, redirected = "\n  environment_id = \"env-1\"", "\n  redirect_domain_id = \"domain-1\""
	var steps []resource.TestStep
	for _, tc := range []struct{ attrs, want string }{
		{`subdomain = "www"` + served, `subdomain value must be none of`},
		{`subdomain = "Docs"` + served, `single name of lowercase`},
		{`subdomain = "api.docs"` + served, `single name of lowercase`},
		{`subdomain = "docs-"` + served, `single name of lowercase`},
		{`subdomain = ""` + served, `single name of lowercase`},
		{`subdomain = "` + fmt.Sprintf("%064d", 0) + `"` + served, `at most 63`},
		{`subdomain = "docs"`, `No attribute specified when one \(and only one\)`},
		{`subdomain = "docs"` + served + redirected, `2 attributes specified when one \(and only one\)`},
		{`subdomain = "docs"` + redirected + "\n  wildcard = true", `Unexpected wildcard`},
		{`subdomain = "docs"` + "\n  environment_id = \"env/1\"", `Invalid ID`},
	} {
		steps = append(steps, resource.TestStep{
			Config: providerCfg(baseURL) + fmt.Sprintf(`
resource "laravel_cloud_organization_subdomain" "docs" {
  organization_domain_id = %q
  %s
}
`, fakeOrgDomainID, tc.attrs),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(tc.want),
		})
	}
	resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: testAccProtoV6ProviderFactories, Steps: steps})
	if len(f.subdomains.writes) != 0 {
		t.Errorf("sent %v", f.subdomains.writes)
	}
}

// TestOrganizationSubdomainLateRedirectPlan: a wildcard on a subdomain that
// redirects to one created in the same apply is refused once the apply knows it
// redirects, before the subdomain is sent.
func TestOrganizationSubdomainLateRedirectPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config:      subdomainsConfig(baseURL, docsOnEnv, helpToDocs+"\n  wildcard = true"),
			ExpectError: regexp.MustCompile(`Unexpected wildcard`),
		}},
	})
	if len(f.subdomains.writes) != 1 {
		t.Errorf("sent %v, want only the subdomain it redirects to", f.subdomains.writes)
	}
}

// TestOrganizationSubdomainIgnoreChangesPlan: ignore_changes keeps a value of
// the state next to the configured ones after the configuration is validated, so
// the plan is what has to refuse a combination that is not allowed. Nothing is
// sent then.
func TestOrganizationSubdomainIgnoreChangesPlan(t *testing.T) {
	const served, redirected = `environment_id = "env-fixed"`, `redirect_domain_id = "domain-fixed"`
	for name, tc := range map[string]struct{ before, after, ignored, want string }{
		"redirect while the environment is ignored":   {served, redirected, "environment_id", `Conflicting targets`},
		"environment while the redirect is ignored":   {redirected, served, "redirect_domain_id", `Conflicting targets`},
		"redirect while the wildcard is ignored":      {served + "\n  wildcard = true", redirected, "wildcard", `Unexpected wildcard`},
		"redirect while both of the rest are ignored": {served + "\n  wildcard = true", redirected, "environment_id, wildcard", `Conflicting targets`},
	} {
		t.Run(name, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			f.envs["env-fixed"] = &client.EnvironmentData{ID: "env-fixed"}
			f.objects["domain"] = map[string]map[string]any{"domain-fixed": seedDomain(map[string]any{"name": "example.com"}, "")}
			f.parents["domain"] = map[string]string{"domain-fixed": "env-fixed"}
			config := func(attrs string) string {
				return providerCfg(baseURL) + fmt.Sprintf(`
resource "laravel_cloud_organization_subdomain" "docs" {
  organization_domain_id = %q
  subdomain              = "docs"
  %s

  lifecycle {
    ignore_changes = [%s]
  }
}
`, fakeOrgDomainID, attrs, tc.ignored)
			}
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: config(tc.before)},
					{Config: config(tc.after), ExpectError: regexp.MustCompile(tc.want)},
					{Config: config(tc.before), ConfigPlanChecks: planNothing()},
				},
			})
			if len(f.subdomains.writes) != 1 {
				t.Errorf("sent %v, want only the create", f.subdomains.writes)
			}
		})
	}
}

// TestOrganizationSubdomainIgnoredTargetPlan: a subdomain disconnected outside
// Terraform stays that way while its target is ignored, and cannot be given a
// wildcard then. A new name replaces it, which connects it again, as Terraform
// creates a replacement from the configuration without ignore_changes.
func TestOrganizationSubdomainIgnoredTargetPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	f.envs["env-fixed"] = &client.EnvironmentData{ID: "env-fixed"}
	config := func(label, extra string) string {
		return providerCfg(baseURL) + fmt.Sprintf(`
resource "laravel_cloud_organization_subdomain" "docs" {
  organization_domain_id = %q
  subdomain              = %q
  %s

  lifecycle {
    ignore_changes = [environment_id]
  }
}
`, fakeOrgDomainID, label, extra)
	}
	const served = `environment_id = "env-fixed"`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config("docs", served)},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.deleteDomain(f.domainOf("docs.acme-demo.dev"))
				},
				Config:           config("docs", served),
				ConfigPlanChecks: planNothing(),
			},
			{Config: config("docs", served+"\n  wildcard = true"), ExpectError: regexp.MustCompile(`Missing target`)},
			{
				Config: config("manual", served+"\n  wildcard = true"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(docsSubdomain, "environment_id", "env-fixed"),
					resource.TestCheckResourceAttr(docsSubdomain, "wildcard", "true"),
				),
			},
			{
				Config: config("guide", `redirect_domain_id = "domain-fixed"`),
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.objects["domain"]["domain-fixed"] = seedDomain(map[string]any{"name": "example.com"}, "")
					f.parents["domain"]["domain-fixed"] = "env-fixed"
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(docsSubdomain, "redirect_domain_id", "domain-fixed"),
					resource.TestCheckNoResourceAttr(docsSubdomain, "environment_id"),
				),
			},
		},
	})
}

// TestOrganizationSubdomainKnownDomainPlan: the plan shows a domain_id that
// stays, and leaves one that may change for the apply.
func TestOrganizationSubdomainKnownDomainPlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: subdomainsConfig(baseURL, docsOnEnv, helpToDocs)},
			{
				Config:           subdomainsConfig(baseURL, docsOnEnv+"\n  verification_timeout = 5", helpToDocs),
				ConfigPlanChecks: subdomainPlans(plancheck.ResourceActionUpdate, plancheck.ResourceActionNoop),
			},
			{
				Config: subdomainsConfig(baseURL, docsOnOther, helpToDocs),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectUnknownValue(docsSubdomain, tfjsonpath.New("domain_id")),
				}},
			},
		},
	})
}
