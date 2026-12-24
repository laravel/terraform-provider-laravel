data "laravel_cloud_caches" "all" {}

# Filters match as substrings, so pick the exact match out of the list.
# Cache names are unique within an organization.
data "laravel_cloud_caches" "shared" {
  name = "shared"
}

variable "application_id" {
  type        = string
  description = "ID of the application the environment belongs to."
}

# Attach a cache managed outside this configuration. The [0] makes the plan
# fail when no cache matches. one() would return null instead, and a null
# cache_id detaches the cache.
resource "laravel_cloud_environment" "production" {
  application_id = var.application_id
  name           = "production"
  branch         = "main"
  cache_id       = [for c in data.laravel_cloud_caches.shared.caches : c.id if c.name == "shared"][0]
}
