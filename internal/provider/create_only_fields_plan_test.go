package provider

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
)

func applicationConfig(baseURL, extra string) string {
	return providerCfg(baseURL) + fmt.Sprintf(`
resource "laravel_cloud_application" "app" {
  name                         = "monorepo-app"
  repository                   = "acme/monorepo"
  region                       = "us-east-2"
  source_control_provider_type = "github"
%s
}
`, extra)
}

// TestApplicationRootDirectoryPlan covers root_directory: sent on create, read
// back, replaced when changed -- and adopted rather than replaced when it was
// set outside Terraform and the configuration does not mention it, which is
// what an existing application looks like after upgrading the provider.
func TestApplicationRootDirectoryPlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	addr := "laravel_cloud_application.app"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: applicationConfig(baseURL, `  root_directory = "apps/web"`),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("root_directory"), knownvalue.StringExact("apps/web")),
				},
			},
			{
				Config:           applicationConfig(baseURL, `  root_directory = "apps/web"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			{
				Config: applicationConfig(baseURL, `  root_directory = "apps/api"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroyBeforeCreate),
				}},
			},
			{
				// Unset in config: the reported directory is kept, not replaced.
				Config:           applicationConfig(baseURL, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("root_directory"), knownvalue.StringExact("apps/api")),
				},
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// TestApplicationStarterKitPlan sends starter_kit on create only. The API never
// reports it, so the configured value is what state keeps. The newer kits
// must get through too: the provider used to refuse any kit it didn't list.
func TestApplicationStarterKitPlan(t *testing.T) {
	for _, kit := range []string{"laravel-react", "laravel-rust", "laravel-go", "agent-kit"} {
		t.Run(kit, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			addr := "laravel_cloud_application.app"
			config := applicationConfig(baseURL, fmt.Sprintf("  starter_kit = %q", kit))

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config: config,
						ConfigStateChecks: []statecheck.StateCheck{
							statecheck.ExpectKnownValue(addr, tfjsonpath.New("starter_kit"), knownvalue.StringExact(kit)),
						},
						Check: func(*terraform.State) error {
							f.mu.Lock()
							defer f.mu.Unlock()
							last := f.appCreates[len(f.appCreates)-1]
							if last.StarterKit == nil || *last.StarterKit != kit {
								return fmt.Errorf("starter_kit was not sent on create: %+v", last)
							}
							return nil
						},
					},
					{
						Config:           config,
						ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
					},
				},
			})
		})
	}
}

// TestApplicationStarterKitChangePlan refuses a different starter kit on an
// existing application. It used to plan a replacement, which destroyed the
// application before Laravel Cloud checked the new kit: a typo deleted it, and
// even a valid kit failed, because the old repository still exists. Removing
// the starter kit only records the change.
func TestApplicationStarterKitChangePlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	addr := "laravel_cloud_application.app"
	var appID string
	sameApplication := func(s *terraform.State) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		if got := s.RootModule().Resources[addr].Primary.ID; got != appID {
			return fmt.Errorf("application %s was replaced by %s", appID, got)
		}
		if _, ok := f.apps[appID]; !ok || len(f.apps) != 1 || len(f.appCreates) != 1 {
			return fmt.Errorf("want only application %s, created once; have %d applications, %d creates", appID, len(f.apps), len(f.appCreates))
		}
		return nil
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: applicationConfig(baseURL, `  starter_kit = "laravel-react"`),
				Check: func(s *terraform.State) error {
					appID = s.RootModule().Resources[addr].Primary.ID
					return nil
				},
			},
			{
				Config:      applicationConfig(baseURL, `  starter_kit = "laravel-cobol"`),
				ExpectError: regexp.MustCompile(`(?s)Starter kit cannot change.*"laravel-react" starter kit`),
			},
			{
				Config:      applicationConfig(baseURL, `  starter_kit = "laravel-vue"`),
				ExpectError: regexp.MustCompile(`Starter kit cannot change`),
			},
			{
				Config: applicationConfig(baseURL, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("starter_kit"), knownvalue.Null()),
				},
				Check: sameApplication,
			},
		},
	})
}

