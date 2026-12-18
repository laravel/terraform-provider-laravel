package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/laravel/terraform-provider-laravel/internal/client"
)

const createBeforeDestroy = "\n  lifecycle {\n    create_before_destroy = true\n  }\n"

// alreadyExists is the error for an existing environment Terraform does not
// take over.
var alreadyExists = regexp.MustCompile(`Environment already exists`)

// environmentExists checks that the fake still has the environment with the
// given ID, which *id holds once an earlier step has recorded it.
func environmentExists(f *fakeCloud, id *string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.envs[*id]; !ok {
		return fmt.Errorf("environment %q was deleted", *id)
	}
	return nil
}

// recordID stores the ID the state holds for addr in *id.
func recordID(addr string, id *string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		*id = s.RootModule().Resources[addr].Primary.ID
		return nil
	}
}

// TestEnvironmentCreateBeforeDestroyRefusedPlan: with create_before_destroy,
// a replacement's create runs first, while the environment it replaces still
// exists under the same name. Terraform takes over only the application's
// default environment, so the create fails, and the environment stays as it
// is. Taking it over instead would let both instances share it, and
// destroying the replaced one would delete it. Without create_before_destroy,
// the replacement works.
func TestEnvironmentCreateBeforeDestroyRefusedPlan(t *testing.T) {
	const env = "laravel_cloud_environment.staging"
	f, baseURL := newFakeCloud(t)
	withCBD := rollbackConfig(baseURL, createBeforeDestroy)
	var id string

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: withCBD, Check: recordID(env, &id)},
			{
				Config:      withCBD,
				Taint:       []string{env},
				ExpectError: alreadyExists,
			},
			{
				// The environment is still there, and still to be replaced.
				PreConfig: func() {
					if err := environmentExists(f, &id); err != nil {
						t.Error(err)
					}
				},
				Config:             withCBD,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				// Without create_before_destroy, the replacement deletes the
				// environment first and then creates it again.
				Config: rollbackConfig(baseURL, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(env, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: func(*terraform.State) error { return stagingIs(f, 1, 2, nil) },
			},
		},
	})
}

// TestEnvironmentCreateBeforeDestroyInheritedPlan: create_before_destroy on a
// resource that depends on the environment is passed on to the environment.
// Replacing the environment is refused the same way, apply after apply, and
// the environment is never deleted.
func TestEnvironmentCreateBeforeDestroyInheritedPlan(t *testing.T) {
	const env = "laravel_cloud_environment.staging"
	f, baseURL := newFakeCloud(t)
	config := providerCfg(baseURL) + `
resource "laravel_cloud_application" "app" {
  name                         = "rollback-app"
  repository                   = "laravel/laravel"
  region                       = "us-east-2"
  source_control_provider_type = "github"
}

resource "laravel_cloud_environment" "staging" {
  application_id = laravel_cloud_application.app.id
  name           = "staging"
  branch         = "main"
}

resource "laravel_cloud_instance" "web" {
  environment_id = laravel_cloud_environment.staging.id
  name           = "web"
  size           = "flex.c-1vcpu-256mb"
  scaling_type   = "custom"
  min_replicas   = 1
  max_replicas   = 1
` + createBeforeDestroy + `}
`
	var id string
	stillThere := func() {
		if err := environmentExists(f, &id); err != nil {
			t.Error(err)
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config, Check: recordID(env, &id)},
			{Config: config, Taint: []string{env}, ExpectError: alreadyExists},
			{PreConfig: stillThere, Config: config, ExpectError: alreadyExists},
			{PreConfig: stillThere, Config: config, PlanOnly: true, ExpectNonEmptyPlan: true},
		},
	})
}

// TestEnvironmentCreateBeforeDestroyDefaultPlan: the application's default
// environment is still taken over, so create_before_destroy can replace it.
// Laravel Cloud cannot delete a default environment, and Delete never tries,
// so destroying the replaced instance leaves it to the replacement.
func TestEnvironmentCreateBeforeDestroyDefaultPlan(t *testing.T) {
	const env = "laravel_cloud_environment.production"
	f, baseURL := newFakeCloud(t)
	app, production := takeoverConfig(baseURL, createBeforeDestroy)
	var id string

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: app},
			{Config: production, Check: recordID(env, &id)},
			{
				Config: production,
				Taint:  []string{env},
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(env, plancheck.ResourceActionCreateBeforeDestroy),
				}},
				Check: func(s *terraform.State) error {
					if got := s.RootModule().Resources[env].Primary.ID; got != id {
						return fmt.Errorf("state holds environment %q, want %q", got, id)
					}
					return environmentExists(f, &id)
				},
			},
			{
				Config:           production,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
	})
}

// TestEnvironmentCreateBeforeDestroyAfterRollbackPlan: a rollback whose delete
// fails leaves the new environment in state, tainted. With
// create_before_destroy, the next apply's replacement is refused rather than
// taking that environment over, so it is never deployed while Laravel Cloud
// may still refuse its configuration. Without create_before_destroy, the
// next apply deletes it, creates it again with its configuration, and deploys
// it once.
func TestEnvironmentCreateBeforeDestroyAfterRollbackPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	withCBD := rollbackConfig(baseURL, "  color = \"red\"\n"+createBeforeDestroy)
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
				Config:      withCBD,
				ExpectError: bothErrors("Could not apply the environment's settings", "Environment kept for replacement"),
			},
			{Config: withCBD, ExpectError: alreadyExists},
			{
				PreConfig: func() {
					if err := stagingIs(f, 1, 0, nil); err != nil {
						t.Errorf("after the refused replacement: %v", err)
					}
				},
				Config: rollbackConfig(baseURL, "  color = \"red\"\n"),
				Check:  func(*terraform.State) error { return stagingIs(f, 1, 1, colorIsRed) },
			},
			{
				Config:           rollbackConfig(baseURL, "  color = \"red\"\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
	})
}
