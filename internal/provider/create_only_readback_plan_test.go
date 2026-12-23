package provider

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	resourcefw "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

// createOnlyCase is one attribute that is chosen on create and read back.
type createOnlyCase struct {
	name, addr, attribute string
	// config sets the attribute to an expression, or leaves it out when empty.
	config func(baseURL, expression string) string
	// report makes the API report another value, or none when nil.
	report func(f *fakeCloud, value *string)
}

func createOnlyCases() []createOnlyCase {
	object := func(typeName, attribute string) func(*fakeCloud, *string) {
		return func(f *fakeCloud, value *string) {
			f.mu.Lock()
			defer f.mu.Unlock()
			for _, attrs := range f.objects[typeName] {
				attrs[attribute] = nil
				if value != nil {
					attrs[attribute] = *value
				}
			}
		}
	}
	set := func(attribute, expression string) string {
		if expression == "" {
			return ""
		}
		return fmt.Sprintf("  %s = %s\n", attribute, expression)
	}
	return []createOnlyCase{
		{
			name: "cache cluster", addr: "laravel_cloud_cache.cache", attribute: "cluster_id",
			config: func(baseURL, e string) string { return cacheConfig(baseURL, set("cluster_id", e)) },
			report: object("cache", "cluster_id"),
		},
		{
			name: "database cluster", addr: "laravel_cloud_database_cluster.db", attribute: "cluster_id",
			config: func(baseURL, e string) string {
				return databaseClusterConfig(baseURL, "type = \"aws_rds_mysql\"\n  version = \"8.4\"\n"+set("cluster_id", e))
			},
			report: object(clusterType, "cluster_id"),
		},
		{
			name: "database version", addr: "laravel_cloud_database_cluster.db", attribute: "version",
			config: func(baseURL, e string) string {
				return databaseClusterConfig(baseURL, "type = \"laravel_mysql\"\n"+set("version", e))
			},
			report: object(clusterType, "version"),
		},
		{
			name: "edge network", addr: "laravel_cloud_environment.staging", attribute: "edge_network_id",
			config: func(baseURL, e string) string {
				return clusterApplicationConfig(baseURL, "", set("edge_network_id", e))
			},
			report: func(f *fakeCloud, value *string) {
				f.mu.Lock()
				defer f.mu.Unlock()
				for _, env := range f.envs {
					env.Attributes.EdgeNetworkID = value
				}
			},
		},
		{
			name: "environment cluster", addr: "laravel_cloud_environment.staging", attribute: "cluster_id",
			config: func(baseURL, e string) string {
				return clusterApplicationConfig(baseURL, "", set("cluster_id", e))
			},
			report: func(f *fakeCloud, value *string) {
				f.mu.Lock()
				defer f.mu.Unlock()
				for _, env := range f.envs {
					env.Attributes.ClusterID = value
				}
			},
		},
	}
}

func planNothing() resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}
}

func (c createOnlyCase) plan(action plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(c.addr, action)}}
}

func (c createOnlyCase) state(value knownvalue.Check) []statecheck.StateCheck {
	return []statecheck.StateCheck{statecheck.ExpectKnownValue(c.addr, tfjsonpath.New(c.attribute), value)}
}

