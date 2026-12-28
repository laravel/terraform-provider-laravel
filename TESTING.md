# Testing the Laravel Cloud Terraform provider

## Unit tests

```sh
make test
```

## Acceptance tests

Acceptance tests create real resources in Laravel Cloud. They need a valid API token and incur usage.

### Prerequisites

Set the following environment variables:

```sh
export LARAVEL_CLOUD_API_TOKEN="your-api-token"
```

Optionally override the API base URL (defaults to `https://cloud.laravel.com/api`):

```sh
export LARAVEL_CLOUD_BASE_URL="https://your-api-host/api"
```

### Running all acceptance tests

```sh
make testacc
```

Acceptance tests build from a real source repository, which defaults to
`laravel/laravel` on branch `13.x`. Override either if that repository is not
connected to the account under test:

```sh
export LARAVEL_CLOUD_TEST_REPOSITORY="your-org/your-repo"
export LARAVEL_CLOUD_TEST_BRANCH="main"
```

A few tests need a fixture that not every organization has. Each one is skipped
unless its variable is set:

| Variable | Fixture |
|---|---|
| `LARAVEL_CLOUD_TEST_MONOREPO_REPOSITORY` | A repository with a `backend/` directory |
| `LARAVEL_CLOUD_TEST_MAIN_BRANCH_REPOSITORY` | A repository whose default branch is `main` |
| `LARAVEL_CLOUD_TEST_UNUSED_REPOSITORY` | A repository with default branch `main` that no other application in the organization uses |
| `LARAVEL_CLOUD_TEST_DOMAIN_ZONE` | A real domain zone, such as `example.dev`; the test adds an unverified domain under it |
| `LARAVEL_CLOUD_TEST_ORGANIZATION_DOMAIN` | A domain whose DNS Laravel Cloud hosts for the organization, such as one bought through Laravel Cloud; the tests add DNS records and subdomains to it and delete them, so use a domain that serves nothing else. The sweeper removes leftover test records and subdomains from this domain only |
| `LARAVEL_CLOUD_TEST_AUTO_SCALING` | Any value, when the organization's plan includes automatic instance scaling |

`LARAVEL_CLOUD_TEST_SLACK_CHANNEL` names a channel in the Slack workspace
connected to the organization. Without it, the application test leaves
`slack_channel` out instead of skipping.

Some tests skip on their own when the organization lacks what they need, and
say why: the edge network rule test needs a dedicated edge network, and the
internal networking test needs a dedicated cluster. Listing edge networks at
all needs an organization that can use dedicated edge networks.

The database cluster acceptance test is commented out. Provisioning a
cluster routinely takes twenty minutes or more, and neither the databases
inside it nor the cluster itself can be deleted until it finishes, so a
create-then-destroy cycle either blocks the run for a long time or leaves a
billable database behind. The plan tests below cover its behaviour. They
run the same code paths against the in-memory fake in under a
second. Uncomment it in `internal/provider/resource_database_cluster_test.go`
to run it against a real API. `TestAccDatabaseCluster_storageAutoscale` does
run a Laravel MySQL cluster live, with `create_default_database = false` so it
destroys cleanly; it takes under a minute in the test organization.

### Running a specific test

```sh
TF_ACC=1 go test ./internal/provider/ -v -run TestAccApplicationResource_basic -timeout 60m
```

### Running in parallel

Acceptance tests use `resource.ParallelTest`, so `-parallel` sets how many run
at once (`make testacc` and CI use 4). Most of a test's time is spent waiting
for Laravel Cloud to provision resources, so running them side by side cuts a
full run from about twenty minutes to about ten. Without `-parallel`, Go runs as
many as the machine has CPUs, which can hit the organization's plan limits.

