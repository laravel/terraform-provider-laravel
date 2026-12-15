# Contributing

The [Laravel documentation](https://laravel.com/docs/contributions) has the general Laravel contribution guide.

The notes below cover what is specific to this Terraform provider.

## Development

Requires Go >= 1.25 and Terraform >= 1.0.

```sh
make build     # compile the provider binary
make install   # install into ~/.terraform.d/plugins for local dev
```

To run a local build against a real configuration, add a `dev_overrides` block
to `~/.terraformrc` pointing at your checkout:

```hcl
provider_installation {
  dev_overrides {
    "registry.opentofu.org/laravel/laravel" = "/path/to/your/checkout"
  }
  direct {}
}
```

With an override active, `terraform init` is not needed. Terraform prints a
warning saying so, which is expected.

## Tests

```sh
make test      # unit tests; no network, no credentials
make testplan  # plan/apply against an in-memory fake API; needs a terraform binary
make testacc   # acceptance tests; creates REAL resources and incurs usage
make lint      # golangci-lint
```

CI requires `make test` and `make testplan` to pass on a pull request. Run both
before you open one. See [TESTING.md](../TESTING.md) for the
full breakdown, including how the fake API works.

### Acceptance tests and the merge queue

Your pull request runs every check except the acceptance tests: those need an
API token, and pull requests never get one. (A first-time contributor's first
run also waits for a maintainer to approve it.) The plan tests against the
fake API are the check you can rely on before review, so cover your change
there.

Once a maintainer has approved your pull request and added it to the merge
queue, GitHub tests it merged onto `main`, acceptance tests included, and
merges it only if every check passes. If one fails, the pull request leaves
the queue, and a comment on it lists the failed checks and tests and links the
run, whose logs are public. A failure can come from the change or from the test environment, so a
maintainer checks it and replies. If it's the change, push a fix, and a
maintainer adds the pull request back to the queue.

To run the acceptance tests yourself first, use your own Laravel Cloud
organization and API token with `make testacc` (see TESTING.md). They create
real resources, billed to that organization. A test that needs something your
organization doesn't have skips and says why.

## Security checks

These run on every pull request, and each must pass before the pull request
can merge:

- **Go Vulnerabilities (govulncheck)** fails when the code can reach a known
  vulnerability in a Go module or in the Go standard library. Upgrade the
  module to the fixed version it names. For the standard library, raise the
  `toolchain` line in `go.mod`.
- **Dependency Review** fails when the pull request adds or upgrades a
  dependency with a known vulnerability of high severity or above. Use a
  version without it.
- **Workflow Security (zizmor)** audits the GitHub Actions workflows. Pin a
  new action to a full commit SHA with its version in a comment, as the
  existing workflows do, and fix whatever else it reports. For a false
  positive, add a `# zizmor: ignore[<audit>]` comment that says why.
- **CodeQL** scans the Go code and the workflows for security problems, and
  shows what it finds on the changed lines, with an explanation. A pull
  request can't merge while it adds a security alert rated high or critical,
  or any other alert rated error. Fix the code it points to. If you think an
  alert is a false positive, say why in a comment, and a maintainer can
  dismiss it.

CI also runs weekly on `main`, without the acceptance tests, so a
vulnerability published after a change merged still fails a check. CodeQL
scans `main` weekly too, so its new queries also check code that has already
merged.

## Documentation

Everything under `docs/` is generated from the provider schema and the files in
`examples/`. Do not edit it by hand. Change the schema descriptions or the
example, then regenerate:

```sh
make generate
```

CI fails if the committed docs differ from what the generator produces.

## Pull requests

- Target `main`.
- Include a test that fails without your change.
- Write the title as a conventional commit for provider users, as the pull
  request template describes: it becomes the squash commit and the changelog
  line. Don't edit `CHANGELOG.md`; release-please writes it (see
  [RELEASE.md](../RELEASE.md)).
- Adding or changing a resource attribute means updating its schema
  `Description`, because that text is what the registry documentation shows.
