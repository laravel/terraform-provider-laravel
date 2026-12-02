data "laravel_cloud_database_clusters" "all" {}

# Filters match as substrings, so pick the exact match out of the list.
# Cluster names are unique within an organization.
data "laravel_cloud_database_clusters" "prod" {
  name = "prod"
}

locals {
  prod_cluster = one([for c in data.laravel_cloud_database_clusters.prod.clusters : c if c.name == "prod"])
}

resource "laravel_cloud_database" "app" {
  cluster_id = local.prod_cluster.id
  name       = "app"
}
