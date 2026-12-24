package provider

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

// TestAccDataSources_listsAndFilters reads the data sources
// against the live API, and the region/type/status and name/domain/status
// filters on the dedicated cluster and edge network lists. The reusable
// Resend keys need an environment, so the test creates an application with a
// staging environment, which the application and environment lists then find.
func TestAccDataSources_listsAndFilters(t *testing.T) {
	name := testAccName()

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "laravel_cloud_application" "test" {
  name       = %[1]q
  repository = %[2]q
  region     = "us-east-2"
}

resource "laravel_cloud_environment" "test" {
  application_id = laravel_cloud_application.test.id
  name           = "staging"
  branch         = %[3]q
}

# The slug and the environment are known only after apply, so both lists are
# read once the application and its staging environment exist.
data "laravel_cloud_applications" "test" {
  slug   = laravel_cloud_application.test.slug
  region = "us-east-2"
}

data "laravel_cloud_environments" "staging" {
  application_id = laravel_cloud_application.test.id
  name           = laravel_cloud_environment.test.name
}

data "laravel_cloud_websocket_server_types" "all" {}

data "laravel_cloud_database_presets" "mysql" {
  type   = "laravel_mysql"
  region = "us-east-2"
}

data "laravel_cloud_resend_domains" "all" {}

data "laravel_cloud_resend_reusable_keys" "staging" {
  environment_id = laravel_cloud_environment.test.id
}

data "laravel_cloud_dedicated_clusters" "all" {}

data "laravel_cloud_dedicated_clusters" "filtered" {
  region = "us-east-2"
  status = "active"
}

data "laravel_cloud_dedicated_clusters" "none" {
  type = "tfacc-no-such-type"
}

data "laravel_cloud_edge_networks" "shared" {
  domain = "laravel.cloud"
  status = "available"
}

data "laravel_cloud_edge_networks" "none" {
  name = "tfacc-no-such-network"
}
`, name, testAccRepository(), testAccBranch()),
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccCheckListFiltered("data.laravel_cloud_applications.test", "applications", map[string]string{
						"region": "us-east-2",
					}),
					resource.TestCheckTypeSetElemNestedAttrs("data.laravel_cloud_applications.test", "applications.*",
						map[string]string{"name": name, "region": "us-east-2"}),
					testAccCheckListFiltered("data.laravel_cloud_environments.staging", "environments", map[string]string{
						"name": "staging",
					}),
					resource.TestCheckTypeSetElemNestedAttrs("data.laravel_cloud_environments.staging", "environments.*",
						map[string]string{"name": "staging"}),
					resource.TestCheckTypeSetElemAttrPair("data.laravel_cloud_environments.staging", "environments.*.id",
						"laravel_cloud_environment.test", "id"),

					resource.TestCheckResourceAttr("data.laravel_cloud_websocket_server_types.all", "types.0.type", "reverb"),
					resource.TestCheckResourceAttrSet("data.laravel_cloud_websocket_server_types.all", "types.0.max_connections.0.value"),

					resource.TestCheckResourceAttrSet("data.laravel_cloud_database_presets.mysql", "presets.0.key"),
					resource.TestCheckResourceAttrWith("data.laravel_cloud_database_presets.mysql", "presets.0.config",
						func(v string) error {
							if !strings.Contains(v, `"size"`) {
								return fmt.Errorf("config %s has no size", v)
							}
							return nil
						}),

					// An organization without sending domains or other
					// environments with Resend gets empty lists, not null.
					resource.TestCheckResourceAttrSet("data.laravel_cloud_resend_domains.all", "domains.#"),
					resource.TestCheckResourceAttrSet("data.laravel_cloud_resend_reusable_keys.staging", "keys.#"),

					testAccCheckListFiltered("data.laravel_cloud_dedicated_clusters.filtered", "clusters", map[string]string{
						"region": "us-east-2", "status": "active",
					}),
					testAccCheckFilterNarrows("data.laravel_cloud_dedicated_clusters.all", "data.laravel_cloud_dedicated_clusters.filtered", "clusters"),
					resource.TestCheckResourceAttr("data.laravel_cloud_dedicated_clusters.none", "clusters.#", "0"),

					testAccCheckListFiltered("data.laravel_cloud_edge_networks.shared", "edge_networks", map[string]string{
						"domain": "laravel.cloud", "status": "available",
					}),
					resource.TestCheckTypeSetElemNestedAttrs("data.laravel_cloud_edge_networks.shared", "edge_networks.*",
						map[string]string{"domain": "laravel.cloud", "tenancy_type": "shared"}),
					resource.TestCheckResourceAttr("data.laravel_cloud_edge_networks.none", "edge_networks.#", "0"),
				),
			},
		},
	})
}

// TestAccDatabaseClustersDataSource_filters creates a cluster and finds it by
// name, type and region. Serverless Postgres is used because it provisions in
// seconds. The status filter is left to the plan test: the cluster can still
// be provisioning when the data source reads it. A database created in the
// cluster is then found by name among the cluster's databases.
func TestAccDatabaseClustersDataSource_filters(t *testing.T) {
	name := testAccName()

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "laravel_cloud_database_cluster" "test" {
  name          = %[1]q
  type          = "neon_serverless_postgres"
  version       = "17"
  region        = "us-east-2"
  force_destroy = true
  config = jsonencode({
    cu_min          = 0.25
    cu_max          = 0.25
    suspend_seconds = 300
    retention_days  = 1
  })
}

data "laravel_cloud_database_clusters" "test" {
  name   = laravel_cloud_database_cluster.test.name
  type   = "neon"
  region = "us-east-2"
}

data "laravel_cloud_database_clusters" "none" {
  name = "tfacc-no-such-cluster"
}

resource "laravel_cloud_database" "app" {
  cluster_id = laravel_cloud_database_cluster.test.id
  name       = "app_db"
}

data "laravel_cloud_databases" "app" {
  cluster_id = laravel_cloud_database_cluster.test.id
  name       = laravel_cloud_database.app.name
}

data "laravel_cloud_databases" "none" {
  cluster_id = laravel_cloud_database_cluster.test.id
  name       = "tfacc-no-such-database"
}
`, name),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.laravel_cloud_database_clusters.test", "clusters.#", "1"),
					resource.TestCheckResourceAttrPair("data.laravel_cloud_database_clusters.test", "clusters.0.id",
						"laravel_cloud_database_cluster.test", "id"),
					resource.TestCheckResourceAttr("data.laravel_cloud_database_clusters.test", "clusters.0.name", name),
					resource.TestCheckResourceAttr("data.laravel_cloud_database_clusters.test", "clusters.0.type", "neon_serverless_postgres"),
					resource.TestCheckResourceAttr("data.laravel_cloud_database_clusters.test", "clusters.0.version", "17"),
					resource.TestCheckResourceAttr("data.laravel_cloud_database_clusters.test", "clusters.0.region", "us-east-2"),
					resource.TestCheckResourceAttrSet("data.laravel_cloud_database_clusters.test", "clusters.0.status"),
					resource.TestCheckNoResourceAttr("data.laravel_cloud_database_clusters.test", "clusters.0.cluster_id"),
					resource.TestCheckResourceAttrSet("data.laravel_cloud_database_clusters.test", "clusters.0.hostname"),
					resource.TestCheckResourceAttr("data.laravel_cloud_database_clusters.test", "clusters.0.port", "5432"),
					resource.TestCheckResourceAttr("data.laravel_cloud_database_clusters.none", "clusters.#", "0"),

					resource.TestCheckResourceAttr("data.laravel_cloud_databases.app", "databases.#", "1"),
					resource.TestCheckResourceAttrPair("data.laravel_cloud_databases.app", "databases.0.id",
						"laravel_cloud_database.app", "id"),
					resource.TestCheckResourceAttr("data.laravel_cloud_databases.app", "databases.0.name", "app_db"),
					resource.TestCheckResourceAttrSet("data.laravel_cloud_databases.app", "databases.0.status"),
					resource.TestCheckResourceAttrSet("data.laravel_cloud_databases.app", "databases.0.created_at"),
					resource.TestCheckResourceAttr("data.laravel_cloud_databases.none", "databases.#", "0"),
				),
			},
		},
	})
}

