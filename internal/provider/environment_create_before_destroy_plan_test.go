package provider

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/laravel/terraform-provider-laravel/internal/client"
)

// TestEnvironmentCreateBeforeDestroyPlan: with create_before_destroy, a
// replacement's create runs first, and it takes over the environment it
// replaces, since an existing environment with the same name is taken over.
// Destroying the replaced instance afterwards must not delete that
// environment: it is only dropped from state, and the replacement keeps
// managing it.
func TestEnvironmentCreateBeforeDestroyPlan(t *testing.T) {
	const env = "laravel_cloud_environment.staging"
	f, baseURL := newFakeCloud(t)
	config := rollbackConfig(baseURL, "  lifecycle {\n    create_before_destroy = true\n  }\n")
	var stagingID string
	stagingStill := func(s *terraform.State) error {
		if got := s.RootModule().Resources[env].Primary.ID; got != stagingID {
			return fmt.Errorf("state holds environment %q, want %q", got, stagingID)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if _, ok := f.envs[stagingID]; !ok {
			return fmt.Errorf("environment %q was deleted", stagingID)
		}
		return nil
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: func(s *terraform.State) error {
					stagingID = s.RootModule().Resources[env].Primary.ID
					return nil
				},
			},
			{
				// The replacement takes over the same environment.
				Config: config,
				Taint:  []string{env},
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(env, plancheck.ResourceActionCreateBeforeDestroy),
				}},
				Check: stagingStill,
			},
			{
				Config:           config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            stagingStill,
			},
		},
	})
}

// TestEnvironmentCreateBeforeDestroyAfterRollbackPlan: a rollback whose delete
// fails leaves the new environment in state, tainted. With
// create_before_destroy, the next apply's replacement takes that environment
// over, and destroying the tainted instance must not delete it. The
// replacement applies the configuration this time, and the environment is
// deployed once.
func TestEnvironmentCreateBeforeDestroyAfterRollbackPlan(t *testing.T) {
	const env = "laravel_cloud_environment.staging"
	f, baseURL := newFakeCloud(t)
	config := rollbackConfig(baseURL, "  color = \"red\"\n\n  lifecycle {\n    create_before_destroy = true\n  }\n")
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
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(env, plancheck.ResourceActionCreateBeforeDestroy),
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
