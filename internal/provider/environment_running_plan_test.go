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

// TestEnvironmentRunningPlan: running stops and starts an
// environment in place. A started environment reports itself running only
// once the deployment that starts it succeeds, so the apply must wait for
// that, or the next plan would try to start it again.
func TestEnvironmentRunningPlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	const env = "laravel_cloud_environment.env"
	config := func(running string) string {
		return providerCfg(baseURL) + fmt.Sprintf(`
resource "laravel_cloud_application" "app" {
  name                         = "stack-app"
  repository                   = "laravel/laravel"
  region                       = "us-east-2"
  source_control_provider_type = "github"
}

resource "laravel_cloud_environment" "env" {
  application_id = laravel_cloud_application.app.id
  name           = "staging"
  branch         = "main"
  %s
}

# Only a deployed environment can be stopped.
resource "laravel_cloud_deployment" "deploy" {
  environment_id = laravel_cloud_environment.env.id
}
`, running)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config(""),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(env, tfjsonpath.New("running"), knownvalue.Bool(true)),
				},
			},
			{
				Config: config("running = false"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(env, plancheck.ResourceActionUpdate),
					plancheck.ExpectUnknownValue(env, tfjsonpath.New("status")),
				}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(env, tfjsonpath.New("running"), knownvalue.Bool(false)),
					statecheck.ExpectKnownValue(env, tfjsonpath.New("status"), knownvalue.StringExact("stopped")),
				},
			},
			{
				Config:           config("running = false"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			{
				Config: config("running = true"),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(env, tfjsonpath.New("running"), knownvalue.Bool(true)),
					statecheck.ExpectKnownValue(env, tfjsonpath.New("status"), knownvalue.StringExact("running")),
				},
			},
			{
				// Leaving running out leaves the environment as it is.
				Config:           config(""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
	})
}

// TestEnvironmentRunningFalseOnCreatePlan: running = false on a new
// environment cannot be applied when it is created, since it has never been
// deployed and the API refuses to stop it. That used to fail the apply with
// "Provider produced inconsistent result after apply". The apply must succeed
// with a warning, and once the environment is deployed, the next apply stops
// it.
func TestEnvironmentRunningFalseOnCreatePlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	const env = "laravel_cloud_environment.env"
	config := providerCfg(baseURL) + `
resource "laravel_cloud_application" "app" {
  name                         = "stack-app"
  repository                   = "laravel/laravel"
  region                       = "us-east-2"
  source_control_provider_type = "github"
}

resource "laravel_cloud_environment" "env" {
  application_id = laravel_cloud_application.app.id
  name           = "staging"
  branch         = "main"
  running        = false
}

resource "laravel_cloud_deployment" "deploy" {
  environment_id = laravel_cloud_environment.env.id
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				// The deployment ran after the stop was refused, so the
				// environment is running and the next plan offers to stop it.
				ExpectNonEmptyPlan: true,
			},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(env, plancheck.ResourceActionUpdate),
				}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(env, tfjsonpath.New("running"), knownvalue.Bool(false)),
					statecheck.ExpectKnownValue(env, tfjsonpath.New("status"), knownvalue.StringExact("stopped")),
				},
			},
			{
				Config:           config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
	})
}

// TestEnvironmentStartAfterFailedSetupPlan: starting an environment deploys
// it. When the provider takes over a stopped environment and then fails to
// set its settings or its vanity domain, it must not start it, or the
// environment would be deployed without them. The next apply sets them and
// then starts it.
func TestEnvironmentStartAfterFailedSetupPlan(t *testing.T) {
	const addr = "laravel_cloud_environment.production"
	colorIsRed := statecheck.ExpectKnownValue(addr, tfjsonpath.New("color"), knownvalue.StringExact("red"))
	vanityIsSet := statecheck.ExpectKnownValue(addr, tfjsonpath.New("vanity_hostname"),
		knownvalue.StringExact("takeover-prod."+fakeVanityZone))

	for _, tc := range []struct {
		name         string
		extra        string
		failSettings bool
		failVanity   bool
		checks       []statecheck.StateCheck
	}{
		{
			name:         "settings",
			extra:        "  color = \"red\"\n",
			failSettings: true,
			checks:       []statecheck.StateCheck{colorIsRed},
		},
		{
			name:       "vanity domain",
			extra:      "  vanity_domain = \"takeover-prod\"\n",
			failVanity: true,
			checks:     []statecheck.StateCheck{vanityIsSet},
		},
		{
			name:         "both",
			extra:        "  color         = \"red\"\n  vanity_domain = \"takeover-prod\"\n",
			failSettings: true,
			failVanity:   true,
			checks:       []statecheck.StateCheck{colorIsRed, vanityIsSet},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			app, production := takeoverConfig(baseURL, "  running = true\n"+tc.extra)
			starts := func(want int) resource.TestCheckFunc {
				return func(*terraform.State) error {
					f.mu.Lock()
					defer f.mu.Unlock()
					if len(f.startRoles) != want {
						return fmt.Errorf("environment started %d times, want %d", len(f.startRoles), want)
					}
					return nil
				}
			}

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: app},
					{
						PreConfig: func() {
							f.mu.Lock()
							defer f.mu.Unlock()
							for _, e := range f.envs {
								if e.Attributes.Name == "production" {
									e.Attributes.Status = "stopped"
								}
							}
							if tc.failSettings {
								f.failEnvUpdates = 1
							}
							if tc.failVanity {
								f.failVanityDomains = 1
							}
						},
						Config:             production,
						ExpectNonEmptyPlan: true,
						Check:              starts(0),
					},
					{
						Config: production,
						ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
						}},
						Check: starts(1),
						ConfigStateChecks: append(tc.checks,
							statecheck.ExpectKnownValue(addr, tfjsonpath.New("running"), knownvalue.Bool(true))),
					},
					{
						Config:           production,
						ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
					},
				},
			})
		})
	}
}
