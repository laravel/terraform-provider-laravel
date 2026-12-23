package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

func buildTokenInState(want knownvalue.Check) []statecheck.StateCheck {
	return []statecheck.StateCheck{
		statecheck.ExpectKnownValue(basicAuthAddr, tfjsonpath.New("uses_read_only_build_token"), want),
	}
}

func setBuildToken(t *testing.T, f *fakeCloud, on bool) func() {
	return func() {
		if err := onProduction(f, func(env *client.EnvironmentData) {
			env.Attributes.UsesReadOnlyBuildToken = ptr(on)
		}); err != nil {
			t.Error(err)
		}
	}
}

// buildTokenIs checks the setting as Laravel Cloud holds it for the
// environment of that name, and how many updates the provider sent so far.
func buildTokenIs(f *fakeCloud, name string, want bool, updates int) resource.TestCheckFunc {
	return func(*terraform.State) error {
		var got bool
		var sent int
		if err := onEnvironment(f, name, func(env *client.EnvironmentData) {
			got, sent = *env.Attributes.UsesReadOnlyBuildToken, len(f.envUpdateBodies)
		}); err != nil {
			return err
		}
		if got != want || sent != updates {
			return fmt.Errorf("Laravel Cloud has %t after %d updates, want %t after %d", got, sent, want, updates)
		}
		return nil
	}
}

// TestEnvironmentBuildTokenPlan: left unset, the setting is what Laravel Cloud
// has, on for a new environment on GitHub, and follows the dashboard. Once
// configured, a change made in the dashboard is put back.
func TestEnvironmentBuildTokenPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	unset := environmentSettingsConfig(baseURL, "")
	off := environmentSettingsConfig(baseURL, "  uses_read_only_build_token = false")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: unset, ConfigStateChecks: buildTokenInState(knownvalue.Bool(true)), Check: buildTokenIs(f, "production", true, 0)},
			{Config: off, Check: buildTokenIs(f, "production", false, 1)},
			{
				PreConfig:        setBuildToken(t, f, true),
				Config:           off,
				ConfigPlanChecks: updatesEnvironment(),
				Check:            buildTokenIs(f, "production", false, 2),
			},
			{
				ResourceName:            basicAuthAddr,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"php_version"},
			},
			{
				PreConfig:         setBuildToken(t, f, true),
				Config:            unset,
				ConfigPlanChecks:  planNothing(),
				ConfigStateChecks: buildTokenInState(knownvalue.Bool(true)),
			},
		},
	})
}

// TestEnvironmentBuildTokenCreatePlan: a new environment gets a configured
// value that differs from Laravel Cloud's default, and nothing is sent for one
// that does not, which Laravel Cloud refuses when the repository is not on
// GitHub.
func TestEnvironmentBuildTokenCreatePlan(t *testing.T) {
	config := func(baseURL, sourceControl, settings string) string {
		return providerCfg(baseURL) + fmt.Sprintf(`
resource "laravel_cloud_application" "app" {
  name                         = "build-token-app"
  repository                   = "acme/build-token-app"
  region                       = "us-east-2"
  source_control_provider_type = %q
}

resource "laravel_cloud_environment" "env" {
  application_id = laravel_cloud_application.app.id
  name           = "staging"
  branch         = "develop"
%s
}
`, sourceControl, settings)
	}
	for _, tc := range []struct {
		name, sourceControl, settings string
		want                          bool
		updates                       int
		refused                       *regexp.Regexp
	}{
		{name: "github off", sourceControl: "github", settings: "uses_read_only_build_token = false", updates: 1},
		{name: "github on", sourceControl: "github", settings: "uses_read_only_build_token = true", want: true},
		{name: "gitlab unset", sourceControl: "gitlab"},
		{name: "gitlab off", sourceControl: "gitlab", settings: "uses_read_only_build_token = false"},
		{name: "gitlab on", sourceControl: "gitlab", settings: "uses_read_only_build_token = true",
			refused: regexp.MustCompile(`only\s+for\s+GitHub\s+repositories`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			step := resource.TestStep{Config: config(baseURL, tc.sourceControl, tc.settings), ExpectError: tc.refused}
			if tc.refused == nil {
				step.Check = buildTokenIs(f, "staging", tc.want, tc.updates)
			}
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps:                    []resource.TestStep{step},
			})
		})
	}
}

// TestEnvironmentAccessSettingsNotReadYetPlan: state written by a version
// without these attributes has neither until a refresh. An update planned
// without one must leave both as they are in Laravel Cloud.
func TestEnvironmentAccessSettingsNotReadYetPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	f.hideUsesFlags = true
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
		Steps: []resource.TestStep{
			{Config: environmentSettingsConfig(baseURL, ""), ConfigStateChecks: buildTokenInState(knownvalue.Null())},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.hideUsesFlags = false
				},
				Config: environmentSettingsConfig(baseURL, `  color = "red"`),
				Check: func(*terraform.State) error {
					body, err := lastEnvUpdate(f)
					if err != nil {
						return err
					}
					if len(body) != 1 || body["color"] != "red" {
						return fmt.Errorf("sent %v, want only the color", body)
					}
					return nil
				},
			},
		},
	})
}
