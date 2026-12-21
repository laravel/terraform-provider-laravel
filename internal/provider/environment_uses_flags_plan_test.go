package provider

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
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
				ImportStateVerifyIgnore: []string{"edge_network_id", "php_version"},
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
