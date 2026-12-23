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

const primaryDomainAddr = "laravel_cloud_environment_primary_domain.env"

// primaryDomainConfig has two domains, first and second, the first under
// name, and makes primary the environment's primary domain, or none when it
// is empty.
func primaryDomainConfig(baseURL, name, primary string) string {
	config := providerCfg(baseURL) + appEnvStack + fmt.Sprintf(`
resource "laravel_cloud_domain" "first" {
  environment_id        = laravel_cloud_environment.env.id
  name                  = %q
  wait_for_verification = true
  verification_timeout  = 5
}

resource "laravel_cloud_domain" "second" {
  environment_id        = laravel_cloud_environment.env.id
  name                  = "second.example.com"
  wait_for_verification = true
  verification_timeout  = 5
}
`, name)
	if primary == "" {
		return config
	}
	return config + fmt.Sprintf(`
resource "laravel_cloud_environment_primary_domain" "env" {
  environment_id = laravel_cloud_environment.env.id
  domain_id      = laravel_cloud_domain.%s.id
}
`, primary)
}

// primaryDomainIs checks that the named domain is primary, or none when name
// is empty, and how many times the provider set or cleared one so far.
func primaryDomainIs(f *fakeCloud, name string, writes int) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		resources := s.RootModule().Resources
		want := ""
		if name != "" {
			want = resources["laravel_cloud_domain."+name].Primary.ID
			if got := resources[primaryDomainAddr].Primary.Attributes["domain_id"]; got != want {
				return fmt.Errorf("state has domain_id %q, want %q", got, want)
			}
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if got := f.primaryDomain(resources["laravel_cloud_environment.env"].Primary.ID).RelatedID(); got != want {
			return fmt.Errorf("Laravel Cloud has primary domain %q, want %q", got, want)
		}
		if f.primaryDomainWrites != writes {
			return fmt.Errorf("%d primary domain writes, want %d", f.primaryDomainWrites, writes)
		}
		return nil
	}
}

// setPrimaryDomain makes the domain of that name primary on every environment
// that has it, as the dashboard would, or clears them all when name is empty.
func setPrimaryDomain(f *fakeCloud, name string) func() {
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		clear(f.primaryDomains)
		for id, attrs := range f.objects["domain"] {
			if name != "" && attrs["name"] == name {
				f.primaryDomains[f.parents["domain"][id]] = id
			}
		}
	}
}

func primaryDomainPlans(action plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
		plancheck.ExpectResourceAction(primaryDomainAddr, action),
	}}
}

// TestEnvironmentPrimaryDomainPlan sets a primary domain, changes it in place,
// puts it back after the dashboard changed or cleared it, and clears it on
// destroy without touching the domains.
func TestEnvironmentPrimaryDomainPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	config := func(primary string) string { return primaryDomainConfig(baseURL, "first.example.com", primary) }

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config("first"), Check: primaryDomainIs(f, "first", 1)},
			{Config: config("first"), ConfigPlanChecks: planNothing()},
			{
				Config:           config("second"),
				ConfigPlanChecks: primaryDomainPlans(plancheck.ResourceActionUpdate),
				Check:            primaryDomainIs(f, "second", 2),
			},
			{
				PreConfig:        setPrimaryDomain(f, "first.example.com"),
				Config:           config("second"),
				ConfigPlanChecks: primaryDomainPlans(plancheck.ResourceActionUpdate),
				Check:            primaryDomainIs(f, "second", 3),
			},
			{
				PreConfig:        setPrimaryDomain(f, ""),
				Config:           config("second"),
				ConfigPlanChecks: primaryDomainPlans(plancheck.ResourceActionCreate),
				Check:            primaryDomainIs(f, "second", 4),
			},
			{ResourceName: primaryDomainAddr, ImportState: true, ImportStateVerify: true},
			{
				Config: config(""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(primaryDomainAddr, plancheck.ResourceActionDestroy),
					plancheck.ExpectResourceAction("laravel_cloud_domain.second", plancheck.ResourceActionNoop),
				}},
				Check: primaryDomainIs(f, "", 5),
			},
			{Config: config(""), ConfigPlanChecks: planNothing()},
		},
	})
}

