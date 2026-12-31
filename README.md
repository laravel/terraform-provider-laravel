# Terraform Provider for Laravel Cloud

Manage [Laravel Cloud](https://cloud.laravel.com) infrastructure as code.

> [!NOTE]
> The provider is available on two registries, and Terraform can install it from
> either. These instructions use the
> [OpenTofu Registry](https://search.opentofu.org/provider/laravel/laravel). The
> [Terraform Registry](https://registry.terraform.io/providers/laravel/laravel)
> has it too, but a few past releases, such as 1.13.1, are missing there.

> [!WARNING]
> This provider is in beta and may change between releases.

## Requirements

- [Terraform](https://www.terraform.io/downloads.html) >= 1.0
- [Go](https://golang.org/doc/install) >= 1.25 (to build the provider)

## Installation

Add the provider to your Terraform configuration and run `terraform init`:

```hcl
terraform {
  required_providers {
    laravel = {
      source  = "registry.opentofu.org/laravel/laravel"
      version = "~> 1.0"
    }
  }
}

provider "laravel" {
  # Set the token here or in the LARAVEL_CLOUD_API_TOKEN environment variable
}
```

The full source address makes Terraform install the provider from the OpenTofu
Registry. OpenTofu installs it from there with or without the host. To install it
from the Terraform Registry instead, use `laravel/laravel`. Use the same address
in all your modules, because Terraform treats the two as different providers.

Then run:

```sh
export LARAVEL_CLOUD_API_TOKEN="your-laravel-cloud-api-token"
terraform init
terraform plan
```

### Moving from the Terraform Registry

In Terraform, a configuration with `source = "laravel/laravel"` installs the
provider from the Terraform Registry. You can keep it that way. To move it to the
OpenTofu Registry:

1. Change the source to `registry.opentofu.org/laravel/laravel` in your root
   module and in every module that declares the provider in its
   `required_providers`. Terraform treats the two addresses as different
   providers, so a module that keeps the old one gets an unconfigured provider
   of its own.
2. Run `terraform init`.
3. Move the resources in your state to the new address:

   ```sh
   terraform state replace-provider \
     registry.terraform.io/laravel/laravel \
     registry.opentofu.org/laravel/laravel
   ```

4. Run `terraform plan`. The new address alone changes nothing, so anything it
   shows comes from the version upgrade.

Until you run step 3, your state still points at the old address, so
`terraform init` keeps downloading the provider from the Terraform Registry as
well.

OpenTofu users don't need to move anything: OpenTofu already installs
`laravel/laravel` from its own registry.

## Authentication

The provider needs a Laravel Cloud API token. Set it in an environment variable:

```sh
export LARAVEL_CLOUD_API_TOKEN="your-token-here"
```

Or set it in the provider block:

```hcl
provider "laravel" {
  token = "your-token-here"
}
```

If neither is set, the provider falls back to the token saved by the
[Laravel Cloud CLI](https://github.com/laravel/cloud-cli) when you run
`cloud auth`, so a local `terraform plan` works without exporting anything.
The token is read from `~/.config/cloud/config.json`, or from
`~/.config/cloud/<host>-config.json` when `base_url` points at another host,
matching where the CLI keeps it. If you are logged in to more than one
organization, the CLI holds several tokens, and the provider asks you to set the
token instead of guessing which organization to manage.

## Resources

| Resource | Description |
|---|---|
| `laravel_cloud_application` | Application |
| `laravel_cloud_environment` | Environment within an application |
| `laravel_cloud_instance` | Compute instance within an environment |
| `laravel_cloud_domain` | Custom domain for an environment |
| `laravel_cloud_edge_network_rule` | Custom firewall, rate limit or cache rule on a dedicated edge network |
| `laravel_cloud_dns_record` | DNS record on a domain whose DNS Laravel Cloud hosts |
| `laravel_cloud_organization_subdomain` | Subdomain of a domain whose DNS Laravel Cloud hosts, served by an environment or redirected |
| `laravel_cloud_database_cluster` | Database cluster (MySQL, Postgres, Neon) |
| `laravel_cloud_database` | Database schema within a cluster |
| `laravel_cloud_database_user` | User in a database cluster, with access to some of its databases |
| `laravel_cloud_database_snapshot` | Point-in-time database snapshot |
| `laravel_cloud_database_restore` | Restore a database from a snapshot |
| `laravel_cloud_cache` | Cache store (Valkey / Redis) |
| `laravel_cloud_storage_bucket` | Object storage bucket |
| `laravel_cloud_storage_bucket_key` | Access key for a storage bucket |
| `laravel_cloud_background_process` | Background worker process |
| `laravel_cloud_scheduled_command` | Command run on a cron schedule on an instance |
| `laravel_cloud_environment_variables` | Environment variables for an environment |
| `laravel_cloud_environment_internal_networking` | Internal networking for an environment on a dedicated cluster |
| `laravel_cloud_environment_primary_domain` | Primary domain of an environment |
| `laravel_cloud_environment_error_monitoring` | Error monitoring for an environment, and what its error reports redact |
| `laravel_cloud_secret` | Organization secret, encrypted before it is sent |
| `laravel_cloud_environment_secret` | Attach a secret to an environment |
| `laravel_cloud_environment_resend` | Resend email sending for an environment |
| `laravel_cloud_webhook_endpoint` | Webhook that receives an environment's deployment events |
| `laravel_cloud_deployment` | Deployment trigger |
| `laravel_cloud_command` | Run a command in an environment |
| `laravel_cloud_websocket_server` | WebSocket server |
| `laravel_cloud_websocket_application` | WebSocket application |

## Actions

Actions need Terraform 1.14 or later.

| Action | Description |
|---|---|
| `laravel_cloud_deploy` | Deploy an environment |
| `laravel_cloud_run_command` | Run a command on an environment |

## Data sources

| Data source | Description |
|---|---|
| `laravel_cloud_organization` | Current organization details |
| `laravel_cloud_applications` | Applications in the organization |
| `laravel_cloud_environments` | Environments of an application |
| `laravel_cloud_dedicated_clusters` | Available dedicated clusters |
| `laravel_cloud_database_clusters` | Database clusters in the organization |
| `laravel_cloud_databases` | Databases of a database cluster |
| `laravel_cloud_caches` | Caches in the organization |
| `laravel_cloud_storage_buckets` | Object storage buckets in the organization |
| `laravel_cloud_storage_bucket_keys` | Access keys of an object storage bucket |
| `laravel_cloud_instance_sizes` | Available instance sizes |
| `laravel_cloud_database_types` | Available database types |
| `laravel_cloud_database_presets` | Database cluster presets for a type and region |
| `laravel_cloud_cache_types` | Available cache types |
| `laravel_cloud_websocket_server_types` | WebSocket server types, regions and connection tiers |
| `laravel_cloud_regions` | Available regions |
| `laravel_cloud_ip_addresses` | IP addresses for allowlisting |
| `laravel_cloud_resend_domains` | Resend sending domains and their DNS records |
| `laravel_cloud_resend_reusable_keys` | Resend sending keys an environment can reuse |
| `laravel_cloud_organization_domains` | Domains whose DNS Laravel Cloud hosts for the organization |
| `laravel_cloud_edge_networks` | Edge networks (CDN zones) available to the organization |

## Development

### Building

```sh
make build     # compile the provider binary
make install   # install into ~/.terraform.d/plugins for local dev
```

### Testing

```sh
make test      # unit tests
make testacc   # acceptance tests (requires LARAVEL_CLOUD_API_TOKEN)
make lint      # golangci-lint
```

See [`examples/`](examples/) for sample Terraform configurations.