// TestAccCachesDataSource_filters creates a cache and finds it by name, type
// and region. The status filter is left to the plan test: the cache can still
// be provisioning when the data source reads it.
func TestAccCachesDataSource_filters(t *testing.T) {
	name := testAccName()

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccCacheConfig(name) + `
data "laravel_cloud_caches" "test" {
  name   = laravel_cloud_cache.test.name
  type   = "valkey"
  region = "us-east-2"
}

data "laravel_cloud_caches" "other_region" {
  name   = laravel_cloud_cache.test.name
  region = "eu-west-1"
}

data "laravel_cloud_caches" "none" {
  name = "tfacc-no-such-cache"
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.laravel_cloud_caches.test", "caches.#", "1"),
					resource.TestCheckResourceAttrPair("data.laravel_cloud_caches.test", "caches.0.id",
						"laravel_cloud_cache.test", "id"),
					resource.TestCheckResourceAttr("data.laravel_cloud_caches.test", "caches.0.name", name),
					resource.TestCheckResourceAttr("data.laravel_cloud_caches.test", "caches.0.type", "laravel_valkey"),
					resource.TestCheckResourceAttr("data.laravel_cloud_caches.test", "caches.0.size", "valkey-pro.250mb"),
					resource.TestCheckResourceAttr("data.laravel_cloud_caches.test", "caches.0.region", "us-east-2"),
					resource.TestCheckResourceAttr("data.laravel_cloud_caches.test", "caches.0.is_public", "false"),
					resource.TestCheckResourceAttrSet("data.laravel_cloud_caches.test", "caches.0.status"),
					resource.TestCheckNoResourceAttr("data.laravel_cloud_caches.test", "caches.0.cluster_id"),
					resource.TestCheckResourceAttrPair("data.laravel_cloud_caches.test", "caches.0.hostname",
						"laravel_cloud_cache.test", "connection_details.hostname"),
					resource.TestCheckResourceAttrPair("data.laravel_cloud_caches.test", "caches.0.port",
						"laravel_cloud_cache.test", "connection_details.port"),
					resource.TestCheckResourceAttr("data.laravel_cloud_caches.other_region", "caches.#", "0"),
					resource.TestCheckResourceAttr("data.laravel_cloud_caches.none", "caches.#", "0"),
				),
			},
		},
	})
}

// TestAccStorageBucketsDataSource_filters creates a bucket with a second key,
// finds the bucket by name and visibility, and finds the key by name among the
// bucket's keys.
func TestAccStorageBucketsDataSource_filters(t *testing.T) {
	name := testAccName()

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccStorageBucketKeyResourceConfig(name, name+"-reader", "read_only") + `
data "laravel_cloud_storage_buckets" "test" {
  name       = laravel_cloud_storage_bucket.test.name
  type       = "r2"
  visibility = "private"
}

data "laravel_cloud_storage_buckets" "public" {
  name       = laravel_cloud_storage_bucket.test.name
  visibility = "public"
}

data "laravel_cloud_storage_buckets" "none" {
  name = "tfacc-no-such-bucket"
}

data "laravel_cloud_storage_bucket_keys" "all" {
  bucket_id  = laravel_cloud_storage_bucket.test.id
  depends_on = [laravel_cloud_storage_bucket_key.test]
}

data "laravel_cloud_storage_bucket_keys" "reader" {
  bucket_id = laravel_cloud_storage_bucket.test.id
  name      = laravel_cloud_storage_bucket_key.test.name
}

data "laravel_cloud_storage_bucket_keys" "none" {
  bucket_id = laravel_cloud_storage_bucket.test.id
  name      = "tfacc-no-such-key"
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.laravel_cloud_storage_buckets.test", "buckets.#", "1"),
					resource.TestCheckResourceAttrPair("data.laravel_cloud_storage_buckets.test", "buckets.0.id",
						"laravel_cloud_storage_bucket.test", "id"),
					resource.TestCheckResourceAttr("data.laravel_cloud_storage_buckets.test", "buckets.0.name", name),
					resource.TestCheckResourceAttr("data.laravel_cloud_storage_buckets.test", "buckets.0.type", "cloudflare_r2"),
					resource.TestCheckResourceAttr("data.laravel_cloud_storage_buckets.test", "buckets.0.visibility", "private"),
					resource.TestCheckResourceAttr("data.laravel_cloud_storage_buckets.test", "buckets.0.jurisdiction", "default"),
					resource.TestCheckResourceAttrPair("data.laravel_cloud_storage_buckets.test", "buckets.0.location_hint",
						"laravel_cloud_storage_bucket.test", "location_hint"),
					resource.TestCheckResourceAttrSet("data.laravel_cloud_storage_buckets.test", "buckets.0.status"),
					resource.TestCheckResourceAttrSet("data.laravel_cloud_storage_buckets.test", "buckets.0.created_at"),
					resource.TestCheckResourceAttr("data.laravel_cloud_storage_buckets.public", "buckets.#", "0"),
					resource.TestCheckResourceAttr("data.laravel_cloud_storage_buckets.none", "buckets.#", "0"),

					resource.TestCheckResourceAttr("data.laravel_cloud_storage_bucket_keys.all", "keys.#", "2"),
					resource.TestCheckResourceAttr("data.laravel_cloud_storage_bucket_keys.reader", "keys.#", "1"),
					resource.TestCheckResourceAttrPair("data.laravel_cloud_storage_bucket_keys.reader", "keys.0.id",
						"laravel_cloud_storage_bucket_key.test", "id"),
					resource.TestCheckResourceAttr("data.laravel_cloud_storage_bucket_keys.reader", "keys.0.name", name+"-reader"),
					resource.TestCheckResourceAttr("data.laravel_cloud_storage_bucket_keys.reader", "keys.0.permission", "read_only"),
					resource.TestCheckResourceAttrSet("data.laravel_cloud_storage_bucket_keys.reader", "keys.0.created_at"),
					resource.TestCheckResourceAttr("data.laravel_cloud_storage_bucket_keys.none", "keys.#", "0"),
				),
			},
		},
	})
}

