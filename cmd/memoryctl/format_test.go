package main

import (
	"fmt"
	"strings"
	"testing"
)

func TestPrintSections(t *testing.T) {
	t.Parallel()
	var out strings.Builder
	err := printSections(&out, []textSection{
		{"First", []textLine{{5, "decision", "verified", "Token bucket"}}},
		{"Empty", nil},
		{"Second", []textLine{{120, "task", "open", "Two\nlines\twith \x1b[31mcolor and é"}}},
	}, "nothing")
	want := `First:
  #5    decision/verified  Token bucket

Second:
  #120  task/open          Two lines with [31mcolor and é
`
	if err != nil || out.String() != want {
		t.Errorf("got %v\n%s\nwant\n%s", err, out.String(), want)
	}

	out.Reset()
	if err := printSections(&out, []textSection{{"Empty", nil}}, "nothing"); err != nil || out.String() != "nothing\n" {
		t.Errorf("no items: %v, %q", err, out.String())
	}
}

func TestIntegrationFormatText(t *testing.T) {
	t.Parallel()
	db := requireDB(t)
	project := uniqueProject(t)
	text := func(want string, args ...string) {
		t.Helper()
		args = append(args, "--project", project, "--format", "text")
		if got := db.ok(args...); got != want {
			t.Errorf("%v: got\n%s\nwant\n%s", args, got, want)
		}
	}

	text(fmt.Sprintf("No current items in project %q.\n", project), "context")
	text("No results.\n", "search", "--query", "bucket")
	text("No results: this project has no embeddings yet. embed-sync --all creates them.\n", "semantic-search", "--query", "bucket")
	text("No results.\n", "semantic-search", "--query", "bucket", "--type", "task")
	text("No results.\n", "list")
	text("No results.\n", "checkpoints")

	decision := db.create("decision", "--project", project, "--title", "Token bucket", "--status", "verified")
	task := db.create("task", "--project", project, "--title", "Test it")
	note := db.create("note", "--project", project, "--title", "Bucket sizes")
	checkpoint := db.create("checkpoint", "--project", project, "--title", "Bucket works")

	line := func(item itemJSON) string {
		return fmt.Sprintf("#%d  %-17s  %s\n", item.ID, item.ItemType+"/"+item.Status, item.Title)
	}
	taskOnly := fmt.Sprintf("#%d  %s/%s  %s\n", task.ID, task.ItemType, task.Status, task.Title)
	text(taskOnly, "search", "--query", "test")
	text(taskOnly, "search", "--query", "test", "--compact")
	text(line(decision), "list", "--type", "decision")
	text(line(checkpoint), "checkpoints")

	db.ok("embed-sync", "--project", project, "--all", "--provider", "hash")
	text(taskOnly, "semantic-search", "--query", "test", "--type", "task")

	got := db.ok("context", "--project", project, "--query", "bucket", "--format", "text")
	for _, want := range []string{
		"Latest checkpoint:\n  #",
		"\n\nRecent decisions:\n  " + line(decision),
		"\n\nActive tasks:\n  " + line(task),
		"\n\nOther relevant items:\n  " + line(note),
	} {
		if !strings.Contains(got, want) {
			t.Errorf("context: got\n%s\nwant it to contain\n%s", got, want)
		}
	}
	if strings.Contains(got, "blockers") {
		t.Errorf("context shows an empty group:\n%s", got)
	}

	// JSON is the default.
	for _, args := range [][]string{
		{"context", "--project", project},
		{"search", "--project", project, "--query", "test"},
		{"semantic-search", "--project", project, "--query", "test"},
		{"list", "--project", project},
		{"checkpoints", "--project", project},
	} {
		if plain, explicit := db.ok(args...), db.ok(append(args, "--format", "json")...); plain != explicit || !strings.HasPrefix(strings.TrimLeft(plain, "["), "{") && !strings.HasPrefix(plain, "[") {
			t.Errorf("%v: the default is not the JSON output:\n%s", args, plain)
		}
	}
}
