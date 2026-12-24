package provider

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

const errorMonitoringAddr = "laravel_cloud_environment_error_monitoring.env"

func errorMonitoringConfig(baseURL, settings string) string {
	return providerCfg(baseURL) + appEnvStack + fmt.Sprintf(`
resource "laravel_cloud_environment_error_monitoring" "env" {
  environment_id = laravel_cloud_environment.env.id
  %s
}
`, settings)
}

// changeErrorMonitoring changes the error monitoring of every environment
// outside Terraform.
func changeErrorMonitoring(f *fakeCloud, change func(*client.EnvironmentErrorMonitoring)) func() {
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, env := range f.envs {
			change(env.Attributes.ErrorMonitoring)
		}
	}
}

// errorMonitoringWrites checks the writes since the last such check.
func errorMonitoringWrites(f *fakeCloud, want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		got := f.errorMonitoringWrites
		f.errorMonitoringWrites = nil
		if !slices.Equal(got, want) {
			return fmt.Errorf("error monitoring writes = %q, want %q", got, want)
		}
		return nil
	}
}

func errorMonitoringUpdate(checks ...plancheck.PlanCheck) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: append([]plancheck.PlanCheck{
		plancheck.ExpectResourceAction(errorMonitoringAddr, plancheck.ResourceActionUpdate),
	}, checks...)}
}

func names(want ...string) knownvalue.Check {
	checks := make([]knownvalue.Check, len(want))
	for i, w := range want {
		checks[i] = knownvalue.StringExact(w)
	}
	return knownvalue.SetExact(checks)
}

func plannedSetting(attribute string, want knownvalue.Check) plancheck.PlanCheck {
	return plancheck.ExpectKnownValue(errorMonitoringAddr, tfjsonpath.New(attribute), want)
}

