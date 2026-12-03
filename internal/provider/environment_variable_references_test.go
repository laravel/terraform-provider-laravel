package provider

import (
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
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
