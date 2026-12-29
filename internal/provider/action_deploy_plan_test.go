package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
)

var requireActions = []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_14_0)}

// deployActionConfig deploys once after any change to the environment or its
// variables, as the example in the documentation does.
func deployActionConfig(baseURL, region, branch, node, feature string) string {
	return providerCfg(baseURL) + fmt.Sprintf(`
resource "laravel_cloud_application" "app" {
  name                         = "deploy-app"
  repository                   = "laravel/laravel"
  region                       = %q
  source_control_provider_type = "github"
}

resource "laravel_cloud_environment" "env" {
  application_id = laravel_cloud_application.app.id
  name           = "staging"
  branch         = %q
  node_version   = %q
}

resource "laravel_cloud_environment_variables" "env" {
  environment_id = laravel_cloud_environment.env.id
  variables      = { FEATURE = %q }
}

resource "terraform_data" "deploy" {
  lifecycle {
    replace_triggered_by = [
      laravel_cloud_environment.env,
      laravel_cloud_environment_variables.env,
    ]

    action_trigger {
      events  = [after_create]
      actions = [action.laravel_cloud_deploy.env]
    }
  }
}

action "laravel_cloud_deploy" "env" {
  config {
    environment_id = laravel_cloud_environment.env.id
  }
}
`, region, branch, node, feature)
}

// deployRequestsAre checks how many deployments were requested, and that the
// last one found the environment with these settings.
func deployRequestsAre(f *fakeCloud, want int, branch, node, feature string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		if got := len(f.deployRequests); got != want {
			return fmt.Errorf("%d deployments requested, want %d", got, want)
		}
		last := f.deployRequests[want-1]
		if id := s.RootModule().Resources["laravel_cloud_environment.env"].Primary.ID; last.ID != id {
			return fmt.Errorf("deployed environment %q, want %q", last.ID, id)
		}
		if got := last.BranchName; got != branch {
			return fmt.Errorf("deployed branch %q, want %q", got, branch)
		}
		if got := last.Attributes.NodeVersion; got != node {
			return fmt.Errorf("deployed with Node.js %q, want %q", got, node)
		}
		for _, v := range *last.Attributes.EnvironmentVariables {
			if v.Key == "FEATURE" && v.Value == feature {
				return nil
			}
		}
		return fmt.Errorf("deployed with variables %v, want FEATURE = %q", *last.Attributes.EnvironmentVariables, feature)
	}
}

// TestDeployActionPlan: the action deploys once for all the changes of an
// apply, after them, and not at all when nothing changed.
func TestDeployActionPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		TerraformVersionChecks:   requireActions,
		Steps: []resource.TestStep{
			{Config: deployActionConfig(baseURL, "us-east-2", "main", "20", "off"), Check: deployRequestsAre(f, 1, "main", "20", "off")},
			{
				Config:           deployActionConfig(baseURL, "us-east-2", "main", "20", "off"),
				ConfigPlanChecks: planNothing(),
				Check:            deployRequestsAre(f, 1, "main", "20", "off"),
			},
			{Config: deployActionConfig(baseURL, "us-east-2", "main", "22", "on"), Check: deployRequestsAre(f, 2, "main", "22", "on")},
			{Config: deployActionConfig(baseURL, "us-east-2", "next", "22", "on"), Check: deployRequestsAre(f, 3, "next", "22", "on")},
			{
				// A variable changed outside Terraform is set back.
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					for _, vars := range f.vars {
						if _, ok := vars["FEATURE"]; ok {
							vars["FEATURE"] = "changed outside"
						}
					}
				},
				Config: deployActionConfig(baseURL, "us-east-2", "next", "22", "on"),
				Check:  deployRequestsAre(f, 4, "next", "22", "on"),
			},
			{
				// The application and everything in it is replaced, with the same
				// settings.
				Config: deployActionConfig(baseURL, "eu-west-1", "next", "22", "on"),
				Check:  deployRequestsAre(f, 5, "next", "22", "on"),
			},
		},
	})
}

// TestDeployActionQueuedPlan: a deployment that Laravel Cloud queues is not
// waited for. It would be cancelled if a newer one were requested meanwhile,
// and that must not fail the apply.
func TestDeployActionQueuedPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	f.queueDeployments = 1
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		TerraformVersionChecks:   requireActions,
		Steps: []resource.TestStep{{
			Config: deployActionConfig(baseURL, "us-east-2", "main", "20", "off"),
			Check: resource.ComposeAggregateTestCheckFunc(
				deployRequestsAre(f, 1, "main", "20", "off"),
				func(*terraform.State) error {
					f.mu.Lock()
					defer f.mu.Unlock()
					for id, q := range f.queued {
						if q.pendingReads != queuedDeploymentPendingReads {
							return fmt.Errorf("queued deployment %s was waited for", id)
						}
					}
					return nil
				},
			),
		}},
	})
}

// TestDeployActionRefusedPlan: when Laravel Cloud refuses the deployment the
// apply fails, but the change that triggered it is kept, so the next apply has
// nothing to do and does not deploy.
func TestDeployActionRefusedPlan(t *testing.T) {
	for _, onCreate := range []bool{true, false} {
		t.Run(fmt.Sprintf("onCreate=%t", onCreate), func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			config := deployActionConfig(baseURL, "us-east-2", "main", "20", "on")
			var steps []resource.TestStep
			requests := 1
			if !onCreate {
				steps = append(steps, resource.TestStep{Config: deployActionConfig(baseURL, "us-east-2", "main", "20", "off")})
				requests = 2
			}
			steps = append(steps,
				resource.TestStep{
					PreConfig: func() {
						f.mu.Lock()
						defer f.mu.Unlock()
						f.refuseDeployments = 1
					},
					Config:      config,
					ExpectError: regexp.MustCompile("Error requesting deployment"),
				},
				resource.TestStep{
					Config:           config,
					ConfigPlanChecks: planNothing(),
					Check:            deployRequestsAre(f, requests, "main", "20", "on"),
				},
			)
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				TerraformVersionChecks:   requireActions,
				Steps:                    steps,
			})
		})
	}
}
