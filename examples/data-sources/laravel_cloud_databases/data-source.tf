data "laravel_cloud_database_clusters" "prod" {
  name = "prod"
}

# Filters match as substrings, so pick the exact match out of the list.
# Database names are unique within a cluster.
data "laravel_cloud_databases" "app" {
  cluster_id = one([for c in data.laravel_cloud_database_clusters.prod.clusters : c.id if c.name == "prod"])
  name       = "app"
}

variable "application_id" {
  type        = string
  description = "ID of the application the environment belongs to."
}

# Attach a database managed outside this configuration. The [0] makes the plan
# fail when no database matches. one() would return null instead, and a null
# database_id detaches the database.
resource "laravel_cloud_environment" "production" {
  application_id = var.application_id
  name           = "production"
  branch         = "main"
  database_id    = [for d in data.laravel_cloud_databases.app.databases : d.id if d.name == "app"][0]
}
