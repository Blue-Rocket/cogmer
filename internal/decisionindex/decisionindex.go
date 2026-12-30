// Package decisionindex renders docs/decisions/index.md, which lists each active or not
// built decision under each of its areas, by number and title, so that a maintainer or an
// agent can find the decisions bearing on a change by reading titles before opening any
// entry. The command that writes the file and the test that compares it share this
// package, so that the test fails exactly when the command would change the file.
package decisionindex

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Path is where the index is kept, relative to the repository root.
const Path = "docs/decisions/index.md"

var (
	headingLine = regexp.MustCompile(`(?m)^# (D-\d{3}) — (.+)$`)
	// The date line of an active or not built entry. A tombstone has a status line
	// with no date, so it never matches.
	dateLine = regexp.MustCompile(`(?m)^\*\*Date:\*\* \d{4}-\d{2}-\d{2} · \*\*Status:\*\* (active|not built) · \*\*Areas:\*\* ([a-z-]+(?:, [a-z-]+)*)$`)
	areaRow  = regexp.MustCompile(`(?m)^\| ([a-z-]+) \| (.*?) \|$`)
)

// An entry is one decision the index lists.
type entry struct {
	id, title string
	notBuilt  bool
	areas     []string
}

// Render returns the index for the repository at root: the areas in the order
// docs/decisions/areas.md lists them, each with what it covers and its decisions in order
// of number.
func Render(root string) (string, error) {
	src, err := os.ReadFile(filepath.Join(root, "docs/decisions/areas.md"))
	if err != nil {
		return "", err
	}
	var areas, covers []string
	for _, m := range areaRow.FindAllStringSubmatch(string(src), -1) {
		areas = append(areas, m[1])
		covers = append(covers, m[2])
	}
	if len(areas) == 0 {
		return "", fmt.Errorf("docs/decisions/areas.md lists no areas")
	}
	files, err := filepath.Glob(filepath.Join(root, "docs/decisions/D-*.md"))
	if err != nil {
		return "", err
	}
	sort.Strings(files)
	byArea := map[string][]entry{}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return "", err
		}
		e, ok := parse(string(data))
		if !ok {
			continue
		}
		for _, a := range e.areas {
			byArea[a] = append(byArea[a], e)
		}
	}

	var b strings.Builder
	b.WriteString("# Index of decisions\n\n")
	b.WriteString("Each active or not built decision, under each area it names, by number and title. A\n")
	b.WriteString("title states the decision, so read the section for the areas a change touches and open\n")
	b.WriteString("only the entries whose titles bear on it. `go run ./cmd/decisionindex` writes this file\n")
	b.WriteString("from the decisions' headings and date lines, so change a decision and run the command,\n")
	b.WriteString("and never edit this file. `ls docs/decisions/D-NNN-*` finds an entry's file.\n")
	for i, a := range areas {
		fmt.Fprintf(&b, "\n## %s\n\n%s\n\n", a, sentence(covers[i]))
		if len(byArea[a]) == 0 {
			b.WriteString("No decision names this area.\n")
			continue
		}
		for _, e := range byArea[a] {
			fmt.Fprintf(&b, "- %s %s", e.id, e.title)
			if e.notBuilt {
				b.WriteString(" (not built)")
			}
			b.WriteString("\n")
		}
	}
	return b.String(), nil
}

// parse reads one decision's file, and reports false for a tombstone.
func parse(src string) (entry, bool) {
	h := headingLine.FindStringSubmatch(src)
	d := dateLine.FindStringSubmatch(src)
	if h == nil || d == nil {
		return entry{}, false
	}
	return entry{
		id: h[1], title: strings.TrimSpace(h[2]),
		notBuilt: d[1] == "not built",
		areas:    strings.Split(d[2], ", "),
	}, true
}

// sentence makes a row of areas.md, written as a phrase, read as a sentence.
func sentence(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return s
	}
	s = strings.ToUpper(s[:1]) + s[1:]
	if !strings.HasSuffix(s, ".") {
		s += "."
	}
	return s
}
