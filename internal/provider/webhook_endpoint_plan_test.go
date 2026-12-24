package provider

import (
	"fmt"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const webhookAddr = "laravel_cloud_webhook_endpoint.hook"

func webhookConfig(baseURL, environment, body string) string {
	return providerCfg(baseURL) + appEnvStack + fmt.Sprintf(`
resource "laravel_cloud_environment" "staging" {
  application_id = laravel_cloud_application.app.id
  name           = "staging"
  branch         = "main"
}

resource "laravel_cloud_webhook_endpoint" "hook" {
  environment_id = laravel_cloud_environment.%s.id
  %s
}
`, environment, body)
}

// webhookPatches checks the PATCH bodies sent so far.
func webhookPatches(f *fakeCloud, want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		if !slices.Equal(f.webhooks.patches, want) {
			return fmt.Errorf("PATCH bodies = %v, want %v", f.webhooks.patches, want)
		}
		return nil
	}
}

func webhookAction(action plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(webhookAddr, action)}}
}

// TestWebhookEndpointPlan creates a webhook, changes it in place sending only
// what changed, imports it, and moves it to another environment. The secret
// is the one the create returned until the webhook is replaced.
func TestWebhookEndpointPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	const (
		first = `url    = "https://example.com/hooks"
  events = ["deployment.succeeded"]`
		moved = `url    = "https://example.com/other"
  events = ["deployment.succeeded"]`
		changed = `url     = "https://example.com/other"
  events  = ["deployment.live"]
  enabled = false`
	)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: webhookConfig(baseURL, "env", first),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(webhookAddr, "id", "webhook-1"),
					resource.TestCheckResourceAttrPair(webhookAddr, "environment_id", "laravel_cloud_environment.env", "id"),
					resource.TestCheckResourceAttr(webhookAddr, "url", "https://example.com/hooks"),
					resource.TestCheckResourceAttr(webhookAddr, "events.#", "1"),
					resource.TestCheckResourceAttr(webhookAddr, "enabled", "true"),
					resource.TestCheckResourceAttr(webhookAddr, "secret", "secret-1"),
				),
			},
			{
				Config:           webhookConfig(baseURL, "env", moved),
				ConfigPlanChecks: webhookAction(plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(
					webhookPatches(f, `{"url":"https://example.com/other"}`),
					resource.TestCheckResourceAttr(webhookAddr, "secret", "secret-1"),
				),
			},
			{
				Config:           webhookConfig(baseURL, "env", changed),
				ConfigPlanChecks: webhookAction(plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(
					webhookPatches(f, `{"url":"https://example.com/other"}`, `{"events":["deployment.live"],"enabled":false}`),
					resource.TestCheckTypeSetElemAttr(webhookAddr, "events.*", "deployment.live"),
					resource.TestCheckResourceAttr(webhookAddr, "enabled", "false"),
				),
			},
			{
				ResourceName:            webhookAddr,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"secret"},
			},
			{
				Config:           webhookConfig(baseURL, "staging", changed),
				ConfigPlanChecks: webhookAction(plancheck.ResourceActionReplace),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(webhookAddr, "id", "webhook-2"),
					resource.TestCheckResourceAttrPair(webhookAddr, "environment_id", "laravel_cloud_environment.staging", "id"),
					resource.TestCheckResourceAttr(webhookAddr, "secret", "secret-2"),
				),
			},
			{
				// The webhook goes away while Terraform deletes it.
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.webhooks.goneOnDelete = true
				},
				Config: providerCfg(baseURL) + appEnvStack,
				Check: func(*terraform.State) error {
					f.mu.Lock()
					defer f.mu.Unlock()
					if n := len(f.webhooks.byID); n != 0 {
						return fmt.Errorf("%d webhooks left, want none", n)
					}
					return nil
				},
			},
		},
	})
}

// TestWebhookEndpointChangedOutsidePlan turns a webhook off outside
// Terraform, as Laravel Cloud does after a 410, then deletes it. The next
// plan turns it on, then creates it again.
func TestWebhookEndpointChangedOutsidePlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	config := webhookConfig(baseURL, "env", `url    = "https://example.com/hooks"
  events = ["deployment.succeeded", "deployment.failed"]`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.webhooks.byID["webhook-1"].enabled = false
				},
				Config:           config,
				ConfigPlanChecks: webhookAction(plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(
					webhookPatches(f, `{"enabled":true}`),
					resource.TestCheckResourceAttr(webhookAddr, "secret", "secret-1"),
				),
			},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					delete(f.webhooks.byID, "webhook-1")
				},
				Config:           config,
				ConfigPlanChecks: webhookAction(plancheck.ResourceActionCreate),
				Check:            resource.TestCheckResourceAttr(webhookAddr, "secret", "secret-2"),
			},
		},
	})
}

// TestWebhookEndpointImportedPlan imports a webhook, which plans nothing, and
// then changes it. Its secret, which no read returns, stays unset.
func TestWebhookEndpointImportedPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	const events = `
  events = ["deployment.failed", "deployment.post_deploy_failed"]`
	config := webhookConfig(baseURL, "env", `url = "https://example.com/hooks"`+events)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerCfg(baseURL) + appEnvStack,
				Check: func(s *terraform.State) error {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.webhooks.byID["webhook-live"] = &fakeWebhook{
						environmentID: s.RootModule().Resources["laravel_cloud_environment.env"].Primary.ID,
						url:           "https://example.com/hooks",
						events:        []string{"deployment.post_deploy_failed", "deployment.failed"},
						enabled:       true,
						secret:        "secret-live",
					}
					return nil
				},
			},
			{
				Config:             config,
				ResourceName:       webhookAddr,
				ImportState:        true,
				ImportStateId:      "webhook-live",
				ImportStatePersist: true,
			},
			{
				Config:           config,
				ConfigPlanChecks: webhookAction(plancheck.ResourceActionNoop),
				Check:            webhookPatches(f),
			},
			{
				Config:           webhookConfig(baseURL, "env", `url = "https://example.com/new"`+events),
				ConfigPlanChecks: webhookAction(plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(
					webhookPatches(f, `{"url":"https://example.com/new"}`),
					resource.TestCheckResourceAttr(webhookAddr, "id", "webhook-live"),
					resource.TestCheckNoResourceAttr(webhookAddr, "secret"),
				),
			},
		},
	})
}

func TestWebhookEndpointValidationPlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	steps := []resource.TestStep{}
	for _, tc := range []struct{ body, want string }{
		{`url    = "http://example.com/hooks"
  events = ["deployment.live"]`, `must start with https://`},
		{`url    = " https://example.com/hooks"
  events = ["deployment.live"]`, `must start with https://`},
		{`url    = "https://example.com/hooks "
  events = ["deployment.live"]`, `cannot end with whitespace`},
		{`url    = "https://example.com/hooks\n"
  events = ["deployment.live"]`, `cannot end with whitespace`},
		{`url    = "https://example.com/hooks\u200b"
  events = ["deployment.live"]`, `cannot end with whitespace`},
		{`url    = "https://example.com/hooks"
  events = []`, `set must contain at least 1 elements`},
		{`url    = "https://example.com/hooks"
  events = ["ping"]`, `value must be one of`},
		{`url    = "https://example.com/hooks"
  events = ["deployment.live", null]`, `This attribute contains a null value`},
	} {
		steps = append(steps, resource.TestStep{
			Config:      webhookConfig(baseURL, "env", tc.body),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(tc.want),
		})
	}
	resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: testAccProtoV6ProviderFactories, Steps: steps})
}