// TestAccDataSources_catalogs reads the data sources that list what Laravel
// Cloud offers. They create nothing, so the test only checks that each answers
// with the values the other acceptance tests rely on, and that the region
// filter on the IP addresses works: the filtered list is exactly what the
// unfiltered API response lists for that region, which fails if the filter is
// ignored wherever Laravel Cloud has more than one region.
func TestAccDataSources_catalogs(t *testing.T) {
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
data "laravel_cloud_regions" "all" {}

data "laravel_cloud_cache_types" "all" {}

data "laravel_cloud_database_types" "all" {}

data "laravel_cloud_instance_sizes" "all" {}

data "laravel_cloud_ip_addresses" "all" {}

data "laravel_cloud_ip_addresses" "use2" {
  region = "us-east-2"
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckTypeSetElemNestedAttrs("data.laravel_cloud_regions.all", "regions.*",
						map[string]string{"name": "us-east-2"}),
					resource.TestCheckResourceAttrSet("data.laravel_cloud_regions.all", "regions.0.label"),

					resource.TestCheckTypeSetElemNestedAttrs("data.laravel_cloud_cache_types.all", "types.*",
						map[string]string{"type": "laravel_valkey"}),
					resource.TestCheckResourceAttrSet("data.laravel_cloud_cache_types.all", "types.0.sizes.0.value"),

					resource.TestCheckTypeSetElemNestedAttrs("data.laravel_cloud_database_types.all", "types.*",
						map[string]string{"type": "laravel_mysql"}),
					resource.TestCheckTypeSetElemNestedAttrs("data.laravel_cloud_database_types.all", "types.*",
						map[string]string{"type": "neon_serverless_postgres"}),

					resource.TestCheckTypeSetElemNestedAttrs("data.laravel_cloud_instance_sizes.all", "sizes.*",
						map[string]string{"name": "flex-512mb", "instance_class": "general"}),
					resource.TestCheckResourceAttrSet("data.laravel_cloud_instance_sizes.all", "sizes.0.memory_mib"),

					testAccCheckListNotEmpty("data.laravel_cloud_ip_addresses.use2", "ip_addresses"),
					testAccCheckListSubset("data.laravel_cloud_ip_addresses.use2", "data.laravel_cloud_ip_addresses.all", "ip_addresses"),
					testAccCheckRegionIPAddresses("data.laravel_cloud_ip_addresses.use2", "us-east-2"),
				),
			},
		},
	})
}

