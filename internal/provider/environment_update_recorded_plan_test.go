package provider

import (
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

// TestEnvironmentUpdateRecordedPlan: an update can reach Laravel Cloud and the
// apply still fail, on stopping the environment or on another setting in the
// same update. A setting that a refresh would not read back must then be
// recorded: state would keep the former value, so configuring that one again
// would plan nothing and leave the environment on the new one.
func TestEnvironmentUpdateRecordedPlan(t *testing.T) {
	const cannotStop, ignored = "running = false", `post_deploy_command = "php artisan queue:restart"`
	for _, tc := range []struct {
		name, former, changed, fails string
		attribute                    string
		want                         any
		hidden                       bool // left out of the API's responses
		noRefresh                    bool
	}{
		{name: "password", attribute: "http_basic_auth_password", want: "former-pass", fails: cannotStop,
			former:  "uses_http_basic_auth = true\nhttp_basic_auth_password = \"former-pass\"",
			changed: "uses_http_basic_auth = true\nhttp_basic_auth_password = \"changed-pass\""},
		{name: "password, another setting ignored", attribute: "http_basic_auth_password", want: "former-pass", fails: ignored,
			former:  "uses_http_basic_auth = true\nhttp_basic_auth_password = \"former-pass\"",
			changed: "uses_http_basic_auth = true\nhttp_basic_auth_password = \"changed-pass\""},
		{name: "write-only password", attribute: "http_basic_auth_password", want: "former-pass", fails: cannotStop,
			former: "uses_http_basic_auth = true\nhttp_basic_auth_password_wo = \"former-pass\"\n" +
				"http_basic_auth_password_wo_version = 1",
			changed: "uses_http_basic_auth = true\nhttp_basic_auth_password_wo = \"changed-pass\"\n" +
				"http_basic_auth_password_wo_version = 2"},
		{name: "nightwatch_token", attribute: "nightwatch_token", want: strings.Repeat("a", 44), fails: cannotStop,
			former:  fmt.Sprintf("nightwatch_token = %q", strings.Repeat("a", 44)),
			changed: fmt.Sprintf("nightwatch_token = %q", strings.Repeat("b", 44))},
		{name: "write-only nightwatch_token", attribute: "nightwatch_token", want: strings.Repeat("a", 44), fails: cannotStop,
			former:  fmt.Sprintf("nightwatch_token_wo = %q\nnightwatch_token_wo_version = 1", strings.Repeat("a", 44)),
			changed: fmt.Sprintf("nightwatch_token_wo = %q\nnightwatch_token_wo_version = 2", strings.Repeat("b", 44))},
		{name: "php_version", attribute: "php_version", want: "8.4:1", fails: cannotStop,
			former: `php_version = "8.4:1"`, changed: `php_version = "8.5:1"`},
		{name: "sleep_timeout", attribute: "sleep_timeout", want: float64(10), fails: cannotStop,
			former: "sleep_timeout = 10", changed: "sleep_timeout = 20"},
		// The API reports these, but a refresh reads them back only once state
		// has them.
		{name: "aws_role_arn", attribute: "aws_role_arn", fails: cannotStop,
			changed: fmt.Sprintf("aws_role_arn = %q", awsRoleA)},
		{name: "database_id", attribute: "database_schema_id", fails: cannotStop, changed: `database_id = "schema-1"`},
		{name: "database_schema_id", attribute: "database_schema_id", fails: cannotStop, changed: `database_schema_id = "schema-1"`},
		{name: "cache_id", attribute: "cache_id", fails: cannotStop, changed: `cache_id = "cache-1"`},
		{name: "websocket_application_id", attribute: "websocket_application_id", fails: cannotStop,
			changed: `websocket_application_id = "wsapp-1"`},
		{name: "filesystem_keys", attribute: "filesystem_keys", want: []any{}, fails: cannotStop,
			changed: `filesystem_keys = [{ key_id = "key-1", disk = "s3", is_default_disk = true }]`},
		// Taken even while hibernation is off, unlike with a sleep_timeout.
		{name: "hibernation_wake_up_interval", attribute: "hibernation_wake_up_interval", want: float64(30), fails: cannotStop, noRefresh: true,
			former: "hibernation_wake_up_interval = 30", changed: "hibernation_wake_up_interval = 60"},
		// A refresh keeps what state has for a setting that is left out.
		{name: "uses_vanity_domain", attribute: "uses_vanity_domain", want: false, fails: cannotStop, hidden: true,
			former: "uses_vanity_domain = false", changed: "uses_vanity_domain = true"},
		{name: "uses_purge_edge_cache_on_deploy", attribute: "uses_purge_edge_cache_on_deploy", want: false, fails: cannotStop, hidden: true,
			former: "uses_purge_edge_cache_on_deploy = false", changed: "uses_purge_edge_cache_on_deploy = true"},
		{name: "uses_read_only_build_token", attribute: "uses_read_only_build_token", want: false, fails: cannotStop, hidden: true,
			former: "uses_read_only_build_token = false", changed: "uses_read_only_build_token = true"},
		{name: "uses_http_basic_auth", attribute: "uses_http_basic_auth", want: false, fails: cannotStop, hidden: true,
			former: "uses_http_basic_auth = false", changed: "uses_http_basic_auth = true\nhttp_basic_auth_password = \"changed-pass\""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			f.byoiam, f.hideUsesFlags = true, tc.hidden
			former := environmentSettingsConfig(baseURL, tc.former)
			testCase := resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: tc.noRefresh}},
				Steps: []resource.TestStep{
					{Config: former},
					{
						PreConfig: func() {
							// An AWS role needs a dedicated cluster.
							if err := onProduction(f, func(env *client.EnvironmentData) {
								env.Attributes.ClusterID = ptr("cluster-1")
								if tc.attribute == "hibernation_wake_up_interval" {
									env.Attributes.UsesHibernation = ptr(false)
								}
							}); err != nil {
								t.Error(err)
							}
						},
						Config:      environmentSettingsConfig(baseURL, tc.changed+"\n"+tc.fails),
						ExpectError: regexp.MustCompile(`Error starting or stopping|` + regexp.QuoteMeta(postDeployIgnoredSummary)),
					},
					{
						Config:           former,
						ConfigPlanChecks: updatesEnvironment(),
						Check: func(*terraform.State) error {
							body, err := lastEnvUpdate(f)
							if err != nil {
								return err
							}
							if got, sent := body[tc.attribute]; !sent || !reflect.DeepEqual(got, tc.want) {
								return fmt.Errorf("sent %v, want %s = %v", body, tc.attribute, tc.want)
							}
							return nil
						},
					},
					{Config: former, ConfigPlanChecks: planNothing()},
				},
			}
			if strings.Contains(tc.former, "_wo") {
				testCase.TerraformVersionChecks = requireWriteOnly
			}
			resource.Test(t, testCase)
		})
	}
}

