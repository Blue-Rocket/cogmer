package citetitle

import (
	"strings"
	"testing"
)

var heads = map[string]Head{
	"D-001": {Title: "Go, not TypeScript/Node or Python"},
	"D-054": {Title: "Verification gates sync on a live exchange", NewForm: true},
	"D-060": {Title: "A title (with a parenthesis)", NewForm: true},
	"D-076": {Title: "T", Tombstone: true},
	"D-140": {Title: "Peer names come from 8,280 combinations"},
	"D-900": {Title: "Claude's desktop app installs cogmer", NewForm: true},
	"D-901": {Title: "ID tokens are signed", NewForm: true},
}

// newFormEntry is a decision in the new form whose body is body.
func newFormEntry(body string) string {
	return "# D-456 — A room keeps its guest list\n\n**Date:** 2026-12-22 · **Status:** active · **Areas:** rooms\n\n" +
		"**Decision.** " + body + "\n\n**Why a decision.** It governs every later change.\n\n" +
		"**The maintainer's words.** On 2026-12-22: \"as D-001 says\".\n\n" +
		"**Rejected.**\n- *None.* It fails.\n"
}

func TestCheckCatchesEachKind(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want []string
	}{
		{"words of the title", "See D-054 (verification gates sync).", nil},
		{"after a comma", "As decided (D-054, gates sync on a live exchange).", nil},
		{"two after commas in one parenthesis", "As decided (D-054, gates sync; D-900, desktop app installs cogmer).", nil},
		{"the second of two in one parenthesis is read", "As decided (D-054, gates sync; D-900, an old title).", []string{KindWords}},
		{"wrapped across comment lines", "// as D-054 (verification\n// gates sync) says", nil},
		{"a word the title lacks", "See D-054 (verification gates every sync).", []string{KindWords}},
		{"words out of order", "See D-054 (sync gates verification).", []string{KindWords}},
		{"an old-form decision elsewhere is not checked", "See D-001 (the language).", nil},
		{"no few words outside a new-form entry", "See D-054.", nil},
		{"a tombstone elsewhere", "See D-076 (T).", nil},
		{"an old-form decision from a new-form entry", newFormEntry("See D-001 (the language)."), []string{KindWords}},
		{"no few words in a new-form entry", newFormEntry("See D-054."), []string{KindMissing}},
		{"a second citation needs none", newFormEntry("See D-054 (gates sync), and D-054 again."), nil},
		{"a tombstone from a new-form entry", newFormEntry("See D-076 (T)."), []string{KindTombstone}},
		{"the maintainer's words are not read", newFormEntry("A choice."), nil},
	}
	for _, c := range cases {
		var got []string
		for _, p := range Check(c.src, Scope(c.src), heads) {
			got = append(got, p.Kind)
		}
		if strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// Fix rewrites each kind of problem Check reports that needs no judgment, so that
// Check then reports nothing, and lists the ones it leaves.
func TestFixRewritesEachKindTheCheckReports(t *testing.T) {
	cases := []struct {
		name, src, want string
		left            int
	}{
		{"wrong words", "See D-054 (an old title).", "See D-054 (verification gates sync on a live exchange).", 0},
		{"wrong words after a comma", "As decided (D-054, an old title).", "As decided (D-054, verification gates sync on a live exchange).", 0},
		{"wrong words in two citations in one parenthesis", "As decided (D-054, an old title; D-900, another).",
			"As decided (D-054, verification gates sync on a live exchange; D-900, Claude's desktop app installs cogmer).", 0},
		{"a semicolon outside a parenthesis ends nothing", "See D-054; D-900, an aside (not a title).", "See D-054; D-900, an aside (not a title).", 0},
		{"wrong words wrapped across comment lines", "// as D-054 (an old\n// title) says", "// as D-054 (verification gates sync on a live exchange) says", 0},
		{"wrong words in a new-form entry", newFormEntry("See D-001 (the language)."), newFormEntry("See D-001 (Go, not TypeScript/Node or Python)."), 0},
		{"missing words in a new-form entry", newFormEntry("See D-054."), newFormEntry("See D-054 (verification gates sync on a live exchange)."), 0},
		{"a tombstone is left", newFormEntry("See D-076 (T)."), newFormEntry("See D-076 (T)."), 1},
		{"a quotation is left", `The page says "D-054 (an old title)".`, `The page says "D-054 (an old title)".`, 1},
		{"a title with a parenthesis is left", "See D-060 (an old title).", "See D-060 (an old title).", 1},
		{"a title with a number is left in a new-form entry", newFormEntry("See D-140."), newFormEntry("See D-140."), 1},
		{"a title naming a product keeps its capital", "See D-900 (an old title).", "See D-900 (Claude's desktop app installs cogmer).", 0},
		{"a title opening with an abbreviation keeps its capitals", "See D-901 (an old title).", "See D-901 (ID tokens are signed).", 0},
		{"words that pass are left alone", "See D-054 (gates sync), and D-001 (the language).", "See D-054 (gates sync), and D-001 (the language).", 0},
	}
	for _, c := range cases {
		got, changes := Fix(c.src, heads, nil)
		if got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
		left := 0
		for _, ch := range changes {
			if ch.Left != "" {
				left++
			}
		}
		if left != c.left {
			t.Errorf("%s: left %d citations, want %d: %+v", c.name, left, c.left, changes)
		}
		if c.left == 0 {
			if p := Check(got, Scope(got), heads); len(p) != 0 {
				t.Errorf("%s: Check still reports %+v", c.name, p)
			}
		}
	}

	src := "See D-054 (an old title) and D-060 (another)."
	if got, _ := Fix(src, heads, map[string]bool{"D-060": true}); got != src {
		t.Errorf("Fix limited to D-060 changed a citation of D-054: %q", got)
	}
}

// A second run of Fix changes nothing, so running it again is always safe.
func TestFixTwiceChangesNothing(t *testing.T) {
	src := newFormEntry("See D-054, D-001 (the language) and D-076 (T).") + "\n// as D-054 (an old\n// title) says\n"
	once, _ := Fix(src, heads, nil)
	if once == src {
		t.Fatal("the first run changed nothing, so this test shows nothing")
	}
	twice, changes := Fix(once, heads, nil)
	if twice != once {
		t.Errorf("the second run changed the text:\n%s\nto\n%s", once, twice)
	}
	for _, ch := range changes {
		if ch.Left == "" {
			t.Errorf("the second run rewrote %+v", ch)
		}
	}
}
