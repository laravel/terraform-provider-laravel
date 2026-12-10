package provider

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestDecodeWorkerConfig(t *testing.T) {
	for _, tc := range []struct {
		raw     string
		want    map[string]any
		wantErr bool
	}{
		{raw: ``, want: map[string]any{}},
		{raw: `null`, want: map[string]any{}},
		{raw: `[]`, want: map[string]any{}},
		{raw: `{"queue":"jobs","tries":3,"timeout":null}`, want: map[string]any{"queue": "jobs", "tries": float64(3)}},
		{raw: `[{"queue":"jobs","tries":3,"timeout":null}]`, want: map[string]any{"queue": "jobs", "tries": float64(3)}},
		{raw: `[null]`, want: map[string]any{}},
		{raw: `[{"queue":"a"},{"queue":"b"}]`, wantErr: true},
		{raw: `["jobs"]`, wantErr: true},
	} {
		got, err := decodeWorkerConfig(json.RawMessage(tc.raw))
		if tc.wantErr {
			if err == nil {
				t.Errorf("decodeWorkerConfig(%s) = %v, want an error", tc.raw, got)
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("decodeWorkerConfig(%s) = %v, %v, want %v", tc.raw, got, err, tc.want)
		}
	}
}

func TestQueueWorkerFromConfig(t *testing.T) {
	worker := func(tries, backoff, timeout types.Int64, force types.Bool) types.Object {
		return types.ObjectValueMust(queueWorkerAttrTypes, map[string]attr.Value{
			"tries": tries, "backoff": backoff, "timeout": timeout, "force": force,
		})
	}
	null := types.Int64Null()
	for _, tc := range []struct {
		name string
		cfg  map[string]any
		want types.Object
	}{
		{"empty", map[string]any{}, worker(null, null, null, types.BoolNull())},
		{
			"from the API",
			map[string]any{"tries": float64(3), "backoff": float64(0), "timeout": float64(900), "force": true},
			worker(types.Int64Value(3), types.Int64Value(0), types.Int64Value(900), types.BoolValue(true)),
		},
		{
			"from the dashboard",
			map[string]any{"tries": "3", "backoff": " 10 ", "timeout": "120", "force": "1"},
			worker(types.Int64Value(3), types.Int64Value(10), types.Int64Value(120), types.BoolValue(true)),
		},
		{"force as a string", map[string]any{"force": "false"}, worker(null, null, null, types.BoolValue(false))},
		{"force as a number", map[string]any{"force": float64(0)}, worker(null, null, null, types.BoolValue(false))},
		{
			"not options",
			map[string]any{"tries": "three", "timeout": float64(1.5), "force": "maybe", "connection": "cloud"},
			worker(null, null, null, types.BoolNull()),
		},
	} {
		if got := queueWorkerFromConfig(tc.cfg); !got.Equal(tc.want) {
			t.Errorf("%s: queueWorkerFromConfig(%v) = %v, want %v", tc.name, tc.cfg, got, tc.want)
		}
	}
}
