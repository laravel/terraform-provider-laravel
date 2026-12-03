package provider

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// TestEnvironmentVariablesRemovalPlan proves that dropping a key from the
// variables map takes it off the environment, not just out of state.
//
// The resource only ever sent a "set" call carrying the keys still in config.
// Because "set" writes the keys it is given rather than replacing the whole
// set -- which is why the API keeps a separate delete route at all -- a removed
// variable stayed live in the environment while Terraform reported it gone.
// For a resource whose whole purpose is holding credentials, that is the wrong
// direction to be wrong in: taking a leaked secret out of config looked like it
// worked and changed nothing.
//
// The fake models the upsert semantics, so this test fails if the provider goes
// back to relying on "set" alone.
func TestEnvironmentVariablesRemovalPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: environmentVariablesConfig(baseURL, `
    API_KEY  = "secret"
    LOG_LEVEL = "debug"
`),
				Check: func(*terraform.State) error { return nil },
			},
			{
				// LOG_LEVEL is gone from config; API_KEY changes value.
				Config: environmentVariablesConfig(baseURL, `
    API_KEY = "rotated"
`),
				Check: func(*terraform.State) error {
					f.mu.Lock()
					defer f.mu.Unlock()

					for envID, vars := range f.vars {
						if _, stale := vars["LOG_LEVEL"]; stale {
							return fmt.Errorf("environment %s still has LOG_LEVEL after it was removed from config: %v", envID, vars)
						}
						if got := vars["API_KEY"]; got != "rotated" {
							return fmt.Errorf("environment %s has API_KEY %q, want %q", envID, got, "rotated")
						}
					}
					return nil
				},
			},
		},
	})
}

