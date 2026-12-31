package main

import (
	"strings"
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// Names are compared in the form a person reading them sees, so that two names a person cannot
// tell apart are the same name wherever cogmer asks whether two colleagues are shown alike (D-316,
// a colleague the user has not named is shown by their claim, with the end of their key only where
// it tells two colleagues apart).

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

// markLike reports whether r is standInMark or a character drawn like it.
func markLike(r rune) bool {
	switch r {
	case 0x00B7, 0x0387, 0x1427, 0x16EB, 0x2022, 0x2027, 0x2219, 0x22C5, 0x2981, 0x2E31, 0x30FB, 0xA78F, 0xFF65:
		return true
	}
	return false
}

// latinLookalikes writes the Cyrillic and Greek small letters drawn like a Latin small letter as
// that letter. It holds the common ones and is no complete table of confusable characters; a name
// that mixes those scripts with Latin is told apart whatever it holds (claimTellsApart).
var latinLookalikes = strings.NewReplacer(
	"а", "a", "в", "b", "е", "e", "һ", "h", "і", "i", "ј", "j", "к", "k", "ӏ", "l", "м", "m", "н", "h",
	"о", "o", "р", "p", "ԛ", "q", "ѕ", "s", "т", "t", "у", "y", "ԝ", "w", "х", "x", "ԁ", "d", "с", "c",
	"α", "a", "β", "b", "ε", "e", "η", "n", "ι", "i", "κ", "k", "μ", "u", "ν", "v", "ο", "o", "ρ", "p",
	"τ", "t", "υ", "u", "χ", "x",
)

var folder = cases.Fold()

// nameKey is name in the form names are compared in: compatibility-normalized (NFKC), with every
// invisible character removed, case-folded, each character drawn like standInMark written as it,
// and the Cyrillic and Greek letters drawn like Latin ones written as those.
func nameKey(name string) string {
	s := strings.Map(func(r rune) rune {
		if invisible(r) {
			return -1
		}
		return r
	}, norm.NFKC.String(name))
	s = norm.NFKC.String(folder.String(s))
	s = strings.Map(func(r rune) rune {
		if markLike(r) {
			return []rune(standInMark)[0]
		}
		return r
	}, s)
	return latinLookalikes.Replace(s)
}

// sameName reports whether a person could not tell names a and b apart.
func sameName(a, b string) bool { return nameKey(a) == nameKey(b) }

// holdsMark reports whether name holds standInMark or a character drawn like it.
func holdsMark(name string) bool {
	return strings.ContainsFunc(name, markLike)
}

// readsAsStandIn reports whether name could be read as a name followed by the end of a key:
// it holds the mark or a character drawn like it, or ends in a full stop followed by at least
// standInChars characters of the alphabet a key is written in, as a command may be typed.
func readsAsStandIn(name string) bool {
	if holdsMark(name) {
		return true
	}
	i := strings.LastIndex(name, ".")
	if i < 0 || len(name)-i-1 < standInChars {
		return false
	}
	for _, r := range name[i+1:] {
		if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// mixedScript reports whether name mixes letters of Latin, Greek and Cyrillic, which a name
// written by one person in one alphabet does not do and a copy of another's name made of
// lookalike letters does.
func mixedScript(name string) bool {
	var latin, greek, cyrillic bool
	for _, r := range name {
		switch {
		case unicode.Is(unicode.Latin, r):
			latin = true
		case unicode.Is(unicode.Greek, r):
			greek = true
		case unicode.Is(unicode.Cyrillic, r):
			cyrillic = true
		}
	}
	return latin && (greek || cyrillic) || greek && cyrillic
}

// claimTellsApart reports whether a claim is shown with the end of its key whatever else is
// shown: it reads as a name with the end of a key, or mixes alphabets.
func claimTellsApart(claim string) bool {
	return readsAsStandIn(claim) || mixedScript(claim)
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
