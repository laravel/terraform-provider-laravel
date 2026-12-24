package provider

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

// The data sources previously had no plan-level coverage at all: nothing drove
// a real terraform plan through their Read methods or checked the shape of what
// landed in state. They were also the one surface the example configs could not
// exercise, because every one of them needs a live API token.
//
// These tests run each data source against the in-memory fake, whose payloads
// are modelled on real captured responses.

func TestOrganizationDataSourcePlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	runDataSourcePlan(t, baseURL, `data "laravel_cloud_organization" "current" {}`,
		[]statecheck.StateCheck{
			statecheck.ExpectKnownValue("data.laravel_cloud_organization.current",
				tfjsonpath.New("name"), knownvalue.StringExact("Acme")),
			statecheck.ExpectKnownValue("data.laravel_cloud_organization.current",
				tfjsonpath.New("slug"), knownvalue.StringExact("acme")),
		})
}

// TestRegionsDataSourcePlan also pins the field naming: the API property is
// "region", not "name", and reading the wrong one yields empty strings.
func TestRegionsDataSourcePlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	runDataSourcePlan(t, baseURL, `data "laravel_cloud_regions" "all" {}`,
		[]statecheck.StateCheck{
			statecheck.ExpectKnownValue("data.laravel_cloud_regions.all",
				tfjsonpath.New("regions").AtSliceIndex(0).AtMapKey("name"),
				knownvalue.StringExact("us-east-2")),
			statecheck.ExpectKnownValue("data.laravel_cloud_regions.all",
				tfjsonpath.New("regions").AtSliceIndex(0).AtMapKey("label"),
				knownvalue.StringExact("Ohio")),
		})
}

// TestInstanceSizesDataSourcePlan covers the two things this data source got
// wrong: managed-queue sizes were dropped entirely, and their cpu_count is
// fractional, which an integer attribute cannot represent.
func TestInstanceSizesDataSourcePlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	runDataSourcePlan(t, baseURL, `data "laravel_cloud_instance_sizes" "all" {}`,
		[]statecheck.StateCheck{
			// Both classes are surfaced, tagged so they can be told apart.
			statecheck.ExpectKnownValue("data.laravel_cloud_instance_sizes.all",
				tfjsonpath.New("sizes"), knownvalue.ListSizeExact(2)),
			statecheck.ExpectKnownValue("data.laravel_cloud_instance_sizes.all",
				tfjsonpath.New("sizes").AtSliceIndex(0).AtMapKey("instance_class"),
				knownvalue.StringExact("general")),
			statecheck.ExpectKnownValue("data.laravel_cloud_instance_sizes.all",
				tfjsonpath.New("sizes").AtSliceIndex(1).AtMapKey("instance_class"),
				knownvalue.StringExact("managed_queue")),
			statecheck.ExpectKnownValue("data.laravel_cloud_instance_sizes.all",
				tfjsonpath.New("sizes").AtSliceIndex(1).AtMapKey("cpu_count"),
				knownvalue.Float64Exact(0.0625)),
		})
}

// TestDatabaseTypesDataSourcePlan pins versions, which is what a caller needs
// to populate the required version argument on a cluster.
func TestDatabaseTypesDataSourcePlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	runDataSourcePlan(t, baseURL, `data "laravel_cloud_database_types" "all" {}`,
		[]statecheck.StateCheck{
			statecheck.ExpectKnownValue("data.laravel_cloud_database_types.all",
				tfjsonpath.New("types").AtSliceIndex(0).AtMapKey("type"),
				knownvalue.StringExact("laravel_mysql")),
			statecheck.ExpectKnownValue("data.laravel_cloud_database_types.all",
				tfjsonpath.New("types").AtSliceIndex(0).AtMapKey("versions"),
				knownvalue.ListExact([]knownvalue.Check{knownvalue.StringExact("8.4")})),
			// Sizes are mined out of config_schema.
			statecheck.ExpectKnownValue("data.laravel_cloud_database_types.all",
				tfjsonpath.New("types").AtSliceIndex(0).AtMapKey("sizes"),
				knownvalue.ListSizeExact(2)),
			// A retired identifier reports no versions, and an absent
			// config_schema must normalise to an empty list, not null.
			statecheck.ExpectKnownValue("data.laravel_cloud_database_types.all",
				tfjsonpath.New("types").AtSliceIndex(1).AtMapKey("sizes"),
				knownvalue.ListSizeExact(0)),
		})
}

func TestCacheTypesDataSourcePlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	runDataSourcePlan(t, baseURL, `data "laravel_cloud_cache_types" "all" {}`,
		[]statecheck.StateCheck{
			statecheck.ExpectKnownValue("data.laravel_cloud_cache_types.all",
				tfjsonpath.New("types").AtSliceIndex(0).AtMapKey("type"),
				knownvalue.StringExact("laravel_valkey")),
			statecheck.ExpectKnownValue("data.laravel_cloud_cache_types.all",
				tfjsonpath.New("types").AtSliceIndex(0).AtMapKey("supports_hibernation"),
				knownvalue.Bool(true)),
			statecheck.ExpectKnownValue("data.laravel_cloud_cache_types.all",
				tfjsonpath.New("types").AtSliceIndex(1).AtMapKey("supports_eviction_policy"),
				knownvalue.Bool(false)),
			// Only some sizes of a type that can scale to zero accept it.
			statecheck.ExpectKnownValue("data.laravel_cloud_cache_types.all",
				tfjsonpath.New("types").AtSliceIndex(0).AtMapKey("sizes"),
				knownvalue.ListExact([]knownvalue.Check{
					knownvalue.ObjectExact(map[string]knownvalue.Check{
						"value": knownvalue.StringExact("valkey-flex-250mb"), "label": knownvalue.StringExact("250 MB"),
						"supports_hibernation": knownvalue.Bool(true),
					}),
					knownvalue.ObjectExact(map[string]knownvalue.Check{
						"value": knownvalue.StringExact("valkey-pro.250mb"), "label": knownvalue.StringExact("250 MB"),
						"supports_hibernation": knownvalue.Bool(false),
					}),
				})),
		})
}

