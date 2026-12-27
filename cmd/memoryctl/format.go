package main

import (
	"flag"
	"fmt"
	"io"
	"strings"
	"unicode"
)

const (
	formatJSON = "json"
	formatText = "text"
)

func formatFlag(fs *flag.FlagSet) *string {
	return fs.String("format", formatJSON, "output format: json, or text with one line per item")
}

func checkFormat(format string) error {
	return checkAllowed("--format", format, []string{formatJSON, formatText})
}

// textLine is one item in text output.
type textLine struct {
	id       int64
	itemType string
	status   string
	title    string
}

type textSection struct {
	heading string
	lines   []textLine
}

func contextLines(items []contextItemSummary) []textLine {
	lines := make([]textLine, 0, len(items))
	for _, item := range items {
		lines = append(lines, textLine{item.ID, item.ItemType, item.Status, item.Title})
	}
	return lines
}

func semanticLines(hits []semanticHitSummary) []textLine {
	lines := make([]textLine, 0, len(hits))
	for _, hit := range hits {
		lines = append(lines, textLine{hit.ID, hit.ItemType, hit.Status, hit.Title})
	}
	return lines
}

// printLines prints one aligned line per item, or empty if there are none.
func printLines(out io.Writer, lines []textLine, empty string) error {
	return printSections(out, []textSection{{lines: lines}}, empty)
}

// printSections prints the sections that have items, aligned with each other,
// or empty if none has any.
func printSections(out io.Writer, sections []textSection, empty string) error {
	var idWidth, kindWidth int
	for _, section := range sections {
		for _, line := range section.lines {
			idWidth = max(idWidth, len(line.idText()))
			kindWidth = max(kindWidth, len(line.kind()))
		}
	}
	if idWidth == 0 {
		_, err := fmt.Fprintln(out, empty)
		return err
	}

	var text strings.Builder
	for _, section := range sections {
		if len(section.lines) == 0 {
			continue
		}
		indent := ""
		if section.heading != "" {
			if text.Len() > 0 {
				text.WriteString("\n")
			}
			fmt.Fprintf(&text, "%s:\n", section.heading)
			indent = "  "
		}
		for _, line := range section.lines {
			fmt.Fprintf(&text, "%s%-*s  %-*s  %s\n", indent, idWidth, line.idText(), kindWidth, line.kind(), oneLine(line.title))
		}
	}
	_, err := io.WriteString(out, text.String())
	return err
}

func (l textLine) idText() string { return fmt.Sprintf("#%d", l.id) }
func (l textLine) kind() string   { return l.itemType + "/" + l.status }

// oneLine replaces line breaks and control characters, which could also change
// the terminal, and collapses spaces.
func oneLine(text string) string {
	printable := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text)
	return strings.Join(strings.Fields(printable), " ")
}
