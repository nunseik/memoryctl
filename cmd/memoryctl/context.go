package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	projectmemory "github.com/nunseik/memoryctl/internal/memory"
)

type contextOutput struct {
	ProjectKey       string               `json:"project_key"`
	Query            string               `json:"query,omitempty"`
	LatestCheckpoint *projectmemory.Item  `json:"latest_checkpoint,omitempty"`
	OpenBlockers     []projectmemory.Item `json:"open_blockers"`
	RecentDecisions  []projectmemory.Item `json:"recent_decisions"`
	ActiveTasks      []projectmemory.Item `json:"active_tasks"`
	RelevantHits     []projectmemory.Item `json:"relevant_hits,omitempty"`
}

type contextItemSummary struct {
	ID       int64    `json:"id"`
	ItemType string   `json:"item_type"`
	Status   string   `json:"status"`
	Title    string   `json:"title"`
	Summary  string   `json:"summary,omitempty"`
	Area     string   `json:"area,omitempty"`
	Platform string   `json:"platform,omitempty"`
	Tags     []string `json:"tags,omitempty"`
}

type contextOutputCompact struct {
	ProjectKey       string               `json:"project_key"`
	Query            string               `json:"query,omitempty"`
	Mode             string               `json:"mode"`
	LatestCheckpoint *contextItemSummary  `json:"latest_checkpoint,omitempty"`
	OpenBlockers     []contextItemSummary `json:"open_blockers"`
	RecentDecisions  []contextItemSummary `json:"recent_decisions"`
	ActiveTasks      []contextItemSummary `json:"active_tasks"`
	RelevantHits     []contextItemSummary `json:"relevant_hits,omitempty"`
}

