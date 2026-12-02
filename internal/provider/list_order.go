package provider

import (
	"cmp"
	"slices"
)

// sortByNameThenID sorts a list that the API returns in no particular order,
// so that the list, and any index into it, stays the same between reads.
// Names are not always unique, so the ID breaks ties.
func sortByNameThenID[T any](items []T, key func(T) (name, id string)) {
	slices.SortFunc(items, func(a, b T) int {
		aName, aID := key(a)
		bName, bID := key(b)
		return cmp.Or(cmp.Compare(aName, bName), cmp.Compare(aID, bID))
	})
}