// TestCreateOnlyChangedOutsidePlan: a value changed outside Terraform, as by an
// engine upgrade in the dashboard, must never plan to replace the resource.
// Only a change to the configuration does.
func TestCreateOnlyChangedOutsidePlan(t *testing.T) {
	for _, c := range createOnlyCases() {
		t.Run(c.name, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config:            c.config(baseURL, `"first"`),
						ConfigStateChecks: c.state(knownvalue.StringExact("first")),
					},
					{
						PreConfig:         func() { c.report(f, ptr("second")) },
						Config:            c.config(baseURL, `"first"`),
						ConfigPlanChecks:  planNothing(),
						ConfigStateChecks: c.state(knownvalue.StringExact("second")),
					},
					{
						// The value before the last change is remembered too.
						PreConfig:         func() { c.report(f, ptr("third")) },
						Config:            c.config(baseURL, `"first"`),
						ConfigPlanChecks:  planNothing(),
						ConfigStateChecks: c.state(knownvalue.StringExact("third")),
					},
					{
						Config:           c.config(baseURL, `"second"`),
						ConfigPlanChecks: planNothing(),
					},
					{
						Config:           c.config(baseURL, `"third"`),
						ConfigPlanChecks: planNothing(),
					},
					{
						Config:           c.config(baseURL, ""),
						ConfigPlanChecks: planNothing(),
					},
					{
						Config:            c.config(baseURL, `"fourth"`),
						ConfigPlanChecks:  c.plan(plancheck.ResourceActionDestroyBeforeCreate),
						ConfigStateChecks: c.state(knownvalue.StringExact("fourth")),
					},
					{
						// The replacement never had the first value, so going
						// back to it is a change to the configuration.
						Config:            c.config(baseURL, `"first"`),
						ConfigPlanChecks:  c.plan(plancheck.ResourceActionDestroyBeforeCreate),
						ConfigStateChecks: c.state(knownvalue.StringExact("first")),
					},
				},
			})
		})
	}
}

// TestCreateOnlyUpgradePlan: the first refresh with a provider that reads these
// attributes back finds state written when nothing was. Whatever that state
// holds, it plans no change.
func TestCreateOnlyUpgradePlan(t *testing.T) {
	hide := func(f *fakeCloud, hidden bool) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.hideCreateOnly = hidden
	}
	for _, c := range createOnlyCases() {
		for _, tc := range []struct {
			name, config string
			// recorded is state before the upgrade.
			recorded knownvalue.Check
		}{
			{"unset", "", knownvalue.Null()},
			{"right", `"actual"`, knownvalue.StringExact("actual")},
			{"wrong", `"wrong"`, knownvalue.StringExact("wrong")},
			{"empty", `""`, knownvalue.StringExact("")},
		} {
			t.Run(c.name+"/"+tc.name, func(t *testing.T) {
				f, baseURL := newFakeCloud(t)
				hide(f, true)
				steps := []resource.TestStep{{
					Config:            c.config(baseURL, tc.config),
					ConfigStateChecks: c.state(tc.recorded),
				}, {
					PreConfig: func() {
						c.report(f, ptr("actual"))
						hide(f, false)
					},
					Config:            c.config(baseURL, tc.config),
					ConfigPlanChecks:  planNothing(),
					ConfigStateChecks: c.state(knownvalue.StringExact("actual")),
				}, {
					// Another refresh, from the state the first one left.
					Config:           c.config(baseURL, tc.config),
					ConfigPlanChecks: planNothing(),
				}}
				resource.Test(t, resource.TestCase{
					ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
					Steps:                    steps,
				})
			})
		}
	}
}

// TestCreateOnlyNoneReportedPlan: the API can say there is no value, as for a
// database cluster on shared infrastructure. A recorded value that is still
// configured then stays, with a warning, and is dropped once it is removed.
// Configuring one is a change like any other.
func TestCreateOnlyNoneReportedPlan(t *testing.T) {
	for _, c := range createOnlyCases() {
		t.Run(c.name, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: c.config(baseURL, `"first"`)},
					{
						PreConfig:         func() { c.report(f, nil) },
						Config:            c.config(baseURL, `"first"`),
						ConfigPlanChecks:  planNothing(),
						ConfigStateChecks: c.state(knownvalue.StringExact("first")),
					},
					{
						Config:            c.config(baseURL, ""),
						ConfigPlanChecks:  c.plan(plancheck.ResourceActionUpdate),
						ConfigStateChecks: c.state(knownvalue.Null()),
					},
					{
						Config:           c.config(baseURL, ""),
						ConfigPlanChecks: planNothing(),
					},
					{
						// An empty string is no value either.
						Config:           c.config(baseURL, `""`),
						ConfigPlanChecks: c.plan(plancheck.ResourceActionUpdate),
					},
					{
						Config:           c.config(baseURL, `""`),
						ConfigPlanChecks: planNothing(),
					},
					{
						Config:            c.config(baseURL, `"first"`),
						ConfigPlanChecks:  c.plan(plancheck.ResourceActionDestroyBeforeCreate),
						ConfigStateChecks: c.state(knownvalue.StringExact("first")),
					},
				},
			})
		})
	}
}

