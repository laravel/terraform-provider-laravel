package provider

import (
	"slices"
	"testing"
)

func TestSortByCreation(t *testing.T) {
	type item struct {
		label     string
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
		{"shared ID, listed first", ptr("2026-01-01T12:00:00Z"), "g"},
		{"shared ID, listed second", ptr("2026-01-01T12:00:00Z"), "g"},
	}
	sortByCreation(items, func(i item) (*string, string) { return i.createdAt, i.id })

	got := make([]string, 0, len(items))
	for _, i := range items {
		got = append(got, i.label)
	}
	want := []string{
		"oldest, with an offset",
		"same time, lower ID",
		"same time, higher ID",
		"shared ID, listed first",
		"shared ID, listed second",
		"newest",
		"no timestamp",
		"unreadable timestamp",
	}
	if !slices.Equal(got, want) {
		t.Errorf("order = %q, want %q", got, want)
	}
}