// TestDedicatedClustersDataSourcePlan covers the filters, which the API
// matches as substrings, and the empty-collection case, which must produce an
// empty list rather than a null one. A nil Go slice decodes to a null
// Terraform list, and length()/for_each over null is a hard error. The list is
// oldest first, which is neither the order the API returns nor ID order.
func TestDedicatedClustersDataSourcePlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	const ds = "data.laravel_cloud_dedicated_clusters"
	runDataSourcePlan(t, baseURL, `
data "laravel_cloud_dedicated_clusters" "all" {}

data "laravel_cloud_dedicated_clusters" "databases" {
  region = "us-east-2"
  type   = "rds"
  status = "active"
}

data "laravel_cloud_dedicated_clusters" "none" {
  region = "eu-west-1"
}
`,
		[]statecheck.StateCheck{
			statecheck.ExpectKnownValue(ds+".all", tfjsonpath.New("clusters"), knownvalue.ListExact([]knownvalue.Check{
				knownvalue.ObjectPartial(map[string]knownvalue.Check{"id": knownvalue.StringExact("cluster-0002")}),
				knownvalue.ObjectPartial(map[string]knownvalue.Check{"id": knownvalue.StringExact("cluster-0001")}),
			})),
			statecheck.ExpectKnownValue(ds+".databases", tfjsonpath.New("clusters"), knownvalue.ListSizeExact(1)),
			statecheck.ExpectKnownValue(ds+".databases",
				tfjsonpath.New("clusters").AtSliceIndex(0).AtMapKey("type"), knownvalue.StringExact("rds-databases")),
			statecheck.ExpectKnownValue(ds+".none", tfjsonpath.New("clusters"), knownvalue.ListSizeExact(0)),
		})
}

// TestDatabaseClustersDataSourcePlan covers the name, type, region and status
// filters, a filter that matches nothing, every attribute read back, and the
// list oldest first, which is not the order the API returns, nor name or ID
// order.
func TestDatabaseClustersDataSourcePlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	shop := seedDatabaseCluster(t, baseURL, client.CreateDatabaseClusterRequest{
		Name: "shop-mysql", Type: "laravel_mysql", Version: "8.4", Region: "us-east-2",
	})
	postgres := seedDatabaseCluster(t, baseURL, client.CreateDatabaseClusterRequest{
		Name: "shop-postgres", Type: "neon_serverless_postgres", Version: "17", Region: "eu-west-1",
	})
	dedicated := "dedicated-1"
	blog := seedDatabaseCluster(t, baseURL, client.CreateDatabaseClusterRequest{
		Name: "blog-mysql", Type: "aws_rds_mysql", Version: "8.0", Region: "us-east-2", ClusterID: &dedicated,
	})
	f.mu.Lock()
	f.objects[clusterType][blog.ID]["status"] = "creating"
	f.objects[clusterType][blog.ID]["created_at"] = "2026-01-01T09:00:00.000000Z"
	f.objects[clusterType][postgres.ID]["created_at"] = "2026-01-02T09:00:00.000000Z"
	f.objects[clusterType][shop.ID]["created_at"] = "2026-01-03T09:00:00.000000Z"
	f.mu.Unlock()

	const ds = "data.laravel_cloud_database_clusters"
	runDataSourcePlan(t, baseURL, `
data "laravel_cloud_database_clusters" "all" {}

data "laravel_cloud_database_clusters" "creating" {
  status = "creating"
}

data "laravel_cloud_database_clusters" "shops" {
  name = "shop"
}

data "laravel_cloud_database_clusters" "shop" {
  name   = "shop-mysql"
  region = "us-east-2"
  status = "available"
}

data "laravel_cloud_database_clusters" "rds" {
  type = "rds"
}

data "laravel_cloud_database_clusters" "none" {
  region = "ap-southeast-1"
}
`,
		[]statecheck.StateCheck{
			statecheck.ExpectKnownValue(ds+".all", tfjsonpath.New("clusters"), knownvalue.ListExact([]knownvalue.Check{
				knownvalue.ObjectPartial(map[string]knownvalue.Check{"name": knownvalue.StringExact("blog-mysql")}),
				knownvalue.ObjectPartial(map[string]knownvalue.Check{"name": knownvalue.StringExact("shop-postgres")}),
				knownvalue.ObjectPartial(map[string]knownvalue.Check{"name": knownvalue.StringExact("shop-mysql")}),
			})),
			statecheck.ExpectKnownValue(ds+".creating", tfjsonpath.New("clusters"), knownvalue.ListExact([]knownvalue.Check{
				knownvalue.ObjectPartial(map[string]knownvalue.Check{"name": knownvalue.StringExact("blog-mysql")}),
			})),
			statecheck.ExpectKnownValue(ds+".shops", tfjsonpath.New("clusters"), knownvalue.ListSizeExact(2)),
			statecheck.ExpectKnownValue(ds+".shop", tfjsonpath.New("clusters"), knownvalue.ListExact([]knownvalue.Check{
				knownvalue.ObjectExact(map[string]knownvalue.Check{
					"id":         knownvalue.StringExact(shop.ID),
					"name":       knownvalue.StringExact("shop-mysql"),
					"type":       knownvalue.StringExact("laravel_mysql"),
					"version":    knownvalue.StringExact("8.4"),
					"status":     knownvalue.StringExact("available"),
					"region":     knownvalue.StringExact("us-east-2"),
					"cluster_id": knownvalue.Null(),
					"hostname":   knownvalue.StringExact("db.test.local"),
					"port":       knownvalue.Int64Exact(3306),
					"created_at": knownvalue.StringExact("2026-01-03T09:00:00.000000Z"),
				}),
			})),
			statecheck.ExpectKnownValue(ds+".rds", tfjsonpath.New("clusters"), knownvalue.ListSizeExact(1)),
			statecheck.ExpectKnownValue(ds+".rds",
				tfjsonpath.New("clusters").AtSliceIndex(0).AtMapKey("cluster_id"), knownvalue.StringExact("dedicated-1")),
			statecheck.ExpectKnownValue(ds+".none", tfjsonpath.New("clusters"), knownvalue.ListSizeExact(0)),
		})
}

