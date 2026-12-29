package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/laravel/terraform-provider-laravel/internal/client"
)

const takeoverRefusedSummary = "Default environment not taken over"

// TestEnvironmentTakeoverRefusedPlan: when Laravel Cloud does not take all of
// the configuration of a default environment Terraform is taking over, the
// apply fails before the deployment in it runs, and the environment is kept.
// The next apply takes it over again, with its configuration this time, and
// only then deploys it.
func TestEnvironmentTakeoverRefusedPlan(t *testing.T) {
	colorIsRed := func(e *client.EnvironmentData) error {
		if got := ptrValue(e.Attributes.Color); got != "red" {
			return fmt.Errorf("color %q, want red", got)
		}
		return nil
	}
	vanityIsSet := func(e *client.EnvironmentData) error {
		if got, want := ptrValue(e.Attributes.VanityDomain), "takeover-prod."+fakeVanityZone; got != want {
			return fmt.Errorf("vanity domain %q, want %q", got, want)
		}
		return nil
	}
	vanityNotSet := func(e *client.EnvironmentData) error {
		if vanityIsSet(e) == nil {
			return fmt.Errorf("the vanity domain was set")
		}
		return nil
	}
	vanityDomainsAre := func(want bool) func(*client.EnvironmentData) error {
		return func(e *client.EnvironmentData) error {
			if !reportsBool(e.Attributes.UsesVanityDomain, want) {
				return fmt.Errorf("vanity domains on = %t, want %t", !want, want)
			}
			return nil
		}
	}
	postDeployIsSet := func(e *client.EnvironmentData) error {
		if got := ptrValue(e.Attributes.PostDeployCommand.Value); got != "php artisan queue:restart" {
			return fmt.Errorf("post-deploy command %q, want php artisan queue:restart", got)
		}
		return nil
	}
	allowPostDeploy := func(_ *fakeCloud, e *client.EnvironmentData) { e.Attributes.PostDeployCommand.Reported = true }
	type check = func(*client.EnvironmentData) error
	for _, tc := range []struct {
		name, settings string
		// refuse makes Laravel Cloud refuse part of the configuration once,
		// and allow makes it take it, where refusing is not a one-off.
		refuse, allow func(f *fakeCloud, e *client.EnvironmentData)
		// refused is the error that names what Laravel Cloud refused.
		refused string
		// failed is checked after the apply that fails, and applied after the
		// next one.
		failed, applied []check
	}{
		{
			name:     "settings",
			settings: "  color = \"red\"\n",
			refuse:   func(f *fakeCloud, _ *client.EnvironmentData) { f.failEnvUpdates = 1 },
			refused:  "Could not apply the environment's settings",
			applied:  []check{colorIsRed},
		},
		{
			name:     "vanity domain",
			settings: "  color         = \"red\"\n  vanity_domain = \"takeover-prod\"\n",
			refuse:   func(f *fakeCloud, _ *client.EnvironmentData) { f.failVanityDomains = 1 },
			refused:  "Could not set the environment's vanity domain",
			applied:  []check{colorIsRed, vanityIsSet},
		},
		{
			name:     "vanity domain too soon after another",
			settings: "  vanity_domain = \"takeover-prod\"\n",
			refuse: func(f *fakeCloud, e *client.EnvironmentData) {
				f.limitVanityDomains, f.vanityDomainsSet[e.ID] = true, true
			},
			allow:   func(f *fakeCloud, _ *client.EnvironmentData) { f.limitVanityDomains = false },
			refused: "Could not set the environment's vanity domain",
			failed:  []check{vanityNotSet},
			applied: []check{vanityIsSet},
		},
		{
			// Laravel Cloud takes a vanity domain only every 30 minutes, so
			// an apply that fails on the settings must not set it.
			name:     "settings next to a vanity domain",
			settings: "  color         = \"red\"\n  vanity_domain = \"takeover-prod\"\n",
			refuse:   func(f *fakeCloud, _ *client.EnvironmentData) { f.failEnvUpdates = 1 },
			refused:  "Could not apply the environment's settings",
			failed:   []check{vanityNotSet},
			applied:  []check{colorIsRed, vanityIsSet},
		},
		{
			// The environment must not become reachable without the password.
			name: "settings that turn vanity domains on",
			settings: `  uses_vanity_domain       = true
  vanity_domain            = "takeover-prod"
  uses_http_basic_auth     = true
  http_basic_auth_password = "secret-pass"
`,
			refuse: func(f *fakeCloud, e *client.EnvironmentData) {
				f.noBasicAuth, e.Attributes.UsesVanityDomain = true, ptr(false)
			},
			allow:   func(f *fakeCloud, _ *client.EnvironmentData) { f.noBasicAuth = false },
			refused: "Could not apply the environment's settings",
			failed:  []check{vanityDomainsAre(false), vanityNotSet},
			applied: []check{vanityDomainsAre(true), vanityIsSet},
		},
		{
			// Here the vanity domain goes before the settings, so the apply
			// that failed did set it, and Laravel Cloud takes no other request
			// for one for a while.
			name:     "settings that turn vanity domains off",
			settings: "  uses_vanity_domain = false\n  vanity_domain      = \"takeover-prod\"\n",
			refuse: func(f *fakeCloud, _ *client.EnvironmentData) {
				f.failEnvUpdates, f.limitVanityDomains = 1, true
			},
			refused: "Could not apply the environment's settings",
			failed:  []check{vanityDomainsAre(true), vanityIsSet},
			applied: []check{vanityDomainsAre(false), vanityIsSet},
		},
		{
			// Once vanity domains are off, Laravel Cloud refuses to set one.
			name:     "vanity domain before settings that turn vanity domains off",
			settings: "  uses_vanity_domain = false\n  vanity_domain      = \"takeover-prod\"\n",
			refuse:   func(f *fakeCloud, _ *client.EnvironmentData) { f.failVanityDomains = 1 },
			refused:  "Could not set the environment's vanity domain",
			failed:   []check{vanityDomainsAre(true), vanityNotSet},
			applied:  []check{vanityDomainsAre(false), vanityIsSet},
		},
		{
			// The apply that failed set the vanity domain and turned vanity
			// domains off, so Laravel Cloud refuses any request for one.
			name: "ignored setting with vanity domains off",
			settings: `  uses_vanity_domain  = false
  vanity_domain       = "takeover-prod"
  post_deploy_command = "php artisan queue:restart"
`,
			refuse:  func(*fakeCloud, *client.EnvironmentData) {},
			allow:   allowPostDeploy,
			refused: postDeployIgnoredSummary,
			failed:  []check{vanityDomainsAre(false), vanityIsSet},
			applied: []check{vanityDomainsAre(false), vanityIsSet, postDeployIsSet},
		},
		{
			// The same when the API does not report that they are off.
			name: "ignored setting with vanity domains off and not reported",
			settings: `  uses_vanity_domain  = false
  vanity_domain       = "takeover-prod"
  post_deploy_command = "php artisan queue:restart"
`,
			refuse:  func(f *fakeCloud, _ *client.EnvironmentData) { f.hideUsesFlags = true },
			allow:   allowPostDeploy,
			refused: postDeployIgnoredSummary,
			failed:  []check{vanityDomainsAre(false), vanityIsSet},
			applied: []check{vanityDomainsAre(false), vanityIsSet, postDeployIsSet},
		},
		{
			// The configuration does not say that they should be off, so the
			// vanity domain it names would not work.
			name:     "vanity domain while vanity domains are off",
			settings: "  vanity_domain = \"takeover-prod\"\n",
			refuse: func(_ *fakeCloud, e *client.EnvironmentData) {
				e.Attributes.UsesVanityDomain, e.Attributes.VanityDomain = ptr(false), ptr("takeover-prod."+fakeVanityZone)
			},
			allow:   func(_ *fakeCloud, e *client.EnvironmentData) { e.Attributes.UsesVanityDomain = ptr(true) },
			refused: "Could not set the environment's vanity domain",
			failed:  []check{vanityDomainsAre(false)},
			applied: []check{vanityDomainsAre(true), vanityIsSet},
		},
		{
			// Laravel Cloud accepts the update but ignores the setting, as for
			// any organization without post-deploy commands.
			name:     "ignored setting",
			settings: "  post_deploy_command = \"php artisan queue:restart\"\n",
			refuse:   func(*fakeCloud, *client.EnvironmentData) {},
			allow:    allowPostDeploy,
			refused:  postDeployIgnoredSummary,
			applied:  []check{postDeployIsSet},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			app, production := takeoverConfig(baseURL, tc.settings)
			production += `
resource "laravel_cloud_deployment" "deploy" {
  environment_id = laravel_cloud_environment.production.id
}
`
			var id string
			// takenOver checks that production is still the same environment and
			// how many deployments ran.
			takenOver := func(deployments int, checks ...check) error {
				var err error
				if missing := onProduction(f, func(e *client.EnvironmentData) {
					if n := len(f.objects["deployment"]); n != deployments {
						err = fmt.Errorf("%d deployments, want %d", n, deployments)
					} else if e.ID != id {
						err = fmt.Errorf("production is %s, want %s", e.ID, id)
					}
					for _, check := range checks {
						if err == nil {
							err = check(e)
						}
					}
				}); missing != nil {
					return missing
				}
				return err
			}
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: app},
					{
						PreConfig: func() {
							if err := onProduction(f, func(e *client.EnvironmentData) {
								id = e.ID
								tc.refuse(f, e)
							}); err != nil {
								t.Error(err)
							}
						},
						Config:      production,
						ExpectError: bothErrors(tc.refused, takeoverRefusedSummary),
					},
					{
						PreConfig: func() {
							if err := takenOver(0, tc.failed...); err != nil {
								t.Errorf("after the failed apply: %v", err)
							}
							if tc.allow != nil {
								if err := onProduction(f, func(e *client.EnvironmentData) { tc.allow(f, e) }); err != nil {
									t.Error(err)
								}
							}
						},
						Config: production,
						Check:  func(*terraform.State) error { return takenOver(1, tc.applied...) },
					},
					{Config: production, ConfigPlanChecks: planNothing()},
				},
			})
		})
	}
}

