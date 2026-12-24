data "laravel_cloud_storage_buckets" "all" {}

# Filters match as substrings, so pick the exact match out of the list.
# Bucket names are unique within an organization.
data "laravel_cloud_storage_buckets" "uploads" {
  name = "my-app-uploads"
}

# Add a key to a bucket managed outside this configuration.
resource "laravel_cloud_storage_bucket_key" "backup" {
  bucket_id  = one([for b in data.laravel_cloud_storage_buckets.uploads.buckets : b.id if b.name == "my-app-uploads"])
  name       = "backup"
  permission = "read_only"
}
