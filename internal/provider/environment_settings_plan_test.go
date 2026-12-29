package provider

import (
	"fmt"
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
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

const testNightwatchToken = "nw_0123456789abcdef0123456789abcdef012345678"

func environmentSettingsConfig(baseURL, settings string) string {
	return providerCfg(baseURL) + fmt.Sprintf(`
resource "laravel_cloud_application" "app" {
  name                         = "settings-app"
  repository                   = "laravel/laravel"
  region                       = "us-east-2"
  source_control_provider_type = "github"
}

resource "laravel_cloud_environment" "env" {
  application_id  = laravel_cloud_application.app.id
  name            = "production"
  branch          = "main"
  edge_network_id = "edgenet-1"
%s
}
`, settings)
}

// lastEnvUpdate returns the most recent PATCH /environments body as sent, so a
// test can tell an omitted field from an explicit null.
func lastEnvUpdate(f *fakeCloud) (map[string]any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.envUpdateBodies) == 0 {
		return nil, fmt.Errorf("no environment update was sent")
	}
	return f.envUpdateBodies[len(f.envUpdateBodies)-1], nil
}

// TestEnvironmentSettingsPlan drives the newer environment settings through
// create, an empty re-plan, clearing each clearable one, a change made in the
// dashboard, and an import.
func TestEnvironmentSettingsPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	addr := "laravel_cloud_environment.env"

	initial := environmentSettingsConfig(baseURL, fmt.Sprintf(`
  hibernation_wake_up_interval             = 60
  nightwatch_token                         = %q
  response_headers_frame                   = "sameorigin"
  response_headers_robots_tag              = "noindex, nofollow"
  response_headers_hsts_max_age            = 31536000
  response_headers_hsts_include_subdomains = true
  firewall_block_path                      = false

  filesystem_keys = [{
    key_id          = "key-1"
    disk            = "s3"
    is_default_disk = true
  }]
`, testNightwatchToken))

	// Every clearable setting cleared; the rest left to the platform.
	cleared := environmentSettingsConfig(baseURL, `
  hibernation_wake_up_interval             = 0
  response_headers_hsts_max_age            = 0
  response_headers_hsts_include_subdomains = false
`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: initial,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("hibernation_wake_up_interval"), knownvalue.Int64Exact(60)),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("response_headers_frame"), knownvalue.StringExact("sameorigin")),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("response_headers_robots_tag"), knownvalue.StringExact("noindex, nofollow")),
					// Left unset: the platform default is adopted, not reset.
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("response_headers_content_type"), knownvalue.StringExact("nosniff")),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("response_headers_hsts_preload"), knownvalue.Bool(false)),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("firewall_block_path"), knownvalue.Bool(false)),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("firewall_browser_integrity_check"), knownvalue.Bool(true)),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("serving_mode"), knownvalue.StringExact("process")),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("serving_root"), knownvalue.Null()),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("start_command"), knownvalue.Null()),
				},
				Check: func(*terraform.State) error {
					body, err := lastEnvUpdate(f)
					if err != nil {
						return err
					}
					// HSTS goes out whole, with the unset preload filled from the API.
					hsts, _ := body["response_headers_hsts"].(map[string]any)
					if hsts == nil || hsts["max_age"] != float64(31536000) || hsts["include_subdomains"] != true || hsts["preload"] != false {
						return fmt.Errorf("response_headers_hsts = %v", body["response_headers_hsts"])
					}
					if body["nightwatch_token"] != testNightwatchToken {
						return fmt.Errorf("nightwatch_token = %v", body["nightwatch_token"])
					}
					keys, _ := body["filesystem_keys"].([]any)
					if len(keys) != 1 {
						return fmt.Errorf("filesystem_keys = %v", body["filesystem_keys"])
					}
					// Settings the configuration left alone must not be sent.
					for _, k := range []string{"response_headers_content_type", "firewall_browser_integrity_check", "start_command", "serving"} {
						if _, ok := body[k]; ok {
							return fmt.Errorf("%s was sent although it is not configured: %v", k, body[k])
						}
					}
					return nil
				},
			},
			{
				Config:           initial,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			{
				Config: cleared,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("hibernation_wake_up_interval"), knownvalue.Int64Exact(0)),
					// Removed from config, but readable: the last value stays.
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("response_headers_frame"), knownvalue.StringExact("sameorigin")),
				},
				Check: func(*terraform.State) error {
					body, err := lastEnvUpdate(f)
					if err != nil {
						return err
					}
					for _, k := range []string{"hibernation_wake_up_interval", "nightwatch_token"} {
						if v, ok := body[k]; !ok || v != nil {
							return fmt.Errorf("clearing %s must send null, sent %v", k, body)
						}
					}
					if keys, ok := body["filesystem_keys"].([]any); !ok || len(keys) != 0 {
						return fmt.Errorf("removing filesystem_keys must send [], sent %v", body["filesystem_keys"])
					}
					hsts, _ := body["response_headers_hsts"].(map[string]any)
					if hsts == nil || hsts["max_age"] != float64(0) || hsts["include_subdomains"] != false {
						return fmt.Errorf("response_headers_hsts = %v", body["response_headers_hsts"])
					}
					return nil
				},
			},
			{
				Config:           cleared,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			{
				// A header changed in the dashboard is adopted on refresh, not
				// reset, because the configuration does not set it.
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					for _, env := range f.envs {
						env.Attributes.NetworkSettings.ResponseHeaders.ContentType = ptr("none")
					}
				},
				Config:           cleared,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("response_headers_content_type"), knownvalue.StringExact("none")),
				},
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateVerify: true,
				// Never reported by the API, so an import cannot recover them;
				// the wake-up interval of 0 reads back as null (off).
				ImportStateVerifyIgnore: []string{"php_version", "hibernation_wake_up_interval"},
			},
		},
	})
}

