resource "laravel_cloud_application" "example" {
  name                         = "my-app"
  repository                   = "my-org/my-app"
  region                       = "us-east-2"
  source_control_provider_type = "github"
}

resource "laravel_cloud_environment" "production" {
  application_id = laravel_cloud_application.example.id
  name           = "production"
  branch         = "main"
}

# Only a verified domain can be primary. Create the domain first without
# wait_for_verification, add its dns_records at your DNS provider, and then
# apply the rest: apply waits for the domain to verify.
resource "laravel_cloud_domain" "example" {
  environment_id        = laravel_cloud_environment.production.id
  name                  = "example.com"
  www_redirect          = "www_to_root"
  wait_for_verification = true
}

resource "laravel_cloud_environment_primary_domain" "production" {
  environment_id = laravel_cloud_environment.production.id
  domain_id      = laravel_cloud_domain.example.id
}