// testAccCheckListNotEmpty checks that a data source's list has an item.
func testAccCheckListNotEmpty(addr, list string) resource.TestCheckFunc {
	return resource.TestCheckResourceAttrWith(addr, list+".#", func(v string) error {
		if n, err := strconv.Atoi(v); err != nil || n == 0 {
			return fmt.Errorf("%s: %s is empty", addr, list)
		}
		return nil
	})
}

// testAccListItems reads a data source's list of strings from state.
func testAccListItems(s *terraform.State, addr, list string) ([]string, error) {
	rs, ok := s.RootModule().Resources[addr]
	if !ok {
		return nil, fmt.Errorf("%s not found in state", addr)
	}
	n, _ := strconv.Atoi(rs.Primary.Attributes[list+".#"])
	out := make([]string, n)
	for i := range out {
		out[i] = rs.Primary.Attributes[fmt.Sprintf("%s.%d", list, i)]
	}
	return out, nil
}

// testAccCheckListSubset checks that every item of one data source's list of
// strings is in another's.
func testAccCheckListSubset(subAddr, allAddr, list string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		sub, err := testAccListItems(s, subAddr, list)
		if err != nil {
			return err
		}
		all, err := testAccListItems(s, allAddr, list)
		if err != nil {
			return err
		}
		for _, v := range sub {
			if !slices.Contains(all, v) {
				return fmt.Errorf("%s lists %q, which %s does not", subAddr, v, allAddr)
			}
		}
		return nil
	}
}