// TestApplicationStarterKitReplacementPlan refuses a starter kit in the same
// plan as a change that replaces the application. Terraform deletes the
// application first, and the new one would be created from the starter kit
// into the repository the old one used, which Laravel Cloud refuses, leaving
// no application. Without the starter kit, the replacement creates the new
// application from the repository. root_directory, which also replaces the
// application, cannot be set with a starter kit at all.
func TestApplicationStarterKitReplacementPlan(t *testing.T) {
	addr := "laravel_cloud_application.app"
	kit := `  starter_kit = "laravel-react"`
	refused := func(attr string) *regexp.Regexp {
		return regexp.MustCompile(`(?s)Starter kit cannot be set while the application is replaced.*Changing\s+` + attr + `\s+replaces`)
	}
	expect := func(action plancheck.ResourceActionType) resource.ConfigPlanChecks {
		return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, action)}}
	}
	empty := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}
	// createdWithoutStarterKit checks that the application was created n times,
	// the last time from the repository, in region.
	createdWithoutStarterKit := func(f *fakeCloud, n int, region string) resource.TestCheckFunc {
		return func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if len(f.appCreates) != n || len(f.apps) != 1 {
				return fmt.Errorf("want %d creates and 1 application, have %d creates and %d applications", n, len(f.appCreates), len(f.apps))
			}
			last := f.appCreates[n-1]
			if last.StarterKit != nil || last.Repository != "acme/app" || last.Region != region {
				return fmt.Errorf("want a create from acme/app in %s without a starter kit, got %+v", region, last)
			}
			return nil
		}
	}

	t.Run("created from a starter kit", func(t *testing.T) {
		f, baseURL := newFakeCloud(t)
		var appID string

		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{
					Config: sourceControlProviderAppConfig(baseURL, "us-east-2", "github", kit),
					Check: func(s *terraform.State) error {
						appID = s.RootModule().Resources[addr].Primary.ID
						return nil
					},
				},
				{
					Config:      sourceControlProviderAppConfig(baseURL, "eu-west-1", "github", kit),
					ExpectError: refused("region"),
				},
				// Nothing was deleted.
				{
					Config:           sourceControlProviderAppConfig(baseURL, "us-east-2", "github", kit),
					ConfigPlanChecks: empty,
					Check: func(s *terraform.State) error {
						f.mu.Lock()
						defer f.mu.Unlock()
						if got := s.RootModule().Resources[addr].Primary.ID; got != appID || len(f.apps) != 1 || len(f.appCreates) != 1 {
							return fmt.Errorf("want only application %s, created once; have %s, %d applications, %d creates", appID, got, len(f.apps), len(f.appCreates))
						}
						return nil
					},
				},
				// Removing the starter kit in the same change lets the
				// replacement go ahead.
				{
					Config:           sourceControlProviderAppConfig(baseURL, "eu-west-1", "github", ""),
					ConfigPlanChecks: expect(plancheck.ResourceActionDestroyBeforeCreate),
					Check:            createdWithoutStarterKit(f, 2, "eu-west-1"),
				},
				{
					Config:           sourceControlProviderAppConfig(baseURL, "eu-west-1", "github", ""),
					ConfigPlanChecks: empty,
				},
			},
		})
	})

	// A region known only at apply time is refused too: Terraform plans a
	// replacement for any value it cannot compare, and the apply then deletes
	// the application even when the region turns out unchanged, as it does
	// here.
	t.Run("region unknown until apply", func(t *testing.T) {
		f, baseURL := newFakeCloud(t)
		app := func(region, extra string) string {
			return providerCfg(baseURL) + fmt.Sprintf(`
resource "laravel_cloud_application" "other" {
  name       = "other-app"
  repository = "acme/other"
  region     = "us-east-2"
}

resource "laravel_cloud_application" "app" {
  name                         = "enterprise-app"
  repository                   = "acme/app"
  region                       = %s
  source_control_provider_type = "github"
%s
}
`, region, extra)
		}
		// Unknown until laravel_cloud_application.other is created, then
		// us-east-2.
		unknown := `"${substr(laravel_cloud_application.other.id, 0, 0)}us-east-2"`

		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{Config: sourceControlProviderAppConfig(baseURL, "us-east-2", "github", kit)},
				{
					Config:      app(unknown, kit),
					ExpectError: refused("region"),
				},
				{
					Config:           app(unknown, ""),
					ConfigPlanChecks: expect(plancheck.ResourceActionDestroyBeforeCreate),
					Check: func(*terraform.State) error {
						f.mu.Lock()
						defer f.mu.Unlock()
						last := f.appCreates[len(f.appCreates)-1]
						if len(f.appCreates) != 3 || last.Repository != "acme/app" || last.Region != "us-east-2" || last.StarterKit != nil {
							return fmt.Errorf("want acme/app created again in us-east-2 without a starter kit, as the third create; have %d creates, last %+v", len(f.appCreates), last)
						}
						return nil
					},
				},
			},
		})
	})

	// Terraform creates a replacement from the configuration as written, not
	// with lifecycle ignore_changes applied, so the check follows what the
	// create would send: an ignored starter kit in the configuration is
	// refused, and one ignored in state, but removed from the configuration,
	// is not.
	ignored := "\n  lifecycle {\n    ignore_changes = [starter_kit]\n  }"
	t.Run("starter kit added under ignore_changes", func(t *testing.T) {
		f, baseURL := newFakeCloud(t)

		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{Config: sourceControlProviderAppConfig(baseURL, "us-east-2", "github", "")},
				{
					Config:      sourceControlProviderAppConfig(baseURL, "eu-west-1", "github", kit+ignored),
					ExpectError: refused("region"),
				},
				// Nothing was deleted.
				{
					Config:           sourceControlProviderAppConfig(baseURL, "us-east-2", "github", ""),
					ConfigPlanChecks: empty,
					Check: func(*terraform.State) error {
						f.mu.Lock()
						defer f.mu.Unlock()
						if len(f.apps) != 1 || len(f.appCreates) != 1 {
							return fmt.Errorf("want 1 application, created once; have %d applications, %d creates", len(f.apps), len(f.appCreates))
						}
						return nil
					},
				},
			},
		})
	})
	t.Run("starter kit removed under ignore_changes", func(t *testing.T) {
		f, baseURL := newFakeCloud(t)

		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{Config: sourceControlProviderAppConfig(baseURL, "us-east-2", "github", kit)},
				{
					Config:           sourceControlProviderAppConfig(baseURL, "eu-west-1", "github", ignored),
					ConfigPlanChecks: expect(plancheck.ResourceActionDestroyBeforeCreate),
					Check:            createdWithoutStarterKit(f, 2, "eu-west-1"),
				},
				{
					Config:           sourceControlProviderAppConfig(baseURL, "eu-west-1", "github", ignored),
					ConfigPlanChecks: empty,
				},
			},
		})
	})

	// replace_triggered_by, like -replace, replaces the application without a
	// change the provider can name.
	t.Run("replace_triggered_by", func(t *testing.T) {
		f, baseURL := newFakeCloud(t)

		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_2_0)},
			Steps: []resource.TestStep{
				{Config: replaceTriggeredConfig(baseURL, "other-app", "github", kit)},
				{
					Config:      replaceTriggeredConfig(baseURL, "renamed-app", "github", kit),
					ExpectError: regexp.MustCompile(`(?s)Starter kit cannot be set while the application is replaced.*This\s+plan\s+replaces`),
				},
				{
					Config:           replaceTriggeredConfig(baseURL, "renamed-app", "github", ""),
					ConfigPlanChecks: expect(plancheck.ResourceActionDestroyBeforeCreate),
					Check: func(*terraform.State) error {
						f.mu.Lock()
						defer f.mu.Unlock()
						last := f.appCreates[len(f.appCreates)-1]
						if len(f.appCreates) != 3 || last.Repository != "acme/app" || last.StarterKit != nil {
							return fmt.Errorf("want acme/app created again without a starter kit, as the third create; have %d creates, last %+v", len(f.appCreates), last)
						}
						return nil
					},
				},
			},
		})
	})

	// A starter kit set after the application was created, as after an
	// import, would be sent by a replacement just the same.
	t.Run("starter kit recorded later", func(t *testing.T) {
		f, baseURL := newFakeCloud(t)
		process := `  serving_mode = "process"`
		static := `  serving_mode = "static"`

		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{Config: sourceControlProviderAppConfig(baseURL, "us-east-2", "github", process)},
				{
					Config:      sourceControlProviderAppConfig(baseURL, "eu-west-1", "github", process+"\n"+kit),
					ExpectError: refused("region"),
				},
				// On its own, a starter kit only records the value.
				{
					Config:           sourceControlProviderAppConfig(baseURL, "us-east-2", "github", process+"\n"+kit),
					ConfigPlanChecks: expect(plancheck.ResourceActionUpdate),
				},
				{
					Config:      sourceControlProviderAppConfig(baseURL, "us-east-2", "github", static+"\n"+kit),
					ExpectError: refused("serving_mode"),
				},
				{
					Config:           sourceControlProviderAppConfig(baseURL, "us-east-2", "github", static),
					ConfigPlanChecks: expect(plancheck.ResourceActionDestroyBeforeCreate),
					Check:            createdWithoutStarterKit(f, 2, "us-east-2"),
				},
			},
		})
	})
}

