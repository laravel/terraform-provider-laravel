package provider

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/laravel/terraform-provider-laravel/internal/client"
)

const usesFlagsAddr = "laravel_cloud_environment.env"

// setUsesFlags changes both flags on the environment named production, as the
// dashboard would.
func setUsesFlags(f *fakeCloud, vanity, purge bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, env := range f.envs {
		if env.Attributes.Name == "production" {
			env.Attributes.UsesVanityDomain = ptr(vanity)
			env.Attributes.UsesPurgeEdgeCacheOnDeploy = ptr(purge)
		}
	}
}

// usesFlagsAre checks both flags as Laravel Cloud holds them for the
// environment named production.
func usesFlagsAre(f *fakeCloud, vanity, purge bool) resource.TestCheckFunc {
	return func(*terraform.State) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, env := range f.envs {
			if env.Attributes.Name != "production" {
				continue
			}
			isOn := func(p *bool) bool { return p != nil && *p }
			gotVanity, gotPurge := isOn(env.Attributes.UsesVanityDomain), isOn(env.Attributes.UsesPurgeEdgeCacheOnDeploy)
			if gotVanity != vanity || gotPurge != purge {
				return fmt.Errorf("Laravel Cloud has uses_vanity_domain = %t and uses_purge_edge_cache_on_deploy = %t, "+
					"want %t and %t", gotVanity, gotPurge, vanity, purge)
			}
			return nil
		}
		return fmt.Errorf("no environment named production")
	}
}

func usesFlagsInState(vanity, purge knownvalue.Check) []statecheck.StateCheck {
	return []statecheck.StateCheck{
		statecheck.ExpectKnownValue(usesFlagsAddr, tfjsonpath.New("uses_vanity_domain"), vanity),
		statecheck.ExpectKnownValue(usesFlagsAddr, tfjsonpath.New("uses_purge_edge_cache_on_deploy"), purge),
	}
}

// TestEnvironmentUsesFlagsDriftPlan: uses_vanity_domain and
// uses_purge_edge_cache_on_deploy are read back, so a change made in the
// dashboard shows in the next plan, and the apply puts the configured values
// back. An import records them too.
func TestEnvironmentUsesFlagsDriftPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	config := environmentSettingsConfig(baseURL, `
  uses_vanity_domain              = false
  uses_purge_edge_cache_on_deploy = false`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:            config,
				ConfigStateChecks: usesFlagsInState(knownvalue.Bool(false), knownvalue.Bool(false)),
				Check:             usesFlagsAre(f, false, false),
			},
			{
				PreConfig: func() { setUsesFlags(f, true, true) },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(usesFlagsAddr, plancheck.ResourceActionUpdate),
					plancheck.ExpectKnownValue(usesFlagsAddr, tfjsonpath.New("uses_vanity_domain"), knownvalue.Bool(false)),
					plancheck.ExpectKnownValue(usesFlagsAddr, tfjsonpath.New("uses_purge_edge_cache_on_deploy"), knownvalue.Bool(false)),
				}},
				Check: usesFlagsAre(f, false, false),
			},
			{
				ResourceName:            usesFlagsAddr,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"php_version"},
			},
			{
				Config:           config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
	})
}

// TestEnvironmentUsesFlagsUnsetPlan: left unset, both flags record what
// Laravel Cloud has, which is on for a new environment, and follow a change
// made in the dashboard without planning anything.
func TestEnvironmentUsesFlagsUnsetPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	config := environmentSettingsConfig(baseURL, "")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:            config,
				ConfigStateChecks: usesFlagsInState(knownvalue.Bool(true), knownvalue.Bool(true)),
			},
			{
				PreConfig:         func() { setUsesFlags(f, true, false) },
				Config:            config,
				ConfigPlanChecks:  resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				ConfigStateChecks: usesFlagsInState(knownvalue.Bool(true), knownvalue.Bool(false)),
			},
		},
	})
}

// TestEnvironmentUsesFlagsUpgradePlan: state written while the API did not
// report the flags holds null for an unset one and the configured value for a
// set one. Once they are reported, the refresh records them and the plan stays
// empty, so upgrading the provider changes nothing.
func TestEnvironmentUsesFlagsUpgradePlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	config := environmentSettingsConfig(baseURL, `
  uses_vanity_domain = false`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.hideUsesFlags = true
				},
				Config:            config,
				ConfigStateChecks: usesFlagsInState(knownvalue.Bool(false), knownvalue.Null()),
			},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.hideUsesFlags = false
				},
				Config:            config,
				ConfigPlanChecks:  resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				ConfigStateChecks: usesFlagsInState(knownvalue.Bool(false), knownvalue.Bool(true)),
			},
		},
	})
}

