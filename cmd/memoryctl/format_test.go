package main

import (
	"strings"
	"testing"
)

func TestValidateOutputFormat(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"", "json"},
		{"json", "json"},
		{"JSON", "json"},
		{"text", "text"},
		{" TEXT ", "text"},
	} {
		got, err := validateOutputFormat(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("validateOutputFormat(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
	}
	if _, err := validateOutputFormat("yaml"); err == nil {
		t.Fatal("expected error for invalid format yaml")
	}
}

func TestFormatSearchAndSemanticText(t *testing.T) {
	if got := formatSearchText(nil); got != "No matching items.\n" {
		t.Errorf("empty search text: %q", got)
	}
	if got := formatSemanticText(nil); got != "No matching items.\n" {
		t.Errorf("empty semantic text: %q", got)
	}

	items := []contextItemSummary{
		{ID: 5, ItemType: "decision", Status: "verified", Title: "Rate-limit per API key"},
		{ID: 3, ItemType: "task", Status: "open", Title: "Add a 429 response test"},
	}
	got := formatSearchText(items)
	want := "#5  decision/verified  Rate-limit per API key\n#3  task/open  Add a 429 response test\n"
	if got != want {
		t.Errorf("formatSearchText:\ngot:  %q\nwant: %q", got, want)
	}

	hits := []semanticHitSummary{
		{ID: 9, Score: 0.91, ItemType: "note", Status: "active", Title: "Burst notes"},
	}
	if got := formatSemanticText(hits); got != "#9  note/active  Burst notes\n" {
		t.Errorf("formatSemanticText: %q", got)
	}
}

func TestFormatContextText(t *testing.T) {
	if got := formatContextText(contextOutputCompact{}); got != "No context items found.\n" {
		t.Errorf("empty context text: %q", got)
	}

	cp := contextItemSummary{ID: 6, ItemType: "checkpoint", Status: "active", Title: "Rate limiter done"}
	out := contextOutputCompact{
		LatestCheckpoint: &cp,
		OpenBlockers:     []contextItemSummary{{ID: 2, ItemType: "blocker", Status: "blocked", Title: "Shared Redis"}},
		RecentDecisions:  []contextItemSummary{{ID: 5, ItemType: "decision", Status: "verified", Title: "Token bucket"}},
	}
	got := formatContextText(out)
	for _, want := range []string{
		"Latest checkpoint\n#6  checkpoint/active  Rate limiter done",
		"Open blockers\n#2  blocker/blocked  Shared Redis",
		"Recent decisions\n#5  decision/verified  Token bucket",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("context text missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Active tasks") {
		t.Errorf("empty Active tasks section should be omitted:\n%s", got)
	}
}
