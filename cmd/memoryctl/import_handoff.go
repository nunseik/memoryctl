package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	projectmemory "github.com/nunseik/memoryctl/internal/memory"
)

type handoffDoc struct {
	Title    string           `json:"title"`
	Intro    string           `json:"intro,omitempty"`
	Sections []handoffSection `json:"sections"`
}

type handoffSection struct {
	Level    int              `json:"level"`
	Title    string           `json:"title"`
	Body     string           `json:"body,omitempty"`
	Sections []handoffSection `json:"sections,omitempty"`
}

type importPreview struct {
	SourceFile  string                `json:"source_file"`
	ProjectKey  string                `json:"project_key"`
	Checkpoint  projectmemory.Item    `json:"checkpoint"`
	Items       []projectmemory.Item  `json:"items"`
	Links       []projectmemory.Link  `json:"links"`
	Refs        []projectmemory.Ref   `json:"refs"`
	Events      []projectmemory.Event `json:"events"`
	SectionTree handoffDoc            `json:"section_tree"`
}

type importOptions struct {
	ProjectKey      string
	FilePath        string
	CheckpointTitle string
	CheckpointState string
	CreatedBy       string
	Branch          string
	HeadSHA         string
	GlobalTags      []string
	DefaultPlatform string
	DefaultArea     string
	DryRun          bool
	SourceKind      string
	ImportedAt      time.Time
	Rules           classificationRules
}

type mutableSection struct {
	Level    int
	Title    string
	Lines    []string
	Sections []*mutableSection
}

type importItemPlan struct {
	ParentIndex int
	Item        projectmemory.CreateItemInput
	Ref         *projectmemory.CreateRefInput
	Event       projectmemory.CreateEventInput
	LinkType    string
}

type sectionClassification struct {
	ItemType string
	Status   string
	Tags     []string
	Platform string
	Area     string
}

func runImportHandoff(ctx context.Context, args []string) error {
	fs := newFlagSet("import-handoff")
	projectKey := fs.String("project", "", "project key")
	filePath := fs.String("file", "", "path to handoff markdown file")
	checkpointTitle := fs.String("checkpoint-title", "", "checkpoint title")
	checkpointStatus := fs.String("checkpoint-status", "active", "checkpoint status")
	createdBy := fs.String("created-by", "memoryctl", "created by")
	branch := fs.String("branch", "", "branch")
	headSHA := fs.String("head", "", "git head sha")
	tags := fs.String("tags", "", "comma-separated tags applied to all imported items")
	platform := fs.String("platform", "", "default platform for imported items")
	area := fs.String("area", "", "default area for imported items")
	dryRun := fs.Bool("dry-run", false, "print planned import without writing to DB")
	sourceKind := fs.String("source-kind", "handoff_import", "source kind")
	rulesPath := fs.String("rules", "", "JSON file with section/content classification rules (default: built-in generic rules)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if *projectKey == "" || *filePath == "" {
		return errors.New("import-handoff requires --project and --file")
	}

	content, err := os.ReadFile(*filePath)
	if err != nil {
		return fmt.Errorf("read handoff file: %w", err)
	}

	doc, err := parseHandoffMarkdown(string(content), *filePath)
	if err != nil {
		return err
	}

	rules := defaultClassificationRules()
	if *rulesPath != "" {
		rules, err = loadClassificationRules(*rulesPath)
		if err != nil {
			return err
		}
	}

	options := importOptions{
		ProjectKey:      *projectKey,
		FilePath:        *filePath,
		CheckpointTitle: *checkpointTitle,
		CheckpointState: *checkpointStatus,
		CreatedBy:       *createdBy,
		Branch:          *branch,
		HeadSHA:         *headSHA,
		GlobalTags:      parseCSV(*tags),
		DefaultPlatform: *platform,
		DefaultArea:     *area,
		DryRun:          *dryRun,
		SourceKind:      *sourceKind,
		ImportedAt:      time.Now().UTC(),
		Rules:           rules,
	}

	plans, err := buildImportPlans(doc, options)
	if err != nil {
		return err
	}

	preview := previewImport(plans, doc, options)
	if options.DryRun {
		return printJSON(preview)
	}

	store, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer store.Close()

	result, err := executeImportPlans(ctx, store, plans, doc, options)
	if err != nil {
		return err
	}

	return printJSON(result)
}

