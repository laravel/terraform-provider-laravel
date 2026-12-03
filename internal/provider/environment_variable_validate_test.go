package provider

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// TestEnvironmentVariablesValidateNamesNoKey checks the errors for null
// values and for too many variables. Neither is attached to the variables:
// the map is sensitive, and Terraform would print that part of the
// configuration, which can hold values written inline. The null error names
// the keys only when LARAVEL_CLOUD_SHOW_VARIABLE_KEYS is set.
func TestEnvironmentVariablesValidateNamesNoKey(t *testing.T) {
	ctx := context.Background()
	r := &EnvironmentVariableResource{}
	schemaResp := &resource.SchemaResponse{}
	r.Schema(ctx, resource.SchemaRequest{}, schemaResp)
	sch := schemaResp.Schema

	validate := func(vars map[string]tftypes.Value) diag.Diagnostics {
		config := tfsdk.Config{Schema: sch, Raw: tftypes.NewValue(sch.Type().TerraformType(ctx), map[string]tftypes.Value{
			"id":             tftypes.NewValue(tftypes.String, nil),
			"environment_id": tftypes.NewValue(tftypes.String, "env-1"),
			"variables":      tftypes.NewValue(tftypes.Map{ElementType: tftypes.String}, vars),
		})}
		resp := &resource.ValidateConfigResponse{}
		r.ValidateConfig(ctx, resource.ValidateConfigRequest{Config: config}, resp)
		return resp.Diagnostics
	}
	onlyError := func(t *testing.T, diags diag.Diagnostics) diag.Diagnostic {
		t.Helper()
		if n := diags.ErrorsCount(); n != 1 {
			t.Fatalf("want 1 error, got %d: %v", n, diags)
		}
		d := diags.Errors()[0]
		if withPath, ok := d.(interface{ Path() path.Path }); ok {
			t.Fatalf("the error is attached to %s, so Terraform would print that configuration", withPath.Path())
		}
		return d
	}
	nulls := map[string]tftypes.Value{
		"PRIVATE_KEY_NAME":  tftypes.NewValue(tftypes.String, nil),
		"ANOTHER_NULL_NAME": tftypes.NewValue(tftypes.String, nil),
		"SET":               tftypes.NewValue(tftypes.String, "inline-secret"),
	}

	t.Run("null values", func(t *testing.T) {
		d := onlyError(t, validate(nulls))
		text := d.Summary() + " " + d.Detail()
		for _, name := range []string{"PRIVATE_KEY_NAME", "ANOTHER_NULL_NAME", "SET", "inline-secret"} {
			if strings.Contains(text, name) {
				t.Fatalf("the error holds %s: %s", name, text)
			}
		}
		for _, want := range []string{"2 values in variables are null", showVariableKeysEnv + "=true"} {
			if !strings.Contains(text, want) {
				t.Fatalf("the error lacks %q: %s", want, text)
			}
		}
	})

	t.Run("null values, keys shown", func(t *testing.T) {
		t.Setenv(showVariableKeysEnv, "true")
		d := onlyError(t, validate(nulls))
		text := d.Summary() + " " + d.Detail()
		if !strings.Contains(text, "The keys: ANOTHER_NULL_NAME, PRIVATE_KEY_NAME.") {
			t.Fatalf("the error doesn't name the keys: %s", text)
		}
		if strings.Contains(text, "inline-secret") || strings.Contains(text, "SET") {
			t.Fatalf("the error holds a value or a key that isn't null: %s", text)
		}
	})

	t.Run("too many variables", func(t *testing.T) {
		many := map[string]tftypes.Value{}
		for i := range maxEnvironmentVariables + 1 {
			many[fmt.Sprintf("KEY_%03d", i)] = tftypes.NewValue(tftypes.String, "inline-secret")
		}
		d := onlyError(t, validate(many))
		if text := d.Detail(); strings.Contains(text, "KEY_") || strings.Contains(text, "inline-secret") {
			t.Fatalf("the error holds a key or a value: %s", text)
		}
	})
}
