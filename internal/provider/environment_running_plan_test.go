package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/laravel/terraform-provider-laravel/internal/client"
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

// startCheck checks what an environment start deployed, given the environment
// updates that had landed before it.
type startCheck func(s fakeStart, before []client.UpdateEnvironmentRequest) error

// environmentStarts checks that environments were started want times in all,
// and runs each check against every start.
func environmentStarts(f *fakeCloud, want int, checks ...startCheck) resource.TestCheckFunc {
	return func(*terraform.State) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		if len(f.starts) != want {
			return fmt.Errorf("environment started %d times, want %d", len(f.starts), want)
		}
		for _, s := range f.starts {
			for _, check := range checks {
				if err := check(s, f.envUpdates[:s.updates]); err != nil {
					return err
				}
			}
		}
		return nil
	}
}

// stopEnvironment marks the environment named name stopped, as one that was
// deployed and then stopped is.
func stopEnvironment(f *fakeCloud, name string) string {
	for id, e := range f.envs {
		if e.Attributes.Name == name {
			e.Attributes.Status = "stopped"
			return id
		}
	}
	return ""
}

// TestEnvironmentStartAfterFailedSetupPlan: starting an environment deploys
// it. When the provider takes over a stopped environment and then fails to
// set its settings or its vanity domain, it must not start it, or the
// environment would be deployed without them. The next apply must set them,
// the settings Laravel Cloud never reports back included, and only then start
// the environment.
func TestEnvironmentStartAfterFailedSetupPlan(t *testing.T) {
	const addr = "laravel_cloud_environment.production"
	const vanityHost = "takeover-prod." + fakeVanityZone
	colorIsRed := func(s fakeStart, _ []client.UpdateEnvironmentRequest) error {
		if got := ptrValue(s.attrs.Color); got != "red" {
			return fmt.Errorf("environment started with color %q, want red", got)
		}
		return nil
	}
	vanityIsSet := func(s fakeStart, _ []client.UpdateEnvironmentRequest) error {
		if got := ptrValue(s.attrs.VanityDomain); got != vanityHost {
			return fmt.Errorf("environment started with vanity domain %q, want %q", got, vanityHost)
		}
		return nil
	}
	// Laravel Cloud reports neither uses_vanity_domain nor php_version as
	// sent, so only the updates that landed before the start can show them.
	unreportedSent := func(_ fakeStart, before []client.UpdateEnvironmentRequest) error {
		var vanityOff, php bool
		for _, u := range before {
			vanityOff = vanityOff || (u.UsesVanityDomain != nil && !*u.UsesVanityDomain)
			php = php || ptrValue(u.PHPVersion) == "8.4:1"
		}
		if !vanityOff || !php {
			return fmt.Errorf("environment started before uses_vanity_domain = false (sent: %t) and "+
				"php_version = 8.4:1 (sent: %t) were applied", vanityOff, php)
		}
		return nil
	}

	robotsTagSet := func(s fakeStart, _ []client.UpdateEnvironmentRequest) error {
		if got := ptrValue(s.attrs.NetworkSettings.ResponseHeaders.RobotsTag); got != "noindex, nofollow" {
			return fmt.Errorf("environment started with robots tag %q, want %q", got, "noindex, nofollow")
		}
		return nil
	}

	for _, tc := range []struct {
		name         string
		extra        string
		failSettings bool
		failVanity   bool
		// leaveOutRobotsTag makes responses leave robots_tag out, as the
		// published response schema allows.
		leaveOutRobotsTag bool
		startedWith       []startCheck
	}{
		{
			name:         "settings",
			extra:        "  color = \"red\"\n",
			failSettings: true,
			startedWith:  []startCheck{colorIsRed},
		},
		{
			name:         "settings Laravel Cloud does not report",
			extra:        "  uses_vanity_domain = false\n  php_version        = \"8.4:1\"\n",
			failSettings: true,
			startedWith:  []startCheck{unreportedSent},
		},
		{
			name:              "a setting the response leaves out",
			extra:             "  response_headers_robots_tag = \"noindex, nofollow\"\n",
			failSettings:      true,
			leaveOutRobotsTag: true,
			startedWith:       []startCheck{robotsTagSet},
		},
		{
			name:        "vanity domain",
			extra:       "  vanity_domain = \"takeover-prod\"\n",
			failVanity:  true,
			startedWith: []startCheck{vanityIsSet},
		},
		{
			name:         "both",
			extra:        "  color         = \"red\"\n  vanity_domain = \"takeover-prod\"\n",
			failSettings: true,
			failVanity:   true,
			startedWith:  []startCheck{colorIsRed, vanityIsSet},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			app, production := takeoverConfig(baseURL, "  running = true\n"+tc.extra)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: app},
					{
						PreConfig: func() {
							f.mu.Lock()
							defer f.mu.Unlock()
							id := stopEnvironment(f, "production")
							if tc.leaveOutRobotsTag {
								f.envs[id].Attributes.NetworkSettings.ResponseHeaders.RobotsTag = nil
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
						Check:              environmentStarts(f, 0),
					},
					{
						Config: production,
						ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
						}},
						Check: environmentStarts(f, 1, tc.startedWith...),
						ConfigStateChecks: []statecheck.StateCheck{
							statecheck.ExpectKnownValue(addr, tfjsonpath.New("running"), knownvalue.Bool(true)),
						},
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

// TestEnvironmentStartAfterIgnoredSettingPlan: Laravel Cloud can accept an
// update without applying a setting in it: sleep_timeout on an app instance
// that cannot hibernate, and post_deploy_command where post-deploy commands
// are not available. A stopped environment taken over with one of those must
// not be started either. The next apply fails on the setting, as any update
// does, without starting it.
func TestEnvironmentStartAfterIgnoredSettingPlan(t *testing.T) {
	for _, tc := range []struct {
		name  string
		extra string
		fails string
	}{
		{"sleep_timeout", "  sleep_timeout = 10\n", hibernationRefusedSummary},
		{"post_deploy_command", "  post_deploy_command = \"php artisan queue:restart\"\n", postDeployIgnoredSummary},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			app, production := takeoverConfig(baseURL, "  running = true\n"+tc.extra)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: app},
					{
						PreConfig: func() {
							f.mu.Lock()
							defer f.mu.Unlock()
							// A Pro size cannot hibernate. Post-deploy commands are
							// off, as for any organization without them.
							f.cannotHibernate = map[string]bool{stopEnvironment(f, "production"): true}
						},
						Config:             production,
						ExpectNonEmptyPlan: true,
						Check:              environmentStarts(f, 0),
					},
					{
						Config:      production,
						ExpectError: regexp.MustCompile(regexp.QuoteMeta(tc.fails)),
					},
				},
			})
			if err := environmentStarts(f, 0)(nil); err != nil {
				t.Error(err)
			}
		})
	}
}