// TestDatabaseClustersDataSourceSharedIDPlan covers a restored Serverless
// Postgres cluster, which the API lists under its source's ID. Its id must be
// null, even when the name filter leaves the source out of the list, so that
// it cannot be passed on to change the source. Neither cluster has a creation
// time and both share an ID, so only the name orders them, whichever order the
// API lists them in.
func TestDatabaseClustersDataSourceSharedIDPlan(t *testing.T) {
	for _, reversed := range []bool{false, true} {
		t.Run(fmt.Sprintf("reversed=%t", reversed), func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			f.mu.Lock()
			f.listReversed = reversed
			f.mu.Unlock()
			source := seedDatabaseCluster(t, baseURL, client.CreateDatabaseClusterRequest{
				Name: "shop-postgres", Type: "neon_serverless_postgres", Version: "17", Region: "us-east-2",
			})
			c := client.NewClient("test-token", client.WithBaseURL(baseURL))
			// A new cluster refuses a restore as busy until it is available.
			var err error
			for range clusterCreatingRefusals + 1 {
				if _, err = c.CreateDatabaseRestore(t.Context(), source.ID, client.CreateDatabaseRestoreRequest{Name: "shop-postgres-restored"}); err == nil {
					break
				}
			}
			if err != nil {
				t.Fatalf("restoring database cluster: %v", err)
			}

			const ds = "data.laravel_cloud_database_clusters"
			runDataSourcePlan(t, baseURL, `
data "laravel_cloud_database_clusters" "restored" {
  name = "restored"
}

data "laravel_cloud_database_clusters" "both" {
  name = "shop-postgres"
}
`,
				[]statecheck.StateCheck{
					statecheck.ExpectKnownValue(ds+".restored", tfjsonpath.New("clusters"), knownvalue.ListExact([]knownvalue.Check{
						knownvalue.ObjectPartial(map[string]knownvalue.Check{
							"id": knownvalue.Null(), "name": knownvalue.StringExact("shop-postgres-restored"),
						}),
					})),
					statecheck.ExpectKnownValue(ds+".both", tfjsonpath.New("clusters"), knownvalue.ListExact([]knownvalue.Check{
						knownvalue.ObjectPartial(map[string]knownvalue.Check{
							"id": knownvalue.StringExact(source.ID), "name": knownvalue.StringExact("shop-postgres"),
						}),
						knownvalue.ObjectPartial(map[string]knownvalue.Check{
							"id": knownvalue.Null(), "name": knownvalue.StringExact("shop-postgres-restored"),
						}),
					})),
				})
		})
	}
}

// seedDatabaseCluster creates a database cluster in the fake API.
func seedDatabaseCluster(t *testing.T, baseURL string, req client.CreateDatabaseClusterRequest) *client.DatabaseClusterData {
	t.Helper()
	c := client.NewClient("test-token", client.WithBaseURL(baseURL))
	if req.Config == nil {
		req.Config = map[string]any{}
	}
	cluster, err := c.CreateDatabaseCluster(t.Context(), req)
	if err != nil {
		t.Fatalf("creating database cluster %s: %v", req.Name, err)
	}
	return cluster
}

// TestDatabasesDataSourcePlan covers a cluster's databases read under its own
// ID only, the name filter, which the provider applies because the API has
// none, a filter that matches nothing, every attribute read back, and the list
// oldest first, which is not the order the API returns, nor name or ID order.
func TestDatabasesDataSourcePlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	shop := seedDatabaseCluster(t, baseURL, client.CreateDatabaseClusterRequest{
		Name: "shop", Type: "laravel_mysql", Version: "8.4", Region: "us-east-2",
	})
	blog := seedDatabaseCluster(t, baseURL, client.CreateDatabaseClusterRequest{
		Name: "blog", Type: "laravel_mysql", Version: "8.4", Region: "us-east-2",
	})
	f.mu.Lock()
	// Replace the databases the clusters came with, to know every ID and date.
	for _, id := range slices.Concat(f.children["database:"+shop.ID], f.children["database:"+blog.ID]) {
		delete(f.objects["database"], id)
	}
	f.children["database:"+shop.ID] = []string{"db-schema-101", "db-schema-102", "db-schema-103"}
	f.children["database:"+blog.ID] = []string{"db-schema-104"}
	f.objects["database"]["db-schema-101"] = map[string]any{
		"name": "orders", "status": "available", "created_at": "2026-01-03T09:00:00.000000Z",
	}
	f.objects["database"]["db-schema-102"] = map[string]any{
		"name": "orders_archive", "status": "creating", "created_at": "2026-01-01T09:00:00.000000Z",
	}
	f.objects["database"]["db-schema-103"] = map[string]any{
		"name": "main", "status": "available", "created_at": "2026-01-02T09:00:00.000000Z",
	}
	f.objects["database"]["db-schema-104"] = map[string]any{
		"name": "orders", "status": "available", "created_at": "2026-01-01T09:00:00.000000Z",
	}
	f.mu.Unlock()

	const ds = "data.laravel_cloud_databases"
	runDataSourcePlan(t, baseURL, fmt.Sprintf(`
data "laravel_cloud_databases" "all" {
  cluster_id = %[1]q
}

data "laravel_cloud_databases" "orders" {
  cluster_id = %[1]q
  name       = "Orders"
}

data "laravel_cloud_databases" "blog" {
  cluster_id = %[2]q
}

data "laravel_cloud_databases" "none" {
  cluster_id = %[1]q
  name       = "billing"
}
`, shop.ID, blog.ID),
		[]statecheck.StateCheck{
			statecheck.ExpectKnownValue(ds+".all", tfjsonpath.New("id"), knownvalue.StringExact(shop.ID)),
			statecheck.ExpectKnownValue(ds+".all", tfjsonpath.New("databases"), knownvalue.ListExact([]knownvalue.Check{
				knownvalue.ObjectPartial(map[string]knownvalue.Check{"name": knownvalue.StringExact("orders_archive")}),
				knownvalue.ObjectPartial(map[string]knownvalue.Check{"name": knownvalue.StringExact("main")}),
				knownvalue.ObjectPartial(map[string]knownvalue.Check{"name": knownvalue.StringExact("orders")}),
			})),
			statecheck.ExpectKnownValue(ds+".orders", tfjsonpath.New("databases"), knownvalue.ListExact([]knownvalue.Check{
				knownvalue.ObjectExact(map[string]knownvalue.Check{
					"id":         knownvalue.StringExact("db-schema-102"),
					"name":       knownvalue.StringExact("orders_archive"),
					"status":     knownvalue.StringExact("creating"),
					"created_at": knownvalue.StringExact("2026-01-01T09:00:00.000000Z"),
				}),
				knownvalue.ObjectPartial(map[string]knownvalue.Check{"id": knownvalue.StringExact("db-schema-101")}),
			})),
			statecheck.ExpectKnownValue(ds+".blog", tfjsonpath.New("databases"), knownvalue.ListExact([]knownvalue.Check{
				knownvalue.ObjectPartial(map[string]knownvalue.Check{"id": knownvalue.StringExact("db-schema-104")}),
			})),
			statecheck.ExpectKnownValue(ds+".none", tfjsonpath.New("databases"), knownvalue.ListSizeExact(0)),
		})
}

