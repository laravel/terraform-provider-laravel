package provider

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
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

// TestEnvironmentBasicAuthConfigErrorsPlan: what Laravel Cloud would refuse, or
// store differently, fails the plan. The error must not show a password
// written in the configuration: Terraform prints the line that an error is
// attached to, and does not redact what a provider's error says.
func TestEnvironmentBasicAuthConfigErrorsPlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	const on, off = "uses_http_basic_auth = true\n", "uses_http_basic_auth = false\n"
	for _, tc := range []struct{ name, settings, want string }{
		{"no password", on, "Missing HTTP basic authentication password"},
		{"null password", on + "http_basic_auth_password = null", "Missing HTTP basic authentication password"},
		{"password alone", `http_basic_auth_password = "hunter2"`, "password without uses_http_basic_auth"},
		{"password while off", off + `http_basic_auth_password = "hunter2"`, "password without uses_http_basic_auth"},
		{"too short", on + `http_basic_auth_password = "hunt"`, "5 to 32 characters"},
		{"too long", on + `http_basic_auth_password = "hunter2hunter2hunter2hunter2hunter2"`, "5 to 32 characters"},
		{"colon", on + `http_basic_auth_password = "hunter2:"`, "cannot contain a colon"},
		{"newline", on + `http_basic_auth_password = "hunter2\n"`, "start or end with whitespace"},
		{"write-only while off", off + "http_basic_auth_password_wo = \"hunter2\"\nhttp_basic_auth_password_wo_version = 1",
			"password without uses_http_basic_auth"},
		{"write-only too short", on + "http_basic_auth_password_wo = \"hunt\"\nhttp_basic_auth_password_wo_version = 1",
			"5 to 32 characters"},
		{"write-only without version", on + `http_basic_auth_password_wo = "hunter2"`, "needs http_basic_auth_password_wo_version"},
		{"both passwords", on + "http_basic_auth_password = \"hunter2\"\nhttp_basic_auth_password_wo = \"hunter2\"\n" +
			"http_basic_auth_password_wo_version = 1", "Two HTTP basic authentication passwords"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			failed := false
			testCase := resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				ErrorCheck: func(err error) error {
					failed = true
					if text := strings.Join(strings.Fields(strings.ReplaceAll(err.Error(), "│", "")), " "); !strings.Contains(text, tc.want) {
						return fmt.Errorf("the error doesn't say %q: %w", tc.want, err)
					}
					if strings.Contains(err.Error(), "hunt") {
						return fmt.Errorf("the error shows the password: %w", err)
					}
					return nil
				},
				Steps: []resource.TestStep{{Config: environmentSettingsConfig(baseURL, tc.settings), PlanOnly: true}},
			}
			if strings.Contains(tc.settings, "_wo") {
				testCase.TerraformVersionChecks = requireWriteOnly
			}
			resource.Test(t, testCase)
			if !failed {
				t.Error("the plan succeeded")
			}
		})
	}
}

