package provider

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

// Acceptance tests run against a real organization that also holds resources
// nobody should touch. Everything a test creates is named with this prefix, and
// the sweepers below delete only names that start with it, so a sweep can never
// reach anything else in the account.
//
// LARAVEL_CLOUD_TEST_NAME_PREFIX replaces the default "tfacc-", so two runners
// sharing an organization, such as CI and someone running the tests locally,
// each sweep only their own resources. A prefix has exactly one dash, at the
// end, so no prefix can start with another: "tfacc-ci-" is refused, since a
// sweep for "tfacc-" would match it. CI uses "tfci-".
var testAccPrefix = mustTestAccPrefix(os.Getenv("LARAVEL_CLOUD_TEST_NAME_PREFIX"))

// Names, database usernames (dashes become underscores) and secret keys
// (uppercased) all have to accept the prefix.
var testAccPrefixPattern = regexp.MustCompile(`^[a-z][a-z0-9]*-$`)

func parseTestAccPrefix(prefix string) (string, error) {
	if prefix == "" {
		return "tfacc-", nil
	}
	if !testAccPrefixPattern.MatchString(prefix) {
		return "", fmt.Errorf("LARAVEL_CLOUD_TEST_NAME_PREFIX %q must be lowercase letters and digits followed by one dash, such as \"tfci-\"", prefix)
	}
	return prefix, nil
}

func mustTestAccPrefix(prefix string) string {
	p, err := parseTestAccPrefix(prefix)
	if err != nil {
		log.Fatal(err)
	}
	return p
}

// testAccName returns a unique name for a test resource. Names use only
// lowercase letters, digits and dashes, which every resource type accepts.
func testAccName() string {
	return testAccPrefix + acctest.RandStringFromCharSet(8, acctest.CharSetAlphaNum)
}

// testAccClient returns an API client for checks and out-of-band changes
// that a test makes behind Terraform's back, such as simulating a change the
// backend makes on its own.
//
// It resolves its request rates exactly as the provider does, so it shares
// the provider's limiter (limiters are shared by base URL, token and rate):
// the tests' own requests count against the same budget as Terraform's, and
// parallel tests stay under the organization's limit together.
func testAccClient() *client.Client {
	var opts []client.ClientOption
	if u := os.Getenv("LARAVEL_CLOUD_BASE_URL"); u != "" {
		opts = append(opts, client.WithBaseURL(u))
	}
	perMinute, err := rateLimit(types.Int64Null(), "LARAVEL_CLOUD_MAX_REQUESTS_PER_MINUTE", client.DefaultMaxRequestsPerMinute)
	if err != nil {
		log.Fatal(err)
	}
	createPerMinute, err := rateLimit(types.Int64Null(), "LARAVEL_CLOUD_MAX_CREATE_REQUESTS_PER_MINUTE", client.DefaultMaxCreateRequestsPerMinute)
	if err != nil {
		log.Fatal(err)
	}
	opts = append(opts, client.WithRateLimits(perMinute, createPerMinute))
	return client.NewClient(os.Getenv("LARAVEL_CLOUD_API_TOKEN"), opts...)
}

// TestMain runs the sweepers when go test is given -sweep, and the tests
// otherwise:
//
//	go test ./internal/provider -v -sweep=all
//
// Around an acceptance run it keeps one application of its own built from the
// test repository (see testAccHoldRepository).
func TestMain(m *testing.M) {
	flag.Parse()
	if f := flag.Lookup("sweep"); f != nil && f.Value.String() != "" {
		resource.TestMain(m) // runs the sweepers and exits
		return
	}
	release := testAccHoldRepository()
	code := m.Run()
	release()
	os.Exit(code)
}

// testAccHoldRepository creates one application from the test repository
// before the acceptance tests start, and returns a func that deletes it.
// Most tests build from that repository, and they create and delete their own
// applications from it side by side; the extra application keeps the
// repository in use for the whole run, whichever test finishes last. It is
// named with the test prefix, so a sweep removes it if the run is cut short.
//
// It does nothing unless acceptance tests can run: TF_ACC and a token are
// set, and -run, if given, can match a TestAcc test.
func testAccHoldRepository() func() {
	if os.Getenv("TF_ACC") == "" || os.Getenv("LARAVEL_CLOUD_API_TOKEN") == "" {
		return func() {}
	}
	if f := flag.Lookup("test.run"); f != nil && f.Value.String() != "" && !strings.Contains(f.Value.String(), "Acc") {
		return func() {}
	}

	ctx := context.Background()
	c := testAccClient()
	app, err := c.CreateApplication(ctx, client.CreateApplicationRequest{
		Name:       testAccName(),
		Repository: testAccRepository(),
		Region:     "us-east-2",
	})
	if err != nil {
		log.Printf("[WARN] could not create the application that holds the test repository: %v", err)
		return func() {}
	}
	return func() {
		if err := c.DeleteApplication(ctx, app.ID); err != nil && !client.IsNotFound(err) {
			log.Printf("[WARN] could not delete %s, which holds the test repository; a sweep removes it: %v", app.Attributes.Name, err)
		}
	}
}