// TestCachesDataSourcePlan covers the type, region and status filters, which
// the API applies, and the name filter, which the provider applies because the
// API has none. It also covers a filter that matches nothing, a cache without
// a hostname, every attribute read back, and the list oldest first, which is
// not the order the API returns, nor name or ID order.
func TestCachesDataSourcePlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	shop := seedCache(t, baseURL, client.CreateCacheRequest{
		Name: "shop-cache", Type: "laravel_valkey", Region: "us-east-2", Size: "valkey-pro.250mb", IsPublic: true,
	})
	sessions := seedCache(t, baseURL, client.CreateCacheRequest{
		Name: "shop-sessions", Type: "laravel_valkey", Region: "eu-west-1", Size: "valkey-pro.250mb",
	})
	dedicated := "dedicated-1"
	blog := seedCache(t, baseURL, client.CreateCacheRequest{
		Name: "blog-cache", Type: "aws_elasticache_redis", Region: "us-east-2", Size: "elasticache.cache.t4g.micro",
		ClusterID: &dedicated,
	})
	f.mu.Lock()
	f.objects["cache"][shop.ID]["status"] = "available"
	f.objects["cache"][sessions.ID]["status"] = "available"
	f.objects["cache"][blog.ID]["created_at"] = "2026-01-01T09:00:00.000000Z"
	f.objects["cache"][sessions.ID]["created_at"] = "2026-01-02T09:00:00.000000Z"
	f.objects["cache"][shop.ID]["created_at"] = "2026-01-03T09:00:00.000000Z"
	f.mu.Unlock()

	const ds = "data.laravel_cloud_caches"
	runDataSourcePlan(t, baseURL, `
data "laravel_cloud_caches" "all" {}

data "laravel_cloud_caches" "creating" {
  status = "creating"
}

data "laravel_cloud_caches" "shops" {
  name = "Shop"
}

data "laravel_cloud_caches" "shop" {
  name   = "shop"
  region = "us-east-2"
  status = "available"
}

data "laravel_cloud_caches" "elasticache" {
  type = "elasticache"
}

data "laravel_cloud_caches" "none" {
  name = "billing"
}
`,
		[]statecheck.StateCheck{
			statecheck.ExpectKnownValue(ds+".all", tfjsonpath.New("caches"), knownvalue.ListExact([]knownvalue.Check{
				knownvalue.ObjectPartial(map[string]knownvalue.Check{"name": knownvalue.StringExact("blog-cache")}),
				knownvalue.ObjectPartial(map[string]knownvalue.Check{"name": knownvalue.StringExact("shop-sessions")}),
				knownvalue.ObjectPartial(map[string]knownvalue.Check{"name": knownvalue.StringExact("shop-cache")}),
			})),
			statecheck.ExpectKnownValue(ds+".creating", tfjsonpath.New("caches"), knownvalue.ListExact([]knownvalue.Check{
				knownvalue.ObjectPartial(map[string]knownvalue.Check{"name": knownvalue.StringExact("blog-cache")}),
			})),
			statecheck.ExpectKnownValue(ds+".shops", tfjsonpath.New("caches"), knownvalue.ListSizeExact(2)),
			// ObjectExact also proves that no credentials are read.
			statecheck.ExpectKnownValue(ds+".shop", tfjsonpath.New("caches"), knownvalue.ListExact([]knownvalue.Check{
				knownvalue.ObjectExact(map[string]knownvalue.Check{
					"id":         knownvalue.StringExact(shop.ID),
					"name":       knownvalue.StringExact("shop-cache"),
					"type":       knownvalue.StringExact("laravel_valkey"),
					"size":       knownvalue.StringExact("valkey-pro.250mb"),
					"status":     knownvalue.StringExact("available"),
					"region":     knownvalue.StringExact("us-east-2"),
					"cluster_id": knownvalue.Null(),
					"is_public":  knownvalue.Bool(true),
					"hostname":   knownvalue.StringExact("cache.test.local"),
					"port":       knownvalue.Int64Exact(6379),
					"created_at": knownvalue.StringExact("2026-01-03T09:00:00.000000Z"),
				}),
			})),
			statecheck.ExpectKnownValue(ds+".elasticache", tfjsonpath.New("caches"), knownvalue.ListExact([]knownvalue.Check{
				knownvalue.ObjectPartial(map[string]knownvalue.Check{
					"id":         knownvalue.StringExact(blog.ID),
					"cluster_id": knownvalue.StringExact("dedicated-1"),
					"hostname":   knownvalue.Null(),
				}),
			})),
			statecheck.ExpectKnownValue(ds+".none", tfjsonpath.New("caches"), knownvalue.ListSizeExact(0)),
		})
}

func seedCache(t *testing.T, baseURL string, req client.CreateCacheRequest) *client.CacheData {
	t.Helper()
	c := client.NewClient("test-token", client.WithBaseURL(baseURL))
	cache, err := c.CreateCache(t.Context(), req)
	if err != nil {
		t.Fatalf("creating cache %s: %v", req.Name, err)
	}
	return cache
}