// TestEnvironmentOmittedSettingsPlan covers settings the published response
// schema leaves out (robots_tag, browser_integrity_check). If the API does
// not report them, a refresh must keep the configured value rather than read
// the absence as null and plan to send them again forever.
func TestEnvironmentOmittedSettingsPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	addr := "laravel_cloud_environment.env"
	config := environmentSettingsConfig(baseURL, `
  response_headers_robots_tag      = "noindex, nofollow"
  firewall_browser_integrity_check = false
`)
	omit := func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, env := range f.envs {
			env.Attributes.NetworkSettings.ResponseHeaders.RobotsTag = nil
			env.Attributes.NetworkSettings.Firewall.BrowserIntegrityCheck = nil
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig:        omit,
				Config:           config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("response_headers_robots_tag"), knownvalue.StringExact("noindex, nofollow")),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("firewall_browser_integrity_check"), knownvalue.Bool(false)),
				},
			},
		},
	})
}

// TestEnvironmentBuildAddonsPlan drives build_addons through create, an empty
// re-plan in another order, a change made in the dashboard, removal from the
// configuration, and an empty set, which must send [] rather than omit the
// field.
func TestEnvironmentBuildAddonsPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	addr := "laravel_cloud_environment.env"
	config := func(addons string) string {
		return environmentSettingsConfig(baseURL, "  build_addons = "+addons)
	}
	unset := environmentSettingsConfig(baseURL, "")
	setInDashboard := func(addons ...string) func() {
		return func() {
			f.mu.Lock()
			defer f.mu.Unlock()
			for _, env := range f.envs {
				env.Attributes.BuildAddons = &addons
			}
		}
	}
	sent := func(want ...any) resource.TestCheckFunc {
		return func(*terraform.State) error {
			body, err := lastEnvUpdate(f)
			if err != nil {
				return err
			}
			got, ok := body["build_addons"].([]any)
			if !ok || len(got) != len(want) {
				return fmt.Errorf("build_addons = %v, want %v", body["build_addons"], want)
			}
			for _, w := range want {
				if !slices.Contains(got, w) {
					return fmt.Errorf("build_addons = %v, want %v", got, want)
				}
			}
			return nil
		}
	}
	has := func(want ...string) statecheck.StateCheck {
		checks := make([]knownvalue.Check, 0, len(want))
		for _, w := range want {
			checks = append(checks, knownvalue.StringExact(w))
		}
		return statecheck.ExpectKnownValue(addr, tfjsonpath.New("build_addons"), knownvalue.SetExact(checks))
	}
	emptyPlan := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:            config(`["ffmpeg", "imagemagick"]`),
				ConfigStateChecks: []statecheck.StateCheck{has("ffmpeg", "imagemagick")},
				Check:             sent("ffmpeg", "imagemagick"),
			},
			{
				Config:           config(`["imagemagick", "ffmpeg"]`),
				ConfigPlanChecks: emptyPlan,
			},
			{
				// An add-on removed in the dashboard is put back.
				PreConfig: setInDashboard("imagemagick"),
				Config:    config(`["ffmpeg", "imagemagick"]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
				}},
				Check: sent("ffmpeg", "imagemagick"),
			},
			{
				// Removed from the configuration: the add-ons stay.
				Config:            unset,
				ConfigPlanChecks:  emptyPlan,
				ConfigStateChecks: []statecheck.StateCheck{has("ffmpeg", "imagemagick")},
			},
			{
				// While unset, a change made in the dashboard is adopted.
				PreConfig:         setInDashboard("ffmpeg"),
				Config:            unset,
				ConfigPlanChecks:  emptyPlan,
				ConfigStateChecks: []statecheck.StateCheck{has("ffmpeg")},
			},
			{
				ResourceName:            addr,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"php_version"},
			},
			{
				Config:            config(`[]`),
				ConfigStateChecks: []statecheck.StateCheck{has()},
				Check:             sent(),
			},
			{
				Config:           config(`[]`),
				ConfigPlanChecks: emptyPlan,
			},
			{
				Config:      config(`["no-such-addon"]`),
				ExpectError: regexp.MustCompile(`no-such-addon`),
			},
		},
	})
}

// TestEnvironmentBuildAddonsNotReportedPlan covers a response without
// build_addons and their versions: a refresh keeps the configured ones rather
// than planning to send them again forever.
func TestEnvironmentBuildAddonsNotReportedPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	addr := "laravel_cloud_environment.env"
	config := environmentSettingsConfig(baseURL, `
  build_addons         = ["valkey-glide"]
  build_addon_versions = { "valkey-glide" = "1.2.0" }
`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					for _, env := range f.envs {
						env.Attributes.BuildAddons, env.Attributes.BuildAddonVersions = nil, nil
					}
				},
				Config:           config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("build_addons"), knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact("valkey-glide")})),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("build_addon_versions"),
						knownvalue.MapExact(map[string]knownvalue.Check{"valkey-glide": knownvalue.StringExact("1.2.0")})),
				},
			},
		},
	})
}

// TestEnvironmentUnsentSettingsPlan covers state an older version wrote when it
// took over an environment whose settings were then refused. The API never
// reports nightwatch_token and php_version, and may leave the robots tag out,
// so unless the refresh drops what did not arrive, state claims it and no later
// plan would ever send it. filesystem_keys, sent in the same update, must be
// sent again too.
func TestEnvironmentUnsentSettingsPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	app, config := takeoverConfig(baseURL, fmt.Sprintf(`
  nightwatch_token            = %q
  php_version                 = "8.4:1"
  response_headers_robots_tag = "noindex, nofollow"
  filesystem_keys             = [{ key_id = "key-1", disk = "s3" }]
`, testNightwatchToken))

	resource.Test(t, resource.TestCase{
		Steps: []resource.TestStep{
			{ProtoV6ProviderFactories: testAccProtoV6ProviderFactories, Config: app},
			{ProtoV6ProviderFactories: olderVersion(unsentSettingsKey), Config: config, ExpectNonEmptyPlan: true},
			{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				PreConfig: func() {
					if err := onProduction(f, func(e *client.EnvironmentData) {
						delete(f.bucketKeys, e.ID)
						e.Attributes.NetworkSettings.ResponseHeaders.RobotsTag = nil
						f.envUpdateBodies = nil
					}); err != nil {
						t.Error(err)
					}
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("laravel_cloud_environment.production", plancheck.ResourceActionUpdate),
				}},
				Check: func(*terraform.State) error {
					body, err := lastEnvUpdate(f)
					if err != nil {
						return err
					}
					for name, want := range map[string]string{
						"nightwatch_token": testNightwatchToken, "php_version": "8.4:1", "response_headers_robots_tag": "noindex, nofollow",
					} {
						if body[name] != want {
							return fmt.Errorf("%s was not sent again: %v", name, body)
						}
					}
					if keys, _ := body["filesystem_keys"].([]any); len(keys) != 1 {
						return fmt.Errorf("filesystem_keys were not sent again: %v", body)
					}
					return nil
				},
			},
			{
				// Once applied, the mark is gone and nothing is planned.
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Config:                   config,
				ConfigPlanChecks:         planNothing(),
			},
		},
	})
}

// TestEnvironmentWebsocketApplicationPlan attaches a WebSocket application to
// an environment and detaches it again by removing the attribute, which must
// send null rather than omit the field.
func TestEnvironmentWebsocketApplicationPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	stack := providerCfg(baseURL) + appEnvStack + serverStack + `
resource "laravel_cloud_websocket_application" "wsapp" {
  server_id = laravel_cloud_websocket_server.server.id
  name      = "chat"
}
`
	// appEnvStack's environment, with the attachment swapped in.
	attached := strings.Replace(stack, `  branch         = "main"
}`, `  branch         = "main"
  websocket_application_id = laravel_cloud_websocket_application.wsapp.id
}`, 1)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: attached,
				Check: func(s *terraform.State) error {
					body, err := lastEnvUpdate(f)
					if err != nil {
						return err
					}
					want := s.RootModule().Resources["laravel_cloud_websocket_application.wsapp"].Primary.ID
					if body["websocket_application_id"] != want {
						return fmt.Errorf("websocket_application_id = %v, want %s", body["websocket_application_id"], want)
					}
					return nil
				},
			},
			{
				Config:           attached,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			{
				Config: stack,
				Check: func(*terraform.State) error {
					body, err := lastEnvUpdate(f)
					if err != nil {
						return err
					}
					if v, ok := body["websocket_application_id"]; !ok || v != nil {
						return fmt.Errorf("detaching must send websocket_application_id: null, sent %v", body)
					}
					return nil
				},
			},
		},
	})
}

// TestEnvironmentCacheSameApplyPlan is the fast counterpart of
// TestAccEnvironmentResource_cacheSameApply. The fake refuses to
// attach a cache that is creating or updating, as the API does: a cache
// created in the same apply as its environment must be waited for, and one
// resized in the same apply as it is attached must be retried.
func TestEnvironmentCacheSameApplyPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	cache := func(size string) string {
		return fmt.Sprintf(`
