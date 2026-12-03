package provider

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

func TestResolveVariableReferences(t *testing.T) {
	vars := map[string]string{"HOST": "api.example.com", "APP_ENV": "production", "EMPTY": ""}
	for value, want := range map[string]string{
		"plain":                          "plain",
		"https://${HOST}/v1":             "https://api.example.com/v1",
		"${HOST}:${APP_ENV}:${HOST}":     "api.example.com:production:api.example.com",
		"${MISSING}":                     "${MISSING}",
		"[${EMPTY}]":                     "[]",
		"$HOST and ${ HOST } and ${HOST": "$HOST and ${ HOST } and ${HOST",
		"${${HOST}}":                     "${api.example.com}",
		"pa$Sw0rd":                       "pa$Sw0rd",
	} {
		if got := resolveVariableReferences(value, vars); got != want {
			t.Errorf("resolveVariableReferences(%q) = %q, want %q", value, got, want)
		}
	}
}

func TestReferencesBelow(t *testing.T) {
	listed := []client.EnvironmentVariable{
		{Key: "HOST"}, {Key: "ABOVE_ONLY"}, {Key: "TO_BELOW"}, {Key: "SELF"}, {Key: "LOOP_A"},
		{Key: "LOOP_B"}, {Key: "UNMANAGED_BELOW"}, {Key: "LATE"},
	}
	written := map[string]types.String{
		"HOST":       types.StringValue("api.example.com"),
		"ABOVE_ONLY": types.StringValue("https://${HOST}/${APP_URL}/${NOT_LISTED}"),
		"TO_BELOW":   types.StringValue("${LATE}-${HOST}-${UNMANAGED_BELOW}-${LATE}"),
		"SELF":       types.StringValue("x${SELF}"),
		"LOOP_A":     types.StringValue("${LOOP_B}"),
		"LOOP_B":     types.StringValue("${LOOP_A}"),
		"LATE":       types.StringValue("late"),
		"NOT_LISTED": types.StringValue("${LATE}"),
		"UNKNOWN":    types.StringUnknown(),
		"NULL":       types.StringNull(),
	}
	want := []string{"LOOP_A", "SELF", "TO_BELOW"}
	if got := referencesBelow(listed, written); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	// Terraform shows the warning at the key it is attached to, so the text
	// names no key, no referenced name and no value.
	for _, line := range []string{
		"references a variable defined below it in the environment, or the variable itself",
		// An injected variable of the same name serves the reference when the
		// application runs, so the warning must not promise an empty string.
		"a variable Laravel Cloud injects under that name, such as APP_URL, if there is one, and an empty string otherwise",
		"If the reference is meant to use the variable defined in this environment",
		"https://laravel.com/cloud/docs/environments#referencing-other-variables",
	} {
		if !strings.Contains(unresolvedReferenceDetail, line) {
			t.Errorf("the warning lacks %q:\n%s", line, unresolvedReferenceDetail)
		}
	}
	for name := range written {
		if strings.Contains(unresolvedReferenceDetail, name) {
			t.Errorf("the warning names %s:\n%s", name, unresolvedReferenceDetail)
		}
	}
}

func TestVariablesInReferenceOrder(t *testing.T) {
	for _, tc := range []struct {
		name string
		vars map[string]string
		want []string
	}{
		{
			name: "no references are sorted",
			vars: map[string]string{"B": "2", "A": "1", "C": "3"},
			want: []string{"A", "B", "C"},
		},
		{
			name: "a key follows the keys it references",
			vars: map[string]string{"A": "${C}-${B}", "B": "b", "C": "c"},
			want: []string{"B", "C", "A"},
		},
		{
			name: "chains",
			vars: map[string]string{"A": "${B}/x", "B": "https://${C}", "C": "host"},
			want: []string{"C", "B", "A"},
		},
		{
			name: "references outside the map are ignored",
			vars: map[string]string{"A": "${APP_URL}/x", "B": "b"},
			want: []string{"A", "B"},
		},
		{
			name: "a self reference is ignored",
			vars: map[string]string{"A": "${A}", "B": "b"},
			want: []string{"A", "B"},
		},
		{
			name: "a loop ends",
			vars: map[string]string{"A": "${B}", "B": "${C}", "C": "${A}", "D": "${A}"},
			want: []string{"C", "B", "A", "D"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vars := make(map[string]types.String, len(tc.vars))
			for k, v := range tc.vars {
				vars[k] = types.StringValue(v)
			}
			// Map order is random, so one lucky run proves little.
			for range 20 {
				if got := variablesInReferenceOrder(vars); !slices.Equal(got, tc.want) {
					t.Fatalf("got %v, want %v", got, tc.want)
				}
			}
		})
	}
}