// TestStorageBucketsDataSourcePlan covers the type, status and visibility
// filters, which the API applies, and the name filter, which the provider
// applies because the API has none. It also covers a filter that matches
// nothing, a bucket without URLs, every attribute read back, and the list
// oldest first, which is not the order the API returns, nor name or ID order.
func TestStorageBucketsDataSourcePlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	hint := "weur"
	uploads := seedStorageBucket(t, baseURL, client.CreateStorageBucketRequest{
		Name: "shop-uploads", Visibility: "public", Jurisdiction: "default", LocationHint: &hint,
	})
	invoices := seedStorageBucket(t, baseURL, client.CreateStorageBucketRequest{
		Name: "shop-invoices", Visibility: "private", Jurisdiction: "eu",
	})
	backups := seedStorageBucket(t, baseURL, client.CreateStorageBucketRequest{
		Name: "backups", Visibility: "private", Jurisdiction: "default",
	})
	f.mu.Lock()
	f.objects["storage_bucket"][uploads.ID]["endpoint"] = "https://s3.test.local"
	f.objects["storage_bucket"][uploads.ID]["url"] = "https://uploads.test.local"
	f.objects["storage_bucket"][backups.ID]["status"] = "creating"
	f.objects["storage_bucket"][backups.ID]["created_at"] = "2026-01-01T09:00:00.000000Z"
	f.objects["storage_bucket"][invoices.ID]["created_at"] = "2026-01-02T09:00:00.000000Z"
	f.objects["storage_bucket"][uploads.ID]["created_at"] = "2026-01-03T09:00:00.000000Z"
	f.mu.Unlock()

	const ds = "data.laravel_cloud_storage_buckets"
	runDataSourcePlan(t, baseURL, `
data "laravel_cloud_storage_buckets" "all" {}

data "laravel_cloud_storage_buckets" "creating" {
  status = "creating"
}

data "laravel_cloud_storage_buckets" "shops" {
  name = "Shop"
  type = "r2"
}

data "laravel_cloud_storage_buckets" "public" {
  visibility = "public"
}

data "laravel_cloud_storage_buckets" "other_type" {
  type = "no-such-type"
}

data "laravel_cloud_storage_buckets" "none" {
  name = "billing"
}
`,
		[]statecheck.StateCheck{
			statecheck.ExpectKnownValue(ds+".all", tfjsonpath.New("buckets"), knownvalue.ListExact([]knownvalue.Check{
				knownvalue.ObjectPartial(map[string]knownvalue.Check{"name": knownvalue.StringExact("backups")}),
				knownvalue.ObjectPartial(map[string]knownvalue.Check{"name": knownvalue.StringExact("shop-invoices")}),
				knownvalue.ObjectPartial(map[string]knownvalue.Check{"name": knownvalue.StringExact("shop-uploads")}),
			})),
			statecheck.ExpectKnownValue(ds+".creating", tfjsonpath.New("buckets"), knownvalue.ListExact([]knownvalue.Check{
				knownvalue.ObjectPartial(map[string]knownvalue.Check{"name": knownvalue.StringExact("backups")}),
			})),
			statecheck.ExpectKnownValue(ds+".shops", tfjsonpath.New("buckets"), knownvalue.ListExact([]knownvalue.Check{
				knownvalue.ObjectPartial(map[string]knownvalue.Check{
					"id":           knownvalue.StringExact(invoices.ID),
					"jurisdiction": knownvalue.StringExact("eu"),
					"endpoint":     knownvalue.Null(),
					"url":          knownvalue.Null(),
				}),
				knownvalue.ObjectPartial(map[string]knownvalue.Check{"id": knownvalue.StringExact(uploads.ID)}),
			})),
			statecheck.ExpectKnownValue(ds+".public", tfjsonpath.New("buckets"), knownvalue.ListExact([]knownvalue.Check{
				knownvalue.ObjectExact(map[string]knownvalue.Check{
					"id":            knownvalue.StringExact(uploads.ID),
					"name":          knownvalue.StringExact("shop-uploads"),
					"type":          knownvalue.StringExact("cloudflare_r2"),
					"status":        knownvalue.StringExact("available"),
					"visibility":    knownvalue.StringExact("public"),
					"jurisdiction":  knownvalue.StringExact("default"),
					"location_hint": knownvalue.StringExact("weur"),
					"endpoint":      knownvalue.StringExact("https://s3.test.local"),
					"url":           knownvalue.StringExact("https://uploads.test.local"),
					"created_at":    knownvalue.StringExact("2026-01-03T09:00:00.000000Z"),
				}),
			})),
			statecheck.ExpectKnownValue(ds+".other_type", tfjsonpath.New("buckets"), knownvalue.ListSizeExact(0)),
			statecheck.ExpectKnownValue(ds+".none", tfjsonpath.New("buckets"), knownvalue.ListSizeExact(0)),
		})
}

// TestStorageBucketKeysDataSourcePlan covers a bucket's keys read under its own
// ID only, two keys with the same name, which the API allows, the name filter,
// which the provider applies because the API has none, a filter that matches
// nothing, every attribute read back, and the list oldest first, which is not
// the order the API returns, nor name or ID order.
func TestStorageBucketKeysDataSourcePlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	uploads := seedStorageBucket(t, baseURL, client.CreateStorageBucketRequest{
		Name: "uploads", Visibility: "private", Jurisdiction: "default",
	})
	backups := seedStorageBucket(t, baseURL, client.CreateStorageBucketRequest{
		Name: "backups", Visibility: "private", Jurisdiction: "default",
	})
	key := func(name, permission, createdAt string) map[string]any {
		return map[string]any{
			"name": name, "permission": permission, "created_at": createdAt,
			"access_key_id": "AKIATEST0002", "access_key_secret": "listed-key-secret",
		}
	}
	f.mu.Lock()
	// Replace the keys the buckets came with, to know every ID and date.
	for _, id := range slices.Concat(f.children["storage_bucket_key:"+uploads.ID], f.children["storage_bucket_key:"+backups.ID]) {
		delete(f.objects["storage_bucket_key"], id)
	}
	f.children["storage_bucket_key:"+uploads.ID] = []string{"key-101", "key-102", "key-103"}
	f.children["storage_bucket_key:"+backups.ID] = []string{"key-104"}
	f.objects["storage_bucket_key"]["key-101"] = key("app", "read_write", "2026-01-03T09:00:00.000000Z")
	f.objects["storage_bucket_key"]["key-102"] = key("app", "read_only", "2026-01-01T09:00:00.000000Z")
	f.objects["storage_bucket_key"]["key-103"] = key("reports", "read_only", "2026-01-02T09:00:00.000000Z")
	f.objects["storage_bucket_key"]["key-104"] = key("app", "read_write", "2026-01-01T09:00:00.000000Z")
	f.mu.Unlock()

	const ds = "data.laravel_cloud_storage_bucket_keys"
	runDataSourcePlan(t, baseURL, fmt.Sprintf(`
data "laravel_cloud_storage_bucket_keys" "all" {
  bucket_id = %[1]q
}

data "laravel_cloud_storage_bucket_keys" "app" {
  bucket_id = %[1]q
  name      = "App"
}

data "laravel_cloud_storage_bucket_keys" "backups" {
  bucket_id = %[2]q
}

data "laravel_cloud_storage_bucket_keys" "none" {
  bucket_id = %[1]q
  name      = "billing"
}
`, uploads.ID, backups.ID),
		[]statecheck.StateCheck{
			statecheck.ExpectKnownValue(ds+".all", tfjsonpath.New("id"), knownvalue.StringExact(uploads.ID)),
			statecheck.ExpectKnownValue(ds+".all", tfjsonpath.New("keys"), knownvalue.ListExact([]knownvalue.Check{
				knownvalue.ObjectPartial(map[string]knownvalue.Check{"id": knownvalue.StringExact("key-102")}),
				knownvalue.ObjectPartial(map[string]knownvalue.Check{"id": knownvalue.StringExact("key-103")}),
				knownvalue.ObjectPartial(map[string]knownvalue.Check{"id": knownvalue.StringExact("key-101")}),
			})),
			// ObjectExact also proves that no credentials are read.
			statecheck.ExpectKnownValue(ds+".app", tfjsonpath.New("keys"), knownvalue.ListExact([]knownvalue.Check{
				knownvalue.ObjectExact(map[string]knownvalue.Check{
					"id":         knownvalue.StringExact("key-102"),
					"name":       knownvalue.StringExact("app"),
					"permission": knownvalue.StringExact("read_only"),
					"created_at": knownvalue.StringExact("2026-01-01T09:00:00.000000Z"),
				}),
				knownvalue.ObjectPartial(map[string]knownvalue.Check{
					"id":         knownvalue.StringExact("key-101"),
					"permission": knownvalue.StringExact("read_write"),
				}),
			})),
			statecheck.ExpectKnownValue(ds+".backups", tfjsonpath.New("keys"), knownvalue.ListExact([]knownvalue.Check{
				knownvalue.ObjectPartial(map[string]knownvalue.Check{"id": knownvalue.StringExact("key-104")}),
			})),
			statecheck.ExpectKnownValue(ds+".none", tfjsonpath.New("keys"), knownvalue.ListSizeExact(0)),
		})
}

