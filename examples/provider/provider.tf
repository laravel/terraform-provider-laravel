terraform {
  required_providers {
    laravel = {
      source  = "registry.opentofu.org/laravel/laravel"
      version = "~> 1.0"
    }
  }
}

provider "laravel" {
  # You can also set the API token in the LARAVEL_CLOUD_API_TOKEN
  # environment variable, which is safer than committing it to config.
  # If neither is set, the token saved by `cloud auth` is used.
  # token = "..."

  # base_url defaults to https://cloud.laravel.com/api and rarely needs setting.
}