// TestEnvironmentVariablesLimitPlan checks that more variables than an
// environment can hold fail at plan time. Cloud stores at most 210
// per environment and takes at most 210 per request, so the plan used to look
// fine and the apply failed with a 422.
func TestEnvironmentVariablesLimitPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	countVars := func(want int) func(*terraform.State) error {
		return func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			for envID, vars := range f.vars {
				if len(vars) != want {
					return fmt.Errorf("environment %s has %d variables, want %d", envID, len(vars), want)
				}
			}
			return nil
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: environmentVariablesConfig(baseURL, numberedVariables(210)),
				Check:  countVars(210),
			},
			{
				Config:      environmentVariablesConfig(baseURL, numberedVariables(211)),
				ExpectError: regexp.MustCompile(`(?s)at most 210 variables per environment.*sets 211`),
			},
			{
				// Nothing was written for the rejected configuration.
				Config: environmentVariablesConfig(baseURL, numberedVariables(210)),
				Check:  countVars(210),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

// TestEnvironmentVariablesNullPlan checks that a null value fails at plan
// time. It used to be sent as an empty string, which Laravel Cloud stored,
// while state kept the null, so every plan showed a change. An empty string
// and a value only known during the apply still work.
func TestEnvironmentVariablesNullPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	valid := environmentVariablesConfig(baseURL, `
    EMPTY  = ""
    APP_ID = laravel_cloud_application.app.id
`)
	expectStored := func(want map[string]string) func(*terraform.State) error {
		return func(s *terraform.State) error {
			appID := s.RootModule().Resources["laravel_cloud_application.app"].Primary.ID
			want["APP_ID"] = appID
			f.mu.Lock()
			defer f.mu.Unlock()
			for envID, vars := range f.vars {
				if fmt.Sprint(vars) != fmt.Sprint(want) {
					return fmt.Errorf("environment %s has %v, want %v", envID, vars, want)
				}
			}
			return nil
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				// APP_ID is unknown when this is planned. The step fails if
				// the plan after the apply is not empty.
				Config: valid,
				Check:  expectStored(map[string]string{"EMPTY": ""}),
			},
			{
				Config: environmentVariablesConfig(baseURL, `
    EMPTY  = ""
    APP_ID = laravel_cloud_application.app.id
    UNSET  = null
    ALSO   = null
`),
				// Terraform may print the two errors in either order.
				// Each error points at its line, which Terraform prints; the
				// message itself names no key.
				ExpectError: regexp.MustCompile(`(?s)UNSET\s+= null\s+A value in variables is null.*ALSO\s+= null\s+A value in variables is null|` +
					`ALSO\s+= null\s+A value in variables is null.*UNSET\s+= null\s+A value in variables is null`),
			},
			{
				// Nothing was written for the refused configuration.
				Config: valid,
				Check:  expectStored(map[string]string{"EMPTY": ""}),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

// numberedVariables is a for expression for a variables map with n keys,
// TFACC_VAR_000 upwards.
func numberedVariables(n int) string {
	return fmt.Sprintf(` for i in range(%d) : format("TFACC_VAR_%%03d", i) => "value-${i}" `, n)
}

func environmentVariablesConfig(baseURL, vars string) string {
	return fmt.Sprintf(`
provider "laravel" {
  token    = "test-token"
  base_url = %[1]q
}

resource "laravel_cloud_application" "app" {
  name       = "vars-app"
  repository = "laravel/laravel"
  region     = "us-east-2"
}

resource "laravel_cloud_environment" "env" {
  application_id = laravel_cloud_application.app.id
  name           = "production"
  branch         = "main"
}

resource "laravel_cloud_environment_variables" "vars" {
  environment_id = laravel_cloud_environment.env.id
  variables = {%[2]s}
}
`, baseURL, vars)
}

// TestEnvironmentVariablesDriftPlan covers reading variables back.
//
// Read used to be a no-op on the belief that the API exposes no way to read
// them: GET /environments/{id}/variables does answer 405, but the environment
// payload carries them, keys and values both. Without that, a variable changed
// or deleted outside Terraform was invisible forever and every plan came back
// clean while the environment said otherwise.
func TestEnvironmentVariablesDriftPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	config := environmentVariablesConfig(baseURL, `
    API_KEY = "secret"
`)

	mutate := func(fn func(vars map[string]string)) {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, vars := range f.vars {
			fn(vars)
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				// Someone edits the value in the dashboard. The refresh must
				// notice and plan to put the configured value back.
				PreConfig: func() { mutate(func(v map[string]string) { v["API_KEY"] = "changed-elsewhere" }) },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("laravel_cloud_environment_variables.vars", plancheck.ResourceActionUpdate),
					},
				},
			},
			{
				// Someone deletes it entirely. Same story.
				PreConfig: func() { mutate(func(v map[string]string) { delete(v, "API_KEY") }) },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("laravel_cloud_environment_variables.vars", plancheck.ResourceActionUpdate),
					},
				},
			},
		},
	})
}