// TestApplicationStarterKitExistingRepositoryPlan fails the apply with Laravel
// Cloud's error when a starter kit names a repository that exists, as one does
// once an application has moved to it.
func TestApplicationStarterKitExistingRepositoryPlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	apps := func(firstRepository, second string) string {
		return providerCfg(baseURL) + fmt.Sprintf(`
resource "laravel_cloud_application" "first" {
  name                         = "first-app"
  repository                   = %q
  region                       = "us-east-2"
  source_control_provider_type = "github"
}
%s`, firstRepository, second)
	}
	second := `
resource "laravel_cloud_application" "second" {
  name                         = "second-app"
  repository                   = "acme/app"
  region                       = "us-east-2"
  source_control_provider_type = "github"
  starter_kit                  = "laravel-react"
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: apps("acme/old", "")},
			{Config: apps("acme/app", "")},
			{
				Config:      apps("acme/app", second),
				ExpectError: regexp.MustCompile(`(?s)status 422.*The\s+repository\s+already\s+exists`),
			},
		},
	})
}

// TestApplicationUnknownStarterKitPlan leaves the starter kit to Laravel Cloud:
// the plan goes through, and the apply reports the API's refusal. An empty or
// blank value is refused at plan time: Laravel Cloud trims it and would read
// it as no starter kit, creating the application from the repository instead.
func TestApplicationUnknownStarterKitPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	config := applicationConfig(baseURL, `  starter_kit = "laravel-cobol"`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config:      config,
				ExpectError: regexp.MustCompile(`(?s)status 422.*The\s+selected\s+starter\s+kit\s+is\s+not\s+available.*request\s+ID:\s+[0-9a-f]{16}-TST`),
			},
			{
				Config:      applicationConfig(baseURL, `  starter_kit = ""`),
				ExpectError: regexp.MustCompile(`(?s)starter_kit.*must name a starter kit`),
			},
			{
				Config:      applicationConfig(baseURL, `  starter_kit = "   "`),
				ExpectError: regexp.MustCompile(`(?s)starter_kit.*must name a starter kit`),
			},
		},
	})

	f.mu.Lock()
	defer f.mu.Unlock()
	if n := len(f.apps); n != 0 {
		t.Fatalf("a refused starter kit left %d applications behind", n)
	}
}

// TestApplicationStarterKitConflictPlan rejects a starter kit combined with a root
// directory, which the API refuses, and, on a new application, with
// serving_mode, build_command or entrypoint, which the API refuses when it
// creates one from a starter kit. Nothing is created.
func TestApplicationStarterKitConflictPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	kit := "  starter_kit = \"laravel\"\n"
	refused := func(names string) *regexp.Regexp {
		return regexp.MustCompile(`(?s)Starter kit cannot be combined with ` + names + `.*refuses`)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      applicationConfig(baseURL, kit+`  root_directory = "apps/web"`),
				ExpectError: regexp.MustCompile(`Invalid Attribute Combination`),
			},
			{
				Config:      applicationConfig(baseURL, kit+`  serving_mode = "static"`),
				ExpectError: refused(`serving_mode`),
			},
			{
				Config:      applicationConfig(baseURL, kit+`  build_command = "npm run build"`),
				ExpectError: refused(`build_command`),
			},
			{
				Config:      applicationConfig(baseURL, kit+"  serving_mode = \"static\"\n  build_command = \"npm run build\""),
				ExpectError: refused(`serving_mode\s+and\s+build_command`),
			},
			{
				Config:      applicationConfig(baseURL, kit+`  entrypoint = "./cmd/server"`),
				ExpectError: refused(`entrypoint`),
			},
		},
	})

	f.mu.Lock()
	defer f.mu.Unlock()
	if n := len(f.appCreates); n != 0 {
		t.Fatalf("a refused starter kit still sent %d creates", n)
	}
}

// TestApplicationStarterKitConflictEdgesPlan covers the edges of the check: a
// blank build_command, which Laravel Cloud ignores, goes through, and a
// serving_mode known only at apply passes the first plan but is refused when
// Terraform plans again with it, before the create is sent.
func TestApplicationStarterKitConflictEdgesPlan(t *testing.T) {
	t.Run("blank build_command", func(t *testing.T) {
		f, baseURL := newFakeCloud(t)
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{{
				Config: applicationConfig(baseURL, "  starter_kit = \"laravel\"\n  build_command = \"   \""),
				Check: func(*terraform.State) error {
					f.mu.Lock()
					defer f.mu.Unlock()
					if len(f.appCreates) != 1 || f.appCreates[0].StarterKit == nil {
						return fmt.Errorf("want one create from the starter kit, got %+v", f.appCreates)
					}
					return nil
				},
			}},
		})
	})

	t.Run("serving_mode known only at apply", func(t *testing.T) {
		f, baseURL := newFakeCloud(t)
		config := providerCfg(baseURL) + `
