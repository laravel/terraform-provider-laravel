resource "laravel_cloud_application" "example" {
  name                         = "my-app"
  repository                   = "my-org/my-app"
  region                       = "us-east-2"
  source_control_provider_type = "github"
}

resource "laravel_cloud_environment" "example" {
  application_id = laravel_cloud_application.example.id
  name           = "production"
  branch         = "main"
  php_version    = "8.4:1"
}

resource "laravel_cloud_webhook_endpoint" "example" {
  environment_id = laravel_cloud_environment.example.id
  url            = "https://example.com/webhooks/laravel-cloud"

  events = [
    "deployment.succeeded",
    "deployment.failed",
  ]
}

# The receiver checks each request's signature with the webhook's secret.
output "webhook_secret" {
  value     = laravel_cloud_webhook_endpoint.example.secret
  sensitive = true
}
