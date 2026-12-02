package provider

import (
	"slices"
	"testing"
)

// TestSortByCreation sorts the same items in two opposite input orders, since
// the result must not depend on the order the API returns.
func TestSortByCreation(t *testing.T) {
	type item struct {
		name      string
		createdAt *string
		id        string
	}
	items := []item{
		{"no timestamp", nil, "a"},
		{"unreadable timestamp", ptr("yesterday"), "b"},
		{"newest", ptr("2026-01-02T00:00:00.000000Z"), "c"},
		{"same time, higher ID", ptr("2026-01-01T00:00:00.000000Z"), "e"},
		{"same time, lower ID", ptr("2026-01-01T00:00:00Z"), "d"},
		{"oldest, with an offset", ptr("2026-01-01T01:00:00+02:00"), "f"},
		{"shared ID, name b", ptr("2026-01-01T12:00:00Z"), "g"},
		{"shared ID, name a", ptr("2026-01-01T12:00:00Z"), "g"},
	}
	want := []string{
		"oldest, with an offset",
		"same time, lower ID",
		"same time, higher ID",
		"shared ID, name a",
		"shared ID, name b",
		"newest",
		"no timestamp",
		"unreadable timestamp",
	}

	reversed := slices.Clone(items)
	slices.Reverse(reversed)
	for _, input := range [][]item{slices.Clone(items), reversed} {
		sortByCreation(input, func(i item) (*string, string, string) { return i.createdAt, i.id, i.name })
		got := make([]string, 0, len(input))
		for _, i := range input {
			got = append(got, i.name)
		}
		if !slices.Equal(got, want) {
			t.Errorf("order = %q, want %q", got, want)
		}
	}
}