// seedStorageBucket creates a bucket, which always comes with a key.
func seedStorageBucket(t *testing.T, baseURL string, req client.CreateStorageBucketRequest) *client.StorageBucketData {
	t.Helper()
	req.KeyName, req.KeyPermission = "initial", "read_write"
	c := client.NewClient("test-token", client.WithBaseURL(baseURL))
	bucket, err := c.CreateStorageBucket(t.Context(), req)
	if err != nil {
		t.Fatalf("creating storage bucket %s: %v", req.Name, err)
	}
	return bucket
}

// TestEdgeNetworksDataSourcePlan covers the filters and the list oldest first,
// which is not the order the API returns, nor name or ID order.
func TestEdgeNetworksDataSourcePlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	const ds = "data.laravel_cloud_edge_networks"
	runDataSourcePlan(t, baseURL, `
data "laravel_cloud_edge_networks" "all" {}

data "laravel_cloud_edge_networks" "demo" {
  domain = "acme-demo"
  status = "available"
}

data "laravel_cloud_edge_networks" "none" {
  name = "nothing-matches"
}
`,
		[]statecheck.StateCheck{
			statecheck.ExpectKnownValue(ds+".all", tfjsonpath.New("edge_networks"), knownvalue.ListExact([]knownvalue.Check{
				knownvalue.ObjectPartial(map[string]knownvalue.Check{
					"name": knownvalue.StringExact("Laravel Cloud shared zone"), "tenancy_type": knownvalue.StringExact("shared"),
				}),
				knownvalue.ObjectPartial(map[string]knownvalue.Check{
					"name": knownvalue.StringExact("acme-staging.cloud"), "tenancy_type": knownvalue.StringExact("dedicated"),
				}),
				knownvalue.ObjectPartial(map[string]knownvalue.Check{
					"name": knownvalue.StringExact("acme-demo.cloud"), "tenancy_type": knownvalue.StringExact("dedicated"),
				}),
			})),
			statecheck.ExpectKnownValue(ds+".demo", tfjsonpath.New("edge_networks"), knownvalue.ListSizeExact(1)),
			statecheck.ExpectKnownValue(ds+".demo",
				tfjsonpath.New("edge_networks").AtSliceIndex(0).AtMapKey("id"), knownvalue.StringExact("edgenet-0002")),
			statecheck.ExpectKnownValue(ds+".none", tfjsonpath.New("edge_networks"), knownvalue.ListSizeExact(0)),
		})
}

// TestApplicationsDataSourcePlan covers the name, region and slug filters,
// default_environment_id, which the list reports only when it asks for the
// defaultEnvironment relationship, and the list oldest first, which is not the
// order the API returns, nor name or ID order.
func TestApplicationsDataSourcePlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	shop := seedApplication(t, baseURL, "shop", "us-east-2")
	admin := seedApplication(t, baseURL, "shop-admin", "eu-west-1")
	blog := seedApplication(t, baseURL, "blog", "us-east-2")
	f.mu.Lock()
	f.apps[admin.ID].Attributes.CreatedAt = ptr("2026-01-01T09:00:00.000000Z")
	f.apps[blog.ID].Attributes.CreatedAt = ptr("2026-01-02T09:00:00.000000Z")
	f.apps[shop.ID].Attributes.CreatedAt = ptr("2026-01-03T09:00:00.000000Z")
	f.mu.Unlock()

	const ds = "data.laravel_cloud_applications"
	runDataSourcePlan(t, baseURL, `
data "laravel_cloud_applications" "all" {}

data "laravel_cloud_applications" "shops" {
  name = "shop"
}

data "laravel_cloud_applications" "shop" {
  name   = "shop"
  region = "us-east-2"
}

data "laravel_cloud_applications" "blog" {
  slug = "blog"
}

data "laravel_cloud_applications" "none" {
  region = "ap-southeast-1"
}
`,
		[]statecheck.StateCheck{
			statecheck.ExpectKnownValue(ds+".all", tfjsonpath.New("applications"), knownvalue.ListExact([]knownvalue.Check{
				knownvalue.ObjectPartial(map[string]knownvalue.Check{"name": knownvalue.StringExact("shop-admin")}),
				knownvalue.ObjectPartial(map[string]knownvalue.Check{"name": knownvalue.StringExact("blog")}),
				knownvalue.ObjectPartial(map[string]knownvalue.Check{"name": knownvalue.StringExact("shop")}),
			})),
			statecheck.ExpectKnownValue(ds+".shops", tfjsonpath.New("applications"), knownvalue.ListSizeExact(2)),
			statecheck.ExpectKnownValue(ds+".shop", tfjsonpath.New("applications"), knownvalue.ListExact([]knownvalue.Check{
				knownvalue.ObjectExact(map[string]knownvalue.Check{
					"id":                           knownvalue.StringExact(shop.ID),
					"name":                         knownvalue.StringExact("shop"),
					"slug":                         knownvalue.StringExact("shop"),
					"region":                       knownvalue.StringExact("us-east-2"),
					"repository":                   knownvalue.StringExact("acme/shop"),
					"repository_default_branch":    knownvalue.StringExact("main"),
					"source_control_provider_type": knownvalue.StringExact("github"),
					"root_directory":               knownvalue.Null(),
					"default_environment_id":       knownvalue.StringExact(shop.Relationships.DefaultEnvironment.RelatedID()),
					"framework":                    knownvalue.StringExact("laravel"),
					"language":                     knownvalue.StringExact("php"),
					"created_at":                   knownvalue.StringExact("2026-01-03T09:00:00.000000Z"),
				}),
			})),
			statecheck.ExpectKnownValue(ds+".blog", tfjsonpath.New("applications"), knownvalue.ListSizeExact(1)),
			statecheck.ExpectKnownValue(ds+".blog",
				tfjsonpath.New("applications").AtSliceIndex(0).AtMapKey("name"), knownvalue.StringExact("blog")),
			statecheck.ExpectKnownValue(ds+".none", tfjsonpath.New("applications"), knownvalue.ListSizeExact(0)),
		})
}