resource "laravel_cloud_application" "other" {
  name       = "other-app"
  repository = "acme/other"
  region     = "us-east-2"
}

resource "laravel_cloud_application" "app" {
  name                         = "monorepo-app"
  repository                   = "acme/monorepo"
  region                       = "us-east-2"
  source_control_provider_type = "github"
  starter_kit                  = "laravel"
  # Unknown until laravel_cloud_application.other is created, then "static".
  serving_mode = "${substr(laravel_cloud_application.other.id, 0, 0)}static"
}
`
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{{
				Config:      config,
				ExpectError: regexp.MustCompile(`(?s)Starter kit cannot be combined with serving_mode`),
			}},
		})

		f.mu.Lock()
		defer f.mu.Unlock()
		if len(f.appCreates) != 1 || f.appCreates[0].Repository != "acme/other" {
			t.Fatalf("want only the other application created, got %+v", f.appCreates)
		}
	})
}

// TestApplicationStarterKitConflictExistingPlan lets an existing application
// record a starter kit next to serving_mode and build_command, as after an
// import: only a create is refused.
func TestApplicationStarterKitConflictExistingPlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	addr := "laravel_cloud_application.app"
	served := "  serving_mode = \"static\"\n  build_command = \"npm run build\"\n"
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: applicationConfig(baseURL, served)},
			{
				Config: applicationConfig(baseURL, served+`  starter_kit = "laravel"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
				}},
			},
			{
				Config:           applicationConfig(baseURL, served+`  starter_kit = "laravel"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
	})
}

// goServicesConfig is an application from a repository whose entrypoint Laravel
// Cloud cannot choose.
func goServicesConfig(baseURL, extra string) string {
	return providerCfg(baseURL) + fmt.Sprintf(`
resource "laravel_cloud_application" "app" {
  name       = "go-services"
  repository = %q
  region     = "us-east-2"
%s
}
`, fakeGoServicesRepository, extra)
}

// TestApplicationEntrypointPlan creates an application that needs an
// entrypoint. Without one, or with one Laravel Cloud does not accept, the apply
// reports the API's refusal and creates nothing. Afterwards a new entrypoint,
// or none, is only recorded: the application is never replaced, and no update
// is sent, which an API token may not be allowed to do.
func TestApplicationEntrypointPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	addr := "laravel_cloud_application.app"
	recorded := func(entrypoint knownvalue.Check) []statecheck.StateCheck {
		return []statecheck.StateCheck{statecheck.ExpectKnownValue(addr, tfjsonpath.New("entrypoint"), entrypoint)}
	}
	expect := func(action plancheck.ResourceActionType) resource.ConfigPlanChecks {
		return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, action)}}
	}
	createdOnce := func(*terraform.State) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		if len(f.appCreates) != 1 || ptrValue(f.appCreates[0].Entrypoint) != "./cmd/api" {
			return fmt.Errorf("want one create with entrypoint ./cmd/api, got %+v", f.appCreates)
		}
		if len(f.appUpdates) != 0 {
			return fmt.Errorf("recording an entrypoint sent updates: %+v", f.appUpdates)
		}
		return nil
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      goServicesConfig(baseURL, ""),
				ExpectError: regexp.MustCompile(`(?s)status 422.*Select\s+an\s+entrypoint:\s+\./cmd/api\s+or\s+\./cmd/worker`),
			},
			{
				Config:      goServicesConfig(baseURL, `  entrypoint = "cmd/api"`),
				ExpectError: regexp.MustCompile(`(?s)status 422.*The\s+entrypoint\s+\\"cmd/api\\"\s+is\s+invalid`),
			},
			{
				Config:            goServicesConfig(baseURL, `  entrypoint = "./cmd/api"`),
				ConfigStateChecks: recorded(knownvalue.StringExact("./cmd/api")),
				Check:             createdOnce,
			},
			{
				Config:           goServicesConfig(baseURL, `  entrypoint = "./cmd/api"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			{
				ResourceName:            addr,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"entrypoint"},
			},
			{
				Config:            goServicesConfig(baseURL, `  entrypoint = "./cmd/worker"`),
				ConfigPlanChecks:  expect(plancheck.ResourceActionUpdate),
				ConfigStateChecks: recorded(knownvalue.StringExact("./cmd/worker")),
				Check:             createdOnce,
			},
			{
				Config:            goServicesConfig(baseURL, ""),
				ConfigPlanChecks:  expect(plancheck.ResourceActionUpdate),
				ConfigStateChecks: recorded(knownvalue.Null()),
				Check:             createdOnce,
			},
			// As after an import: nothing recorded, one configured.
			{
				Config:            goServicesConfig(baseURL, `  entrypoint = "./cmd/api"`),
				ConfigPlanChecks:  expect(plancheck.ResourceActionUpdate),
				ConfigStateChecks: recorded(knownvalue.StringExact("./cmd/api")),
				Check:             createdOnce,
			},
		},
	})
}