// TestEnvironmentBasicAuthUnknownPlan: a password or a flag that another
// resource provides is unknown when Terraform validates the configuration,
// which must read neither as missing nor as off.
func TestEnvironmentBasicAuthUnknownPlan(t *testing.T) {
	const unknownFlag, unknownPassword = "terraform_data.auth.output.on", "terraform_data.auth.output.password"
	for _, tc := range []struct{ name, flag, password string }{
		{"password", "true", unknownPassword},
		{"flag", unknownFlag, `"generated"`},
		{"both", unknownFlag, unknownPassword},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			resource.Test(t, resource.TestCase{
				TerraformVersionChecks:   requireWriteOnly,
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config: environmentSettingsConfig(baseURL, `
  uses_http_basic_auth     = `+tc.flag+`
  http_basic_auth_password = `+tc.password) + `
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

// TestEnvironmentBasicAuthUnknownPasswordOffPlan: a password that is unknown
// when Terraform validates the configuration may still turn out null, which is
// right while HTTP basic authentication is off. One that is not null fails the
// apply before anything is sent.
func TestEnvironmentBasicAuthUnknownPasswordOffPlan(t *testing.T) {
	const fromVariable = `
variable "password" {
  type    = string
  default = null
}
`
	fromResource := func(password string) string {
		return fmt.Sprintf(`
resource "terraform_data" "auth" {
  input = { password = %s }
}
`, password)
	}
	const passwordIs = "  http_basic_auth_password = "
	for _, tc := range []struct {
		name, settings, source string
		refused                *regexp.Regexp
		checks                 []tfversion.TerraformVersionCheck
	}{
		{name: "null variable, off", settings: "  uses_http_basic_auth = false\n" + passwordIs + "var.password", source: fromVariable},
		{name: "null variable, unset", settings: passwordIs + "var.password", source: fromVariable},
		{name: "resource, null", settings: passwordIs + "terraform_data.auth.output.password", source: fromResource("null"),
			checks: requireWriteOnly},
		{name: "resource, not null", settings: passwordIs + "terraform_data.auth.output.password", source: fromResource(`"generated"`),
			checks: requireWriteOnly, refused: regexp.MustCompile(`password\s+without\s+uses_http_basic_auth`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			step := resource.TestStep{Config: environmentSettingsConfig(baseURL, tc.settings) + tc.source, ExpectError: tc.refused}
			if tc.refused == nil {
				step.Check = basicAuthIs(f, "", 0)
			}
			resource.Test(t, resource.TestCase{
				TerraformVersionChecks:   tc.checks,
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps:                    []resource.TestStep{step},
			})
			if n := len(f.envUpdateBodies); n != 0 {
				t.Errorf("%d updates sent, want none", n)
			}
		})
	}
}

// TestEnvironmentBasicAuthTakeoverRefusedPlan: when Laravel Cloud does not
// take the password for the default environment, the apply fails before
// anything that depends on the environment runs. A deployment in the same
// apply would otherwise put the application online without the password, and
// the next apply would send the password without deploying again. The
// environment itself is left as it was.
func TestEnvironmentBasicAuthTakeoverRefusedPlan(t *testing.T) {
	const deployment = `
resource "laravel_cloud_deployment" "deploy" {
  environment_id = laravel_cloud_environment.production.id
}
`
	deployments := func(f *fakeCloud) int {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.objects["deployment"])
	}
	for _, tc := range []struct {
		name, password string
		refuse, accept func(f *fakeCloud, env *client.EnvironmentData)
		before         string
		// updates counts those the fake logged while it refused them.
		updates int
	}{
		{
			name:     "not on the plan",
			password: `  http_basic_auth_password = "configured"`,
			refuse:   func(f *fakeCloud, _ *client.EnvironmentData) { f.noBasicAuth = true },
			accept:   func(f *fakeCloud, _ *client.EnvironmentData) { f.noBasicAuth = false },
			updates:  1,
		},
		{
			name:     "on with another password",
			password: "  http_basic_auth_password_wo         = \"configured\"\n  http_basic_auth_password_wo_version = 1",
			refuse: func(f *fakeCloud, env *client.EnvironmentData) {
				env.Attributes.UsesHTTPBasicAuth = ptr(true)
				f.basicAuthPasswords[env.ID] = "dashboard"
				f.failEnvUpdates = 1
			},
			accept: func(*fakeCloud, *client.EnvironmentData) {},
			before: "dashboard",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			app, config := takeoverConfig(baseURL, "  uses_http_basic_auth = true\n"+tc.password+"\n")
			config += deployment
			testCase := resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: app},
					{
						PreConfig: func() {
							if err := onProduction(f, func(env *client.EnvironmentData) { tc.refuse(f, env) }); err != nil {
								t.Error(err)
							}
						},
						Config:      config,
						ExpectError: bothErrors("Could not apply the environment's settings", takeoverRefusedSummary),
					},
					{
						PreConfig: func() {
							if n := deployments(f); n != 0 {
								t.Errorf("%d deployments ran without the password", n)
							}
							if err := basicAuthIs(f, tc.before, tc.updates)(nil); err != nil {
								t.Error(err)
							}
							if err := onProduction(f, func(env *client.EnvironmentData) { tc.accept(f, env) }); err != nil {
								t.Error(err)
							}
						},
						Config: config,
						Check:  basicAuthIs(f, "configured", tc.updates+1),
					},
					{Config: config, ConfigPlanChecks: planNothing()},
				},
			}
			if strings.Contains(tc.password, "_wo") {
				testCase.TerraformVersionChecks = requireWriteOnly
			}
			resource.Test(t, testCase)
			if n := deployments(f); n != 1 && !t.Skipped() {
				t.Errorf("%d deployments, want 1", n)
			}
		})
	}
}
