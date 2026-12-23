package provider

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func inlineSecretConfig(baseURL, settings string) string {
	return providerCfg(baseURL) + fmt.Sprintf(`
resource "laravel_cloud_secret" "s" {
  key = "STRIPE_SECRET"
%s
}
`, settings)
}

// errorText is the text of a Terraform error on one line, without the frame
// Terraform draws around it.
func errorText(err error) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(err.Error(), "│", "")), " ")
}

// TestSecretConfigErrorsPlan refuses secrets that cannot be sent. Terraform prints
// the configuration line an error is attached to, so none of the errors may
// show a secret written inline.
func TestSecretConfigErrorsPlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	const token = "hunter2_hunter2_hunter2_hunter2_hunter2_hunt" // 44 characters
	line := func(name, value string) string { return fmt.Sprintf("  %s = %q\n", name, value) }
	const version, tokenVersion = "  value_wo_version = 1\n", "  nightwatch_token_wo_version = 1\n"

	for _, tc := range []struct {
		name, settings, want string
		config               func(baseURL, settings string) string
	}{
		{"secret with both values", line("value", "hunter2") + line("value_wo", "hunter2") + version,
			"Set either value or value_wo, not both.", inlineSecretConfig},
		{"secret without a value", "", "Set value, or value_wo with value_wo_version.", inlineSecretConfig},
		{"secret with null values", "  value = null\n  value_wo = null\n",
			"Set value, or value_wo with value_wo_version.", inlineSecretConfig},
		{"secret without a version", line("value_wo", "hunter2"), "value_wo needs value_wo_version", inlineSecretConfig},
		{"secret with only a version", line("value", "hunter2") + version, "Invalid Attribute Combination", inlineSecretConfig},
		{"token too short", line("nightwatch_token", token[1:]),
			"nightwatch_token must have 44 characters, not 43.", environmentSettingsConfig},
		{"token too long", line("nightwatch_token", token+"\n"),
			"nightwatch_token must have 44 characters, not 45.", environmentSettingsConfig},
		{"write-only token too short", line("nightwatch_token_wo", token[1:]) + tokenVersion,
			"nightwatch_token_wo must have 44 characters, not 43.", environmentSettingsConfig},
		{"both tokens", line("nightwatch_token", token) + line("nightwatch_token_wo", token) + tokenVersion,
			"Set either nightwatch_token or nightwatch_token_wo, not both.", environmentSettingsConfig},
		{"write-only token without a version", line("nightwatch_token_wo", token),
			"nightwatch_token_wo needs nightwatch_token_wo_version", environmentSettingsConfig},
	} {
		t.Run(tc.name, func(t *testing.T) {
			failed := false
			testCase := resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				ErrorCheck: func(err error) error {
					failed = true
					if !strings.Contains(errorText(err), tc.want) {
						return fmt.Errorf("the error doesn't say %q: %w", tc.want, err)
					}
					if strings.Contains(err.Error(), "hunt") {
						return fmt.Errorf("the error shows the secret: %w", err)
					}
					return nil
				},
				Steps: []resource.TestStep{{Config: tc.config(baseURL, tc.settings), PlanOnly: true}},
			}
			if strings.Contains(tc.settings, "_wo") {
				testCase.TerraformVersionChecks = requireWriteOnly
			}
			resource.Test(t, testCase)
			if !failed {
				t.Error("the plan succeeded")
			}
		})
	}
}

// TestSecretUnknownPlan sets one of the two attributes from a value that is
// known only during apply and turns out null. It counts as unset by then, so
// the other attribute is used.
func TestSecretUnknownPlan(t *testing.T) {
	const later = `
resource "terraform_data" "later" {
  input = { unset = null, value = "generated" }
}
`
	for _, tc := range []struct{ name, settings, want string }{
		{"value turns out set", "  value = terraform_data.later.output.value", "generated"},
		{"value turns out null", "  value = terraform_data.later.output.unset\n" +
			"  value_wo = \"write-only\"\n  value_wo_version = 1", "write-only"},
		{"value_wo turns out null", "  value = \"stored\"\n  value_wo = terraform_data.later.output.unset", "stored"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			resource.Test(t, resource.TestCase{
				TerraformVersionChecks:   requireWriteOnly,
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config: inlineSecretConfig(baseURL, tc.settings) + later,
					Check: func(s *terraform.State) error {
						id := s.RootModule().Resources["laravel_cloud_secret.s"].Primary.ID
						f.mu.Lock()
						defer f.mu.Unlock()
						if got := f.secrets.values[id]; got != tc.want {
							return fmt.Errorf("the API holds %q, want %q", got, tc.want)
						}
						return nil
					},
				}},
			})
		})
	}
}

// TestSecretUnknownWithoutVersionPlan: a value_wo known only during apply is
// still refused without its version, before the secret is created.
func TestSecretUnknownWithoutVersionPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	resource.Test(t, resource.TestCase{
		TerraformVersionChecks:   requireWriteOnly,
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: inlineSecretConfig(baseURL, "  value_wo = terraform_data.later.output") + `
resource "terraform_data" "later" {
  input = "generated"
}
`,
			ExpectError: regexp.MustCompile(`value_wo needs\s+value_wo_version`),
		}},
	})
	f.mu.Lock()
	defer f.mu.Unlock()
	if n := len(f.secrets.values); n != 0 {
		t.Errorf("a refused configuration created %d secrets", n)
	}
}

// TestEnvironmentNightwatchTokenUnknownPlan accepts a token whose length is
// known only during apply.
func TestEnvironmentNightwatchTokenUnknownPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	resource.Test(t, resource.TestCase{
		TerraformVersionChecks:   requireWriteOnly,
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: environmentSettingsConfig(baseURL, "  nightwatch_token = terraform_data.later.output") + fmt.Sprintf(`
resource "terraform_data" "later" {
  input = %q
}
`, testNightwatchToken),
			Check: func(*terraform.State) error {
				body, err := lastEnvUpdate(f)
				if err != nil {
					return err
				}
				if got := body["nightwatch_token"]; got != testNightwatchToken {
					return fmt.Errorf("nightwatch_token sent %v, want %v", got, testNightwatchToken)
				}
				return nil
			},
		}},
	})
}