// TestApplicationEntrypointReplacementPlan sends the configured entrypoint to
// the application that replaces an existing one.
func TestApplicationEntrypointReplacementPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	config := func(region, entrypoint string) string {
		return strings.Replace(goServicesConfig(baseURL, fmt.Sprintf("  entrypoint = %q", entrypoint)), "us-east-2", region, 1)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config("us-east-2", "./cmd/api")},
			{
				Config: config("eu-west-1", "./cmd/worker"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("laravel_cloud_application.app", plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: func(*terraform.State) error {
					f.mu.Lock()
					defer f.mu.Unlock()
					if len(f.appCreates) != 2 || ptrValue(f.appCreates[1].Entrypoint) != "./cmd/worker" {
						return fmt.Errorf("want a second create with entrypoint ./cmd/worker, got %+v", f.appCreates)
					}
					return nil
				},
			},
		},
	})
}

// TestApplicationEntrypointInvalidPlan refuses an empty entrypoint, one with
// whitespace of any kind, which Laravel Cloud would trim or refuse, and one that
// is too long. The values are written as in HCL.
func TestApplicationEntrypointInvalidPlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	var steps []resource.TestStep
	for _, entrypoint := range []string{
		"", "   ", " ./cmd/api", "./cmd/my api", `./cmd/api\u000b`, `./cmd/my\u00a0api`, `./cmd/api\u200b`,
		"./" + strings.Repeat("a", 254),
	} {
		steps = append(steps, resource.TestStep{
			Config:      goServicesConfig(baseURL, `  entrypoint = "`+entrypoint+`"`),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`(?s)Invalid Attribute Value.*entrypoint`),
		})
	}
	resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: testAccProtoV6ProviderFactories, Steps: steps})
}

