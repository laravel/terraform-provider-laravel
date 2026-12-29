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
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			f.byoiam = true
			former := environmentSettingsConfig(baseURL, tc.former)
			testCase := resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: former},
					{
						PreConfig: func() {
							// An AWS role needs a dedicated cluster.
							if err := onProduction(f, func(env *client.EnvironmentData) {
								env.Attributes.ClusterID = ptr("cluster-1")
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

// TestEnvironmentRefusedSleepTimeoutNotRecordedPlan: a sleep_timeout that
// Laravel Cloud turned hibernation off for is not recorded, so a plan without
// a refresh offers it again.
func TestEnvironmentRefusedSleepTimeoutNotRecordedPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	refused := resource.TestStep{
		Config:           environmentSettingsConfig(baseURL, "sleep_timeout = 10"),
		ConfigPlanChecks: updatesEnvironment(),
		ExpectError:      regexp.MustCompile(regexp.QuoteMeta(hibernationRefusedSummary)),
	}
	first := refused
	first.PreConfig = func() {
		if err := onProduction(f, func(env *client.EnvironmentData) {
			f.cannotHibernate = map[string]bool{env.ID: true}
		}); err != nil {
			t.Error(err)
		}
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
		Steps:                    []resource.TestStep{{Config: environmentSettingsConfig(baseURL, "")}, first, refused},
	})
}
