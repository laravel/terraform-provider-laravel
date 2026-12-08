package provider

import (
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/laravel/terraform-provider-laravel/internal/client"
)

// checkImportIDParts checks each part of a composite import ID with
// client.CheckPathID, and adds an error for the first that isn't a single path
// segment. The read after an import may use only some of the parts, such as
// a bucket key's own ID, so a malformed parent ID would otherwise go into
// state unchecked, and correcting it later would replace the resource.
func checkImportIDParts(diags *diag.Diagnostics, parts ...string) bool {
	for _, part := range parts {
		if err := client.CheckPathID(part); err != nil {
			diags.AddError("Invalid import ID", err.Error())
			return false
		}
	}
	return true
}