// TestEnvironmentVariablesReferencesPlan covers values that reference other
// variables as ${NAME}. Laravel Cloud stores a reference as written, reports
// the value with it resolved, and resolves it only to a variable above it.
// Read used to record the resolved value, so every plan showed a change, and
// keys were sent in map order, so a reference to a key in the same map
// resolved only by chance.
func TestEnvironmentVariablesReferencesPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	addr := "laravel_cloud_environment_variables.vars"
	config := func(serviceName, extra string) string {
		return environmentVariablesConfig(baseURL, fmt.Sprintf(`
    OTEL_RESOURCE_ATTRIBUTES = "service=$${OTEL_SERVICE_NAME},environment=$${APP_ENV}"
    OTEL_SERVICE_NAME        = %q
    APP_ENV                  = "production"
    A_CALLBACK_URL           = "$${B_BASE_URL}/callback"
    B_BASE_URL               = "https://$${C_HOST}"
    C_HOST                   = "api.example.com"
    D_MIXED                  = "$${NOT_DEFINED}-$${C_HOST}"
    E_LOOP                   = "$${F_LOOP}"
    F_LOOP                   = "$${E_LOOP}"
%s`, serviceName, extra))
	}

	// expectResolved checks the values as the API reports them, references
	// resolved.
	expectResolved := func(want map[string]string) func(*terraform.State) error {
		return func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			for envID := range f.vars {
				got := map[string]string{}
				for _, v := range f.resolvedVariables(envID) {
					got[v.Key] = v.Value
				}
				for k, w := range want {
					if got[k] != w {
						return fmt.Errorf("environment %s resolves %s to %q, want %q", envID, k, got[k], w)
					}
				}
			}
			return nil
		}
	}
	mutate := func(key, value string) func() {
		return func() {
			f.mu.Lock()
			defer f.mu.Unlock()
			for _, vars := range f.vars {
				vars[key] = value
			}
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				// The step fails if the plan after the apply is not empty.
				Config: config("checkout", ""),
				Check: resource.ComposeTestCheckFunc(
					expectResolved(map[string]string{
						"OTEL_RESOURCE_ATTRIBUTES": "service=checkout,environment=production",
						"A_CALLBACK_URL":           "https://api.example.com/callback",
						"D_MIXED":                  "${NOT_DEFINED}-api.example.com",
					}),
					func(*terraform.State) error {
						f.mu.Lock()
						defer f.mu.Unlock()
						want := []string{"APP_ENV", "C_HOST", "B_BASE_URL", "A_CALLBACK_URL", "D_MIXED",
							"F_LOOP", "E_LOOP", "OTEL_SERVICE_NAME", "OTEL_RESOURCE_ATTRIBUTES"}
						if got := f.varRequests[0]; !slices.Equal(got, want) {
							return fmt.Errorf("keys sent in order %v, want %v", got, want)
						}
						return nil
					},
				),
			},
			{
				Config: config("checkout", ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				// The value as written is changed outside Terraform. It resolves
				// to something else, so the plan puts it back.
				PreConfig: mutate("OTEL_RESOURCE_ATTRIBUTES", "service=${OTEL_SERVICE_NAME},environment=staging"),
				Config:    config("checkout", ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: expectResolved(map[string]string{"OTEL_RESOURCE_ATTRIBUTES": "service=checkout,environment=production"}),
			},
			{
				// A referenced value changes: the referencing key follows it.
				Config: config("renamed", ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: expectResolved(map[string]string{"OTEL_RESOURCE_ATTRIBUTES": "service=renamed,environment=production"}),
			},
			{
				// The key a stored reference names is added later, so it lands
				// below the reference, which stays unresolved, as documented,
				// while the reference to C_HOST above it resolves. The plan after
				// the apply is still empty: resolving against every variable,
				// not only those above, showed a change on every plan here.
				Config: config("renamed", `    NOT_DEFINED = "defined now"`),
				Check:  expectResolved(map[string]string{"D_MIXED": "${NOT_DEFINED}-api.example.com"}),
			},
		},
	})
}

// TestEnvironmentVariablesReferenceSecretPlan keeps another variable's value
// out of state. ALIAS references SECRET_TOKEN, which is set outside
// Terraform, so Laravel Cloud reports ALIAS with the secret in it. While the
// value as written resolves to that, state keeps the value as written; when
// it changes outside Terraform, state records a placeholder, not the reported
// value. A value without references still records what Laravel Cloud reports.
func TestEnvironmentVariablesReferenceSecretPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	addr := "laravel_cloud_environment_variables.vars"
	const secret = "s3cr3t-token"
	config := environmentVariablesConfig(baseURL, `
    ALIAS = "$${SECRET_TOKEN}-alias"
    PLAIN = "plain"
`)
	stateHas := func(want map[string]string) func(*terraform.State) error {
		return func(s *terraform.State) error {
			attrs := s.RootModule().Resources[addr].Primary.Attributes
			for k, v := range attrs {
				if strings.Contains(v, secret) {
					return fmt.Errorf("state holds the secret in %s", k)
				}
			}
			for key, w := range want {
				if got := attrs["variables."+key]; got != w {
					return fmt.Errorf("state has %s = %q, want %q", key, got, w)
				}
			}
			return nil
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				// The secret is set outside Terraform, above ALIAS.
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					for envID, vars := range f.vars {
						vars["SECRET_TOKEN"] = secret
						f.varOrder[envID] = append([]string{"SECRET_TOKEN"}, f.varOrder[envID]...)
					}
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: stateHas(map[string]string{"ALIAS": "${SECRET_TOKEN}-alias"}),
			},
			{
				// Both values change outside Terraform.
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					for _, vars := range f.vars {
						vars["ALIAS"] = "${SECRET_TOKEN}-edited"
						vars["PLAIN"] = "edited"
					}
				},
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check:              stateHas(map[string]string{"ALIAS": unrecordedReferencesPlaceholder, "PLAIN": "edited"}),
			},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeTestCheckFunc(
					stateHas(map[string]string{"ALIAS": "${SECRET_TOKEN}-alias", "PLAIN": "plain"}),
					func(*terraform.State) error {
						f.mu.Lock()
						defer f.mu.Unlock()
						for envID, vars := range f.vars {
							if vars["ALIAS"] != "${SECRET_TOKEN}-alias" {
								return fmt.Errorf("environment %s stores ALIAS = %q", envID, vars["ALIAS"])
							}
						}
						return nil
					},
				),
			},
		},
	})
}

