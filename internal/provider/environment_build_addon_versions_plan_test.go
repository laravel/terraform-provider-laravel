package provider

import (
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
)

// valkeyGlideAt is valkey-glide in an environment update, at a version.
func valkeyGlideAt(version string) any {
	return map[string]any{"name": "valkey-glide", "version": version}
}

// setFakeBuildAddons installs add-ons on every environment, as the dashboard
// would.
func setFakeBuildAddons(f *fakeCloud, versions map[string]string, addons ...string) func() {
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, env := range f.envs {
			env.Attributes.BuildAddons = &addons
			env.Attributes.BuildAddonVersions = versions
		}
	}
}

// buildAddonsSent checks the add-ons in the last environment update, in any
// order.
func buildAddonsSent(f *fakeCloud, want ...any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		body, err := lastEnvUpdate(f)
		if err != nil {
			return err
		}
		got, _ := body["build_addons"].([]any)
		if len(got) != len(want) {
			return fmt.Errorf("build_addons = %v, want %v", body["build_addons"], want)
		}
		for _, w := range want {
			if !slices.ContainsFunc(got, func(g any) bool { return reflect.DeepEqual(g, w) }) {
				return fmt.Errorf("build_addons = %v, want %v", got, want)
			}
		}
		return nil
	}
}

// TestEnvironmentBuildAddonVersionsPlan drives build_addon_versions through
// create, an empty re-plan, a new version, a version changed in the dashboard,
// another add-on added, and removal from the configuration, after which the
// version is no longer Terraform's.
func TestEnvironmentBuildAddonVersionsPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	addr := "laravel_cloud_environment.env"
	config := func(addons, version string) string {
		return environmentSettingsConfig(baseURL, fmt.Sprintf(`
  build_addons         = %s
  build_addon_versions = { "valkey-glide" = %q }
`, addons, version))
	}
	unpinned := environmentSettingsConfig(baseURL, `  build_addons = ["ffmpeg", "valkey-glide"]`)
	has := func(version string) statecheck.StateCheck {
		return statecheck.ExpectKnownValue(addr, tfjsonpath.New("build_addon_versions"),
			knownvalue.MapExact(map[string]knownvalue.Check{"valkey-glide": knownvalue.StringExact(version)}))
	}
	emptyPlan := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}
	update := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
		plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
	}}
	var updates int

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:            config(`["ffmpeg", "valkey-glide"]`, "1.2.0"),
				ConfigStateChecks: []statecheck.StateCheck{has("1.2.0")},
				Check:             buildAddonsSent(f, "ffmpeg", valkeyGlideAt("1.2.0")),
			},
			{
				Config:           config(`["valkey-glide", "ffmpeg"]`, "1.2.0"),
				ConfigPlanChecks: emptyPlan,
			},
			{
				// Only the version changes; the update still names every add-on.
				Config:            config(`["ffmpeg", "valkey-glide"]`, "1.3.0"),
				ConfigPlanChecks:  update,
				ConfigStateChecks: []statecheck.StateCheck{has("1.3.0")},
				Check:             buildAddonsSent(f, "ffmpeg", valkeyGlideAt("1.3.0")),
			},
			{
				// A version changed in the dashboard is put back.
				PreConfig:        setFakeBuildAddons(f, map[string]string{"valkey-glide": "1.2.0"}, "ffmpeg", "valkey-glide"),
				Config:           config(`["ffmpeg", "valkey-glide"]`, "1.3.0"),
				ConfigPlanChecks: update,
				Check:            buildAddonsSent(f, "ffmpeg", valkeyGlideAt("1.3.0")),
			},
			{
				// So is an add-on removed there, with its version.
				PreConfig:        setFakeBuildAddons(f, map[string]string{}, "ffmpeg"),
				Config:           config(`["ffmpeg", "valkey-glide"]`, "1.2.0"),
				ConfigPlanChecks: update,
				Check:            buildAddonsSent(f, "ffmpeg", valkeyGlideAt("1.2.0")),
			},
			{
				// An add-on without a configured version gets the newest, which
				// is not followed.
				Config:            config(`["ffmpeg", "made-up", "valkey-glide"]`, "1.2.0"),
				ConfigPlanChecks:  update,
				ConfigStateChecks: []statecheck.StateCheck{has("1.2.0")},
				Check:             buildAddonsSent(f, "ffmpeg", "made-up", valkeyGlideAt("1.2.0")),
			},
			{
				Config:           config(`["ffmpeg", "made-up", "valkey-glide"]`, "1.2.0"),
				ConfigPlanChecks: emptyPlan,
			},
			{
				Config:      config(`["ffmpeg", "made-up", "valkey-glide"]`, "9.9.9"),
				ExpectError: regexp.MustCompile(`must\s+be\s+one\s+of\s+these\s+versions`),
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateVerify: true,
				// Followed only once configured.
				ImportStateVerifyIgnore: []string{"php_version", "build_addon_versions"},
			},
			{
				// Without a version, a bare name keeps the one it has.
				Config: unpinned,
				Check: resource.ComposeTestCheckFunc(buildAddonsSent(f, "ffmpeg", "valkey-glide"), func(*terraform.State) error {
					f.mu.Lock()
					defer f.mu.Unlock()
					updates = len(f.envUpdateBodies)
					for _, env := range f.envs {
						if v := env.Attributes.BuildAddonVersions["valkey-glide"]; env.Attributes.Name == "production" && v != "1.2.0" {
							return fmt.Errorf("valkey-glide is at %q, want it kept at 1.2.0", v)
						}
					}
					return nil
				}),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("build_addon_versions"), knownvalue.Null()),
				},
			},
			{
				PreConfig:        setFakeBuildAddons(f, map[string]string{"valkey-glide": "1.3.0"}, "ffmpeg", "valkey-glide"),
				Config:           unpinned,
				ConfigPlanChecks: emptyPlan,
			},
			{
				// Naming the version it has, then dropping it again.
				Config: config(`["ffmpeg", "valkey-glide"]`, "1.3.0"),
				Check:  func(*terraform.State) error { updates = len(f.envUpdateBodies); return nil },
			},
			{
				Config: unpinned,
				Check: func(*terraform.State) error {
					if n := len(f.envUpdateBodies); n != updates {
						return fmt.Errorf("dropping only the version sent %d updates, want none", n-updates)
					}
					return nil
				},
			},
		},
	})
}