func isTestName(name string) bool {
	return strings.HasPrefix(strings.ToLower(name), testAccPrefix)
}

// sweepEach deletes every item whose name has the test prefix and reports
// all failures together, so one stuck resource does not hide the others.
func sweepEach[T any](items []T, name func(T) string, del func(T) error) error {
	var errs []string
	for _, it := range items {
		if !isTestName(name(it)) {
			continue
		}
		if err := del(it); err != nil && !client.IsNotFound(err) {
			errs = append(errs, fmt.Sprintf("%s: %v", name(it), err))
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("sweep failed for %d resource(s):\n%s", len(errs), strings.Join(errs, "\n"))
	}
	return nil
}

// withoutSharedIDs drops every cluster whose ID appears more than once in the
// whole listing, before anything is filtered by name. The API gives a
// Serverless Postgres restore the same ID as the cluster it was restored
// from, and a request for that ID reaches the source: sweeping a test restore
// by its ID would delete the source's databases and the source itself, which
// may be a real cluster. Neither is swept; a test restore left behind has to
// be deleted in the dashboard.
func withoutSharedIDs(clusters []client.DatabaseClusterData) []client.DatabaseClusterData {
	count := map[string]int{}
	for _, c := range clusters {
		count[c.ID]++
	}
	var out []client.DatabaseClusterData
	for _, c := range clusters {
		if count[c.ID] > 1 {
			log.Printf("[WARN] not sweeping database cluster %q: another cluster shares its ID %s", c.Attributes.Name, c.ID)
			continue
		}
		out = append(out, c)
	}
	return out
}

// testRecordName is a DNS record's name relative to the test domain, which
// is what has to start with the test prefix for the record to be swept. It
// is empty for the domain itself and for a name outside it, which are never
// swept.
func testRecordName(fqdn, domain string) string {
	rel, _ := strings.CutSuffix(fqdn, "."+domain)
	if rel == fqdn {
		return ""
	}
	return rel
}

// testOrganizationDomain returns the domain the tests add DNS records and
// subdomains to, the only one swept, since the organization's other domains may
// serve live sites. It returns nil when there is none to sweep: without the
// variable, or without access to the domains (a 404 for an organization that
// can't manage them through the API, a 403 for a token without the permission),
// the tests could not have added anything either.
func testOrganizationDomain(ctx context.Context, c *client.Client) (*client.OrganizationDomainData, error) {
	name := strings.ToLower(os.Getenv("LARAVEL_CLOUD_TEST_ORGANIZATION_DOMAIN"))
	if name == "" {
		log.Printf("[INFO] not sweeping organization domains: LARAVEL_CLOUD_TEST_ORGANIZATION_DOMAIN is not set")
		return nil, nil
	}
	domains, err := c.ListOrganizationDomains(ctx, map[string]string{"name": name})
	if client.IsNotFound(err) || client.IsForbidden(err) {
		log.Printf("[WARN] not sweeping organization domains: they can't be listed: %v", err)
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	for _, d := range domains {
		if d.Attributes.Name == name {
			return &d, nil
		}
	}
	return nil, nil
}

func init() {
	ctx := context.Background()

	// Applications go first: deleting one deletes its environments,
	// instances and domains, and releases the resources attached to them.
	resource.AddTestSweepers("laravel_cloud_application", &resource.Sweeper{
		Name: "laravel_cloud_application",
		F: func(string) error {
			c := testAccClient()
			apps, err := c.ListApplications(ctx, nil)
			if err != nil {
				return err
			}
			return sweepEach(apps,
				func(a client.ApplicationData) string { return a.Attributes.Name },
				func(a client.ApplicationData) error { return c.DeleteApplication(ctx, a.ID) })
		},
	})

	resource.AddTestSweepers("laravel_cloud_websocket_server", &resource.Sweeper{
		Name:         "laravel_cloud_websocket_server",
		Dependencies: []string{"laravel_cloud_application"},
		F: func(string) error {
			c := testAccClient()
			servers, err := c.ListWebsocketServers(ctx)
			if err != nil {
				return err
			}
			return sweepEach(servers,
				func(s client.WebsocketServerData) string { return s.Attributes.Name },
				func(s client.WebsocketServerData) error { return c.DeleteWebsocketServer(ctx, s.ID) })
		},
	})

	resource.AddTestSweepers("laravel_cloud_cache", &resource.Sweeper{
		Name:         "laravel_cloud_cache",
		Dependencies: []string{"laravel_cloud_application"},
		F: func(string) error {
			c := testAccClient()
			caches, err := c.ListCaches(ctx, nil)
			if err != nil {
				return err
			}
			return sweepEach(caches,
				func(x client.CacheData) string { return x.Attributes.Name },
				func(x client.CacheData) error { return c.DeleteCache(ctx, x.ID) })
		},
	})

	resource.AddTestSweepers("laravel_cloud_storage_bucket", &resource.Sweeper{
		Name:         "laravel_cloud_storage_bucket",
		Dependencies: []string{"laravel_cloud_application"},
		F: func(string) error {
			c := testAccClient()
			buckets, err := c.ListStorageBuckets(ctx, nil)
			if err != nil {
				return err
			}
			return sweepEach(buckets,
				func(b client.StorageBucketData) string { return b.Attributes.Name },
				// The API refuses to delete a bucket that still has keys.
				func(b client.StorageBucketData) error {
					keys, err := c.ListStorageBucketKeys(ctx, b.ID)
					if err != nil {
						return err
					}
					for _, k := range keys {
						if err := c.DeleteStorageBucketKey(ctx, k.ID); err != nil && !client.IsNotFound(err) {
							return err
						}
					}
					return c.DeleteStorageBucket(ctx, b.ID)
				})
		},
	})

	// Database users are named with the prefix in underscores, since
	// usernames may not contain dashes. They are looked for in every cluster,
	// not only test clusters, because a test may add one to any cluster; only
	// prefixed users are deleted. Serverless Postgres has no database users,
	// and the superuser cannot be deleted.
	resource.AddTestSweepers("laravel_cloud_database_user", &resource.Sweeper{
		Name:         "laravel_cloud_database_user",
		Dependencies: []string{"laravel_cloud_application"},
		F: func(string) error {
			c := testAccClient()
			clusters, err := c.ListDatabaseClusters(ctx, nil)
			if err != nil {
				return err
			}
			var errs []string
			for _, d := range withoutSharedIDs(clusters) {
				if strings.HasPrefix(d.Attributes.DBType, "neon_serverless_postgres") {
					continue
				}
				users, err := c.ListDatabaseUsers(ctx, d.ID)
				if err != nil {
					if !client.IsNotFound(err) {
						errs = append(errs, fmt.Sprintf("%s: %v", d.Attributes.Name, err))
					}
					continue
				}
				err = sweepEach(users,
					func(u client.DatabaseUserData) string {
						if u.Attributes.Type == "superuser" {
							return ""
						}
						return strings.ReplaceAll(u.Attributes.Username, "_", "-")
					},
					func(u client.DatabaseUserData) error { return c.DeleteDatabaseUser(ctx, d.ID, u.ID) })
				if err != nil {
					errs = append(errs, err.Error())
				}
			}
			if len(errs) > 0 {
				return fmt.Errorf("%s", strings.Join(errs, "\n"))
			}
			return nil
		},
	})

	// A cluster cannot be deleted while it still holds databases, so its
	// databases go first. A cluster that is still busy fails here and is
	// picked up by the next sweep.
	resource.AddTestSweepers("laravel_cloud_database_cluster", &resource.Sweeper{
		Name:         "laravel_cloud_database_cluster",
		Dependencies: []string{"laravel_cloud_application", "laravel_cloud_database_user"},
		F: func(string) error {
			c := testAccClient()
			clusters, err := c.ListDatabaseClusters(ctx, nil)
			if err != nil {
				return err
			}
			return sweepEach(withoutSharedIDs(clusters),
				func(d client.DatabaseClusterData) string { return d.Attributes.Name },
				func(d client.DatabaseClusterData) error {
					dbs, err := c.ListDatabases(ctx, d.ID)
					if err != nil {
						return err
					}
					for _, db := range dbs {
						if err := c.DeleteDatabase(ctx, d.ID, db.ID); err != nil && !client.IsNotFound(err) {
							return err
						}
					}
					return c.DeleteDatabaseCluster(ctx, d.ID)
				})
		},
	})

	// Secret keys are environment variable names, so the prefix is
	// upper-cased with an underscore.
	resource.AddTestSweepers("laravel_cloud_secret", &resource.Sweeper{
		Name:         "laravel_cloud_secret",
		Dependencies: []string{"laravel_cloud_application"},
		F: func(string) error {
			c := testAccClient()
			secrets, err := c.ListSecrets(ctx)
			if err != nil {
				return err
			}
			return sweepEach(secrets,
				func(s client.SecretData) string {
					return strings.ReplaceAll(strings.ToLower(s.Attributes.Key), "_", "-")
				},
				func(s client.SecretData) error { return c.DeleteSecret(ctx, s.ID) })
		},
	})
	// DNS records and subdomains are swept only from the test domain, the one
	// domain the tests add them to. One is swept when its name relative to that
	// domain starts with the prefix; the domain's own records never are, even
	// on a domain whose name starts with the prefix.
	resource.AddTestSweepers("laravel_cloud_dns_record", &resource.Sweeper{
		Name: "laravel_cloud_dns_record",
		F: func(string) error {
			c := testAccClient()
			d, err := testOrganizationDomain(ctx, c)
			if d == nil || err != nil {
				return err
			}
			records, err := c.ListDNSRecords(ctx, d.ID)
			if err != nil {
				return err
			}
			return sweepEach(records,
				func(r client.DNSRecordData) string { return testRecordName(r.Attributes.Name, d.Attributes.Name) },
				func(r client.DNSRecordData) error { return c.DeleteDNSRecord(ctx, d.ID, r.ID) })
		},
	})
	// A subdomain can't be deleted while it is its environment's primary
	// domain, so the environments go first, with their application.
	resource.AddTestSweepers("laravel_cloud_organization_subdomain", &resource.Sweeper{
		Name:         "laravel_cloud_organization_subdomain",
		Dependencies: []string{"laravel_cloud_application"},
		F: func(string) error {
			c := testAccClient()
			d, err := testOrganizationDomain(ctx, c)
			if d == nil || err != nil {
				return err
			}
			subdomains, err := c.ListOrganizationSubdomains(ctx, d.ID)
			if err != nil {
				return err
			}
			return sweepEach(subdomains,
				func(s client.OrganizationSubdomainData) string {
					return testRecordName(s.Attributes.Name, d.Attributes.Name)
				},
				func(s client.OrganizationSubdomainData) error { return c.DeleteOrganizationSubdomain(ctx, d.ID, s.ID) })
		},
	})
	// Edge network rules sit in the rulesets of every dedicated edge
	// network, which belong to live sites; only prefixed rules are deleted.
	resource.AddTestSweepers("laravel_cloud_edge_network_rule", &resource.Sweeper{
		Name: "laravel_cloud_edge_network_rule",
		F: func(string) error {
			c := testAccClient()
			networks, err := c.ListEdgeNetworks(ctx, nil)
			if err != nil {
				return err
			}
			var errs []string
			for _, n := range networks {
				if n.Attributes.TenancyType != "dedicated" {
					continue
				}
				for _, ruleset := range []string{"firewall", "rate_limit", "cache"} {
					rules, err := c.ListEdgeNetworkRules(ctx, n.ID, ruleset)
					if err == nil {
						err = sweepEach(rules,
							func(r client.EdgeNetworkRuleData) string { return r.Attributes.Name },
							func(r client.EdgeNetworkRuleData) error {
								return client.RetryOnConflict(ctx, edgeRuleBusyAttempts, edgeRuleBusyInterval, func() error {
									return c.DeleteEdgeNetworkRule(ctx, n.ID, ruleset, r.ID)
								}, client.IsRulesetBusy)
							})
					}
					if err != nil {
						errs = append(errs, fmt.Sprintf("%s %s: %v", n.ID, ruleset, err))
					}
				}
			}
			if len(errs) > 0 {
				return fmt.Errorf("%s", strings.Join(errs, "\n"))
			}
			return nil
		},
	})
}