// TestEnvironmentPrimaryDomainReplacedPlan: renaming a domain replaces it,
// which leaves the environment without a primary domain until the same apply
// makes the new one primary.
func TestEnvironmentPrimaryDomainReplacedPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: primaryDomainConfig(baseURL, "first.example.com", "first"), Check: primaryDomainIs(f, "first", 1)},
			{
				Config:           primaryDomainConfig(baseURL, "renamed.example.com", "first"),
				ConfigPlanChecks: primaryDomainPlans(plancheck.ResourceActionUpdate),
				Check:            primaryDomainIs(f, "first", 2),
			},
			{Config: primaryDomainConfig(baseURL, "renamed.example.com", "first"), ConfigPlanChecks: planNothing()},
		},
	})
}

// TestEnvironmentPrimaryDomainUnverifiedPlan: Laravel Cloud refuses a domain
// that is not verified, and the apply after it verifies makes it primary.
func TestEnvironmentPrimaryDomainUnverifiedPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	config := primaryDomainConfig(baseURL, "never.example.com", "first")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config, ExpectError: regexp.MustCompile(`(?s)Error setting the primary domain.*Only\s+verified\s+root\s+domains`)},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					for _, attrs := range f.objects["domain"] {
						verifyDomain(attrs)
					}
				},
				Config:           config,
				ConfigPlanChecks: primaryDomainPlans(plancheck.ResourceActionCreate),
				Check:            primaryDomainIs(f, "first", 1),
			},
		},
	})
}

// TestEnvironmentPrimaryDomainNotReportedPlan: a response without the primary
// domain says nothing about it, so nothing is planned. An import has no
// earlier value to keep, so it fails.
func TestEnvironmentPrimaryDomainNotReportedPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	config := primaryDomainConfig(baseURL, "first.example.com", "first")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.hidePrimaryDomain = true
				},
				Config:           config,
				ConfigPlanChecks: planNothing(),
			},
			{
				ResourceName: primaryDomainAddr,
				ImportState:  true,
				ExpectError:  regexp.MustCompile(`Laravel\s+Cloud\s+did\s+not\s+report\s+the\s+primary\s+domain`),
			},
		},
	})
}

// TestEnvironmentPrimaryDomainEnvironmentGonePlan: with the environment
// deleted outside Terraform there is nothing left to clear, and the next apply
// sets everything up again.
func TestEnvironmentPrimaryDomainEnvironmentGonePlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	config := primaryDomainConfig(baseURL, "first.example.com", "first")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					clear(f.envs)
					clear(f.objects["domain"])
				},
				Config:           config,
				ConfigPlanChecks: primaryDomainPlans(plancheck.ResourceActionCreate),
				Check:            primaryDomainIs(f, "first", 2),
			},
		},
	})
}

// TestEnvironmentPrimaryDomainDestroyPlan: destroying it fails when Laravel
// Cloud refuses to clear the primary domain, but not when the environment was
// deleted since the last refresh, although both writes are answered with a
// redirect.
func TestEnvironmentPrimaryDomainDestroyPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	config := func(primary string) string { return primaryDomainConfig(baseURL, "first.example.com", primary) }
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
		Steps: []resource.TestStep{
			{Config: config("first"), Check: primaryDomainIs(f, "first", 1)},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.redirectWrites = 1
				},
				Config:      config(""),
				ExpectError: regexp.MustCompile(`Error clearing the primary domain`),
			},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					clear(f.envs)
				},
				Config:           config(""),
				ConfigPlanChecks: primaryDomainPlans(plancheck.ResourceActionDestroy),
			},
		},
	})
}