func parseHandoffMarkdown(content string, sourcePath string) (handoffDoc, error) {
	var doc handoffDoc
	var introLines []string
	var level2Sections []*mutableSection
	var currentLevel2 *mutableSection
	var currentLevel3 *mutableSection
	var inFence bool

	scanner := bufio.NewScanner(strings.NewReader(content))
	scanner.Buffer(make([]byte, 1024), 1024*1024)

	appendLine := func(line string) {
		switch {
		case currentLevel3 != nil:
			currentLevel3.Lines = append(currentLevel3.Lines, line)
		case currentLevel2 != nil:
			currentLevel2.Lines = append(currentLevel2.Lines, line)
		default:
			introLines = append(introLines, line)
		}
	}

	for scanner.Scan() {
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)

		if isFenceDelimiter(trimmed) {
			appendLine(line)
			inFence = !inFence
			continue
		}

		if !inFence {
			if level, title, ok := parseMarkdownHeading(trimmed); ok {
				switch level {
				case 1:
					if doc.Title == "" {
						doc.Title = title
						continue
					}
				case 2:
					section := &mutableSection{Level: 2, Title: title}
					level2Sections = append(level2Sections, section)
					currentLevel2 = section
					currentLevel3 = nil
					continue
				case 3:
					if currentLevel2 == nil {
						currentLevel2 = &mutableSection{Level: 2, Title: "General"}
						level2Sections = append(level2Sections, currentLevel2)
					}
					section := &mutableSection{Level: 3, Title: title}
					currentLevel2.Sections = append(currentLevel2.Sections, section)
					currentLevel3 = section
					continue
				}
			}
		}

		appendLine(line)
	}
	if err := scanner.Err(); err != nil {
		return handoffDoc{}, fmt.Errorf("scan handoff markdown: %w", err)
	}

	doc.Intro = strings.TrimSpace(strings.Join(introLines, "\n"))
	doc.Sections = freezeSections(level2Sections)
	if doc.Title == "" {
		base := filepath.Base(sourcePath)
		doc.Title = strings.TrimSuffix(base, filepath.Ext(base))
	}
	return doc, nil
}

func freezeSections(sections []*mutableSection) []handoffSection {
	result := make([]handoffSection, 0, len(sections))
	for _, section := range sections {
		result = append(result, freezeSection(section))
	}
	return result
}

func freezeSection(section *mutableSection) handoffSection {
	children := make([]handoffSection, 0, len(section.Sections))
	for _, child := range section.Sections {
		children = append(children, freezeSection(child))
	}
	return handoffSection{
		Level:    section.Level,
		Title:    section.Title,
		Body:     strings.TrimSpace(strings.Join(section.Lines, "\n")),
		Sections: children,
	}
}

func parseMarkdownHeading(line string) (int, string, bool) {
	if !strings.HasPrefix(line, "#") {
		return 0, "", false
	}
	level := 0
	for level < len(line) && line[level] == '#' {
		level++
	}
	if level == 0 || level > 3 || level >= len(line) || line[level] != ' ' {
		return 0, "", false
	}
	title := strings.TrimSpace(line[level+1:])
	if title == "" {
		return 0, "", false
	}
	return level, title, true
}

func isFenceDelimiter(line string) bool {
	return strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~")
}

func buildImportPlans(doc handoffDoc, options importOptions) ([]importItemPlan, error) {
	checkpointTitle := strings.TrimSpace(options.CheckpointTitle)
	if checkpointTitle == "" {
		checkpointTitle = fmt.Sprintf("Import handoff: %s", doc.Title)
	}

	checkpointMetadata, err := buildMetadata(
		"source_file", options.FilePath,
		"source_title", doc.Title,
		"imported_at", options.ImportedAt.Format(time.RFC3339),
	)
	if err != nil {
		return nil, err
	}

	checkpointSummary := summarizeText(doc.Intro)
	if checkpointSummary == "" {
		checkpointSummary = fmt.Sprintf("Imported %d top-level sections from %s", len(doc.Sections), options.FilePath)
	}

	plans := []importItemPlan{{
		ParentIndex: -1,
		Item: projectmemory.CreateItemInput{
			ProjectKey:     options.ProjectKey,
			ItemType:       "checkpoint",
			Status:         options.CheckpointState,
			Title:          checkpointTitle,
			Summary:        checkpointSummary,
			BodyMD:         buildCheckpointBody(doc, options.FilePath),
			Tags:           mergeTags(options.GlobalTags, []string{"handoff", "import"}),
			Branch:         options.Branch,
			HeadSHA:        options.HeadSHA,
			SourceKind:     options.SourceKind,
			CreatedBy:      options.CreatedBy,
			CheckpointedAt: &options.ImportedAt,
			Metadata:       checkpointMetadata,
		},
		Ref: &projectmemory.CreateRefInput{
			ProjectKey: options.ProjectKey,
			RefKind:    "file",
			Label:      "source handoff",
			RepoPath:   options.FilePath,
			Metadata:   checkpointMetadata,
		},
		Event: projectmemory.CreateEventInput{
			ProjectKey: options.ProjectKey,
			EventType:  "imported",
			Actor:      options.CreatedBy,
			Summary:    fmt.Sprintf("Imported handoff from %s", options.FilePath),
			Payload:    checkpointMetadata,
		},
	}}

	for _, section := range doc.Sections {
		appendSectionPlan(&plans, section, 0, doc.Title, options)
	}

	return plans, nil
}

