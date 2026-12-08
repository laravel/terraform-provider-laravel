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
