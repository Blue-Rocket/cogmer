// Command citetitles rewrites the few words of each citation of a decision that are
// not words of its title, as docs/writing.md requires (W-45), to the title itself, and
// adds the title where a new-form entry's first citation of a decision has none. It
// reads the files the citation tests read, in the way they read them, and rewrites
// only what they report. Run it from the repository root, in the commit that changes a
// title:
//
//	go run ./cmd/citetitles [D-NNN ...]
//
// With decision numbers it rewrites only citations of those decisions; with none, every
// citation the tests report. It prints each citation it rewrote, and each it left
// because rewriting it needs a judgment, with the reason. A second run changes nothing.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Blue-Rocket/cogmer/internal/citetitle"
)

var decisionNumber = regexp.MustCompile(`^D-\d{3}$`)

func main() {
	if err := run(".", os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "citetitles:", err)
		os.Exit(1)
	}
}

func run(root string, args []string) error {
	only := map[string]bool{}
	for _, a := range args {
		if !decisionNumber.MatchString(a) {
			return fmt.Errorf("%q is not a decision number such as D-054", a)
		}
		only[a] = true
	}
	decisions, err := filepath.Glob(filepath.Join(root, "docs/decisions/D-*.md"))
	if err != nil {
		return err
	}
	if len(decisions) == 0 {
		return fmt.Errorf("found no decisions under %s; run it from the repository root", filepath.Join(root, "docs/decisions"))
	}
	var log strings.Builder
	for _, f := range decisions {
		data, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		log.Write(data)
		log.WriteString("\n")
	}
	heads := citetitle.Heads(log.String())
	for id := range only {
		if _, ok := heads[id]; !ok {
			return fmt.Errorf("%s has no file in docs/decisions", id)
		}
	}
	files, err := citetitle.Sources(root)
	if err != nil {
		return err
	}
	rewrote, left := 0, 0
	for _, rel := range files {
		path := filepath.Join(root, rel)
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		fixed, changes := citetitle.Fix(string(data), heads, only)
		for _, c := range changes {
			if c.Left != "" {
				left++
				fmt.Printf("%s:%d: left %s (%s): %s\n", rel, c.Line, c.ID, c.From, c.Left)
				continue
			}
			rewrote++
			fmt.Printf("%s:%d: %s (%s) -> (%s)\n", rel, c.Line, c.ID, c.From, c.To)
		}
		if fixed != string(data) {
			info, err := os.Stat(path)
			if err != nil {
				return err
			}
			if err := os.WriteFile(path, []byte(fixed), info.Mode()); err != nil {
				return err
			}
		}
	}
	fmt.Printf("rewrote %d citations, left %d\n", rewrote, left)
	return nil
}