// TestEnvironmentBuildAddonVersionsTakeoverPlan: a default environment that
// already has the add-on, at another version, is moved to the configured one
// when it is taken over.
func TestEnvironmentBuildAddonVersionsTakeoverPlan(t *testing.T) {
	for _, tc := range []struct {
		name, installed string
		sent            bool
	}{
		{"other version", "1.3.0", true},
		{"same version", "1.2.0", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			app, config := takeoverConfig(baseURL, `
  build_addons         = ["valkey-glide"]
  build_addon_versions = { "valkey-glide" = "1.2.0" }
`)
			check := buildAddonsSent(f, valkeyGlideAt("1.2.0"))
			if !tc.sent {
				check = func(*terraform.State) error {
					for _, body := range f.envUpdateBodies {
						if v, ok := body["build_addons"]; ok {
							return fmt.Errorf("sent build_addons = %v, which the environment already had", v)
						}
					}
					return nil
				}
			}
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: app},
					{
						PreConfig: setFakeBuildAddons(f, map[string]string{"valkey-glide": tc.installed}, "valkey-glide"),
						Config:    config,
						Check:     check,
					},
					{
						Config:           config,
						ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
					},
				},
			})
		})
	}
}

// TestEnvironmentBuildAddonVersionsInvalidPlan: a version for an add-on that
// build_addons does not install, or without a value, is refused at plan time.
func TestEnvironmentBuildAddonVersionsInvalidPlan(t *testing.T) {
	for _, tc := range []struct{ name, settings, want string }{
		{"not installed", `
  build_addons         = ["ffmpeg"]
  build_addon_versions = { "valkey-glide" = "1.3.0" }
`, `sets a version for "valkey-glide", which is not in build_addons`},
		{"no build_addons", `
  build_addon_versions = { "valkey-glide" = "1.3.0" }
`, `sets a version for "valkey-glide", which is not in build_addons`},
		{"empty version", `
  build_addons         = ["valkey-glide"]
  build_addon_versions = { "valkey-glide" = "" }
`, `has no version for "valkey-glide"`},
		{"null version", `
  build_addons         = ["valkey-glide"]
  build_addon_versions = { "valkey-glide" = null }
`, `has no version for "valkey-glide"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, baseURL := newFakeCloud(t)
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config:      environmentSettingsConfig(baseURL, tc.settings),
					PlanOnly:    true,
					ExpectError: regexp.MustCompile(strings.ReplaceAll(regexp.QuoteMeta(tc.want), " ", `\s+`)),
				}},
			})
		})
	}
}

// TestEnvironmentBuildAddonVersionsUnknownPlan: add-ons and versions that
// another resource provides are unknown when Terraform validates the
// configuration, and count as neither missing nor empty.
func TestEnvironmentBuildAddonVersionsUnknownPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	config := environmentSettingsConfig(baseURL, `
  build_addons         = ["ffmpeg", terraform_data.addon.output.slug]
  build_addon_versions = { "valkey-glide" = terraform_data.addon.output.version }
`) + `
resource "terraform_data" "addon" {
  input = { slug = "valkey-glide", version = "1.2.0" }
}
`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_4_0)},
		Steps: []resource.TestStep{
			{
				Config: config,
				Check:  buildAddonsSent(f, "ffmpeg", valkeyGlideAt("1.2.0")),
			},
			{
				Config:           config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
	})
}

// TestEnvironmentBuildAddonVersionsTakeoverRefusedPlan: when Laravel Cloud
// refuses the version while Terraform takes over a default environment, nothing
// that depends on the environment runs. A deployment would build it with
// another version, and the next apply would not deploy again.
func TestEnvironmentBuildAddonVersionsTakeoverRefusedPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	config := func(version string) string {
		_, production := takeoverConfig(baseURL, fmt.Sprintf(`
  build_addons         = ["valkey-glide"]
  build_addon_versions = { "valkey-glide" = %q }
`, version))
		return production + `
resource "laravel_cloud_deployment" "deploy" {
  environment_id = laravel_cloud_environment.production.id
}
`
	}
	deployments := func() int {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.objects["deployment"])
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      config("9.9.9"),
				ExpectError: regexp.MustCompile(`must\s+be\s+one\s+of\s+these\s+versions`),
			},
			{
				PreConfig: func() {
					if n := deployments(); n != 0 {
						t.Errorf("%d deployments ran without the configured version", n)
					}
				},
				Config: config("1.2.0"),
				Check: resource.ComposeTestCheckFunc(buildAddonsSent(f, valkeyGlideAt("1.2.0")), func(*terraform.State) error {
					if n := deployments(); n != 1 {
						return fmt.Errorf("want 1 deployment, got %d", n)
					}
					return nil
				}),
			},
		},
	})
}

// TestEnvironmentBuildAddonVersionsIgnoredAddonsPlan: with build_addons in
// ignore_changes, the plan holds the add-ons the environment has rather than
// the configured ones. A version for one it does not have would never be sent,
// so the plan fails. Versions carried over by ignore_changes are not refused.
func TestEnvironmentBuildAddonVersionsIgnoredAddonsPlan(t *testing.T) {
	config := func(baseURL, addons, version, ignored string) string {
		return environmentSettingsConfig(baseURL, fmt.Sprintf(`
  build_addons         = %s
  build_addon_versions = %s
  lifecycle {
    ignore_changes = [%s]
  }
`, addons, version, ignored))
	}
	const both, only, pinned = `["ffmpeg", "valkey-glide"]`, `["ffmpeg"]`, `{ "valkey-glide" = "1.2.0" }`

	t.Run("build_addons", func(t *testing.T) {
		f, baseURL := newFakeCloud(t)
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{Config: config(baseURL, both, pinned, "build_addons")},
				{
					PreConfig:   setFakeBuildAddons(f, map[string]string{}, "ffmpeg"),
					Config:      config(baseURL, both, `{ "valkey-glide" = "1.3.0" }`, "build_addons"),
					ExpectError: regexp.MustCompile(`the\s+environment\s+does\s+not\s+have`),
				},
				{
					// Installed again outside Terraform, the version is set.
					PreConfig: setFakeBuildAddons(f, map[string]string{"valkey-glide": "1.2.0"}, "ffmpeg", "valkey-glide"),
					Config:    config(baseURL, both, `{ "valkey-glide" = "1.3.0" }`, "build_addons"),
					Check:     buildAddonsSent(f, "ffmpeg", valkeyGlideAt("1.3.0")),
				},
			},
		})
	})
	t.Run("build_addon_versions", func(t *testing.T) {
		f, baseURL := newFakeCloud(t)
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{Config: config(baseURL, both, pinned, "build_addon_versions")},
				{
					Config: config(baseURL, only, "{}", "build_addon_versions"),
					Check:  buildAddonsSent(f, "ffmpeg"),
				},
				{
					Config:           config(baseURL, only, "{}", "build_addon_versions"),
					ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				},
			},
		})
	})
}
