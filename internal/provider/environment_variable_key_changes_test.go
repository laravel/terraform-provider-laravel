package provider

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func stringValues(m map[string]string) map[string]types.String {
	out := make(map[string]types.String, len(m))
	for k, v := range m {
		out[k] = types.StringValue(v)
	}
	return out
}

func TestCompareVariableKeys(t *testing.T) {
	prior := stringValues(map[string]string{"KEEP": "same-secret", "EDIT": "old-secret", "DROP": "gone-secret", "LATE": "late-secret"})
	next := stringValues(map[string]string{"KEEP": "same-secret", "EDIT": "new-secret", "NEW": "new-key-secret", "LATER": "x"})
	next["LATE"] = types.StringUnknown()
	next["NEW_UNKNOWN"] = types.StringUnknown()

	got := compareVariableKeys(prior, next)
	want := variableKeyChanges{
		added:   []string{"LATER", "NEW", "NEW_UNKNOWN"},
		removed: []string{"DROP"},
		changed: []string{"EDIT"},
		unknown: []string{"LATE"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}

	if got := compareVariableKeys(prior, prior); !reflect.DeepEqual(got, variableKeyChanges{}) {
		t.Fatalf("no change: got %+v", got)
	}
}

// TestLogPlannedVariableKeys drives ModifyPlan's logging with real plan and
// state values. Only an update in place logs: creating, destroying and
// replacing the resource (a new or not yet known environment_id) log nothing,
// because they write or delete every key.
func TestLogPlannedVariableKeys(t *testing.T) {
	ctx := context.Background()
	schemaResp := &resource.SchemaResponse{}
	(&EnvironmentVariableResource{}).Schema(ctx, resource.SchemaRequest{}, schemaResp)
	sch := schemaResp.Schema
	objType := sch.Type().TerraformType(ctx)
	mapType := tftypes.Map{ElementType: tftypes.String}

	vars := func(m map[string]string, unknown ...string) tftypes.Value {
		values := map[string]tftypes.Value{}
		for k, v := range m {
			values[k] = tftypes.NewValue(tftypes.String, v)
		}
		for _, k := range unknown {
			values[k] = tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
		}
		return tftypes.NewValue(mapType, values)
	}
	object := func(envID any, variables tftypes.Value) tftypes.Value {
		return tftypes.NewValue(objType, map[string]tftypes.Value{
			"id":             tftypes.NewValue(tftypes.String, "env-1"),
			"environment_id": tftypes.NewValue(tftypes.String, envID),
			"variables":      variables,
		})
	}
	prior := object("env-1", vars(map[string]string{"KEEP": "same-secret", "EDIT": "old-secret", "DROP": "gone-secret", "LATE": "late-secret"}))
	changed := vars(map[string]string{"KEEP": "same-secret", "EDIT": "new-secret", "NEW": "new-key-secret"}, "LATE")
	null := tftypes.NewValue(objType, nil)

	for _, tc := range []struct {
		name        string
		state, plan tftypes.Value
		want        []map[string]any
	}{
		{
			name:  "update",
			state: prior, plan: object("env-1", changed),
			want: []map[string]any{{
				"environment_id": "env-1", "added": []string{"NEW"}, "removed": []string{"DROP"},
				"changed": []string{"EDIT"}, "unknown_until_apply": []string{"LATE"},
			}},
		},
		{
			name:  "whole map only known during the apply",
			state: prior, plan: object("env-1", tftypes.NewValue(mapType, tftypes.UnknownValue)),
			want: []map[string]any{{"environment_id": "env-1"}},
		},
		{name: "no change", state: prior, plan: prior},
		{name: "replaced by a new environment", state: prior, plan: object("env-2", changed)},
		{name: "replaced by an environment not known yet", state: prior, plan: object(tftypes.UnknownValue, changed)},
		{name: "create", state: null, plan: object("env-1", changed)},
		{name: "destroy", state: prior, plan: null},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logged []map[string]any
			capture := func(_ context.Context, _ string, fields ...map[string]any) {
				logged = append(logged, fields...)
			}
			diags := logPlannedVariableKeys(ctx, resource.ModifyPlanRequest{
				State: tfsdk.State{Schema: sch, Raw: tc.state},
				Plan:  tfsdk.Plan{Schema: sch, Raw: tc.plan},
			}, capture)
			if diags.HasError() {
				t.Fatalf("unexpected diagnostics: %v", diags)
			}
			if !reflect.DeepEqual(logged, tc.want) {
				t.Fatalf("logged %v, want %v", logged, tc.want)
			}
		})
	}
}

// TestLogVariableKeyChanges checks what reaches the log: key names by
// category, never a value, and nothing at all when no key changes. It covers
// both callers: a plan (prior state against the plan) and a refresh (prior
// state against what Laravel Cloud reports, where keys can only change or go).
func TestLogVariableKeyChanges(t *testing.T) {
	prior := stringValues(map[string]string{"KEEP": "same-secret", "EDIT": "old-secret", "DROP": "gone-secret", "LATE": "late-secret"})
	planned := stringValues(map[string]string{"KEEP": "same-secret", "EDIT": "new-secret", "NEW": "new-key-secret"})
	planned["LATE"] = types.StringUnknown()
	refreshed := stringValues(map[string]string{"KEEP": "same-secret", "EDIT": "edited-outside-secret", "LATE": "late-secret"})

	for _, tc := range []struct {
		name string
		next map[string]types.String
		want map[string]any
	}{
		{
			name: "plan",
			next: planned,
			want: map[string]any{
				"environment_id": "env-1", "added": []string{"NEW"}, "removed": []string{"DROP"},
				"changed": []string{"EDIT"}, "unknown_until_apply": []string{"LATE"},
			},
		},
		{
			name: "changed outside Terraform",
			next: refreshed,
			want: map[string]any{"environment_id": "env-1", "removed": []string{"DROP"}, "changed": []string{"EDIT"}},
		},
		{
			name: "no change",
			next: prior,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logged []map[string]any
			capture := func(_ context.Context, msg string, fields ...map[string]any) {
				logged = append(logged, fields...)
			}
			logVariableKeyChanges(context.Background(), capture, "msg", "env-1", compareVariableKeys(prior, tc.next))

			if tc.want == nil {
				if len(logged) != 0 {
					t.Fatalf("logged %v for no change", logged)
				}
				return
			}
			if len(logged) != 1 || !reflect.DeepEqual(logged[0], tc.want) {
				t.Fatalf("logged %v, want %v", logged, tc.want)
			}
			out, err := json.Marshal(logged)
			if err != nil {
				t.Fatal(err)
			}
			for _, values := range []map[string]types.String{prior, tc.next} {
				for key, v := range values {
					if v.IsUnknown() {
						continue
					}
					if strings.Contains(string(out), v.ValueString()) {
						t.Fatalf("the log holds the value of %s: %s", key, out)
					}
				}
			}
		})
	}
}