resource "laravel_cloud_cache" "cache" {
  name                 = "sessions"
  type                 = "laravel_valkey"
  region               = "us-east-2"
  size                 = %q
  auto_upgrade_enabled = false
  is_public            = false
}
`, size)
	}
	stack := providerCfg(baseURL) + appEnvStack
	attached := strings.Replace(stack, `  branch         = "main"
}`, `  branch         = "main"
  cache_id       = laravel_cloud_cache.cache.id
}`, 1)
	checkAttached := func(s *terraform.State) error {
		envID := s.RootModule().Resources["laravel_cloud_environment.env"].Primary.ID
		want := s.RootModule().Resources["laravel_cloud_cache.cache"].Primary.ID
		f.mu.Lock()
		defer f.mu.Unlock()
		if got := f.attachments[envID]["cache"]; got != want {
			return fmt.Errorf("attached cache = %q, want %q", got, want)
		}
		return nil
	}
	empty := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: attached + cache("valkey-flex-250mb"), Check: checkAttached},
			{Config: attached + cache("valkey-flex-250mb"), ConfigPlanChecks: empty},
			{Config: stack + cache("valkey-flex-250mb")},
			{Config: attached + cache("valkey-flex-1gb"), Check: checkAttached},
			{Config: attached + cache("valkey-flex-1gb"), ConfigPlanChecks: empty},
		},
	})
}

// TestEnvironmentServingRootPlan changes the directory a static environment
// serves, which goes out with the environment's current, fixed mode.
func TestEnvironmentServingRootPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	addr := "laravel_cloud_environment.env"
	config := func(root string) string {
		return environmentSettingsConfig(baseURL, fmt.Sprintf(`  serving_root = %q`, root))
	}

	// The platform decides the mode on create; make every new environment a
	// static site, as it does for frameworks that build to static files.
	makeStatic := func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, env := range f.envs {
			env.Attributes.Serving = &client.EnvironmentServing{Mode: "static", Root: ptr(".")}
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				// Without a configured root the environment is created as is.
				Config: environmentSettingsConfig(baseURL, ""),
			},
			{
				PreConfig: makeStatic,
				Config:    config("dist"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
				}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("serving_mode"), knownvalue.StringExact("static")),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("serving_root"), knownvalue.StringExact("dist")),
				},
				Check: func(*terraform.State) error {
					body, err := lastEnvUpdate(f)
					if err != nil {
						return err
					}
					serving, _ := body["serving"].(map[string]any)
					if serving == nil || serving["mode"] != "static" || serving["root"] != "dist" {
						return fmt.Errorf("serving = %v", body["serving"])
					}
					return nil
				},
			},
			{
				Config:           config("dist"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
	})
}

// TestEnvironmentHibernationRefusedPlan covers sleep_timeout on an app
// instance size that cannot hibernate. The API answers the update
// with 200 but turns hibernation and the periodic wake-up off, so the apply
// must fail rather than record settings the environment does not have.
// Hibernation turned off outside Terraform must also show in the plan, even
// though the API never reports sleep_timeout itself.
func TestEnvironmentHibernationRefusedPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	addr := "laravel_cloud_environment.env"
	sleeping := environmentSettingsConfig(baseURL, `
  sleep_timeout                = 10
  hibernation_wake_up_interval = 60`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: sleeping,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("sleep_timeout"), knownvalue.Int64Exact(10)),
				},
			},
			// The app instance moves to a Pro size, which needs hibernation
			// off: the plan shows it, and applying it fails.
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.cannotHibernate = map[string]bool{}
					for id, env := range f.envs {
						f.cannotHibernate[id] = true
						env.Attributes.UsesHibernation = ptr(false)
						env.Attributes.HibernationWakeUpInterval = nil
					}
				},
				Config: sleeping,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectKnownValue(addr, tfjsonpath.New("sleep_timeout"), knownvalue.Int64Exact(10)),
					},
				},
				ExpectError: regexp.MustCompile(`turned hibernation off instead of applying sleep_timeout`),
			},
			// Removing both settings converges.
			{
				Config: environmentSettingsConfig(baseURL, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

// TestEnvironmentDeployHookURLPlan covers deploy_hook_url, which the
// API reports while the deploy hook is on. It must follow uses_deploy_hook
// and, null or not, plan empty when nothing changes.
func TestEnvironmentDeployHookURLPlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	addr := "laravel_cloud_environment.env"
	on := environmentSettingsConfig(baseURL, "  uses_deploy_hook = true")
	off := environmentSettingsConfig(baseURL, "  uses_deploy_hook = false")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: on,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("deploy_hook_url"),
						knownvalue.StringRegexp(regexp.MustCompile(`^https://cloud\.laravel\.com/deploy-hooks/env-\d+/token$`))),
				},
			},
			{
				Config: on,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: off,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectUnknownValue(addr, tfjsonpath.New("deploy_hook_url"))},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("deploy_hook_url"), knownvalue.Null()),
				},
			},
			{
				Config: off,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}
