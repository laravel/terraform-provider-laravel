package provider

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

const basicAuthAddr = "laravel_cloud_environment.env"

// onProduction runs use on the environment named production, as Laravel Cloud
// holds it.
func onProduction(f *fakeCloud, use func(*client.EnvironmentData)) error {
	return onEnvironment(f, "production", use)
}

func onEnvironment(f *fakeCloud, name string, use func(*client.EnvironmentData)) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, env := range f.envs {
		if env.Attributes.Name == name {
			use(env)
			return nil
		}
	}
	return fmt.Errorf("no environment named %s", name)
}

// basicAuthIs checks that the environment asks for password, or for none when
// it is empty, and that the provider sent updates updates so far.
func basicAuthIs(f *fakeCloud, password string, updates int) resource.TestCheckFunc {
	return func(*terraform.State) error {
		var got string
		if err := onProduction(f, func(env *client.EnvironmentData) { got = f.basicAuthPasswords[env.ID] }); err != nil {
			return err
		}
		if got != password {
			return fmt.Errorf("Laravel Cloud has password %q, want %q", got, password)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if n := len(f.envUpdateBodies); n != updates {
			return fmt.Errorf("%d updates sent, want %d: %v", n, updates, f.envUpdateBodies)
		}
		return nil
	}
}

func turnBasicAuthOff(t *testing.T, f *fakeCloud) func() {
	return func() {
		if err := onProduction(f, func(env *client.EnvironmentData) {
			env.Attributes.UsesHTTPBasicAuth = ptr(false)
			delete(f.basicAuthPasswords, env.ID)
		}); err != nil {
			t.Error(err)
		}
	}
}

func updatesEnvironment() resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
		plancheck.ExpectResourceAction(basicAuthAddr, plancheck.ResourceActionUpdate),
	}}
}

// TestEnvironmentBasicAuthPlan turns HTTP basic authentication on, changes its
// password, puts it back after the dashboard turned it off, and turns it off.
// Laravel Cloud takes the password only next to uses_http_basic_auth = true,
// so each change sends both and any other update sends neither.
func TestEnvironmentBasicAuthPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	with := func(password, extra string) string {
		return environmentSettingsConfig(baseURL, fmt.Sprintf(`
  uses_http_basic_auth     = true
  http_basic_auth_password = %q
%s`, password, extra))
	}
	off := environmentSettingsConfig(baseURL, `
  uses_http_basic_auth = false
  color                = "red"`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: with("first-pass", ""), Check: basicAuthIs(f, "first-pass", 1)},
			{Config: with("first-pass", ""), ConfigPlanChecks: planNothing()},
			{Config: with("other-pass", ""), Check: basicAuthIs(f, "other-pass", 2)},
			{
				PreConfig:        turnBasicAuthOff(t, f),
				Config:           with("other-pass", ""),
				ConfigPlanChecks: updatesEnvironment(),
				Check:            basicAuthIs(f, "other-pass", 3),
			},
			{
				Config: with("other-pass", `  color = "red"`),
				Check: resource.ComposeTestCheckFunc(basicAuthIs(f, "other-pass", 4), func(*terraform.State) error {
					body, err := lastEnvUpdate(f)
					if err != nil {
						return err
					}
					if len(body) != 1 || body["color"] != "red" {
						return fmt.Errorf("sent %v, want only the color", body)
					}
					return nil
				}),
			},
			{
				ResourceName:            basicAuthAddr,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"php_version", "http_basic_auth_password"},
			},
			{Config: off, Check: basicAuthIs(f, "", 5)},
			{Config: off, ConfigPlanChecks: planNothing()},
		},
	})
}

