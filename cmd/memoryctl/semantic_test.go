package main

import (
	"strings"
	"testing"

	projectmemory "github.com/nunseik/memoryctl/internal/memory"
)

func TestChunkExcerpt(t *testing.T) {
	first := func(item projectmemory.Item) string { return projectmemory.ChunkItem(item, 0)[0].ChunkText }
	cases := []struct {
		name string
		text string
		want string
	}{
		{"body without header", first(projectmemory.Item{Title: "T", ItemType: "note", Summary: "S", BodyMD: "One\n\ntwo\nthree"}), "One two three"},
		{"summary if there is no body", first(projectmemory.Item{Title: "T", ItemType: "note", Summary: "Short summary"}), "Short summary"},
		{"title only", first(projectmemory.Item{Title: "T", ItemType: "note"}), ""},
		{"piece of a long segment", "no header here", "no header here"},
		{"long text", strings.Repeat("ã", 301), strings.Repeat("ã", 297) + "..."},
	}
	for _, tc := range cases {
		if got := chunkExcerpt(tc.text); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}
