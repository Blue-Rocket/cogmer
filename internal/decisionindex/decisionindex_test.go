package decisionindex

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A decision is listed under each area it names, in order of number, with "(not built)"
// after a decision not yet built, and a tombstone is left out.
func TestRenderListsEachLiveDecisionUnderEachOfItsAreas(t *testing.T) {
	root := t.TempDir()
	write := func(rel, text string) {
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("docs/decisions/areas.md", "| Area | What it covers |\n|---|---|\n| rooms | what a room is |\n| sync | replicating events |\n| view | the browser view |\n")
	write("docs/decisions/D-002-b.md", "# D-002 — Sync waits\n\n**Date:** 2026-12-22 · **Status:** not built · **Areas:** sync\n")
	write("docs/decisions/D-001-a.md", "# D-001 — A room has a key\n\n**Date:** 2026-12-22 · **Status:** active · **Areas:** rooms, sync\n")
	write("docs/decisions/D-003-c.md", "# D-003 — Gone\n\n**Status:** withdrawn 2026-12-23. Replaced by D-001 (a room has a key).\n")

	got, err := Render(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"## rooms\n\nWhat a room is.\n\n- D-001 A room has a key\n\n## sync",
		"## sync\n\nReplicating events.\n\n- D-001 A room has a key\n- D-002 Sync waits (not built)\n",
		"## view\n\nThe browser view.\n\nNo decision names this area.\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the index lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "D-003") {
		t.Errorf("the index lists a tombstone:\n%s", got)
	}
}
