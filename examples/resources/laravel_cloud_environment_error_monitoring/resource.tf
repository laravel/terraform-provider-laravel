resource "laravel_cloud_application" "example" {
  name                         = "my-app"
  repository                   = "my-org/my-app"
  region                       = "us-east-2"
  source_control_provider_type = "github"
}

resource "laravel_cloud_environment" "staging" {
  application_id = laravel_cloud_application.example.id
  name           = "staging"
  branch         = "develop"
}

resource "laravel_cloud_environment" "qa" {
  application_id = laravel_cloud_application.example.id
  name           = "qa"
  branch         = "develop"
}

# Include the request's input in error reports, and redact more than Laravel
# Cloud does by default.
resource "laravel_cloud_environment_error_monitoring" "staging" {
  environment_id = laravel_cloud_environment.staging.id

  capture_request_payload       = true
  redact_request_payload_fields = ["card_number", "tax_id"]
  redact_headers                = ["X-Api-Key"]
  redact_command_input_fields   = ["license"]
}

# Turn error monitoring off for an environment.
resource "laravel_cloud_environment_error_monitoring" "qa" {
  environment_id = laravel_cloud_environment.qa.id
  enabled        = false
}