// TestEnvironmentPrimaryDomainEnvironmentChangePlan: pointing it at another
// environment clears the primary domain of the one it leaves, also when the
// replacement goes first.
func TestEnvironmentPrimaryDomainEnvironmentChangePlan(t *testing.T) {
	t.Run("destroy first", func(t *testing.T) {
		testPrimaryDomainEnvironmentChange(t, false, plancheck.ResourceActionDestroyBeforeCreate)
	})
	t.Run("create first", func(t *testing.T) {
		testPrimaryDomainEnvironmentChange(t, true, plancheck.ResourceActionCreateBeforeDestroy)
	})
}

func testPrimaryDomainEnvironmentChange(t *testing.T, createBeforeDestroy bool, action plancheck.ResourceActionType) {
	f, baseURL := newFakeCloud(t)
	config := func(env, domain string) string {
		return primaryDomainConfig(baseURL, "first.example.com", "") + fmt.Sprintf(`
resource "laravel_cloud_environment" "staging" {
  application_id = laravel_cloud_application.app.id
  name           = "staging"
  branch         = "develop"
}

resource "laravel_cloud_domain" "staging" {
  environment_id        = laravel_cloud_environment.staging.id
  name                  = "staging.example.com"
  wait_for_verification = true
  verification_timeout  = 5
}

resource "laravel_cloud_environment_primary_domain" "env" {
  environment_id = laravel_cloud_environment.%s.id
  domain_id      = laravel_cloud_domain.%s.id

  lifecycle {
    create_before_destroy = %t
  }
}
`, env, domain, createBeforeDestroy)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config("env", "first"), Check: primaryDomainIs(f, "first", 1)},
			{
				Config:           config("staging", "staging"),
				ConfigPlanChecks: primaryDomainPlans(action),
				Check: func(s *terraform.State) error {
					resources := s.RootModule().Resources
					f.mu.Lock()
					defer f.mu.Unlock()
					for env, want := range map[string]string{"env": "", "staging": resources["laravel_cloud_domain.staging"].Primary.ID} {
						id := resources["laravel_cloud_environment."+env].Primary.ID
						if got := f.primaryDomain(id).RelatedID(); got != want {
							return fmt.Errorf("environment %s has primary domain %q, want %q", env, got, want)
						}
					}
					return nil
				},
			},
		},
	})
}

// TestEnvironmentPrimaryDomainReplacedInPlacePlan: a replacement on the same
// environment, whichever of the two instances goes first and whether or not
// the domain changes, leaves the environment with its primary domain.
func TestEnvironmentPrimaryDomainReplacedInPlacePlan(t *testing.T) {
	for _, tc := range []struct {
		name, after         string
		createBeforeDestroy bool
		action              plancheck.ResourceActionType
		writes              int
	}{
		{"create first, another domain", "second", true, plancheck.ResourceActionCreateBeforeDestroy, 2},
		{"create first, same domain", "first", true, plancheck.ResourceActionCreateBeforeDestroy, 2},
		{"destroy first, same domain", "first", false, plancheck.ResourceActionDestroyBeforeCreate, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			config := func(trigger, domain string) string {
				return primaryDomainConfig(baseURL, "first.example.com", "") + fmt.Sprintf(`
resource "laravel_cloud_application" "other" {
  name       = %q
  repository = "acme/other"
  region     = "us-east-2"
}

resource "laravel_cloud_environment_primary_domain" "env" {
  environment_id = laravel_cloud_environment.env.id
  domain_id      = laravel_cloud_domain.%s.id

  lifecycle {
    create_before_destroy = %t
    replace_triggered_by  = [laravel_cloud_application.other.name]
  }
}
`, trigger, domain, tc.createBeforeDestroy)
			}
			resource.Test(t, resource.TestCase{
				TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_2_0)},
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: config("before", "first"), Check: primaryDomainIs(f, "first", 1)},
					{
						Config:           config("after", tc.after),
						ConfigPlanChecks: primaryDomainPlans(tc.action),
						Check:            primaryDomainIs(f, tc.after, tc.writes),
					},
					{Config: config("after", tc.after), ConfigPlanChecks: planNothing()},
				},
			})
		})
	}
}
