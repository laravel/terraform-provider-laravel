package provider

import (
	"cmp"
	"slices"
	"time"
)

// sortByCreation sorts a list that the API returns in no guaranteed order, so
// that the list, and any index into it, stays the same between reads. Oldest
// first is the order the API returns today, so sorting moves nothing, and a
// new item goes to the end instead of shifting the others. The ID, then the
// name, break ties, since two items can share an ID. An item without a
// readable creation time goes last.
func sortByCreation[T any](items []T, key func(T) (createdAt *string, id, name string)) {
	slices.SortStableFunc(items, func(a, b T) int {
		aCreated, aID, aName := key(a)
		bCreated, bID, bName := key(b)
		return cmp.Or(compareCreatedAt(aCreated, bCreated), cmp.Compare(aID, bID), cmp.Compare(aName, bName))
	})
}

func compareCreatedAt(a, b *string) int {
	aTime, aOK := parseCreatedAt(a)
	bTime, bOK := parseCreatedAt(b)
	switch {
	case aOK && bOK:
		return aTime.Compare(bTime)
	case aOK:
		return -1
	case bOK:
		return 1
	}
	return 0
}

func parseCreatedAt(s *string) (time.Time, bool) {
	if s == nil {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, *s)
	return t, err == nil
}