// TestCreateOnlyNoneReportedAfterChangePlan: a value the resource had before
// keeps it only while there is a recorded value to keep. Once the API reports
// none and the configuration dropped it, configuring that former value is a
// change.
func TestCreateOnlyNoneReportedAfterChangePlan(t *testing.T) {
	for _, c := range createOnlyCases() {
		t.Run(c.name, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: c.config(baseURL, `"first"`)},
					{
						PreConfig:         func() { c.report(f, ptr("second")) },
						Config:            c.config(baseURL, `"first"`),
						ConfigPlanChecks:  planNothing(),
						ConfigStateChecks: c.state(knownvalue.StringExact("second")),
					},
					{
						PreConfig:         func() { c.report(f, nil) },
						Config:            c.config(baseURL, `"first"`),
						ConfigPlanChecks:  planNothing(),
						ConfigStateChecks: c.state(knownvalue.StringExact("second")),
					},
					{
						Config:            c.config(baseURL, ""),
						ConfigPlanChecks:  c.plan(plancheck.ResourceActionUpdate),
						ConfigStateChecks: c.state(knownvalue.Null()),
					},
					{
						Config:            c.config(baseURL, `"first"`),
						ConfigPlanChecks:  c.plan(plancheck.ResourceActionDestroyBeforeCreate),
						ConfigStateChecks: c.state(knownvalue.StringExact("first")),
					},
				},
			})
		})
	}
}

// TestCreateOnlyAddedWithoutRefreshPlan: the create already says that the API
// reports no value, so adding one is a change even when no refresh ran since.
func TestCreateOnlyAddedWithoutRefreshPlan(t *testing.T) {
	for _, c := range createOnlyCases() {
		t.Run(c.name, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			f.hideCreateOnly = true
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
				Steps: []resource.TestStep{
					{
						Config:            c.config(baseURL, ""),
						ConfigStateChecks: c.state(knownvalue.Null()),
					},
					{
						Config:           c.config(baseURL, `"first"`),
						ConfigPlanChecks: c.plan(plancheck.ResourceActionDestroyBeforeCreate),
					},
				},
			})
		})
	}
}

// TestCreateOnlyNotReadYet: a null that no refresh has confirmed, as when the
// first plan after an upgrade skips the refresh, says nothing about the real
// value, so adding one must not replace the resource.
func TestCreateOnlyNotReadYet(t *testing.T) {
	object := tftypes.Object{AttributeTypes: map[string]tftypes.Type{}}
	exists := tftypes.NewValue(object, map[string]tftypes.Value{})
	req := planmodifier.StringRequest{
		Path:        path.Root("cluster_id"),
		State:       tfsdk.State{Raw: exists},
		Plan:        tfsdk.Plan{Raw: exists},
		ConfigValue: types.StringValue("dc-1"),
		PlanValue:   types.StringValue("dc-1"),
		StateValue:  types.StringNull(),
	}
	resp := &planmodifier.StringResponse{PlanValue: req.PlanValue}
	replaceIfConfigurationChanges().PlanModifyString(context.Background(), req, resp)
	if resp.RequiresReplace || !resp.PlanValue.Equal(req.ConfigValue) || resp.Diagnostics.WarningsCount() != 1 || resp.Diagnostics.HasError() {
		t.Errorf("replace = %t, plan = %s, diagnostics = %v; want the configured value recorded in place, with a warning",
			resp.RequiresReplace, resp.PlanValue, resp.Diagnostics)
	}
}

