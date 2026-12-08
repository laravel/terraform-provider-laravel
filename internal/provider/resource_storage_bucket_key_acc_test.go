package provider

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

// TestAccStorageBucketKey_basic adds a key to a bucket next to the bucket's
// own key, renames it in place, replaces it for a new permission and imports
// it. The bucket's own key is untouched throughout.
func TestAccStorageBucketKey_basic(t *testing.T) {
	name := testAccName()
	const addr = "laravel_cloud_storage_bucket_key.test"
	var bucketID, keyID string

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			for _, get := range []func() error{
				func() error { _, err := testAccClient().GetStorageBucketKey(context.Background(), keyID); return err },
				func() error { _, err := testAccClient().GetStorageBucket(context.Background(), bucketID); return err },
			} {
				if err := get(); !client.IsNotFound(err) {
					return fmt.Errorf("key %s or bucket %s still exists after destroy (err: %v)", keyID, bucketID, err)
				}
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: testAccStorageBucketKeyResourceConfig(name, name+"-reader", "read_only"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "name", name+"-reader"),
					resource.TestCheckResourceAttr(addr, "permission", "read_only"),
					resource.TestCheckResourceAttrSet(addr, "access_key_id"),
					resource.TestCheckResourceAttrSet(addr, "access_key_secret"),
					resource.TestCheckResourceAttrSet(addr, "created_at"),
					func(s *terraform.State) error {
						bucketID = s.RootModule().Resources["laravel_cloud_storage_bucket.test"].Primary.ID
						keyID = s.RootModule().Resources[addr].Primary.ID
						return testAccCheckBucketKeys(bucketID, map[string]string{
							name + "-initial": "read_write",
							name + "-reader":  "read_only",
						})
					},
				),
			},
			{
				Config: testAccStorageBucketKeyResourceConfig(name, name+"-renamed", "read_only"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPtr(addr, "id", &keyID),
					func(*terraform.State) error {
						return testAccCheckBucketKeys(bucketID, map[string]string{
							name + "-initial": "read_write",
							name + "-renamed": "read_only",
						})
					},
				),
			},
			{
				// A key's permission cannot change in place, so a new one
				// replaces the key.
				Config: testAccStorageBucketKeyResourceConfig(name, name+"-renamed", "read_write"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					func(s *terraform.State) error {
						// The new key has the old one's name, so the old key
						// is checked by its ID: a replacement that left it
						// behind would leave its credentials working.
						oldID := keyID
						keyID = s.RootModule().Resources[addr].Primary.ID
						if keyID == oldID {
							return fmt.Errorf("key %s was not replaced", oldID)
						}
						if _, err := testAccClient().GetStorageBucketKey(context.Background(), oldID); !client.IsNotFound(err) {
							return fmt.Errorf("replaced key %s still exists (err: %v)", oldID, err)
						}
						return testAccCheckBucketKeys(bucketID, map[string]string{
							name + "-initial": "read_write",
							name + "-renamed": "read_write",
						})
					},
				),
			},
			{
				// A read may answer without the credentials, so an import
				// cannot verify them.
				ResourceName: addr,
				ImportState:  true,
				ImportStateIdFunc: func(s *terraform.State) (string, error) {
					return bucketID + ":" + keyID, nil
				},
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"access_key_id", "access_key_secret"},
			},
		},
	})
}

// testAccCheckBucketKeys checks with the API that the bucket has exactly the
// keys named, one of each, with those permissions.
func testAccCheckBucketKeys(bucketID string, want map[string]string) error {
	keys, err := testAccClient().ListStorageBucketKeys(context.Background(), bucketID)
	if err != nil {
		return err
	}
	var got []string
	ok := len(keys) == len(want)
	seen := map[string]bool{}
	for _, k := range keys {
		got = append(got, k.Attributes.Name+"="+k.Attributes.Permission)
		if want[k.Attributes.Name] != k.Attributes.Permission || seen[k.Attributes.Name] {
			ok = false
		}
		seen[k.Attributes.Name] = true
	}
	if !ok {
		return fmt.Errorf("bucket %s has keys %v, want one each of %v", bucketID, got, want)
	}
	return nil
}

func testAccStorageBucketKeyResourceConfig(name, keyName, permission string) string {
	return fmt.Sprintf(`
resource "laravel_cloud_storage_bucket" "test" {
  name     = %[1]q
  key_name = "%[1]s-initial"
}

resource "laravel_cloud_storage_bucket_key" "test" {
  bucket_id  = laravel_cloud_storage_bucket.test.id
  name       = %[2]q
  permission = %[3]q
}
`, name, keyName, permission)
}