func appendSectionPlan(plans *[]importItemPlan, section handoffSection, parentIndex int, docTitle string, options importOptions) {
	if shouldSkipImportedSection(section) {
		for _, child := range section.Sections {
			appendSectionPlan(plans, child, parentIndex, docTitle, options)
		}
		return
	}

	classification := options.Rules.classify(section)
	metadata, _ := buildMetadata(
		"source_file", options.FilePath,
		"source_title", docTitle,
		"section_title", section.Title,
		"section_level", section.Level,
	)

	currentIndex := len(*plans)
	*plans = append(*plans, importItemPlan{
		ParentIndex: parentIndex,
		LinkType:    "relates_to",
		Item: projectmemory.CreateItemInput{
			ProjectKey: options.ProjectKey,
			ItemType:   classification.ItemType,
			Status:     classification.Status,
			Title:      section.Title,
			Summary:    summarizeText(section.Body),
			BodyMD:     strings.TrimSpace(section.Body),
			Platform:   firstNonEmpty(options.DefaultPlatform, classification.Platform),
			Area:       firstNonEmpty(options.DefaultArea, classification.Area),
			Tags:       mergeTags(options.GlobalTags, classification.Tags),
			Branch:     options.Branch,
			HeadSHA:    options.HeadSHA,
			SourceKind: options.SourceKind,
			CreatedBy:  options.CreatedBy,
			Metadata:   metadata,
		},
		Ref: &projectmemory.CreateRefInput{
			ProjectKey: options.ProjectKey,
			RefKind:    "file",
			Label:      section.Title,
			RepoPath:   options.FilePath,
			Metadata:   metadata,
		},
		Event: projectmemory.CreateEventInput{
			ProjectKey: options.ProjectKey,
			EventType:  "imported",
			Actor:      options.CreatedBy,
			Summary:    fmt.Sprintf("Imported section %s", section.Title),
			Payload:    metadata,
		},
	})

	for _, child := range section.Sections {
		appendSectionPlan(plans, child, currentIndex, docTitle, options)
	}
}

func shouldSkipImportedSection(section handoffSection) bool {
	return strings.TrimSpace(section.Body) == "" && len(section.Sections) > 0
}

func previewImport(plans []importItemPlan, doc handoffDoc, options importOptions) importPreview {
	preview := importPreview{
		SourceFile:  options.FilePath,
		ProjectKey:  options.ProjectKey,
		SectionTree: doc,
	}
	for index, plan := range plans {
		item := previewItemFromPlan(plan, index)
		if index == 0 {
			preview.Checkpoint = item
		} else {
			preview.Items = append(preview.Items, item)
		}
		if plan.Ref != nil {
			preview.Refs = append(preview.Refs, projectmemory.Ref{
				ItemID:      int64(index),
				ProjectKey:  options.ProjectKey,
				RefKind:     plan.Ref.RefKind,
				Label:       plan.Ref.Label,
				RepoPath:    plan.Ref.RepoPath,
				SymbolName:  plan.Ref.SymbolName,
				CommitSHA:   plan.Ref.CommitSHA,
				ExternalURL: plan.Ref.ExternalURL,
				Metadata:    plan.Ref.Metadata,
			})
		}
		preview.Events = append(preview.Events, projectmemory.Event{
			ItemID:     int64(index),
			ProjectKey: options.ProjectKey,
			EventType:  plan.Event.EventType,
			Actor:      plan.Event.Actor,
			Summary:    plan.Event.Summary,
			Payload:    plan.Event.Payload,
		})
		if plan.ParentIndex >= 0 {
			preview.Links = append(preview.Links, projectmemory.Link{
				ProjectKey: options.ProjectKey,
				FromItemID: int64(plan.ParentIndex),
				ToItemID:   int64(index),
				LinkType:   plan.LinkType,
				CreatedBy:  options.CreatedBy,
				Metadata:   plan.Event.Payload,
			})
		}
	}
	return preview
}

