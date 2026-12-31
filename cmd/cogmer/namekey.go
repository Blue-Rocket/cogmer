package main

import (
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// Names are compared in the form a person reading them sees, so that two names a person cannot
// tell apart are the same name wherever cogmer asks whether two colleagues are shown alike (D-316,
// a colleague the user has not named is shown by their claim, with the end of their key only where
// it tells two colleagues apart; D-315, a name the user gave more than one key is shown with the
// end of each key, and only the user settles it). The comparison is the skeleton of UTS #39, from
// Unicode's table of confusable characters (confusables_table.go), taken again after case folding.

// invisible reports whether r is drawn as nothing, or as a blank that is no space: a Unicode
// default-ignorable code point, such as a joiner, a variation selector or a Hangul filler, or the
// blank Braille pattern.
func invisible(r rune) bool {
	switch {
	case r == 0x00AD, r == 0x034F, r == 0x061C, r == 0x115F, r == 0x1160, r == 0x17B4, r == 0x17B5,
		r >= 0x180B && r <= 0x180F, r >= 0x200B && r <= 0x200F, r >= 0x202A && r <= 0x202E,
		r >= 0x2060 && r <= 0x206F, r == 0x2800, r == 0x3164, r >= 0xFE00 && r <= 0xFE0F, r == 0xFEFF,
		r == 0xFFA0, r >= 0xFFF0 && r <= 0xFFF8, r >= 0x1BCA0 && r <= 0x1BCA3,
		r >= 0x1D173 && r <= 0x1D17A, r >= 0xE0000 && r <= 0xE0FFF:
		return true
	}
	return false
}

// markRune is standInMark as a character.
var markRune = []rune(standInMark)[0]

// drawnAsMark holds characters drawn as a raised or middle dot that confusables.txt does not give
// the prototype of standInMark.
var drawnAsMark = map[rune]bool{0x02D1: true, 0x0F0B: true, 0x119E: true, 0x2E33: true, 0x318D: true}

// markLike reports whether r is standInMark, a character whose prototype in confusables.txt is
// standInMark's, or one drawn like it that the table leaves out.
func markLike(r rune) bool {
	if r == markRune || drawnAsMark[r] {
		return true
	}
	p, ok := confusables[r]
	return ok && (p == standInMark || drawnAsMark[[]rune(p)[0]] && len([]rune(p)) == 1)
}

// stopLike reports whether r is a full stop or a character whose prototype in confusables.txt is
// one.
func stopLike(r rune) bool {
	return r == '.' || confusables[r] == "."
}

var folder = cases.Fold()

// visible is name compatibility-normalized (NFKC) with every invisible character removed.
func visible(name string) string {
	return strings.Map(func(r rune) rune {
		if invisible(r) {
			return -1
		}
		return r
	}, norm.NFKC.String(name))
}

// skeleton is the UTS #39 skeleton of s: decomposed, each character replaced by its prototype,
// and decomposed again.
func skeleton(s string) string {
	var b strings.Builder
	for _, r := range norm.NFD.String(s) {
		if p, ok := confusables[r]; ok {
			b.WriteString(p)
		} else {
			b.WriteRune(r)
		}
	}
	return norm.NFD.String(b.String())
}

// nameKey is name in the form names are compared in: visible, its skeleton, case-folded and its
// skeleton again, so that neither a lookalike character nor a difference of case tells two names
// apart, with every character drawn like standInMark or like a full stop written as standInMark,
// so that a name with a full stop compares with a name followed by the end of a key typed with one.
func nameKey(name string) string {
	s := skeleton(folder.String(skeleton(visible(name))))
	return strings.Map(func(r rune) rune {
		if markLike(r) || stopLike(r) {
			return markRune
		}
		return r
	}, s)
}

// sameName reports whether a person could not tell names a and b apart.
func sameName(a, b string) bool { return nameKey(a) == nameKey(b) }

// keyCharKeys holds each character nameKey makes of a character a key is written in.
var keyCharKeys = func() map[rune]bool {
	out := map[rune]bool{}
	for _, c := range "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_" {
		for _, r := range skeleton(folder.String(skeleton(string(c)))) {
			out[r] = true
		}
	}
	return out
}()

// readsAsStandIn reports whether name ends as a name followed by the end of a key is written:
// standInMark, or a character drawn like it, followed to its end only by characters a key is
// written in, compared as nameKey compares them. A name holding the mark elsewhere, such as
// ジョン・スミス, and a name with a full stop, such as john.smith, do not.
func readsAsStandIn(name string) bool {
	s := []rune(skeleton(folder.String(skeleton(visible(name)))))
	i := len(s) - 1
	for i >= 0 && keyCharKeys[s[i]] {
		i--
	}
	return i > 0 && i < len(s)-1 && markLike(s[i])
}

// highlyRestrictive reports whether name passes the UTS #39 highly restrictive check: its
// letters, apart from those common to every script, are of one script, or of Latin with the
// scripts written together in Japanese, Chinese or Korean.
func highlyRestrictive(name string) bool {
	found := map[string]bool{}
	for _, r := range visible(name) {
		if unicode.Is(unicode.Common, r) || unicode.Is(unicode.Inherited, r) {
			continue
		}
		for script, table := range unicode.Scripts {
			if script != "Common" && script != "Inherited" && unicode.Is(table, r) {
				found[script] = true
				break
			}
		}
	}
	if len(found) <= 1 {
		return true
	}
	for _, allowed := range [][]string{{"Latin", "Han", "Hiragana", "Katakana"}, {"Latin", "Han", "Bopomofo"}, {"Latin", "Han", "Hangul"}} {
		within := true
		for s := range found {
			if !slices.Contains(allowed, s) {
				within = false
				break
			}
		}
		if within {
			return true
		}
	}
	return false
}

// claimTellsApart reports whether a claim is shown with the end of its key whatever else is
// shown: it reads as a name with the end of a key, or fails the highly restrictive check.
func claimTellsApart(claim string) bool {
	return readsAsStandIn(claim) || !highlyRestrictive(claim)
}

// splitStandIn splits arg at its last mark, a character drawn like the mark, or full stop, into
// the name and the end of a key, or reports false when arg holds none after its first character.
func splitStandIn(arg string) (name, end string, ok bool) {
	i, size := -1, 0
	for j, r := range arg {
		if markLike(r) || r == '.' {
			i, size = j, len(string(r))
		}
	}
	if i <= 0 {
		return "", "", false
	}
	return arg[:i], arg[i+size:], true
}
