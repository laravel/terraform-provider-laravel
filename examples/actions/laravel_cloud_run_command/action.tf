variable "environment_id" {
  description = "An environment that is already deployed."
  type        = string
}

# Run by hand with
# terraform apply -invoke=action.laravel_cloud_run_command.clear_cache
action "laravel_cloud_run_command" "clear_cache" {
  config {
    environment_id = var.environment_id
    command        = "php artisan cache:clear"
  }
}

# Creates the Stripe webhook of a new domain, once the domain is added.
action "laravel_cloud_run_command" "stripe_webhook" {
  config {
    environment_id = var.environment_id
    command        = "php artisan cashier:webhook --url=https://example.com/stripe/webhook"
  }
}

resource "laravel_cloud_domain" "example" {
  environment_id = var.environment_id
  name           = "example.com"

  lifecycle {
    action_trigger {
      events  = [after_create]
      actions = [action.laravel_cloud_run_command.stripe_webhook]
    }
  }
}