// TestCreateOnlyUnsetPlan: left unset, the attribute records what the platform
// chose, survives an unrelated update and follows a change made outside
// Terraform.
func TestCreateOnlyUnsetPlan(t *testing.T) {
	for _, tc := range []struct {
		createOnlyCase
		chosen string
	}{
		{createOnlyCases()[0], fakePickedClusterID},
		{createOnlyCases()[1], fakePickedClusterID},
		{createOnlyCases()[3], fakeDefaultEdgeNetworkID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			config := tc.config(baseURL, "")
			// One in-place change to each of the resources.
			updated := strings.NewReplacer(
				`"1gb"`, `"2gb"`,
				`"mysql-flex-1gb"`, `"mysql-flex-2gb"`,
				`branch         = "staging"`, "branch         = \"staging\"\n  color          = \"green\"",
			).Replace(config)
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: config, ConfigStateChecks: tc.state(knownvalue.StringExact(tc.chosen))},
					{Config: config, ConfigPlanChecks: planNothing()},
					{
						Config:            updated,
						ConfigPlanChecks:  tc.plan(plancheck.ResourceActionUpdate),
						ConfigStateChecks: tc.state(knownvalue.StringExact(tc.chosen)),
					},
					{
						PreConfig:         func() { tc.report(f, ptr("moved")) },
						Config:            updated,
						ConfigPlanChecks:  planNothing(),
						ConfigStateChecks: tc.state(knownvalue.StringExact("moved")),
					},
				},
			})
		})
	}
}

// TestCreateOnlyUpdateWhileDifferentPlan: another change still applies in place
// while the configuration holds a former value, and keeps the real one.
func TestCreateOnlyUpdateWhileDifferentPlan(t *testing.T) {
	for _, c := range createOnlyCases() {
		t.Run(c.name, func(t *testing.T) {
			f, baseURL := newFakeCloud(t)
			config := c.config(baseURL, `"first"`)
			updated := strings.NewReplacer(
				`"1gb"`, `"2gb"`,
				`"mysql-flex-1gb"`, `"mysql-flex-2gb"`,
				`branch         = "staging"`, "branch         = \"staging\"\n  color          = \"green\"",
			).Replace(config)
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: config},
					{
						PreConfig:         func() { c.report(f, ptr("second")) },
						Config:            updated,
						ConfigPlanChecks:  c.plan(plancheck.ResourceActionUpdate),
						ConfigStateChecks: c.state(knownvalue.StringExact("second")),
					},
					{Config: updated, ConfigPlanChecks: planNothing()},
				},
			})
		})
	}
}

// TestCreateOnlyImportPlan: an import records the real value.
func TestCreateOnlyImportPlan(t *testing.T) {
	for _, c := range createOnlyCases() {
		t.Run(c.name, func(t *testing.T) {
			_, baseURL := newFakeCloud(t)
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: c.config(baseURL, `"first"`)},
					{
						ResourceName:      c.addr,
						ImportState:       true,
						ImportStateVerify: true,
						// Not read back, or not in the form it is sent.
						ImportStateVerifyIgnore: []string{"force_destroy", "config", "php_version"},
					},
				},
			})
		})
	}
}

// TestCreateOnlyKnownAfterApplyPlan: a value known only after apply can turn
// out to be another one, so the replacement is planned up front.
func TestCreateOnlyKnownAfterApplyPlan(t *testing.T) {
	c := createOnlyCases()[0]
	_, baseURL := newFakeCloud(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: c.config(baseURL, `"first"`)},
			{
				Config: c.config(baseURL, `"${substr(laravel_cloud_application.app.id, 0, 0)}first"`) + `
resource "laravel_cloud_application" "app" {
  name       = "unknown-app"
  repository = "acme/unknown-app"
  region     = "us-east-2"
}
`,
				ConfigPlanChecks:  c.plan(plancheck.ResourceActionDestroyBeforeCreate),
				ConfigStateChecks: c.state(knownvalue.StringExact("first")),
			},
		},
	})
}