// testAccCheckRegionIPAddresses checks that an IP addresses data source
// filtered to a region lists exactly what the unfiltered API response lists
// for that region. The unfiltered response is keyed by region, so it shows
// which addresses belong where without going through the filter.
func testAccCheckRegionIPAddresses(addr, region string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		got, err := testAccListItems(s, addr, "ip_addresses")
		if err != nil {
			return err
		}
		var byRegion client.IPAddressesResponse
		if err := testAccClient().Do(context.Background(), "GET", client.Pathf("/ip"), nil, &byRegion); err != nil {
			return err
		}
		r, ok := byRegion[region]
		if !ok {
			return fmt.Errorf("the unfiltered response lists no addresses for %s", region)
		}
		want := slices.Concat(r.IPv4, r.IPv6)
		slices.Sort(want)
		got = slices.Sorted(slices.Values(got))
		if !slices.Equal(got, want) {
			return fmt.Errorf("%s lists %v, but the unfiltered response lists %v for %s", addr, got, want, region)
		}
		return nil
	}
}

// testAccCheckListFiltered checks that every item of a data source's list
// contains each filter value in the attribute of the same name.
func testAccCheckListFiltered(addr, list string, filters map[string]string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[addr]
		if !ok {
			return fmt.Errorf("%s not found in state", addr)
		}
		n, err := strconv.Atoi(rs.Primary.Attributes[list+".#"])
		if err != nil {
			return fmt.Errorf("%s: %s.# is %q", addr, list, rs.Primary.Attributes[list+".#"])
		}
		for i := 0; i < n; i++ {
			for attr, want := range filters {
				got := rs.Primary.Attributes[fmt.Sprintf("%s.%d.%s", list, i, attr)]
				if !strings.Contains(got, want) {
					return fmt.Errorf("%s: %s.%d.%s is %q, which does not contain the filter %q", addr, list, i, attr, got, want)
				}
			}
		}
		return nil
	}
}

// testAccCheckFilterNarrows checks that a filtered list has no more items
// than the unfiltered one.
func testAccCheckFilterNarrows(allAddr, filteredAddr, list string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		all, _ := strconv.Atoi(s.RootModule().Resources[allAddr].Primary.Attributes[list+".#"])
		filtered, _ := strconv.Atoi(s.RootModule().Resources[filteredAddr].Primary.Attributes[list+".#"])
		if filtered > all {
			return fmt.Errorf("the filtered list has %d items, more than the %d unfiltered", filtered, all)
		}
		return nil
	}
}