// TestEnvironmentVariablesIgnoresUnmanagedPlan is the safety property that
// makes reading variables back survivable.
//
// The environment also holds variables this resource never set. Adopting them
// on refresh would put them in state, the next plan would see them missing from
// the configuration, and Update -- which now deletes removed keys by name --
// would delete them. Reading has to stay strictly narrower than owning, or
// adding drift detection would quietly turn into deleting other people's
// variables on the next apply.
func TestEnvironmentVariablesIgnoresUnmanagedPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	config := environmentVariablesConfig(baseURL, `
    API_KEY = "secret"
`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				// A variable arrives from outside Terraform.
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					for _, vars := range f.vars {
						vars["SET_IN_DASHBOARD"] = "keep me"
					}
				},
				Config: config,
				// It is not ours, so it must not produce a diff...
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				// ...and must still be on the environment afterwards.
				Check: func(*terraform.State) error {
					f.mu.Lock()
					defer f.mu.Unlock()
					for envID, vars := range f.vars {
						if _, ok := vars["SET_IN_DASHBOARD"]; !ok {
							return fmt.Errorf("environment %s lost the unmanaged variable: %v", envID, vars)
						}
					}
					return nil
				},
			},
		},
	})
}

// TestEnvironmentVariablesHiddenPlan covers a token that can edit variables
// but not view them. The API then leaves environment_variables out of
// the environment response. Read took that as an empty list, so every
// variable looked deleted and every apply rewrote them all. Read now keeps
// state, so the second plan is empty.
//
// It also covers what that token makes likely: deleting keys that are already
// gone, which the API refuses atomically with a 422, and an empty map, which
// the API refuses to store.
func TestEnvironmentVariablesHiddenPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	f.hideVariables = true

	expectVars := func(want map[string]string) func(*terraform.State) error {
		return func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			for envID, vars := range f.vars {
				if fmt.Sprint(vars) != fmt.Sprint(want) {
					return fmt.Errorf("environment %s has %v, want %v", envID, vars, want)
				}
			}
			return nil
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				// The framework fails the step if the plan after apply is not
				// empty, which is the endless diff this guards against.
				Config: environmentVariablesConfig(baseURL, `
    API_KEY   = "secret"
    LOG_LEVEL = "debug"
`),
				Check: expectVars(map[string]string{"API_KEY": "secret", "LOG_LEVEL": "debug"}),
			},
			{
				// LOG_LEVEL is removed outside Terraform, which this token
				// cannot see, and then from config. The delete must skip it.
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					for _, vars := range f.vars {
						delete(vars, "LOG_LEVEL")
					}
				},
				Config: environmentVariablesConfig(baseURL, `
    API_KEY = "secret"
`),
				Check: expectVars(map[string]string{"API_KEY": "secret"}),
			},
			{
				// An empty map deletes the last key and stores nothing.
				Config: environmentVariablesConfig(baseURL, ""),
				Check:  expectVars(map[string]string{}),
			},
		},
	})
}