// TestEnvironmentUpdateRecordedWholePlan: after an apply that failed later on,
// state has every setting the update carried, so even a plan without a refresh
// has none of them left to send. Stopping the environment, which is what
// failed, is still offered.
func TestEnvironmentUpdateRecordedWholePlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	f.postDeploy = true
	const settings = `
  node_version                             = "22"
  build_command                            = "npm run build"
  deploy_command                           = "php artisan migrate --force"
  post_deploy_command                      = "php artisan queue:restart"
  start_command                            = "php artisan serve"
  color                                    = "red"
  timeout                                  = 30
  shutdown_timeout                         = 15
  sleep_timeout                            = 10
  hibernation_wake_up_interval             = 60
  uses_octane                              = true
  uses_push_to_deploy                      = false
  uses_deploy_hook                         = true
  uses_vanity_domain                       = false
  uses_purge_edge_cache_on_deploy          = false
  uses_read_only_build_token               = true
  uses_http_basic_auth                     = true
  http_basic_auth_password                 = "secret-pass"
  cache_id                                 = "cache-1"
  response_headers_frame                   = "deny"
  response_headers_content_type            = "nosniff"
  response_headers_robots_tag              = "noindex, nofollow"
  response_headers_hsts_max_age            = 86400
  response_headers_hsts_include_subdomains = true
  response_headers_hsts_preload            = false
  firewall_block_path                      = true
  firewall_browser_integrity_check         = true`
	cannotStop := resource.TestStep{
		Config:           environmentSettingsConfig(baseURL, settings+"\n  running = false"),
		ConfigPlanChecks: updatesEnvironment(),
		ExpectError:      regexp.MustCompile("Error starting or stopping"),
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
		Steps: []resource.TestStep{
			{Config: environmentSettingsConfig(baseURL, "")},
			cannotStop,
			cannotStop,
			{
				Config:           environmentSettingsConfig(baseURL, settings),
				ConfigPlanChecks: planNothing(),
				Check:            resource.TestCheckResourceAttrSet("laravel_cloud_environment.env", "status"),
			},
		},
	})
}

// TestEnvironmentRefusedNotRecordedPlan: a setting that Laravel Cloud accepted
// without applying it is not recorded, so even a plan without a refresh offers
// all of it again.
func TestEnvironmentRefusedNotRecordedPlan(t *testing.T) {
	for _, tc := range []struct{ name, settings, summary string }{
		{"hibernation", "sleep_timeout = 10\nhibernation_wake_up_interval = 60", hibernationRefusedSummary},
		{"post_deploy_command", `post_deploy_command = "php artisan queue:restart"`, postDeployIgnoredSummary},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			var first map[string]any
			// lastUpdate is what the step before sent.
			lastUpdate := func() map[string]any {
				body, err := lastEnvUpdate(f)
				if err != nil {
					t.Error(err)
				}
				return body
			}
			refused := func(before func()) resource.TestStep {
				return resource.TestStep{
					PreConfig:        before,
					Config:           environmentSettingsConfig(baseURL, tc.settings),
					ConfigPlanChecks: updatesEnvironment(),
					ExpectError:      regexp.MustCompile(regexp.QuoteMeta(tc.summary)),
				}
			}
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
				Steps: []resource.TestStep{
					{Config: environmentSettingsConfig(baseURL, "")},
					refused(func() {
						if err := onProduction(f, func(env *client.EnvironmentData) {
							f.cannotHibernate = map[string]bool{env.ID: true}
						}); err != nil {
							t.Error(err)
						}
					}),
					refused(func() { first = lastUpdate() }),
					refused(func() {
						if again := lastUpdate(); len(first) == 0 || !reflect.DeepEqual(again, first) {
							t.Errorf("sent %v, then %v", first, again)
						}
					}),
				},
			})
		})
	}
}