// TestEnvironmentUsesFlagsVanityBackOnPlan: Laravel Cloud refuses to set the
// vanity domain while vanity domains are off. When someone turns them off in
// the dashboard and the vanity domain changes too, the next apply turns them
// back on before it sets the vanity domain again, instead of failing.
func TestEnvironmentUsesFlagsVanityBackOnPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	config := environmentSettingsConfig(baseURL, `
  uses_vanity_domain = true
  vanity_domain      = "flags-prod"`)
	want := "flags-prod." + fakeVanityZone
	vanityIs := func(*terraform.State) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, env := range f.envs {
			if env.Attributes.Name != "production" {
				continue
			}
			on := env.Attributes.UsesVanityDomain != nil && *env.Attributes.UsesVanityDomain
			if got := ptrValue(env.Attributes.VanityDomain); !on || got != want {
				return fmt.Errorf("Laravel Cloud has vanity domains on = %t and vanity domain %q, want true and %q", on, got, want)
			}
			return nil
		}
		return fmt.Errorf("no environment named production")
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config, Check: vanityIs},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					for _, env := range f.envs {
						if env.Attributes.Name == "production" {
							env.Attributes.UsesVanityDomain = ptr(false)
							env.Attributes.VanityDomain = ptr("other." + fakeVanityZone)
						}
					}
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(usesFlagsAddr, plancheck.ResourceActionUpdate),
				}},
				Check: vanityIs,
			},
			{
				Config:           config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
	})
}

// TestEnvironmentUsesFlagsVanityOnRefusedPlan: an update that turns vanity
// domains on sends them with the other settings. If Laravel Cloud refuses one
// of those, here HTTP basic authentication, they stay off and the environment
// does not become reachable without its password.
func TestEnvironmentUsesFlagsVanityOnRefusedPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	off := environmentSettingsConfig(baseURL, "  uses_vanity_domain = false")
	on := environmentSettingsConfig(baseURL, `
  uses_vanity_domain       = true
  vanity_domain            = "flags-prod"
  uses_http_basic_auth     = true
  http_basic_auth_password = "secret-pass"`)
	const host = "flags-prod." + fakeVanityZone

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: off},
			{
				PreConfig:   func() { f.noBasicAuth = true },
				Config:      on,
				ExpectError: regexp.MustCompile("Error updating environment"),
			},
			{
				PreConfig: func() {
					if err := onProduction(f, func(env *client.EnvironmentData) {
						if *env.Attributes.UsesVanityDomain || ptrValue(env.Attributes.VanityDomain) == host {
							t.Errorf("after the refused update, vanity domains on = %t and vanity domain %q",
								*env.Attributes.UsesVanityDomain, ptrValue(env.Attributes.VanityDomain))
						}
						f.noBasicAuth = false
					}); err != nil {
						t.Error(err)
					}
				},
				Config:            on,
				Check:             basicAuthIs(f, "secret-pass", 3),
				ConfigStateChecks: usesFlagsInState(knownvalue.Bool(true), knownvalue.Bool(true)),
			},
			{Config: on, Check: resource.TestCheckResourceAttr(usesFlagsAddr, "vanity_hostname", host), ConfigPlanChecks: planNothing()},
		},
	})
}