// TestEnvironmentBasicAuthUnsetPlan: left unset, HTTP basic authentication
// follows the dashboard without planning anything, and removing it from the
// configuration leaves the environment protected.
func TestEnvironmentBasicAuthUnsetPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	unset := environmentSettingsConfig(baseURL, "")
	usesBasicAuth := func(want bool) []statecheck.StateCheck {
		return []statecheck.StateCheck{
			statecheck.ExpectKnownValue(basicAuthAddr, tfjsonpath.New("uses_http_basic_auth"), knownvalue.Bool(want)),
			statecheck.ExpectKnownValue(basicAuthAddr, tfjsonpath.New("http_basic_auth_password"), knownvalue.Null()),
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: unset, ConfigStateChecks: usesBasicAuth(false), Check: basicAuthIs(f, "", 0)},
			{
				PreConfig: func() {
					if err := onProduction(f, func(env *client.EnvironmentData) {
						env.Attributes.UsesHTTPBasicAuth = ptr(true)
						f.basicAuthPasswords[env.ID] = "dashboard"
					}); err != nil {
						t.Error(err)
					}
				},
				Config:            unset,
				ConfigPlanChecks:  planNothing(),
				ConfigStateChecks: usesBasicAuth(true),
			},
			{
				// The dashboard's password is unknown, so the configured one
				// is sent although HTTP basic authentication is already on.
				Config: environmentSettingsConfig(baseURL, `
  uses_http_basic_auth     = true
  http_basic_auth_password = "configured"`),
				ConfigPlanChecks: updatesEnvironment(),
				Check:            basicAuthIs(f, "configured", 1),
			},
			{Config: unset, ConfigStateChecks: usesBasicAuth(true), Check: basicAuthIs(f, "configured", 1)},
			{Config: unset, ConfigPlanChecks: planNothing()},
		},
	})
}

// TestEnvironmentBasicAuthOffPlan: turning it off where it is off already sends
// nothing, on create and later.
func TestEnvironmentBasicAuthOffPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	off := environmentSettingsConfig(baseURL, "  uses_http_basic_auth = false")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: off, Check: basicAuthIs(f, "", 0)},
			{Config: off, ConfigPlanChecks: planNothing()},
		},
	})
}

// TestEnvironmentBasicAuthWriteOnlyPlan: the write-only password stays out of
// state and is sent when its version changes, and when HTTP basic
// authentication has to be turned on again, whatever the version.
func TestEnvironmentBasicAuthWriteOnlyPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	with := func(password string, version int) string {
		return environmentSettingsConfig(baseURL, fmt.Sprintf(`
  uses_http_basic_auth                = true
  http_basic_auth_password_wo         = %q
  http_basic_auth_password_wo_version = %d
`, password, version))
	}
	plain := environmentSettingsConfig(baseURL, `
  uses_http_basic_auth     = true
  http_basic_auth_password = "kept-in-state"`)

	resource.Test(t, resource.TestCase{
		TerraformVersionChecks:   requireWriteOnly,
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: with("first-pass", 1),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(basicAuthAddr, tfjsonpath.New("http_basic_auth_password_wo"), knownvalue.Null()),
					statecheck.ExpectKnownValue(basicAuthAddr, tfjsonpath.New("http_basic_auth_password"), knownvalue.Null()),
				},
				Check: basicAuthIs(f, "first-pass", 1),
			},
			{Config: with("first-pass", 1), ConfigPlanChecks: planNothing()},
			{Config: with("other-pass", 1), ConfigPlanChecks: planNothing()},
			{Config: with("other-pass", 2), Check: basicAuthIs(f, "other-pass", 2)},
			{
				PreConfig:        turnBasicAuthOff(t, f),
				Config:           with("other-pass", 2),
				ConfigPlanChecks: updatesEnvironment(),
				Check:            basicAuthIs(f, "other-pass", 3),
			},
			{Config: plain, Check: basicAuthIs(f, "kept-in-state", 4)},
			{Config: with("write-only", 1), Check: basicAuthIs(f, "write-only", 5)},
			{Config: with("write-only", 1), ConfigPlanChecks: planNothing()},
		},
	})
}