// TestEnvironmentErrorMonitoringPlan changes what error reports redact,
// keeping the settings that the configuration leaves out, imports it, reverts
// changes made outside Terraform, and turns it off on destroy.
func TestEnvironmentErrorMonitoringPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: providerCfg(baseURL) + appEnvStack},
			{
				// Someone redacted a command option in the dashboard.
				PreConfig: changeErrorMonitoring(f, func(e *client.EnvironmentErrorMonitoring) {
					e.RedactCommandInputFields = append(e.RedactCommandInputFields, "license")
				}),
				Config: errorMonitoringConfig(baseURL, `redact_headers = ["X-Api-Key"]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					errorMonitoringWrites(f, `POST {"redact_headers":["X-Api-Key"]}`),
					resource.TestCheckResourceAttrPair(errorMonitoringAddr, "id", "laravel_cloud_environment.env", "id"),
					resource.TestCheckResourceAttr(errorMonitoringAddr, "enabled", "true"),
					resource.TestCheckResourceAttr(errorMonitoringAddr, "capture_request_payload", "false"),
					resource.TestCheckResourceAttr(errorMonitoringAddr, "redact_headers.#", "1"),
					resource.TestCheckResourceAttr(errorMonitoringAddr, "redact_request_payload_fields.#", "0"),
					resource.TestCheckResourceAttr(errorMonitoringAddr, "redact_command_input_fields.#", "1"),
					resource.TestCheckTypeSetElemAttr(errorMonitoringAddr, "redact_command_input_fields.*", "license"),
				),
			},
			{
				Config: errorMonitoringConfig(baseURL, `capture_request_payload = true
  redact_request_payload_fields = ["tax_id"]
  redact_headers = []`),
				ConfigPlanChecks: errorMonitoringUpdate(plannedSetting("redact_command_input_fields", names("license"))),
				Check: errorMonitoringWrites(f,
					`POST {"capture_request_payload":true,"redact_request_payload_fields":["tax_id"],"redact_headers":[]}`),
			},
			{
				ResourceName:      errorMonitoringAddr,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				// Left out, the settings stay.
				Config:           errorMonitoringConfig(baseURL, ""),
				ConfigPlanChecks: planNothing(),
			},
			{
				// One redaction removed and another added outside Terraform.
				PreConfig: changeErrorMonitoring(f, func(e *client.EnvironmentErrorMonitoring) {
					e.RedactRequestPayloadFields = append(slices.Clone(fakeRedactedFields), "iban")
				}),
				Config:           errorMonitoringConfig(baseURL, `redact_request_payload_fields = ["tax_id"]`),
				ConfigPlanChecks: errorMonitoringUpdate(plannedSetting("redact_request_payload_fields", names("tax_id"))),
				Check:            errorMonitoringWrites(f, `POST {"redact_request_payload_fields":["tax_id"]}`),
			},
			{
				PreConfig:        changeErrorMonitoring(f, func(e *client.EnvironmentErrorMonitoring) { e.Enabled = false }),
				Config:           errorMonitoringConfig(baseURL, `redact_request_payload_fields = ["tax_id"]`),
				ConfigPlanChecks: errorMonitoringUpdate(plannedSetting("enabled", knownvalue.Bool(true))),
				Check:            errorMonitoringWrites(f, `POST {"redact_request_payload_fields":["tax_id"]}`),
			},
			{
				Config: providerCfg(baseURL) + appEnvStack,
				Check:  errorMonitoringWrites(f, "DELETE"),
			},
		},
	})
}

// TestEnvironmentErrorMonitoringOffPlan turns error monitoring off. The
// settings then wait until it is turned on again, and the ones that the
// configuration leaves out are read again.
func TestEnvironmentErrorMonitoringOffPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: errorMonitoringConfig(baseURL, `enabled = false
  redact_headers = ["X-Api-Key"]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					errorMonitoringWrites(f, "DELETE"),
					resource.TestCheckResourceAttr(errorMonitoringAddr, "enabled", "false"),
					resource.TestCheckResourceAttr(errorMonitoringAddr, "capture_request_payload", "false"),
					resource.TestCheckResourceAttr(errorMonitoringAddr, "redact_headers.#", "1"),
					resource.TestCheckResourceAttr(errorMonitoringAddr, "redact_command_input_fields.#", "0"),
				),
			},
			{
				Config: errorMonitoringConfig(baseURL, `enabled = false
  redact_headers = ["X-Signature"]`),
				ConfigPlanChecks: errorMonitoringUpdate(plannedSetting("redact_command_input_fields", names())),
				Check:            errorMonitoringWrites(f, "DELETE"),
			},
			{
				PreConfig: changeErrorMonitoring(f, func(e *client.EnvironmentErrorMonitoring) {
					e.RedactCommandInputFields = append(e.RedactCommandInputFields, "license")
				}),
				Config: errorMonitoringConfig(baseURL, `redact_headers = ["X-Signature"]`),
				ConfigPlanChecks: errorMonitoringUpdate(
					plancheck.ExpectUnknownValue(errorMonitoringAddr, tfjsonpath.New("redact_command_input_fields"))),
				Check: resource.ComposeAggregateTestCheckFunc(
					errorMonitoringWrites(f, `POST {"redact_headers":["X-Signature"]}`),
					resource.TestCheckTypeSetElemAttr(errorMonitoringAddr, "redact_command_input_fields.*", "license"),
				),
			},
			{
				Config: errorMonitoringConfig(baseURL, `enabled = false
  redact_headers = ["X-Signature"]`),
				ConfigPlanChecks: errorMonitoringUpdate(plannedSetting("redact_command_input_fields", names("license"))),
				Check:            errorMonitoringWrites(f, "DELETE"),
			},
			{
				ResourceName:      errorMonitoringAddr,
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// TestEnvironmentErrorMonitoringDefaultRedactionsPlan plans nothing for the
// entries that Laravel Cloud always redacts: configured in another case, or
// added to its defaults after this version of the provider.
func TestEnvironmentErrorMonitoringDefaultRedactionsPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: errorMonitoringConfig(baseURL, `redact_headers = ["authorization", "x-api-key"]`),
				Check:  resource.TestCheckResourceAttr(errorMonitoringAddr, "redact_headers.#", "2"),
			},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.alwaysRedactedHeaders = append(slices.Clone(fakeRedactedHeaders), "X-New-Default")
				},
				Config: errorMonitoringConfig(baseURL, `redact_headers = ["X-Signature"]`),
				Check:  resource.TestCheckResourceAttr(errorMonitoringAddr, "redact_headers.#", "1"),
			},
			{
				// Another setting is changed: the default is still known.
				Config: errorMonitoringConfig(baseURL, `redact_headers = ["X-Signature"]
  capture_request_payload = true`),
				ConfigPlanChecks: errorMonitoringUpdate(plannedSetting("redact_headers", names("X-Signature"))),
			},
			{
				Config: errorMonitoringConfig(baseURL, `capture_request_payload = false`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(errorMonitoringAddr, "redact_headers.#", "1"),
					resource.TestCheckTypeSetElemAttr(errorMonitoringAddr, "redact_headers.*", "X-Signature"),
				),
			},
		},
	})
}