Laravel Cloud allows 120 API requests a minute per organization. Every test in
one `go test` process shares the provider's limiter of 100 requests a minute
(and 25 creates), so a run stays under that limit however many tests run at
once. The client the tests use for their own checks and changes outside
Terraform (`testAccClient()`, and its `Do` for requests the typed methods
can't express) shares that limiter too. Two processes against the same
organization don't share it, so avoid running the suite while another run,
such as CI's, is using the same organization.

Most tests build from the same repository, creating and deleting their own
applications from it side by side. While an acceptance run is going, the suite
keeps one extra application built from that repository, named with the test
prefix, and deletes it at the end, so the repository stays in use throughout.

New acceptance tests should use `resource.ParallelTest` too, and name
everything with `testAccName()` so they never collide with each other.
`TestAccProvider_pacedReads` is the exception: it sets its own request rate,
so it stays a sequential `resource.Test`, which Go runs before the parallel
ones.

### Debugging

Enable Terraform debug logging:

```sh
TF_LOG=DEBUG make testacc
```

### Cleaning up (sweepers)

Every acceptance test names its resources with a prefix, `tfacc-` by default
(use `testAccName()`). The sweepers delete only resources with that prefix, so
they are safe to run against an organization that also holds real resources:

```sh
go test ./internal/provider -v -sweep=all -sweep-allow-failures
```

`-sweep-allow-failures` keeps going when one sweeper fails, such as on a
database cluster that is still provisioning, and the command still fails at
the end.

They delete applications (and with them their environments), WebSocket
servers, caches, buckets (keys first), database users (in any cluster, by
the prefix with underscores, `tfacc_`), database clusters (databases first),
secrets and edge network rules.

`LARAVEL_CLOUD_TEST_NAME_PREFIX` replaces the prefix, for both the tests and
the sweepers. Use it when more than one runner shares an organization, so
each sweep deletes only its own runner's resources. It must be lowercase
letters and digits followed by one dash, so no prefix can start with another
(`tfacc-ci-` is refused, since a `tfacc-` sweep would delete its resources).
CI uses `tfci-`.

### In CI

Changes reach `main` through a merge queue. When an approved pull request is
added to the queue, GitHub tests it merged onto `main`, and the Acceptance
Tests job runs there: the change lands only if they pass. That includes pull
requests from forks, which never get secrets on their own. The Acceptance
Tests job also runs when the CI workflow is run by hand on `main`. Pushes to
`main` skip it, since the change already passed it in the queue, and so do
pull requests, since every run creates billable resources: run the acceptance
tests a change touches locally before opening one. CI's weekly run on `main`
skips it too.

If any check fails in the queue, the Report Merge Queue Failure job comments
on the pull request with the failed checks, the failed acceptance tests and a
link to the run. It's the only job that can write to pull requests, and it
runs no code from the repository.

The Acceptance Tests job reads `LARAVEL_CLOUD_API_TOKEN` from the `acceptance`
GitHub environment, which only `main` and the merge queue's branches can use,
and fails straight away if the secret is missing, instead of letting every
test skip. The fixture variables above can be set as variables of the same
environment. CI names its resources `tfci-`, so it never sweeps resources from
a local run against the same organization. Every run ends by running the
sweepers. The Sweep workflow runs them by hand, for a run that never got that
far.

## Plan-check tests (fake API)

Plan-check tests run a real `terraform plan`/`apply` cycle against an
in-memory fake of the Laravel Cloud API (`internal/provider/mock_cloud_test.go`).
They assert that the plan and applied state match what the configuration asks
for. For example, they check that the `examples/basic-app` config plans cleanly,
that `php_version = "8.4:1"` reads back as `php_major_version = "8.4"`, and
that re-applying the same config changes nothing (no perpetual diff).

Unlike acceptance tests, they create no real resources and need no API token or
network. They need only `TF_ACC=1`, which the testing framework requires before
it runs any plan or apply, and a `terraform` binary on `PATH`.

```sh
make testplan
```

This splits the tests over four processes that run at the same time. Set
`PLAN_TEST_PROCESSES` to use more or fewer. CI runs the same script,
`scripts/plan-tests.sh`, so a new plan-check test needs a name that ends in
`Plan` to run there.

To run one test, or a few:

```sh
TF_ACC=1 go test ./internal/provider/ -v -run 'TestOrganizationSubdomain.*Plan$'
```

Without `TF_ACC=1` these tests are skipped, so they do not run as part of
`make test`.

### Coverage

Every resource has a plan-check test that creates and applies it against the
fake API, then plans again and expects an empty plan.

> `connection_details` on the cache, database cluster, and database
> restore resources is modeled as a `types.Object`. A Go pointer-struct
> (`*XConnectionModel`) cannot hold an `unknown` value, so the previous modeling
> made `Create`'s `req.Plan.Get` fail with *"Received unknown value, however the
> target type cannot handle unknown values"*, so these resources could be planned
> but not applied. The `types.Object` modeling fixes that; the tests above guard
> against a regression.

## Writing tests

Tests use `terraform-plugin-testing` and follow the usual Terraform provider patterns:

1. Use `testAccPreCheck(t)` in every test's `PreCheck` to check the API token
2. Use `testAccProtoV6ProviderFactories` as the provider factory
3. Name resources with `testAccName()`, which adds the test prefix the sweepers rely on
4. Use `resource.ParallelTest` for acceptance tests (see "Running in parallel")
5. Include both create and import test steps
6. Test updates in a separate test function with multiple steps