// TestEnvironmentUsesFlagsVanityRefusedLastPlan: when an update turns vanity
// domains on and Laravel Cloud then refuses the vanity domain, the settings
// did land. The apply fails without starting the environment, and the next
// plan offers only what is left, or the former settings if those are
// configured again, even one that a refresh would not read back.
func TestEnvironmentUsesFlagsVanityRefusedLastPlan(t *testing.T) {
	const host = "flags-prod." + fakeVanityZone
	tokenA, tokenB := strings.Repeat("a", 44), strings.Repeat("b", 44)
	for _, tc := range []struct{ back, hidden, noRefresh bool }{
		{}, {back: true}, {hidden: true}, {back: true, hidden: true}, {noRefresh: true},
	} {
		t.Run(fmt.Sprintf("back=%t,hidden=%t,noRefresh=%t", tc.back, tc.hidden, tc.noRefresh), func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			f.hideUsesFlags = tc.hidden
			starts := 1
			if tc.noRefresh {
				starts = 0 // the plan cannot know that the environment was stopped
			}
			former := environmentSettingsConfig(baseURL, fmt.Sprintf("  uses_vanity_domain = false\n  nightwatch_token = %q", tokenA))
			changed := environmentSettingsConfig(baseURL, fmt.Sprintf(`
  uses_vanity_domain = true
  vanity_domain      = "flags-prod"
  nightwatch_token   = %q
  cache_id           = "cache-1"
  running            = true`, tokenB))
			next, check := changed, resource.ComposeAggregateTestCheckFunc(
				environmentStarts(f, starts, func(s client.EnvironmentAttributes) error {
					if got := ptrValue(s.VanityDomain); got != host {
						return fmt.Errorf("environment started with vanity domain %q, want %q", got, host)
					}
					return nil
				}),
				func(*terraform.State) error {
					f.mu.Lock()
					defer f.mu.Unlock()
					// One update from the first apply and one from the second.
					if n := len(f.envUpdateBodies); n != 2 {
						return fmt.Errorf("%d updates sent, want 2: %v", n, f.envUpdateBodies)
					}
					return nil
				},
			)
			if tc.back {
				next, check = former, func(*terraform.State) error {
					body, err := lastEnvUpdate(f)
					cache, sent := body["cache_id"]
					if err == nil && (body["nightwatch_token"] != tokenA || body["uses_vanity_domain"] != false || !sent || cache != nil) {
						err = fmt.Errorf("sent %v, want the former token, uses_vanity_domain = false and no cache", body)
					}
					return err
				}
			}
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: tc.noRefresh}},
				Steps: []resource.TestStep{
					{Config: former},
					{
						PreConfig: func() {
							f.mu.Lock()
							defer f.mu.Unlock()
							stopEnvironment(f, "production")
							f.failVanityDomains = 1
						},
						Config:      changed,
						ExpectError: regexp.MustCompile("Error setting vanity domain"),
					},
					{
						PreConfig: func() {
							if err := environmentStarts(f, 0)(nil); err != nil {
								t.Error(err)
							}
						},
						Config:           next,
						ConfigPlanChecks: updatesEnvironment(),
						Check:            check,
					},
					{Config: next, ConfigPlanChecks: planNothing()},
				},
			})
		})
	}
}

// TestEnvironmentVanityDomainRecordedPlan: a vanity domain that was set is
// recorded even if the apply fails after it. Laravel Cloud takes one only once
// every 30 minutes, so a plan without a refresh must not send it again.
func TestEnvironmentVanityDomainRecordedPlan(t *testing.T) {
	for _, tc := range []struct{ name, former, changed, fails string }{
		{"with vanity domains turned on", "uses_vanity_domain = false", "uses_vanity_domain = true\nrunning = false", "Error starting or stopping"},
		{"alone", "", "running = false", "Error starting or stopping"},
		{"before refused settings", "", "uses_http_basic_auth = true\nhttp_basic_auth_password = \"secret-pass\"", "Error updating environment"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			f.limitVanityDomains, f.noBasicAuth = true, true
			changed := resource.TestStep{
				Config:           environmentSettingsConfig(baseURL, tc.changed+"\nvanity_domain = \"flags-prod\""),
				ConfigPlanChecks: updatesEnvironment(),
				ExpectError:      regexp.MustCompile(tc.fails),
			}
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
				Steps:                    []resource.TestStep{{Config: environmentSettingsConfig(baseURL, tc.former)}, changed, changed},
			})
		})
	}
}

// TestEnvironmentUsesFlagsMatchingNotSentPlan: a new environment has both
// flags on already, so configuring one on sends nothing for it, and only the
// one configured off is sent. An update that changes nothing could still be
// refused, and a refused update deletes a new environment again.
func TestEnvironmentUsesFlagsMatchingNotSentPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	config := environmentSettingsConfig(baseURL, `
  uses_vanity_domain              = true
  uses_purge_edge_cache_on_deploy = false`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:            config,
				ConfigStateChecks: usesFlagsInState(knownvalue.Bool(true), knownvalue.Bool(false)),
				Check: func(*terraform.State) error {
					f.mu.Lock()
					defer f.mu.Unlock()
					sentPurge := false
					for _, body := range f.envUpdateBodies {
						if _, ok := body["uses_vanity_domain"]; ok {
							return fmt.Errorf("an update sent uses_vanity_domain, which already matched: %v", body)
						}
						if v, ok := body["uses_purge_edge_cache_on_deploy"]; ok && v == false {
							sentPurge = true
						}
					}
					if !sentPurge {
						return fmt.Errorf("no update sent uses_purge_edge_cache_on_deploy = false: %v", f.envUpdateBodies)
					}
					return nil
				},
			},
			{
				Config:           config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
	})
}
