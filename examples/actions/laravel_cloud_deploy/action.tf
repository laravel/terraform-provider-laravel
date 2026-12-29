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
  node_version   = "22"
}

resource "laravel_cloud_environment_variables" "example" {
  environment_id = laravel_cloud_environment.example.id
  variables = {
    APP_ENV   = "production"
    LOG_LEVEL = "info"
  }
}

# To deploy by hand, run
# terraform apply -invoke=action.laravel_cloud_deploy.example
action "laravel_cloud_deploy" "example" {
  config {
    environment_id = laravel_cloud_environment.example.id
  }
}

# An action runs right after the resource that triggers it, while others in the
# same apply may still be changing. This resource changes only after everything
# in its input is applied, so the environment is deployed once, with every
# change. List each value whose change should deploy the environment.
resource "terraform_data" "deploy" {
  input = [
    laravel_cloud_environment.example.id,
    laravel_cloud_environment.example.branch,
    laravel_cloud_environment.example.node_version,
    laravel_cloud_environment_variables.example.variables,
  ]

  lifecycle {
    action_trigger {
      events  = [after_create, after_update]
      actions = [action.laravel_cloud_deploy.example]
    }
  }
}