func bucketConfig(baseURL, extra string) string {
	return providerCfg(baseURL) + fmt.Sprintf(`
resource "laravel_cloud_storage_bucket" "bucket" {
  name     = "assets"
  key_name = "primary"
%s
}
`, extra)
}

// TestStorageBucketLocationHintPlan reads the platform's default when unset
// and forces a new bucket when the hint changes.
func TestStorageBucketLocationHintPlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	addr := "laravel_cloud_storage_bucket.bucket"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: bucketConfig(baseURL, ""),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("location_hint"), knownvalue.StringExact("automatic")),
				},
			},
			{
				Config: bucketConfig(baseURL, `  location_hint = "weur"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("location_hint"), knownvalue.StringExact("weur")),
				},
			},
			{
				Config:           bucketConfig(baseURL, `  location_hint = "weur"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
	})
}

// TestDatabaseClusterWithoutDefaultDatabasePlan creates a cluster without the
// database the platform would otherwise put in it, which also means it can be
// destroyed without force_destroy.
func TestDatabaseClusterWithoutDefaultDatabasePlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	addr := "laravel_cloud_database_cluster.cluster"
	config := providerCfg(baseURL) + `
resource "laravel_cloud_database_cluster" "cluster" {
  name                    = "empty-db"
  type                    = "laravel_mysql_84"
  region                  = "us-east-1"
  config                  = jsonencode({ size = "db-1vcpu-1gb" })
  create_default_database = false
}
`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("create_default_database"), knownvalue.Bool(false)),
				},
				Check: func(s *terraform.State) error {
					id := s.RootModule().Resources[addr].Primary.ID
					f.mu.Lock()
					defer f.mu.Unlock()
					if dbs := f.children["database:"+id]; len(dbs) != 0 {
						return fmt.Errorf("the cluster got a default database: %v", dbs)
					}
					return nil
				},
			},
			{
				Config:           config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
	})
}

