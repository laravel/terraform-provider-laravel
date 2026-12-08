package provider

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

// TestAccSecret_attachToEnvironment creates an organization secret, attaches
// it to an application's default environment, rotates its value and then
// clears its notes in place, and imports both. Laravel Cloud opens the value
// with the organization's private key, so the create and the rotation only
// succeed if the provider sealed it to the published public key. The API never
// returns a value, so this test can't read the new one back: the rotation step
// checks that Laravel Cloud recorded an update, which it does not when the
// value is left out, and the plan tests check what the provider sends.
func TestAccSecret_attachToEnvironment(t *testing.T) {
	name := testAccName()
	// Secret keys allow no dashes; the sweeper maps the key back to the name.
	key := strings.ToUpper(strings.ReplaceAll(name, "-", "_"))
	const secretAddr = "laravel_cloud_secret.test"
	const attachAddr = "laravel_cloud_environment_secret.test"
	const notes = `notes = "Created by an acceptance test"`
	var secretID, envID, createdUpdatedAt string

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			if secretID == "" {
				return nil
			}
			_, err := testAccClient().GetSecret(context.Background(), secretID)
			if client.IsNotFound(err) {
				return nil
			}
			return fmt.Errorf("secret %s still exists after destroy (err: %v)", secretID, err)
		},
		Steps: []resource.TestStep{
			{
				Config: testAccSecretConfig(name, key, "first-value", notes),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(secretAddr, "key", key),
					resource.TestCheckResourceAttr(secretAddr, "notes", "Created by an acceptance test"),
					resource.TestCheckResourceAttrSet(secretAddr, "created_at"),
					func(s *terraform.State) error {
						secret := s.RootModule().Resources[secretAddr].Primary
						secretID = secret.ID
						createdUpdatedAt = secret.Attributes["updated_at"]
						envID = s.RootModule().Resources["laravel_cloud_application.test"].Primary.Attributes["default_environment_id"]
						if got, want := s.RootModule().Resources[attachAddr].Primary.ID, envID+"/"+secretID; got != want {
							return fmt.Errorf("attachment id is %q, want %q", got, want)
						}
						return testAccCheckSecretAttached(envID, secretID)
					},
				),
			},
			{
				// Laravel Cloud records updated_at to the second, so the
				// rotation waits for the next one.
				PreConfig: func() { time.Sleep(1100 * time.Millisecond) },
				// Only the value changes, so only the value can move updated_at.
				Config: testAccSecretConfig(name, key, "second-value", notes),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(secretAddr, plancheck.ResourceActionUpdate),
						plancheck.ExpectResourceAction(attachAddr, plancheck.ResourceActionNoop),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPtr(secretAddr, "id", &secretID),
					func(*terraform.State) error {
						secret, err := testAccClient().GetSecret(context.Background(), secretID)
						if err != nil {
							return err
						}
						if got := secret.Attributes.UpdatedAt; got == nil || *got == createdUpdatedAt {
							return fmt.Errorf("no update recorded for the new value: updated_at is still %q", createdUpdatedAt)
						}
						return testAccCheckSecretAttached(envID, secretID)
					},
				),
			},
			{
				Config: testAccSecretConfig(name, key, "second-value", ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(secretAddr, plancheck.ResourceActionUpdate)},
				},
				Check: resource.TestCheckNoResourceAttr(secretAddr, "notes"),
			},
			{
				// The API never returns the value, so an import cannot recover it.
				ResourceName:            secretAddr,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"value"},
			},
			{
				ResourceName:      attachAddr,
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// testAccCheckSecretAttached checks with the API that the environment has the
// secret attached.
func testAccCheckSecretAttached(envID, secretID string) error {
	ids, err := testAccClient().ListEnvironmentSecretIDs(context.Background(), envID)
	if err != nil {
		return err
	}
	if !slices.Contains(ids, secretID) {
		return fmt.Errorf("environment %s has secrets %v, not %s", envID, ids, secretID)
	}
	return nil
}

func testAccSecretConfig(name, key, value, notesLine string) string {
	return fmt.Sprintf(`
resource "laravel_cloud_application" "test" {
  name       = %[1]q
  repository = %[2]q
  region     = "us-east-2"
}

resource "laravel_cloud_secret" "test" {
  key   = %[3]q
  value = %[4]q
  %[5]s
}

resource "laravel_cloud_environment_secret" "test" {
  environment_id = laravel_cloud_application.test.default_environment_id
  secret_id      = laravel_cloud_secret.test.id
}
`, name, testAccRepository(), key, value, notesLine)
}