func executeImportPlans(ctx context.Context, store *projectmemory.Store, plans []importItemPlan, doc handoffDoc, options importOptions) (map[string]any, error) {
	createdItems := make([]projectmemory.Item, 0, len(plans))
	createdLinks := make([]projectmemory.Link, 0, len(plans))
	createdRefs := make([]projectmemory.Ref, 0, len(plans))
	createdEvents := make([]projectmemory.Event, 0, len(plans))
	createdIDs := make([]int64, len(plans))

	for index, plan := range plans {
		item, err := store.CreateItem(ctx, plan.Item)
		if err != nil {
			return nil, fmt.Errorf("create imported item %q: %w", plan.Item.Title, err)
		}
		createdItems = append(createdItems, *item)
		createdIDs[index] = item.ID

		if plan.Ref != nil {
			refInput := *plan.Ref
			refInput.ItemID = item.ID
			ref, err := store.CreateRef(ctx, refInput)
			if err != nil {
				return nil, fmt.Errorf("create ref for %q: %w", plan.Item.Title, err)
			}
			createdRefs = append(createdRefs, *ref)
		}

		eventInput := plan.Event
		eventInput.ItemID = item.ID
		event, err := store.CreateEvent(ctx, eventInput)
		if err != nil {
			return nil, fmt.Errorf("create event for %q: %w", plan.Item.Title, err)
		}
		createdEvents = append(createdEvents, *event)

		if plan.ParentIndex >= 0 {
			link, err := store.CreateLink(ctx, projectmemory.CreateLinkInput{
				ProjectKey: options.ProjectKey,
				FromItemID: createdIDs[plan.ParentIndex],
				ToItemID:   item.ID,
				LinkType:   plan.LinkType,
				Metadata:   plan.Event.Payload,
				CreatedBy:  options.CreatedBy,
			})
			if err != nil {
				return nil, fmt.Errorf("create link for %q: %w", plan.Item.Title, err)
			}
			createdLinks = append(createdLinks, *link)
		}
	}

	result := map[string]any{
		"source_file":  options.FilePath,
		"project_key":  options.ProjectKey,
		"checkpoint":   createdItems[0],
		"items":        createdItems[1:],
		"links":        createdLinks,
		"refs":         createdRefs,
		"events":       createdEvents,
		"section_tree": doc,
	}
	return result, nil
}

func previewItemFromPlan(plan importItemPlan, fakeID int) projectmemory.Item {
	return projectmemory.Item{
		ID:         int64(fakeID),
		ProjectKey: plan.Item.ProjectKey,
		ItemType:   plan.Item.ItemType,
		Status:     plan.Item.Status,
		Title:      plan.Item.Title,
		Summary:    plan.Item.Summary,
		BodyMD:     plan.Item.BodyMD,
		Platform:   plan.Item.Platform,
		Area:       plan.Item.Area,
		Tags:       plan.Item.Tags,
		Branch:     plan.Item.Branch,
		HeadSHA:    plan.Item.HeadSHA,
		SourceKind: plan.Item.SourceKind,
		CreatedBy:  plan.Item.CreatedBy,
		Metadata:   plan.Item.Metadata,
	}
}

func buildCheckpointBody(doc handoffDoc, sourceFile string) string {
	var builder strings.Builder
	builder.WriteString(fmt.Sprintf("Imported from `%s`.\n\n", sourceFile))
	if doc.Intro != "" {
		builder.WriteString(doc.Intro)
		builder.WriteString("\n\n")
	}
	builder.WriteString("## Imported sections\n\n")
	for _, section := range doc.Sections {
		builder.WriteString(fmt.Sprintf("- %s\n", section.Title))
		for _, child := range section.Sections {
			builder.WriteString(fmt.Sprintf("  - %s\n", child.Title))
		}
	}
	return strings.TrimSpace(builder.String())
}

const maxSummaryChars = 180

// truncateText shortens text to limit characters. It counts characters, not
// bytes, so it never cuts one in half.
func truncateText(text string, limit int) string {
	if runes := []rune(text); len(runes) > limit {
		return string(runes[:limit-3]) + "..."
	}
	return text
}

func summarizeText(body string) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}
	lines := strings.Split(body, "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "- ")
		line = strings.TrimPrefix(line, "* ")
		if line == "" {
			continue
		}
		return truncateText(line, maxSummaryChars)
	}
	return ""
}

func buildMetadata(entries ...any) ([]byte, error) {
	if len(entries)%2 != 0 {
		return nil, errors.New("metadata entries must be key/value pairs")
	}
	data := make(map[string]any, len(entries)/2)
	for index := 0; index < len(entries); index += 2 {
		key, ok := entries[index].(string)
		if !ok {
			return nil, errors.New("metadata key must be a string")
		}
		data[key] = entries[index+1]
	}
	encoded, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	return encoded, nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func mergeTags(parts ...[]string) []string {
	var all []string
	for _, group := range parts {
		all = append(all, group...)
	}
	return dedupeStrings(all)
}

func dedupeStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = slugSanitizer.ReplaceAllString(strings.ToLower(strings.TrimSpace(value)), "-")
		value = strings.Trim(value, "-")
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

var slugSanitizer = regexp.MustCompile(`[^a-z0-9]+`)
