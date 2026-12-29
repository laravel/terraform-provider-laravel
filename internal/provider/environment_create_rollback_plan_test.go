package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/laravel/terraform-provider-laravel/internal/client"
)

// rollbackConfig is an application with a new environment, staging, and a
// deployment of it, in one apply. The application's own default environment
// is production, so staging is created rather than taken over.
func rollbackConfig(baseURL, settings string) string {
	return providerCfg(baseURL) + `
resource "laravel_cloud_application" "app" {
  name                         = "rollback-app"
  repository                   = "laravel/laravel"
  region                       = "us-east-2"
  source_control_provider_type = "github"
}

resource "laravel_cloud_environment" "staging" {
  application_id = laravel_cloud_application.app.id
  name           = "staging"
  branch         = "main"
` + settings + `}

resource "laravel_cloud_deployment" "deploy" {
  environment_id = laravel_cloud_environment.staging.id
}
`
}

// bothErrors matches apply output that has both a and b, in either order:
// Terraform prints errors on an attribute after the others.
func bothErrors(a, b string) *regexp.Regexp {
	qa, qb := regexp.QuoteMeta(a), regexp.QuoteMeta(b)
	return regexp.MustCompile(`(?s)(` + qa + `.*` + qb + `|` + qb + `.*` + qa + `)`)
}

// stagingIs checks that the fake has want environments named staging and
// deployments deployments, and runs check, if any, on the staging environment.
func stagingIs(f *fakeCloud, want, deployments int, check func(*client.EnvironmentData) error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	var staging []*client.EnvironmentData
	for _, env := range f.envs {
		if env.Attributes.Name == "staging" {
			staging = append(staging, env)
		}
	}
	if len(staging) != want {
		return fmt.Errorf("%d environments named staging, want %d", len(staging), want)
	}
	if n := len(f.objects["deployment"]); n != deployments {
		return fmt.Errorf("%d deployments, want %d", n, deployments)
	}
	if check != nil && len(staging) == 1 {
		return check(staging[0])
	}
	return nil
}

// TestEnvironmentCreateRollbackPlan: when Laravel Cloud does not take all of a
// new environment's configuration, the provider deletes the environment again
// and fails the apply, so the deployment in the same apply never runs without
// that configuration. The next apply creates the environment again, with its
// configuration this time, and only then deploys it.
func TestEnvironmentCreateRollbackPlan(t *testing.T) {
	const (
		env    = "laravel_cloud_environment.staging"
		deploy = "laravel_cloud_deployment.deploy"
	)
	for _, tc := range []struct {
		name     string
		settings string
		// refuse makes Laravel Cloud refuse part of the configuration once,
		// and allow makes it take it, where refusing is not a one-off.
		refuse, allow func(f *fakeCloud)
		// refused is the error that names what Laravel Cloud refused.
		refused string
		applied func(*client.EnvironmentData) error
	}{
		{
			name:     "settings",
			settings: "  color = \"red\"\n",
			refuse:   func(f *fakeCloud) { f.failEnvUpdates = 1 },
			refused:  "Could not apply the environment's settings",
			applied: func(e *client.EnvironmentData) error {
				if got := ptrValue(e.Attributes.Color); got != "red" {
					return fmt.Errorf("color %q, want red", got)
				}
				return nil
			},
		},
		{
			name:     "vanity domain",
			settings: "  vanity_domain = \"rollback-staging\"\n",
			refuse:   func(f *fakeCloud) { f.failVanityDomains = 1 },
			refused:  "Could not set the environment's vanity domain",
			applied: func(e *client.EnvironmentData) error {
				if got, want := ptrValue(e.Attributes.VanityDomain), "rollback-staging."+fakeVanityZone; got != want {
					return fmt.Errorf("vanity domain %q, want %q", got, want)
				}
				return nil
			},
		},
		{
			// Left without its password, the environment would be public.
			name: "basic auth not on the plan",
			settings: `  uses_http_basic_auth     = true
  http_basic_auth_password = "secret-pass"
`,
			refuse:  func(f *fakeCloud) { f.noBasicAuth = true },
			allow:   func(f *fakeCloud) { f.noBasicAuth = false },
			refused: "Could not apply the environment's settings",
			applied: func(e *client.EnvironmentData) error {
				if !*e.Attributes.UsesHTTPBasicAuth {
					return fmt.Errorf("HTTP basic authentication is off")
				}
				return nil
			},
		},
		{
			// Laravel Cloud accepts the update but ignores the setting.
			name:     "ignored setting",
			settings: "  post_deploy_command = \"php artisan queue:restart\"\n",
			refuse:   func(f *fakeCloud) { f.postDeploy = false },
			allow:    func(f *fakeCloud) { f.postDeploy = true },
			refused:  postDeployIgnoredSummary,
			applied: func(e *client.EnvironmentData) error {
				if got := ptrValue(e.Attributes.PostDeployCommand.Value); got != "php artisan queue:restart" {
					return fmt.Errorf("post-deploy command %q, want php artisan queue:restart", got)
				}
				return nil
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			config := rollbackConfig(baseURL, tc.settings)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						PreConfig: func() {
							f.mu.Lock()
							defer f.mu.Unlock()
							tc.refuse(f)
						},
						Config:      config,
						ExpectError: bothErrors(tc.refused, "Environment deleted again"),
					},
					{
						PreConfig: func() {
							// The environment is gone and was never deployed.
							if err := stagingIs(f, 0, 0, nil); err != nil {
								t.Errorf("after the failed apply: %v", err)
							}
							if tc.allow != nil {
								f.mu.Lock()
								defer f.mu.Unlock()
								tc.allow(f)
							}
						},
						Config: config,
						ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(env, plancheck.ResourceActionCreate),
							plancheck.ExpectResourceAction(deploy, plancheck.ResourceActionCreate),
						}},
						Check: func(*terraform.State) error { return stagingIs(f, 1, 1, tc.applied) },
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

// TestEnvironmentCreateRollbackDeleteFailsPlan: when deleting the new
// environment again fails too, it stays in state, tainted. The deployment
// still does not run, and the next apply replaces the environment.
func TestEnvironmentCreateRollbackDeleteFailsPlan(t *testing.T) {
	const (
		env    = "laravel_cloud_environment.staging"
		deploy = "laravel_cloud_deployment.deploy"
	)
	f, baseURL := newFakeCloud(t)
	config := rollbackConfig(baseURL, "  color = \"red\"\n")
	colorIsRed := func(e *client.EnvironmentData) error {
		if got := ptrValue(e.Attributes.Color); got != "red" {
			return fmt.Errorf("color %q, want red", got)
		}
		return nil
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.failEnvUpdates = 1
					f.failEnvDeletes = 1
				},
				Config:      config,
				ExpectError: bothErrors("Could not apply the environment's settings", "Environment kept for replacement"),
			},
			{
				PreConfig: func() {
					// The environment is still there, but was never deployed.
					if err := stagingIs(f, 1, 0, nil); err != nil {
						t.Errorf("after the failed apply: %v", err)
					}
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(env, plancheck.ResourceActionReplace),
					plancheck.ExpectResourceAction(deploy, plancheck.ResourceActionCreate),
				}},
				Check: func(*terraform.State) error { return stagingIs(f, 1, 1, colorIsRed) },
			},
			{
				Config:           config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
	})
}