// TestEnvironmentTakeoverVanityDomainsOffPlan: Laravel Cloud refuses to set
// the vanity domain while vanity domains are off, so taking over an environment
// that has them off turns them on first, all in one apply, whether or not the
// API reports that they are off.
func TestEnvironmentTakeoverVanityDomainsOffPlan(t *testing.T) {
	for _, hidden := range []bool{false, true} {
		t.Run(fmt.Sprintf("hidden=%t", hidden), func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			f.hideUsesFlags = hidden
			app, production := takeoverConfig(baseURL, "  uses_vanity_domain = true\n  vanity_domain      = \"takeover-prod\"\n")
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: app},
					{
						PreConfig: func() {
							if err := onProduction(f, func(e *client.EnvironmentData) { e.Attributes.UsesVanityDomain = ptr(false) }); err != nil {
								t.Error(err)
							}
						},
						Config: production,
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr("laravel_cloud_environment.production", "vanity_hostname", "takeover-prod."+fakeVanityZone),
							func(*terraform.State) error {
								on := false
								err := onProduction(f, func(e *client.EnvironmentData) { on = reportsBool(e.Attributes.UsesVanityDomain, true) })
								if err == nil && !on {
									err = fmt.Errorf("vanity domains are off")
								}
								return err
							},
						),
					},
					{Config: production, ConfigPlanChecks: planNothing()},
				},
			})
		})
	}
}

