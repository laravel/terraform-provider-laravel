package provider

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// TestEnvironmentVariablesNullNamesNoKey checks that the error for a null
// value names no key, even though it is attached to that key. The map is
// sensitive, so Terraform hides its keys, and a key can come from a
// sensitive input; Terraform still points at the value through the path.
func TestEnvironmentVariablesNullNamesNoKey(t *testing.T) {
	ctx := context.Background()
	r := &EnvironmentVariableResource{}
	schemaResp := &resource.SchemaResponse{}
	r.Schema(ctx, resource.SchemaRequest{}, schemaResp)
	sch := schemaResp.Schema

	config := tfsdk.Config{Schema: sch, Raw: tftypes.NewValue(sch.Type().TerraformType(ctx), map[string]tftypes.Value{
		"id":             tftypes.NewValue(tftypes.String, nil),
		"environment_id": tftypes.NewValue(tftypes.String, "env-1"),
		"variables": tftypes.NewValue(tftypes.Map{ElementType: tftypes.String}, map[string]tftypes.Value{
			"PRIVATE_KEY_NAME": tftypes.NewValue(tftypes.String, nil),
			"SET":              tftypes.NewValue(tftypes.String, "value"),
		}),
	})}
	resp := &resource.ValidateConfigResponse{}
	r.ValidateConfig(ctx, resource.ValidateConfigRequest{Config: config}, resp)

	if n := resp.Diagnostics.ErrorsCount(); n != 1 {
		t.Fatalf("want 1 error, got %d: %v", n, resp.Diagnostics)
	}
	d := resp.Diagnostics.Errors()[0]
	if text := d.Summary() + " " + d.Detail(); strings.Contains(text, "PRIVATE_KEY_NAME") {
		t.Fatalf("the error names the key: %s", text)
	}
	withPath, ok := d.(interface{ Path() path.Path })
	if !ok || !withPath.Path().Equal(path.Root("variables").AtMapKey("PRIVATE_KEY_NAME")) {
		t.Fatalf("the error is not attached to the null value: %#v", d)
	}
}
