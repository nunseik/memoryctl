package main

import (
	"fmt"
	"strings"
)

func validateOutputFormat(format string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "json":
		return "json", nil
	case "text":
		return "text", nil
	default:
		return "", fmt.Errorf("invalid --format %q: expected json or text", format)
	}
}

func formatItemLine(id int64, itemType, status, title string) string {
	return fmt.Sprintf("#%d  %s/%s  %s", id, itemType, status, title)
}

func formatSearchText(items []contextItemSummary) string {
	if len(items) == 0 {
		return "No matching items.\n"
	}
	var b strings.Builder
	for _, item := range items {
		b.WriteString(formatItemLine(item.ID, item.ItemType, item.Status, item.Title))
		b.WriteByte('\n')
	}
	return b.String()
}

func formatSemanticText(hits []semanticHitSummary) string {
	if len(hits) == 0 {
		return "No matching items.\n"
	}
	var b strings.Builder
	for _, hit := range hits {
		b.WriteString(formatItemLine(hit.ID, hit.ItemType, hit.Status, hit.Title))
		b.WriteByte('\n')
	}
	return b.String()
}

func formatContextText(out contextOutputCompact) string {
	var sections []string
	appendSection := func(heading string, items []contextItemSummary) {
		if len(items) == 0 {
			return
		}
		var b strings.Builder
		b.WriteString(heading)
		b.WriteByte('\n')
		for _, item := range items {
			b.WriteString(formatItemLine(item.ID, item.ItemType, item.Status, item.Title))
			b.WriteByte('\n')
		}
		sections = append(sections, strings.TrimRight(b.String(), "\n"))
	}

	if out.LatestCheckpoint != nil {
		appendSection("Latest checkpoint", []contextItemSummary{*out.LatestCheckpoint})
	}
	appendSection("Open blockers", out.OpenBlockers)
	appendSection("Recent decisions", out.RecentDecisions)
	appendSection("Active tasks", out.ActiveTasks)
	appendSection("Relevant hits", out.RelevantHits)

	if len(sections) == 0 {
		return "No context items found.\n"
	}
	return strings.Join(sections, "\n\n") + "\n"
}