// TestEnvironmentsDataSourcePlan covers listing one application's
// environments, the name, slug and status filters, and the list oldest first,
// which is not the order the API returns, nor name or ID order.
func TestEnvironmentsDataSourcePlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	shop := seedApplication(t, baseURL, "shop", "us-east-2")
	seedApplication(t, baseURL, "blog", "us-east-2")
	c := client.NewClient("test-token", client.WithBaseURL(baseURL))
	staging, err := c.CreateEnvironment(t.Context(), shop.ID, client.CreateEnvironmentRequest{Name: "staging", Branch: "develop"})
	if err != nil {
		t.Fatalf("creating the staging environment: %v", err)
	}
	demo, err := c.CreateEnvironment(t.Context(), shop.ID, client.CreateEnvironmentRequest{Name: "demo", Branch: "demo"})
	if err != nil {
		t.Fatalf("creating the demo environment: %v", err)
	}
	f.mu.Lock()
	f.envs[staging.ID].Attributes.CreatedAt = ptr("2026-01-01T09:00:00.000000Z")
	f.envs[demo.ID].Attributes.CreatedAt = ptr("2026-01-02T09:00:00.000000Z")
	f.envs[shop.Relationships.DefaultEnvironment.RelatedID()].Attributes.CreatedAt = ptr("2026-01-03T09:00:00.000000Z")
	f.mu.Unlock()

	const ds = "data.laravel_cloud_environments"
	runDataSourcePlan(t, baseURL, fmt.Sprintf(`
data "laravel_cloud_environments" "all" {
  application_id = %[1]q
}

data "laravel_cloud_environments" "staging" {
  application_id = %[1]q
  name           = "stag"
}

data "laravel_cloud_environments" "production" {
  application_id = %[1]q
  slug           = "production"
  status         = "active"
}

data "laravel_cloud_environments" "none" {
  application_id = %[1]q
  status         = "stopped"
}
`, shop.ID),
		[]statecheck.StateCheck{
			statecheck.ExpectKnownValue(ds+".all", tfjsonpath.New("id"), knownvalue.StringExact(shop.ID)),
			// The other application's production environment is not listed.
			statecheck.ExpectKnownValue(ds+".all", tfjsonpath.New("environments"), knownvalue.ListExact([]knownvalue.Check{
				knownvalue.ObjectPartial(map[string]knownvalue.Check{"name": knownvalue.StringExact("staging")}),
				knownvalue.ObjectPartial(map[string]knownvalue.Check{"name": knownvalue.StringExact("demo")}),
				knownvalue.ObjectPartial(map[string]knownvalue.Check{"name": knownvalue.StringExact("production")}),
			})),
			statecheck.ExpectKnownValue(ds+".staging", tfjsonpath.New("environments"), knownvalue.ListExact([]knownvalue.Check{
				knownvalue.ObjectExact(map[string]knownvalue.Check{
					"id":                  knownvalue.StringExact(staging.ID),
					"name":                knownvalue.StringExact("staging"),
					"slug":                knownvalue.StringExact("staging"),
					"display_name":        knownvalue.StringExact("staging"),
					"status":              knownvalue.StringExact("active"),
					"cluster_id":          knownvalue.Null(),
					"php_major_version":   knownvalue.StringExact("8.4"),
					"node_version":        knownvalue.StringExact("20"),
					"vanity_hostname":     knownvalue.StringExact(ptrValue(staging.Attributes.VanityDomain)),
					"framework":           knownvalue.StringExact("laravel"),
					"language":            knownvalue.StringExact("php"),
					"uses_push_to_deploy": knownvalue.Bool(false),
					"created_at":          knownvalue.StringExact("2026-01-01T09:00:00.000000Z"),
				}),
			})),
			statecheck.ExpectKnownValue(ds+".production", tfjsonpath.New("environments"), knownvalue.ListSizeExact(1)),
			statecheck.ExpectKnownValue(ds+".production",
				tfjsonpath.New("environments").AtSliceIndex(0).AtMapKey("id"),
				knownvalue.StringExact(shop.Relationships.DefaultEnvironment.RelatedID())),
			statecheck.ExpectKnownValue(ds+".none", tfjsonpath.New("environments"), knownvalue.ListSizeExact(0)),
		})
}

// seedApplication creates an application on the fake, outside Terraform, as
// one made in the dashboard would be.
func seedApplication(t *testing.T, baseURL, name, region string) *client.ApplicationData {
	t.Helper()
	c := client.NewClient("test-token", client.WithBaseURL(baseURL))
	app, err := c.CreateApplication(t.Context(), client.CreateApplicationRequest{
		Name: name, Repository: "acme/" + name, Region: region,
	})
	if err != nil {
		t.Fatalf("creating application %s: %v", name, err)
	}
	// The create response carries no relationships; the read reports the
	// default environment.
	app, err = c.GetApplication(t.Context(), app.ID)
	if err != nil {
		t.Fatalf("reading application %s: %v", name, err)
	}
	return app
}

func TestWebsocketServerTypesDataSourcePlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	const ds = "data.laravel_cloud_websocket_server_types.all"
	runDataSourcePlan(t, baseURL, `data "laravel_cloud_websocket_server_types" "all" {}`,
		[]statecheck.StateCheck{
			statecheck.ExpectKnownValue(ds, tfjsonpath.New("types").AtSliceIndex(0).AtMapKey("type"), knownvalue.StringExact("reverb")),
			statecheck.ExpectKnownValue(ds, tfjsonpath.New("types").AtSliceIndex(0).AtMapKey("regions"),
				knownvalue.ListExact([]knownvalue.Check{knownvalue.StringExact("us-east-1"), knownvalue.StringExact("us-east-2")})),
			// A tier the plan does not include is listed, marked unavailable.
			statecheck.ExpectKnownValue(ds, tfjsonpath.New("types").AtSliceIndex(0).AtMapKey("max_connections").AtSliceIndex(2),
				knownvalue.ObjectExact(map[string]knownvalue.Check{
					"value": knownvalue.Int64Exact(10000), "label": knownvalue.StringExact("10,000"),
					"available": knownvalue.Bool(false),
				})),
		})
}

// TestDatabasePresetsDataSourcePlan checks that type and region reach the
// API and that each preset's config is kept as the JSON the API returned.
func TestDatabasePresetsDataSourcePlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	const ds = "data.laravel_cloud_database_presets.mysql"
	runDataSourcePlan(t, baseURL, `
data "laravel_cloud_database_presets" "mysql" {
  type   = "laravel_mysql"
  region = "us-east-2"
}
`,
		[]statecheck.StateCheck{
			statecheck.ExpectKnownValue(ds, tfjsonpath.New("presets"), knownvalue.ListSizeExact(2)),
			statecheck.ExpectKnownValue(ds, tfjsonpath.New("presets").AtSliceIndex(1).AtMapKey("key"), knownvalue.StringExact("prod")),
			statecheck.ExpectKnownValue(ds, tfjsonpath.New("presets").AtSliceIndex(1).AtMapKey("config"),
				knownvalue.StringFunc(func(v string) error {
					var config map[string]any
					if err := json.Unmarshal([]byte(v), &config); err != nil {
						return err
					}
					if config["size"] != "mysql-flex-2gb" {
						return fmt.Errorf("config %s does not have size mysql-flex-2gb", v)
					}
					return nil
				})),
		})
}

func TestResendDomainsDataSourcePlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	const ds = "data.laravel_cloud_resend_domains.all"
	records := tfjsonpath.New("domains").AtSliceIndex(0).AtMapKey("records")
	runDataSourcePlan(t, baseURL, `data "laravel_cloud_resend_domains" "all" {}`,
		[]statecheck.StateCheck{
			statecheck.ExpectKnownValue(ds, tfjsonpath.New("domains").AtSliceIndex(0).AtMapKey("name"), knownvalue.StringExact("mail.example.com")),
			statecheck.ExpectKnownValue(ds, tfjsonpath.New("domains").AtSliceIndex(0).AtMapKey("status"), knownvalue.StringExact("verified")),
			// Only MX records carry a priority.
			statecheck.ExpectKnownValue(ds, records.AtSliceIndex(0).AtMapKey("priority"), knownvalue.Null()),
			statecheck.ExpectKnownValue(ds, records.AtSliceIndex(1).AtMapKey("priority"), knownvalue.Int64Exact(10)),
		})
}

// TestResendReusableKeysDataSourcePlan lists the keys of the other
// environments, once each, and never the environment's own.
func TestResendReusableKeysDataSourcePlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	for id, key := range map[string]string{"env-a": "shared", "env-b": "shared", "env-c": "own", "env-d": ""} {
		env := &client.EnvironmentData{ID: id, Type: "environments"}
		if key != "" {
			env.Attributes.Resend = &client.EnvironmentResend{KeyName: key}
		}
		f.envs[id] = env
	}

	const ds = "data.laravel_cloud_resend_reusable_keys.c"
	runDataSourcePlan(t, baseURL, `
data "laravel_cloud_resend_reusable_keys" "c" {
  environment_id = "env-c"
}`,
		[]statecheck.StateCheck{
			statecheck.ExpectKnownValue(ds, tfjsonpath.New("keys"), knownvalue.ListExact([]knownvalue.Check{
				knownvalue.ObjectExact(map[string]knownvalue.Check{
					"id": knownvalue.StringExact("rkey-shared"), "name": knownvalue.StringExact("shared"),
					"environment_count": knownvalue.Int64Exact(2),
				}),
			})),
		})
}

// TestIPAddressesDataSourcePlan covers both shapes of the /ip route: the
// region-keyed object, and the flat form returned when region is passed. The
// addresses are flattened and sorted so the list does not churn between plans.
func TestIPAddressesDataSourcePlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)

	runDataSourcePlan(t, baseURL, `data "laravel_cloud_ip_addresses" "all" {}`,
		[]statecheck.StateCheck{
			statecheck.ExpectKnownValue("data.laravel_cloud_ip_addresses.all",
				tfjsonpath.New("ip_addresses"), knownvalue.ListSizeExact(3)),
		})

	_, baseURL2 := newFakeCloud(t)
	runDataSourcePlan(t, baseURL2, `
data "laravel_cloud_ip_addresses" "one" {
  region = "us-east-1"
}`,
		[]statecheck.StateCheck{
			statecheck.ExpectKnownValue("data.laravel_cloud_ip_addresses.one",
				tfjsonpath.New("ip_addresses"), knownvalue.ListSizeExact(2)),
		})
}

// runDataSourcePlan applies a data-source-only config and then re-plans it,
// which must be empty -- a data source that churns between reads causes a
// perpetual diff in every configuration that depends on it.
func runDataSourcePlan(t *testing.T, baseURL, body string, checks []statecheck.StateCheck) {
	t.Helper()

	config := fmt.Sprintf(`
provider "laravel" {
  token    = "test-token"
  base_url = %[1]q
}
%[2]s
`, baseURL, body)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:            config,
				ConfigStateChecks: checks,
			},
			{
				Config:   config,
				PlanOnly: true,
			},
		},
	})
}
