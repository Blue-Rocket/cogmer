// Command decisionindex writes docs/decisions/index.md, the list of each active or not
// built decision under each of its areas, from the decisions' headings and date lines.
// Run it from the repository root in the commit that adds a decision, changes a title,
// an area or a status, or makes an entry a tombstone:
//
//	go run ./cmd/decisionindex
//
// TestTheDecisionIndexIsWhatTheCommandWrites fails while the file differs from what this
// writes.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/Blue-Rocket/cogmer/internal/decisionindex"
)

func main() {
	index, err := decisionindex.Render(".")
	if err != nil {
		fmt.Fprintln(os.Stderr, "decisionindex:", err, "(run it from the repository root)")
		os.Exit(1)
	}
	if err := os.WriteFile(filepath.FromSlash(decisionindex.Path), []byte(index), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "decisionindex:", err)
		os.Exit(1)
	}
}