func runContext(ctx context.Context, args []string) error {
	fs := newFlagSet("context")
	projectKey := fs.String("project", "", "project key")
	query := fs.String("query", "", "optional search query")
	full := fs.Bool("full", false, "include full item records instead of compact summaries")
	format := formatFlag(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *projectKey == "" {
		return errors.New("context requires --project")
	}
	if err := checkFormat(*format); err != nil {
		return err
	}
	if *full && *format == formatText {
		return errors.New("--full cannot be combined with --format text: full items do not fit on one line")
	}

	store, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer store.Close()

	output, err := loadContextOutput(ctx, store, *projectKey, strings.TrimSpace(*query))
	if err != nil {
		return err
	}

	if *full {
		return printJSON(output)
	}
	compact := compactContextOutput(output)
	if *format == formatText {
		return printContextText(os.Stdout, compact)
	}
	return printJSON(compact)
}

func printContextText(out io.Writer, output contextOutputCompact) error {
	var checkpoint []contextItemSummary
	if output.LatestCheckpoint != nil {
		checkpoint = append(checkpoint, *output.LatestCheckpoint)
	}
	return printSections(out, []textSection{
		{"Latest checkpoint", contextLines(checkpoint)},
		{"Open blockers", contextLines(output.OpenBlockers)},
		{"Recent decisions", contextLines(output.RecentDecisions)},
		{"Active tasks", contextLines(output.ActiveTasks)},
		{"Other relevant items", contextLines(output.RelevantHits)},
	}, fmt.Sprintf("No current items in project %q.", output.ProjectKey))
}

func loadContextOutput(ctx context.Context, store *projectmemory.Store, projectKey string, query string) (contextOutput, error) {
	checkpoints, err := store.ListLatestCheckpoints(ctx, projectKey, 1)
	if err != nil {
		return contextOutput{}, err
	}
	blockers, err := store.ListItems(ctx, projectmemory.ListItemsFilter{
		ProjectKey: projectKey,
		ItemType:   "blocker",
		Limit:      12,
	})
	if err != nil {
		return contextOutput{}, err
	}
	decisions, err := store.ListItems(ctx, projectmemory.ListItemsFilter{
		ProjectKey: projectKey,
		ItemType:   "decision",
		Limit:      8,
	})
	if err != nil {
		return contextOutput{}, err
	}
	tasks, err := store.ListItems(ctx, projectmemory.ListItemsFilter{
		ProjectKey: projectKey,
		ItemType:   "task",
		Limit:      12,
	})
	if err != nil {
		return contextOutput{}, err
	}

	output := contextOutput{
		ProjectKey:      projectKey,
		Query:           query,
		OpenBlockers:    filterItemsByStatus(blockers, map[string]struct{}{"open": {}, "active": {}, "blocked": {}, "watching": {}}),
		RecentDecisions: filterItemsByStatus(decisions, map[string]struct{}{"open": {}, "active": {}, "proposed": {}, "watching": {}, "verified": {}}),
		ActiveTasks:     filterItemsByStatus(tasks, map[string]struct{}{"open": {}, "active": {}, "blocked": {}, "proposed": {}, "watching": {}}),
	}
	output.RecentDecisions = limitItems(output.RecentDecisions, 3)
	output.OpenBlockers = limitItems(output.OpenBlockers, 3)
	output.ActiveTasks = limitItems(output.ActiveTasks, 3)
	if len(checkpoints) > 0 {
		for _, checkpoint := range checkpoints {
			if shouldIncludeInContext(checkpoint) {
				checkpointCopy := checkpoint
				output.LatestCheckpoint = &checkpointCopy
				break
			}
		}
	}

	if output.Query != "" {
		results, err := store.SearchItems(ctx, projectmemory.SearchFilter{
			ProjectKey: projectKey,
			Query:      output.Query,
			Limit:      20,
		})
		if err != nil {
			return contextOutput{}, err
		}

		if topical := filterItemsByTypeAndStatus(results, "blocker", map[string]struct{}{"open": {}, "active": {}, "blocked": {}, "watching": {}}); len(topical) > 0 {
			output.OpenBlockers = limitItems(topical, 3)
		}
		if topical := filterItemsByTypeAndStatus(results, "decision", nil); len(topical) > 0 {
			output.RecentDecisions = limitItems(topical, 3)
		}
		if topical := filterItemsByTypeAndStatus(results, "task", map[string]struct{}{"open": {}, "active": {}, "blocked": {}, "proposed": {}, "watching": {}}); len(topical) > 0 {
			output.ActiveTasks = limitItems(topical, 3)
		}

		output.RelevantHits = dedupeContextHits(results, output)
		output.RelevantHits = limitItems(output.RelevantHits, 3)
	}

	return output, nil
}

func compactContextOutput(output contextOutput) contextOutputCompact {
	compact := contextOutputCompact{
		ProjectKey:      output.ProjectKey,
		Query:           output.Query,
		Mode:            "compact",
		OpenBlockers:    compactContextItems(output.OpenBlockers),
		RecentDecisions: compactContextItems(output.RecentDecisions),
		ActiveTasks:     compactContextItems(output.ActiveTasks),
		RelevantHits:    compactContextItems(output.RelevantHits),
	}
	if output.LatestCheckpoint != nil {
		item := compactContextItem(*output.LatestCheckpoint)
		compact.LatestCheckpoint = &item
	}
	return compact
}

func compactContextItems(items []projectmemory.Item) []contextItemSummary {
	if len(items) == 0 {
		return []contextItemSummary{}
	}
	summaries := make([]contextItemSummary, 0, len(items))
	for _, item := range items {
		summaries = append(summaries, compactContextItem(item))
	}
	return summaries
}

func compactContextItem(item projectmemory.Item) contextItemSummary {
	summary := strings.TrimSpace(item.Summary)
	if summary == "" {
		summary = summarizeText(item.BodyMD)
	}
	return contextItemSummary{
		ID:       item.ID,
		ItemType: item.ItemType,
		Status:   item.Status,
		Title:    item.Title,
		Summary:  truncateText(summary, maxSummaryChars),
		Area:     item.Area,
		Platform: item.Platform,
		Tags:     trimTags(item.Tags, 5),
	}
}

func trimTags(tags []string, limit int) []string {
	if limit <= 0 || len(tags) <= limit {
		return tags
	}
	return tags[:limit]
}

func filterItemsByStatus(items []projectmemory.Item, allowed map[string]struct{}) []projectmemory.Item {
	filtered := make([]projectmemory.Item, 0, len(items))
	for _, item := range items {
		if !shouldIncludeInContext(item) {
			continue
		}
		if _, ok := allowed[item.Status]; ok {
			filtered = append(filtered, item)
		}
	}
	return filtered
}

func filterItemsByTypeAndStatus(items []projectmemory.Item, itemType string, allowed map[string]struct{}) []projectmemory.Item {
	filtered := make([]projectmemory.Item, 0, len(items))
	seen := make(map[int64]struct{}, len(items))
	for _, item := range items {
		if !shouldIncludeInContext(item) {
			continue
		}
		if item.ItemType != itemType {
			continue
		}
		if allowed != nil {
			if _, ok := allowed[item.Status]; !ok {
				continue
			}
		}
		if _, ok := seen[item.ID]; ok {
			continue
		}
		seen[item.ID] = struct{}{}
		filtered = append(filtered, item)
	}
	return filtered
}

func limitItems(items []projectmemory.Item, limit int) []projectmemory.Item {
	if limit <= 0 || len(items) <= limit {
		return items
	}
	return items[:limit]
}

func dedupeContextHits(items []projectmemory.Item, output contextOutput) []projectmemory.Item {
	excluded := make(map[int64]struct{})
	if output.LatestCheckpoint != nil {
		excluded[output.LatestCheckpoint.ID] = struct{}{}
	}
	for _, item := range output.OpenBlockers {
		excluded[item.ID] = struct{}{}
	}
	for _, item := range output.RecentDecisions {
		excluded[item.ID] = struct{}{}
	}
	for _, item := range output.ActiveTasks {
		excluded[item.ID] = struct{}{}
	}

	unique := make([]projectmemory.Item, 0, len(items))
	for _, item := range items {
		if !shouldIncludeInContext(item) {
			continue
		}
		if _, ok := excluded[item.ID]; ok {
			continue
		}
		unique = append(unique, item)
	}
	sort.SliceStable(unique, func(i, j int) bool {
		return unique[i].UpdatedAt.After(unique[j].UpdatedAt)
	})
	return unique
}

func shouldIncludeInContext(item projectmemory.Item) bool {
	if item.Status == "superseded" || item.Status == "archived" {
		return false
	}
	if item.SourceKind == "handoff_import" && strings.TrimSpace(item.Summary) == "" && strings.TrimSpace(item.BodyMD) == "" {
		return false
	}
	return true
}