// TestEnvironmentDefaultEdgeNetworkPlan: the default environment cannot be
// replaced, so choosing another edge network for it fails the plan. One it was
// taken over with, or moved from, plans nothing.
func TestEnvironmentDefaultEdgeNetworkPlan(t *testing.T) {
	f, baseURL := newFakeCloud(t)
	const addr = "laravel_cloud_environment.production"
	config := func(id string) string {
		edge := ""
		if id != "" {
			edge = fmt.Sprintf("  edge_network_id = %q\n", id)
		}
		_, production := takeoverConfig(baseURL, edge)
		return production
	}
	setEdge := func(id *string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, env := range f.envs {
			env.Attributes.EdgeNetworkID = id
		}
	}
	inState := func(id string) []statecheck.StateCheck {
		return []statecheck.StateCheck{
			statecheck.ExpectKnownValue(addr, tfjsonpath.New("edge_network_id"), knownvalue.StringExact(id)),
		}
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			// Taken over, the environment keeps the edge network it has.
			{Config: config("edgenet-0002")},
			{
				Config:            config("edgenet-0002"),
				ConfigPlanChecks:  planNothing(),
				ConfigStateChecks: inState(fakeDefaultEdgeNetworkID),
			},
			{
				Config:           config(fakeDefaultEdgeNetworkID),
				ConfigPlanChecks: planNothing(),
			},
			{
				Config:      config("edgenet-0003"),
				ExpectError: regexp.MustCompile(`edge_network_id cannot be changed on the default environment`),
			},
			{
				PreConfig:         func() { setEdge(ptr("edgenet-0003")) },
				Config:            config("edgenet-0003"),
				ConfigPlanChecks:  planNothing(),
				ConfigStateChecks: inState("edgenet-0003"),
			},
			{
				PreConfig: func() { setEdge(nil) },
				Config:    config(""),
			},
			{
				// An empty string is not another edge network.
				Config: strings.Replace(config("x"), `"x"`, `""`, 1),
			},
			{
				Config:      config("edgenet-0004"),
				ExpectError: regexp.MustCompile(`Remove\s+edge_network_id`),
			},
		},
	})
}

// TestReadBackStateUpgrade: state written before these attributes were read
// back is taken over as it is, even when an older version wrote it, without
// newer attributes and with one that no longer exists.
func TestReadBackStateUpgrade(t *testing.T) {
	ctx := context.Background()
	server, err := testAccProtoV6ProviderFactories["laravel"]()
	if err != nil {
		t.Fatal(err)
	}
	schemas, err := server.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for typeName, v0 := range map[string]string{
		"laravel_cloud_cache":            `{"id": "x-1", "name": "kept", "cluster_id": null, "status": "available"}`,
		"laravel_cloud_database_cluster": `{"id": "x-1", "name": "kept", "version": "8.0", "cluster_id": null}`,
		"laravel_cloud_environment":      `{"id": "x-1", "name": "kept", "filesystem_keys": [{"key_id": "key-1", "disk": "a", "is_default_disk": true}]}`,
	} {
		t.Run(typeName, func(t *testing.T) {
			s := schemas.ResourceSchemas[typeName]
			if s.Version != 1 {
				t.Fatalf("schema version = %d, want 1, so that older providers refuse this state", s.Version)
			}
			resp, err := server.UpgradeResourceState(ctx, &tfprotov6.UpgradeResourceStateRequest{
				TypeName: typeName, Version: 0,
				RawState: &tfprotov6.RawState{JSON: []byte(strings.Replace(v0, "{", `{"dropped": "x", `, 1))},
			})
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range resp.Diagnostics {
				t.Fatalf("%s: %s", d.Summary, d.Detail)
			}
			got, err := resp.UpgradedState.Unmarshal(s.ValueType())
			if err != nil {
				t.Fatal(err)
			}
			want, err := (&tfprotov6.RawState{JSON: []byte(v0)}).Unmarshal(s.ValueType())
			if err != nil {
				t.Fatal(err)
			}
			if !got.Equal(want) {
				t.Errorf("upgraded state = %s, want %s", got, want)
			}
		})
	}
}

