package provider

import (
	"fmt"
	"reflect"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

// TestInstanceQueueWorkerPlan: a managed queue's worker options are sent with
// the queue, changed and reset on its worker, and refreshed while
// configured, but options set elsewhere are left alone once the attribute is
// removed.
func TestInstanceQueueWorkerPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	const queue = "laravel_cloud_instance.queue"
	config := func(worker string) string {
		return providerCfg(baseURL) + appEnvStack + fmt.Sprintf(`
resource "laravel_cloud_instance" "queue" {
  environment_id = laravel_cloud_environment.env.id
  name           = "jobs"
  type           = "managed_queue"
  size           = "mq.flex.256mb"
  scaling_type   = "custom"
  max_replicas   = 2
%s
}
`, worker)
	}
	const initial = `
  worker = {
    tries   = 3
    backoff = 3
    timeout = 900
  }`
	const changed = `
  worker = {
    tries   = 3
    backoff = 3
    timeout = 600
    force   = true
  }`
	const triesOnly = `
  worker = {
    tries = 3
  }`

	workerID := func(s *terraform.State) string {
		return "bgp-" + s.RootModule().Resources[queue].Primary.ID
	}
	// workerConfig checks the config the fake API stores for the queue's
	// worker.
	workerConfig := func(want map[string]any) resource.TestCheckFunc {
		return func(s *terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			got := f.objects["background_process"][workerID(s)]["config"]
			if !reflect.DeepEqual(got, want) {
				return fmt.Errorf("worker config = %v, want %v", got, want)
			}
			return nil
		}
	}
	// setWorkerOption changes the worker's config outside Terraform.
	var lastState *terraform.State
	captureState := func(s *terraform.State) error { lastState = s; return nil }
	setWorkerOption := func(key string, value any) func() {
		return func() {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.objects["background_process"][workerID(lastState)]["config"].(map[string]any)[key] = value
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config(initial),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(queue, tfjsonpath.New("worker"), knownvalue.ObjectExact(map[string]knownvalue.Check{
						"tries":   knownvalue.Int64Exact(3),
						"backoff": knownvalue.Int64Exact(3),
						"timeout": knownvalue.Int64Exact(900),
						"force":   knownvalue.Null(),
					})),
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					captureState,
					workerConfig(map[string]any{
						"connection": "cloud", "queue": "jobs", "sleep": float64(0),
						"tries": float64(3), "backoff": float64(3), "timeout": float64(900),
					}),
				),
			},
			{
				Config:           config(initial),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			{
				Config: config(changed),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(queue, plancheck.ResourceActionUpdate),
				}},
				Check: workerConfig(map[string]any{
					"connection": "cloud", "queue": "jobs", "sleep": float64(0),
					"tries": float64(3), "backoff": float64(3), "timeout": float64(600), "force": true,
				}),
			},
			{
				// A configured option changed elsewhere is drift, and the apply
				// sets it back.
				PreConfig: setWorkerOption("tries", float64(5)),
				Config:    config(changed),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(queue, plancheck.ResourceActionUpdate),
				}},
				Check: workerConfig(map[string]any{
					"connection": "cloud", "queue": "jobs", "sleep": float64(0),
					"tries": float64(3), "backoff": float64(3), "timeout": float64(600), "force": true,
				}),
			},
			{
				// Options left out of the attribute are reset.
				Config: config(triesOnly),
				Check: workerConfig(map[string]any{
					"connection": "cloud", "queue": "jobs", "sleep": float64(0), "tries": float64(3),
				}),
			},
			{
				// An option set from the dashboard comes back as a string. One
				// the attribute leaves out is drift, and the apply resets it.
				PreConfig: setWorkerOption("timeout", "120"),
				Config:    config(triesOnly),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(queue, plancheck.ResourceActionUpdate),
				}},
				Check: workerConfig(map[string]any{
					"connection": "cloud", "queue": "jobs", "sleep": float64(0), "tries": float64(3),
				}),
			},
			{
				// Removing the attribute resets every option.
				Config: config(""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(queue, plancheck.ResourceActionUpdate),
				}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(queue, tfjsonpath.New("worker"), knownvalue.Null()),
				},
				Check: workerConfig(map[string]any{"connection": "cloud", "queue": "jobs", "sleep": float64(0)}),
			},
			{
				// Unset, the attribute does not adopt options set elsewhere.
				PreConfig:        setWorkerOption("tries", float64(7)),
				Config:           config(""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
	})
}

// TestInstanceQueueWorkerUnknownPlan sets worker on a service instance from a
// value known only at apply: it is refused if it resolves to options, and
// applies if it resolves to null.
func TestInstanceQueueWorkerUnknownPlan(t *testing.T) {
	config := func(baseURL, condition string) string {
		return providerCfg(baseURL) + appEnvStack + fmt.Sprintf(`
resource "laravel_cloud_instance" "service" {
  environment_id = laravel_cloud_environment.env.id
  name           = "web"
  size           = "flex-512mb"
  scaling_type   = "none"

  # The environment's slug is known only once it is created.
  worker = %s ? { tries = 3 } : null
}
`, condition)
	}
	t.Run("resolves to null", func(t *testing.T) {
		_, baseURL := newFakeCloud(t)
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{{
				Config: config(baseURL, `laravel_cloud_environment.env.slug == ""`),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("laravel_cloud_instance.service", tfjsonpath.New("worker"), knownvalue.Null()),
				},
			}},
		})
	})
	t.Run("resolves to options", func(t *testing.T) {
		_, baseURL := newFakeCloud(t)
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{{
				Config:      config(baseURL, `laravel_cloud_environment.env.slug != ""`),
				ExpectError: regexp.MustCompile(`worker is only for managed queues`),
			}},
		})
	})
}

// TestInstanceQueueWorkerValidationPlan: only a managed queue has a worker
// this attribute can configure.
func TestInstanceQueueWorkerValidationPlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerCfg(baseURL) + appEnvStack + `
resource "laravel_cloud_instance" "service" {
  environment_id = laravel_cloud_environment.env.id
  name           = "web"
  size           = "flex-512mb"
  scaling_type   = "none"

  worker = {
    tries = 3
  }
}
`,
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`worker is only for managed queues`),
		}},
	})
}