// TestEnvironmentCreateRollbackDefaultPlan: an environment can become its
// application's default while it is being set up. Laravel Cloud cannot delete
// a default environment, so the rollback must leave it as it is, with its
// cache still attached, rather than detach the cache and then fail to delete
// it. It is kept in state, tainted, and nothing is deployed. The next apply
// takes it over, which fails too, without deploying it, for as long as Laravel
// Cloud still refuses part of the configuration.
func TestEnvironmentCreateRollbackDefaultPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	config := providerCfg(baseURL) + `
resource "laravel_cloud_application" "app" {
  name                         = "rollback-app"
  repository                   = "laravel/laravel"
  region                       = "us-east-2"
  source_control_provider_type = "github"
}

resource "laravel_cloud_cache" "cache" {
  name                 = "sessions"
  type                 = "laravel_valkey"
  region               = "us-east-2"
  size                 = "250mb"
  auto_upgrade_enabled = false
  is_public            = false
}

resource "laravel_cloud_environment" "staging" {
  application_id      = laravel_cloud_application.app.id
  name                = "staging"
  branch              = "main"
  cache_id            = laravel_cloud_cache.cache.id
  post_deploy_command = "php artisan queue:restart"
}

resource "laravel_cloud_deployment" "deploy" {
  environment_id = laravel_cloud_environment.staging.id
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				// The update attaches the cache and ignores the post-deploy
				// command, and the environment becomes the default meanwhile.
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.promoteOnUpdate = true
				},
				Config:      config,
				ExpectError: bothErrors(postDeployIgnoredSummary, "Default environment kept"),
			},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.promoteOnUpdate = false
					var stagingID string
					for id, e := range f.envs {
						if e.Attributes.Name == "staging" {
							stagingID = id
						}
					}
					switch {
					case stagingID == "":
						t.Errorf("the default environment was deleted")
					case f.attachments[stagingID]["cache"] == "":
						t.Errorf("the rollback detached the cache from the default environment")
					}
					if n := len(f.objects["deployment"]); n != 0 {
						t.Errorf("%d deployments, want none", n)
					}
				},
				Config:      config,
				ExpectError: bothErrors(postDeployIgnoredSummary, takeoverRefusedSummary),
			},
			{
				PreConfig: func() {
					if err := stagingIs(f, 1, 0, nil); err != nil {
						t.Errorf("after the failed take-over: %v", err)
					}
					if err := onEnvironment(f, "staging", func(e *client.EnvironmentData) {
						e.Attributes.PostDeployCommand.Reported = true
					}); err != nil {
						t.Error(err)
					}
				},
				Config: config,
				Check:  func(*terraform.State) error { return stagingIs(f, 1, 1, nil) },
			},
			{Config: config, ConfigPlanChecks: planNothing()},
		},
	})
}