// fakePrivate is private state for calling readCreateOnly directly.
type fakePrivate map[string][]byte

func (p fakePrivate) GetKey(_ context.Context, key string) ([]byte, diag.Diagnostics) {
	return p[key], nil
}

func (p fakePrivate) SetKey(_ context.Context, key string, value []byte) diag.Diagnostics {
	p[key] = value
	return nil
}

func TestReadCreateOnly(t *testing.T) {
	ctx, private := context.Background(), fakePrivate{}
	recorded := types.StringNull()
	for _, step := range []struct {
		reported *string
		want     types.String
		former   []string
	}{
		{nil, types.StringNull(), nil},
		// Filling in a value nothing was recorded for replaces none.
		{ptr("8.0"), types.StringValue("8.0"), nil},
		{ptr("8.4"), types.StringValue("8.4"), []string{"8.0"}},
		// Not reported: what is recorded stays.
		{nil, types.StringValue("8.4"), []string{"8.0"}},
		{ptr(""), types.StringValue("8.4"), []string{"8.0"}},
		{ptr("8.4"), types.StringValue("8.4"), []string{"8.0"}},
		{ptr("9.0"), types.StringValue("9.0"), []string{"8.0", "8.4"}},
		{ptr("8.4"), types.StringValue("8.4"), []string{"8.0", "8.4", "9.0"}},
		// Each is remembered once.
		{ptr("9.0"), types.StringValue("9.0"), []string{"8.0", "8.4", "9.0"}},
	} {
		if d := readCreateOnly(ctx, private, "version", &recorded, step.reported); d.HasError() {
			t.Fatal(d)
		}
		former, d := formerValues(ctx, private, "version")
		if d.HasError() {
			t.Fatal(d)
		}
		if !recorded.Equal(step.want) || !slices.Equal(former, step.former) {
			t.Fatalf("after %v: recorded %s, former %v; want %s, %v", ptrValue(step.reported), recorded, former, step.want, step.former)
		}
		if none, _ := noneReported(ctx, private, "version"); none != (ptrValue(step.reported) == "") {
			t.Fatalf("after %q: none reported = %t", ptrValue(step.reported), none)
		}
	}
}

// TestCreateOnlyReplaceAdvice: the warning suggests -replace, which removes an
// application's default environment from state and cannot create it again, so
// the ones for an environment say so.
func TestCreateOnlyReplaceAdvice(t *testing.T) {
	const caveat = "does not work for an application's default environment"
	for _, tc := range []struct {
		name       string
		resource   resourcefw.Resource
		attributes []string
		caveat     bool
	}{
		{"environment", NewEnvironmentResource(), []string{"cluster_id", "edge_network_id"}, true},
		{"cache", NewCacheResource(), []string{"cluster_id"}, false},
		{"database cluster", NewDatabaseClusterResource(), []string{"cluster_id", "version"}, false},
	} {
		var s resourcefw.SchemaResponse
		tc.resource.Schema(context.Background(), resourcefw.SchemaRequest{}, &s)
		for _, attribute := range tc.attributes {
			found := false
			for _, m := range s.Schema.Attributes[attribute].(schema.StringAttribute).PlanModifiers {
				if m, ok := m.(createOnlyReadBack); ok {
					found = true
					advice := m.mismatch(attribute, "a", "b", false)
					if !strings.Contains(advice, "-replace") || strings.Contains(advice, caveat) != tc.caveat {
						t.Errorf("%s %s: want the caveat about default environments = %t in %q", tc.name, attribute, tc.caveat, advice)
					}
				}
			}
			if !found {
				t.Errorf("%s %s does not use createOnlyReadBack", tc.name, attribute)
			}
		}
	}
}