// TestEnvironmentTakeoverSameVanityDomainPlan: a generated vanity domain
// changes when the application is renamed, unless it was asked for, so taking
// over an environment asks for the configured one even if the environment has
// it already. Laravel Cloud refuses that for 30 minutes after another request,
// which then is the one that asked for it, so the apply goes on.
func TestEnvironmentTakeoverSameVanityDomainPlan(t *testing.T) {
	for _, limited := range []bool{false, true} {
		t.Run(fmt.Sprintf("limited=%t", limited), func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			app, production := takeoverConfig(baseURL, "  vanity_domain = \"takeover-prod\"\n")
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: app},
					{
						PreConfig: func() {
							if err := onProduction(f, func(e *client.EnvironmentData) {
								e.Attributes.VanityDomain = ptr("takeover-prod." + fakeVanityZone)
								f.limitVanityDomains, f.vanityDomainsSet[e.ID] = limited, limited
							}); err != nil {
								t.Error(err)
							}
						},
						Config: production,
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr("laravel_cloud_environment.production", "vanity_hostname", "takeover-prod."+fakeVanityZone),
							func(*terraform.State) error {
								asked := false
								err := onProduction(f, func(e *client.EnvironmentData) { asked = f.vanityDomainsSet[e.ID] })
								if err == nil && !asked {
									err = fmt.Errorf("the vanity domain was never asked for")
								}
								return err
							},
						),
					},
					{Config: production, ConfigPlanChecks: planNothing()},
				},
			})
		})
	}
}

// olderVersion is the provider as older versions left a default environment
// they took over when its settings were refused: in state, with private marks
// for what did not arrive. The settings do arrive here, so a test has to take
// them away again.
func olderVersion(marks ...string) map[string]func() (tfprotov6.ProviderServer, error) {
	return map[string]func() (tfprotov6.ProviderServer, error){"laravel": func() (tfprotov6.ProviderServer, error) {
		server, err := testAccProtoV6ProviderFactories["laravel"]()
		return markingServer{server, marks}, err
	}}
}

type markingServer struct {
	tfprotov6.ProviderServer
	marks []string
}

func (s markingServer) ApplyResourceChange(ctx context.Context, req *tfprotov6.ApplyResourceChangeRequest) (*tfprotov6.ApplyResourceChangeResponse, error) {
	resp, err := s.ProviderServer.ApplyResourceChange(ctx, req)
	if err != nil || req.TypeName != "laravel_cloud_environment" {
		return resp, err
	}
	private := map[string][]byte{}
	if len(resp.Private) > 0 {
		if err := json.Unmarshal(resp.Private, &private); err != nil {
			return nil, err
		}
	}
	for _, mark := range s.marks {
		private[mark] = []byte("true")
	}
	resp.Private, err = json.Marshal(private)
	return resp, err
}