func cacheConfig(baseURL, extra string) string {
	return providerCfg(baseURL) + fmt.Sprintf(`
resource "laravel_cloud_cache" "cache" {
  name                 = "sessions"
  type                 = "aws_elasticache_valkey"
  region               = "us-east-2"
  size                 = "1gb"
  auto_upgrade_enabled = false
%s
}
`, extra)
}

// TestCacheElastiCacheIsPublicPlan covers is_public for ElastiCache:
// the API stores false whatever create sends and refuses to change it, so
// leaving it out applies and re-plans cleanly, true is refused at plan time
// instead of drifting, and types other than ElastiCache still require it.
func TestCacheElastiCacheIsPublicPlan(t *testing.T) {
	_, baseURL := newFakeCloud(t)
	addr := "laravel_cloud_cache.cache"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      cacheConfig(baseURL, `  is_public = true`),
				ExpectError: regexp.MustCompile(`is_public must be false for ElastiCache caches`),
			},
			{
				Config:      strings.Replace(valkeyFlexConfig(baseURL, "sessions", ""), "  is_public            = false\n", "", 1),
				ExpectError: regexp.MustCompile(`is_public is required for laravel_valkey caches`),
			},
			{
				Config: cacheConfig(baseURL, ""),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("is_public"), knownvalue.Bool(false)),
				},
			},
			{
				Config:           cacheConfig(baseURL, `  is_public = false`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
	})
}

// TestCacheClusterIDPlan covers cluster_id: sent on create, stable on re-plan,
// and replaced when changed.
func TestCacheClusterIDPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	addr := "laravel_cloud_cache.cache"

	sentClusterID := func(want string) resource.TestCheckFunc {
		return func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			for _, attrs := range f.objects["cache"] {
				if attrs["cluster_id"] == want {
					return nil
				}
			}
			return fmt.Errorf("no cache was created with cluster_id %q", want)
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cacheConfig(baseURL, `  cluster_id = "dc-1"`),
				Check:  sentClusterID("dc-1"),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("cluster_id"), knownvalue.StringExact("dc-1")),
				},
			},
			{
				Config:           cacheConfig(baseURL, `  cluster_id = "dc-1"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			{
				Config: cacheConfig(baseURL, `  cluster_id = "dc-2"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: sentClusterID("dc-2"),
			},
		},
	})
}