// TestEnvironmentErrorMonitoringIgnoreChangesPlan sends the recorded value of
// a setting that is listed in ignore_changes, not the configured one.
func TestEnvironmentErrorMonitoringIgnoreChangesPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: errorMonitoringConfig(baseURL, `capture_request_payload = false
  redact_request_payload_fields = ["tax_id"]`),
				Check: errorMonitoringWrites(f, `POST {"capture_request_payload":false,"redact_request_payload_fields":["tax_id"]}`),
			},
			{
				Config: errorMonitoringConfig(baseURL, `capture_request_payload = true
  redact_request_payload_fields = []
  redact_headers = ["X-Api-Key"]

  lifecycle {
    ignore_changes = [capture_request_payload, redact_request_payload_fields]
  }`),
				ConfigPlanChecks: errorMonitoringUpdate(
					plannedSetting("capture_request_payload", knownvalue.Bool(false)),
					plannedSetting("redact_request_payload_fields", names("tax_id"))),
				Check: errorMonitoringWrites(f,
					`POST {"capture_request_payload":false,"redact_request_payload_fields":["tax_id"],"redact_headers":["X-Api-Key"]}`),
			},
		},
	})
}

// TestEnvironmentErrorMonitoringDroppedRedactionPlan fails the apply when
// Laravel Cloud does not report a redaction that it was sent. Error monitoring
// is on by then, so the resource must be recorded, with the settings that the
// environment has: removing it after a failed create turns it off.
func TestEnvironmentErrorMonitoringDroppedRedactionPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	f.dropRedaction = "tax_id"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      errorMonitoringConfig(baseURL, `redact_request_payload_fields = ["iban", "tax_id"]`),
				ExpectError: regexp.MustCompile(`(?s)Redaction not applied.*"tax_id"`),
			},
			{
				PreConfig: func() { _ = errorMonitoringWrites(f)(nil) },
				Config:    providerCfg(baseURL) + appEnvStack,
				Check:     errorMonitoringWrites(f, "DELETE"),
			},
			{Config: errorMonitoringConfig(baseURL, `redact_request_payload_fields = ["iban"]`)},
			{
				Config:      errorMonitoringConfig(baseURL, `redact_request_payload_fields = ["bic", "tax_id"]`),
				ExpectError: regexp.MustCompile(`(?s)Redaction not applied.*"tax_id"`),
			},
			{
				Config:           errorMonitoringConfig(baseURL, `redact_request_payload_fields = ["bic"]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
	})
}

// TestEnvironmentErrorMonitoringReplacedPlan: a replacement on the same
// environment leaves error monitoring on, whichever instance goes first.
func TestEnvironmentErrorMonitoringReplacedPlan(t *testing.T) {
	for _, tc := range []struct {
		name                string
		createBeforeDestroy bool
		action              plancheck.ResourceActionType
		writes              []string
	}{
		{"create first", true, plancheck.ResourceActionCreateBeforeDestroy, []string{"POST {}"}},
		{"destroy first", false, plancheck.ResourceActionDestroyBeforeCreate, []string{"DELETE", "POST {}"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			config := func(trigger string) string {
				return errorMonitoringConfig(baseURL, fmt.Sprintf(`
  lifecycle {
    create_before_destroy = %t
    replace_triggered_by  = [laravel_cloud_application.other.name]
  }`, tc.createBeforeDestroy)) + fmt.Sprintf(`
resource "laravel_cloud_application" "other" {
  name       = %q
  repository = "acme/other"
  region     = "us-east-2"
}
`, trigger)
			}
			resource.Test(t, resource.TestCase{
				TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_2_0)},
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: config("before"), Check: errorMonitoringWrites(f, "POST {}")},
					{
						Config: config("after"),
						ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(errorMonitoringAddr, tc.action),
						}},
						Check: errorMonitoringWrites(f, tc.writes...),
					},
				},
			})
		})
	}
}

// TestEnvironmentErrorMonitoringUnavailablePlan: an environment can stop
// having error monitoring, as while it serves a static site. The resource then
// stays in state and plans nothing, but it cannot be changed or imported.
func TestEnvironmentErrorMonitoringUnavailablePlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	const settings = `redact_headers = ["X-Api-Key"]`
	unavailable := map[string]*client.EnvironmentErrorMonitoring{}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: errorMonitoringConfig(baseURL, settings)},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					for id, env := range f.envs {
						unavailable[id], env.Attributes.ErrorMonitoring = env.Attributes.ErrorMonitoring, nil
					}
				},
				Config:           errorMonitoringConfig(baseURL, settings),
				ConfigPlanChecks: planNothing(),
			},
			{
				Config:      errorMonitoringConfig(baseURL, "enabled = false"),
				ExpectError: regexp.MustCompile(`not\s+available\s+for\s+Express`),
			},
			{
				Config:       errorMonitoringConfig(baseURL, settings),
				ResourceName: errorMonitoringAddr,
				ImportState:  true,
				ImportStateIdFunc: func(s *terraform.State) (string, error) {
					return s.RootModule().Resources["laravel_cloud_environment.env"].Primary.ID, nil
				},
				ExpectError: regexp.MustCompile(`Error monitoring not available`),
			},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					for id, settings := range unavailable {
						f.envs[id].Attributes.ErrorMonitoring = settings
					}
				},
				Config:           errorMonitoringConfig(baseURL, settings),
				ConfigPlanChecks: planNothing(),
			},
		},
	})
}

// TestEnvironmentErrorMonitoringUnavailableWarningsPlan: Read and Delete say
// so when the environment no longer has error monitoring, and Delete only when
// it leaves it on.
func TestEnvironmentErrorMonitoringUnavailableWarningsPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	f.mu.Lock()
	env := f.newEnvironment("app-1", "staging", "main")
	env.Attributes.ErrorMonitoring = nil
	f.mu.Unlock()

	ctx := t.Context()
	r := &EnvironmentErrorMonitoringResource{client: client.NewClient("test-token", client.WithBaseURL(baseURL))}
	var schema fwresource.SchemaResponse
	r.Schema(ctx, fwresource.SchemaRequest{}, &schema)

	for enabled, deleteWarnings := range map[bool]int{true: 1, false: 0} {
		state := tfsdk.State{Schema: schema.Schema, Raw: tftypes.NewValue(schema.Schema.Type().TerraformType(ctx), nil)}
		none := types.SetValueMust(types.StringType, nil)
		if d := state.Set(ctx, &EnvironmentErrorMonitoringResourceModel{
			ID: types.StringValue(env.ID), EnvironmentID: types.StringValue(env.ID), Enabled: types.BoolValue(enabled),
			CaptureRequestPayload: types.BoolValue(false), RedactRequestPayloadFields: none, RedactHeaders: none, RedactCommandInputFields: none,
		}); d.HasError() {
			t.Fatal(d)
		}

		read := fwresource.ReadResponse{State: state}
		r.Read(ctx, fwresource.ReadRequest{State: state}, &read)
		if read.Diagnostics.HasError() || read.Diagnostics.WarningsCount() != 1 || !read.State.Raw.Equal(state.Raw) {
			t.Errorf("enabled = %t: Read left %s with %v, want the same state and one warning", enabled, read.State.Raw, read.Diagnostics)
		}
		deleted := fwresource.DeleteResponse{State: state}
		r.Delete(ctx, fwresource.DeleteRequest{State: state}, &deleted)
		if deleted.Diagnostics.HasError() || deleted.Diagnostics.WarningsCount() != deleteWarnings {
			t.Errorf("enabled = %t: Delete reported %v, want %d warnings", enabled, deleted.Diagnostics, deleteWarnings)
		}
	}
}

// TestEnvironmentErrorMonitoringGonePlan destroys error monitoring that became
// unavailable, or whose environment was deleted, after the last refresh.
func TestEnvironmentErrorMonitoringGonePlan(t *testing.T) {
	for name, change := range map[string]func(*fakeCloud, string){
		"unavailable":         func(f *fakeCloud, id string) { f.envs[id].Attributes.ErrorMonitoring = nil },
		"environment deleted": func(f *fakeCloud, id string) { delete(f.envs, id) },
	} {
		t.Run(name, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			var id string
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
				Steps: []resource.TestStep{
					{
						Config: errorMonitoringConfig(baseURL, ""),
						Check: resource.TestCheckResourceAttrWith(errorMonitoringAddr, "id", func(v string) error {
							id = v
							return nil
						}),
					},
					{
						PreConfig: func() {
							f.mu.Lock()
							defer f.mu.Unlock()
							change(f, id)
						},
						Config:  errorMonitoringConfig(baseURL, ""),
						Destroy: true,
					},
				},
			})
		})
	}
}

func TestEnvironmentErrorMonitoringValidationPlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	const untrimmed = `cannot\s+be\s+empty,\s+or\s+start\s+or\s+end\s+with\s+whitespace`
	var steps []resource.TestStep
	for _, tc := range []struct{ list, want string }{
		{`["X-Api-Key "]`, untrimmed},
		{`["\tX-Api-Key"]`, untrimmed},
		{`[""]`, untrimmed},
		{`["X-Api-Key", null]`, `Null\s+Set\s+Value`},
		{`["` + strings.Repeat("a", 256) + `"]`, `must\s+be\s+at\s+most\s+255`},
	} {
		steps = append(steps, resource.TestStep{
			Config:      errorMonitoringConfig(baseURL, "redact_headers = "+tc.list),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(tc.want),
		})
	}
	resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: testAccProtoV6ProviderFactories, Steps: steps})
}
