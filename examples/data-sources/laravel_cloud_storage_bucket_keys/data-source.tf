data "laravel_cloud_storage_buckets" "uploads" {
  name = "my-app-uploads"
}

# Filters match as substrings, so pick the exact match out of the list.
data "laravel_cloud_storage_bucket_keys" "app" {
  bucket_id = one([for b in data.laravel_cloud_storage_buckets.uploads.buckets : b.id if b.name == "my-app-uploads"])
  name      = "my-app"
}

variable "application_id" {
  type        = string
  description = "ID of the application the environment belongs to."
}

# Attach a bucket managed outside this configuration. filesystem_keys replaces
# every attachment, so list each bucket the environment needs. Several keys of
# a bucket can have the same name, and one() makes the plan fail when more than
# one matches.
resource "laravel_cloud_environment" "staging" {
  application_id = var.application_id
  name           = "staging"
  branch         = "develop"

  filesystem_keys = [{
    key_id          = one([for k in data.laravel_cloud_storage_bucket_keys.app.keys : k.id if k.name == "my-app"])
    disk            = "s3"
    is_default_disk = true
  }]
}
