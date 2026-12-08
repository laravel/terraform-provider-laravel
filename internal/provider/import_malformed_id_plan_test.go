package provider

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// TestImportMalformedIDPlan imports with IDs that aren't single path
// segments. Each import fails naming the ID, before anything with it is sent:
// whether the resource's import reads the API itself, leaves the ID to Read, or
// splits a composite ID into the IDs it holds.
func TestImportMalformedIDPlan(t *testing.T) {
	invalid := regexp.MustCompile(`is not a valid ID`)
	for _, tc := range []struct {
		name     string
		resource string
		config   string
		id       string
	}{
		{
			name:     "application, read by its import",
			resource: "laravel_cloud_application.test",
			config: `
resource "laravel_cloud_application" "test" {
  name       = "web"
  repository = "acme/web"
  region     = "us-east-2"
}`,
			id: "../applications",
		},
		{
			name:     "scheduled command, read by Read",
			resource: "laravel_cloud_scheduled_command.test",
			config: `
resource "laravel_cloud_scheduled_command" "test" {
  instance_id = "inst-1"
  command     = "php artisan inspire"
  schedule    = "@daily"
}`,
			id: "cmd-1?include=instance",
		},
		{
			name:     "bucket key, composite",
			resource: "laravel_cloud_storage_bucket_key.test",
			config: `
resource "laravel_cloud_storage_bucket_key" "test" {
  bucket_id  = "bucket-1"
  name       = "reader"
  permission = "read_only"
}`,
			id: "bucket-1:..",
		},
		{
			name:     "environment secret, composite",
			resource: "laravel_cloud_environment_secret.test",
			config: `
resource "laravel_cloud_environment_secret" "test" {
  environment_id = "env-1"
  secret_id      = "secret-1"
}`,
			id: "env-1/secret 1",
		},
		{
			name:     "database, composite",
			resource: "laravel_cloud_database.test",
			config: `
resource "laravel_cloud_database" "test" {
  cluster_id = "cluster-1"
  name       = "app"
}`,
			id: "../cluster-1:app",
		},
		// The read after these imports uses only the resource's own ID, so a
		// malformed parent ID would go into state unchecked, and correcting it
		// later would replace the resource.
		{
			name:     "bucket key, malformed bucket",
			resource: "laravel_cloud_storage_bucket_key.test",
			config: `
resource "laravel_cloud_storage_bucket_key" "test" {
  bucket_id  = "bucket-1"
  name       = "reader"
  permission = "read_only"
}`,
			id: "bucket 1:key-1",
		},
		{
			name:     "WebSocket application, malformed server",
			resource: "laravel_cloud_websocket_application.test",
			config: `
resource "laravel_cloud_websocket_application" "test" {
  server_id = "ws-1"
  name      = "app"
}`,
			id: "ws 1:wsapp-1",
		},
		{
			name:     "database user, malformed cluster",
			resource: "laravel_cloud_database_user.test",
			config: `
resource "laravel_cloud_database_user" "test" {
  cluster_id = "cluster-1"
  username   = "reader"
  type       = "read_only"
  databases  = ["db-1"]
}`,
			id: "cluster#1:user-1",
		},
		{
			name:     "edge network rule, malformed edge network",
			resource: "laravel_cloud_edge_network_rule.test",
			config: `
resource "laravel_cloud_edge_network_rule" "test" {
  edge_network_id = "edgenet-1"
  ruleset         = "firewall"
  name            = "block"
  settings        = jsonencode({})
}`,
			id: "edgenet%1:firewall:rule-1",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, baseURL := newFakeCloud(t)
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config:        providerCfg(baseURL) + tc.config,
					ResourceName:  tc.resource,
					ImportState:   true,
					ImportStateId: tc.id,
					ExpectError:   invalid,
				}},
			})
		})
	}
}
