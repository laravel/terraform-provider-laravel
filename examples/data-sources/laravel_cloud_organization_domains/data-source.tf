data "laravel_cloud_organization_domains" "all" {}

# The name filter matches as a substring.
data "laravel_cloud_organization_domains" "example" {
  name = "example.com"
}