// TestApplicationRootDirectoryClearedPlan covers Laravel Cloud clearing
// root_directory when the repository changes to one without that directory.
// Unset in the configuration, the cleared value is read back; still
// configured, the apply fails and the next plan refuses to replace the
// application, which would delete its environments.
func TestApplicationRootDirectoryClearedPlan(t *testing.T) {
	addr := "laravel_cloud_application.app"
	withRepo := func(baseURL, repo, extra string) string {
		return strings.Replace(applicationConfig(baseURL, extra), `"acme/monorepo"`, fmt.Sprintf("%q", repo), 1)
	}

	t.Run("unset", func(t *testing.T) {
		_, baseURL := newFakeCloud(t)
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{Config: applicationConfig(baseURL, `  root_directory = "apps/web"`)},
				{
					Config: withRepo(baseURL, "acme/site", ""),
					ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
						plancheck.ExpectUnknownValue(addr, tfjsonpath.New("root_directory")),
					}},
					ConfigStateChecks: []statecheck.StateCheck{
						statecheck.ExpectKnownValue(addr, tfjsonpath.New("root_directory"), knownvalue.Null()),
					},
				},
			},
		})
	})

	// A new provider type alone points at the same-named repository on that
	// provider, which may lack the directory just the same.
	t.Run("provider switch", func(t *testing.T) {
		_, baseURL := newFakeCloud(t)
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{Config: applicationConfig(baseURL, `  root_directory = "apps/web"`)},
				{
					Config: strings.Replace(applicationConfig(baseURL, ""), `"github"`, `"gitlab"`, 1),
					ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
						plancheck.ExpectUnknownValue(addr, tfjsonpath.New("root_directory")),
					}},
					ConfigStateChecks: []statecheck.StateCheck{
						statecheck.ExpectKnownValue(addr, tfjsonpath.New("root_directory"), knownvalue.Null()),
					},
				},
			},
		})
	})

	t.Run("configured", func(t *testing.T) {
		_, baseURL := newFakeCloud(t)
		cleared := regexp.MustCompile(`Laravel Cloud cleared root_directory`)
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{Config: applicationConfig(baseURL, `  root_directory = "apps/web"`)},
				{
					Config:      withRepo(baseURL, "acme/site", `  root_directory = "apps/web"`),
					ExpectError: cleared,
				},
				{
					// Planning again fails too, instead of replacing.
					Config:      withRepo(baseURL, "acme/site", `  root_directory = "apps/web"`),
					PlanOnly:    true,
					ExpectError: cleared,
				},
				{
					Config:           withRepo(baseURL, "acme/site", ""),
					ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
					ConfigStateChecks: []statecheck.StateCheck{
						statecheck.ExpectKnownValue(addr, tfjsonpath.New("root_directory"), knownvalue.Null()),
					},
				},
				{
					// Any other directory is a new application, as before.
					Config: withRepo(baseURL, "acme/site", `  root_directory = "apps/api"`),
					ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroyBeforeCreate),
					}},
				},
			},
		})
	})
}

// TestSlugPlan sends a configured slug for an application and an environment,
// both on create, which takes none, and on update.
func TestSlugPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	config := func(app, env string) string {
		return applicationConfig(baseURL, fmt.Sprintf("  slug = %q", app)) + fmt.Sprintf(`
resource "laravel_cloud_environment" "env" {
  application_id = laravel_cloud_application.app.id
  name           = "staging"
  branch         = "main"
  slug           = %q
}
`, env)
	}
	check := func(app, env string) []statecheck.StateCheck {
		return []statecheck.StateCheck{
			statecheck.ExpectKnownValue("laravel_cloud_application.app", tfjsonpath.New("slug"), knownvalue.StringExact(app)),
			statecheck.ExpectKnownValue("laravel_cloud_environment.env", tfjsonpath.New("slug"), knownvalue.StringExact(env)),
		}
	}
	remote := func(app, env string) resource.TestCheckFunc {
		return func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			for _, a := range f.apps {
				if a.Attributes.Slug != app {
					return fmt.Errorf("API application slug = %q, want %q", a.Attributes.Slug, app)
				}
			}
			for _, e := range f.envs {
				if e.Attributes.Name == "staging" && e.Attributes.Slug != env {
					return fmt.Errorf("API environment slug = %q, want %q", e.Attributes.Slug, env)
				}
			}
			return nil
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config("acme-web", "stage"), ConfigStateChecks: check("acme-web", "stage"), Check: remote("acme-web", "stage")},
			{Config: config("acme-www", "staging-2"), ConfigStateChecks: check("acme-www", "staging-2"), Check: remote("acme-www", "staging-2")},
		},
	})
}
