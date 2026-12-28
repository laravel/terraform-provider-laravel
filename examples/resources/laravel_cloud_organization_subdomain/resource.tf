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

data "laravel_cloud_organization_domains" "example" {
  name = "example.com"
}

# The name filter matches as a substring, so pick the exact match out of the
# list. one() fails the plan if more than one domain matches.
locals {
  domain_id = one([for d in data.laravel_cloud_organization_domains.example.domains : d if d.name == "example.com"]).id
}

# docs.example.com, served by an environment.
resource "laravel_cloud_organization_subdomain" "docs" {
  organization_domain_id = local.domain_id
  subdomain              = "docs"
  environment_id         = laravel_cloud_environment.production.id

  # Only a verified domain can be the primary one.
  wait_for_verification = true
}

resource "laravel_cloud_environment_primary_domain" "production" {
  environment_id = laravel_cloud_environment.production.id
  domain_id      = laravel_cloud_organization_subdomain.docs.domain_id
}

# help.example.com, redirecting to docs.example.com.
resource "laravel_cloud_organization_subdomain" "help" {
  organization_domain_id = local.domain_id
  subdomain              = "help"
  redirect_domain_id     = laravel_cloud_organization_subdomain.docs.domain_id
}
