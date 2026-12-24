package provider

import "strings"

// nameContains reports whether name contains filter, ignoring case, as the
// API's own name filters do. It is for lists the API can't filter by name. An
// empty filter matches every name.
func nameContains(name, filter string) bool {
	return strings.Contains(strings.ToLower(name), strings.ToLower(filter))
}