// TestEnvironmentBasicAuthConfigErrors: what Laravel Cloud would refuse, or
// store differently, fails the plan.
func TestEnvironmentBasicAuthConfigErrors(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	for _, tc := range []struct{ name, settings, want string }{
		{"no password", `uses_http_basic_auth = true`, "Missing HTTP basic authentication password"},
		{"null password", "uses_http_basic_auth = true\nhttp_basic_auth_password = null", "Missing HTTP basic authentication password"},
		{"password alone", `http_basic_auth_password = "secret"`, "password without uses_http_basic_auth"},
		{"password while off", "uses_http_basic_auth = false\nhttp_basic_auth_password = \"secret\"", "password without uses_http_basic_auth"},
		{"too short", "uses_http_basic_auth = true\nhttp_basic_auth_password = \"1234\"", "between 5 and 32"},
		{"colon", "uses_http_basic_auth = true\nhttp_basic_auth_password = \"se:cret\"", "cannot contain a colon"},
		{"newline", "uses_http_basic_auth = true\nhttp_basic_auth_password = \"secret\\n\"", "start or end with whitespace"},
	} {
		t.Run(tc.name, func(t *testing.T) {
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

// TestEnvironmentBasicAuthUnknownPlan: a password or a flag that another
// resource provides is unknown when Terraform validates the configuration,
// which must read neither as missing nor as off.
func TestEnvironmentBasicAuthUnknownPlan(t *testing.T) {
	for _, flag := range []string{"true", "terraform_data.auth.output.on"} {
		t.Run(flag, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			resource.Test(t, resource.TestCase{
				TerraformVersionChecks:   requireWriteOnly,
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config: environmentSettingsConfig(baseURL, `
  uses_http_basic_auth     = `+flag+`
  http_basic_auth_password = terraform_data.auth.output.password`) + `
resource "terraform_data" "auth" {
  input = { on = true, password = "generated" }
}
`,
					Check: basicAuthIs(f, "generated", 1),
				}},
			})
		})
	}
}

// TestValidateHTTPBasicAuthPasswordHidesPassword: an error about a password
// must not show it, because Terraform does not redact a provider's errors.
func TestValidateHTTPBasicAuthPasswordHidesPassword(t *testing.T) {
	for _, password := range []string{"hunter2:hunter2", " hunter2", "hunter2\n"} {
		var diags diag.Diagnostics
		validateHTTPBasicAuthPassword("http_basic_auth_password", types.StringValue(password), &diags)
		if !diags.HasError() {
			t.Errorf("%q passed", password)
		}
		for _, d := range diags {
			if strings.Contains(d.Summary()+d.Detail(), "hunter2") {
				t.Errorf("the error shows the password: %s: %s", d.Summary(), d.Detail())
			}
		}
	}
}

// TestEnvironmentBasicAuthUnsentPlan: when taking over an environment whose
// settings update then fails, the password must be sent again. Laravel Cloud
// never reports it, so state would otherwise claim a password that never
// arrived. HTTP basic authentication may already be on, with another password,
// so the flag alone does not show it.
func TestEnvironmentBasicAuthUnsentPlan(t *testing.T) {
	for _, tc := range []struct{ name, password string }{
		{"stored", `  http_basic_auth_password = "configured"
`},
		{"write-only", `  http_basic_auth_password_wo         = "configured"
  http_basic_auth_password_wo_version = 1
`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			app, config := takeoverConfig(baseURL, "  uses_http_basic_auth = true\n"+tc.password)
			resource.Test(t, resource.TestCase{
				TerraformVersionChecks:   requireWriteOnly,
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: app},
					{
						PreConfig: func() {
							if err := onProduction(f, func(env *client.EnvironmentData) {
								env.Attributes.UsesHTTPBasicAuth = ptr(true)
								f.basicAuthPasswords[env.ID] = "dashboard"
								f.failEnvUpdates = 1
							}); err != nil {
								t.Error(err)
							}
						},
						Config:             config,
						ExpectNonEmptyPlan: true,
						Check:              basicAuthIs(f, "dashboard", 0),
					},
					{Config: config, Check: basicAuthIs(f, "configured", 1)},
					{Config: config, ConfigPlanChecks: planNothing()},
				},
			})
		})
	}
}
