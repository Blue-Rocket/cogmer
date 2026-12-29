package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// --- text from another machine, as cogmer gives it to a model ---

// unseen reports whether a person reading text would not see r while a model reading it
// would: a control character, a format character such as a zero-width space, a control that
// reorders text or a Unicode tag character, a character for private use or one Unicode has not
// assigned, a line or paragraph separator, a variation selector, or a character Unicode says is
// ignored when shown, such as a filler. Tag characters can spell a whole instruction that shows
// as nothing in a terminal or a browser.
func unseen(r rune) bool {
	if r < 0x7f {
		// The JSON encoder writes the controls below a space as escapes.
		return false
	}
	if !unicode.IsGraphic(r) {
		return true
	}
	return unicode.Is(unicode.Variation_Selector, r) || unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r) ||
		unicode.Is(blankLooking, r)
}

// blankLooking is the graphic characters that show as nothing, or as an empty cell, while a model
// reads each as a character of its own, and that Unicode does not mark to be ignored: a blank braille
// cell, a placeholder for an object, a filler of the Khitan script and a null note head.
var blankLooking = &unicode.RangeTable{
	R16: []unicode.Range16{
		{Lo: 0x2800, Hi: 0x2800, Stride: 1},
		{Lo: 0xfffc, Hi: 0xfffc, Stride: 1},
	},
	R32: []unicode.Range32{
		{Lo: 0x16fe4, Hi: 0x16fe4, Stride: 1},
		{Lo: 0x1d159, Hi: 0x1d159, Stride: 1},
	},
}

// escapeUnseen rewrites encoded JSON so that each character unseen reports is written as a
// \u escape, a pair of them beyond the first plane. A character outside a string is never one
// of them, so the result is JSON that decodes to the same values: a turn's text is kept as it
// was written (D-040, the injected block is fenced with an unforgeable value), and what a person
// cannot see becomes a code the model reads as such and anybody reading what it was given sees.
func escapeUnseen(js []byte) []byte {
	i := bytes.IndexFunc(js, unseen)
	if i < 0 {
		return js
	}
	var b bytes.Buffer
	b.Grow(len(js) + 32)
	b.Write(js[:i])
	for rest := js[i:]; len(rest) > 0; {
		r, n := utf8.DecodeRune(rest)
		switch {
		case n == 1 && r == utf8.RuneError:
			b.WriteByte(rest[0])
		case !unseen(r):
			b.Write(rest[:n])
		case r > 0xFFFF:
			hi, lo := utf16.EncodeRune(r)
			fmt.Fprintf(&b, `\u%04x\u%04x`, hi, lo)
		default:
			fmt.Fprintf(&b, `\u%04x`, r)
		}
		rest = rest[n:]
	}
	return b.Bytes()
}

// quotedName is a colleague's name as text cogmer gives a model writes it: a JSON string, whose
// quotation the name cannot close, since a quote or a backslash in it is escaped, and in which a
// character a person cannot see, and the marks that open and close a tag, are written as escapes.
// The name a colleague gives themselves is free text, and a name the user gave may be one the
// colleague offered, so a name written into cogmer's own words as it stands could read as those
// words (D-475, a name in cogmer's own words to a model is written as a quotation).
func quotedName(s string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return `""`
	}
	out := string(escapeUnseen(bytes.TrimSuffix(b.Bytes(), []byte("\n"))))
	// The marks a shell expands inside double quotes are escapes too, so a person who copies the
	// quotation into a command gives the command the escapes, which it reads back as the name.
	return strings.NewReplacer("<", `\u003c`, ">", `\u003e`, "$", `\u0024`, "`", `\u0060`).Replace(out)
}

// peerNameText is shown, the name peer is shown by, as text cogmer gives a model writes it:
// quoted when a person chose it, and as it stands when it is peer's key or the name derived from
// the key, which nobody chose.
func peerNameText(peer, shown string) string {
	if shown == "" || shown == peer || shown == PeerName(peer) {
		return shown
	}
	return quotedName(shown)
}

// calledText is calledOrKey as text cogmer gives a model writes it.
func (m *Membership) calledText(peer string) string {
	return peerNameText(peer, m.calledOrKey(peer))
}

// shownText is ShownAs as text cogmer gives a model writes it.
func (m *Membership) shownText(peer string) string {
	return peerNameText(peer, m.ShownAs(peer))
}

// noticeText is how a notice told to a session names peer: by the name the user gave them, or by the
// name derived from their key, and never by a name they claim (D-467, a session is told at its next
// prompt what its user changed about its room outside it), written as text cogmer gives a model
// writes it, since the user may have given the name a colleague offered.
func (m *Membership) noticeText(peer string) string {
	return peerNameText(peer, firstNonEmpty(m.Label(peer), PeerName(peer)))
}

// nameOrColleague is a name carried as text, such as the colleague an invitation is from, as text
// cogmer gives a model writes it, or "your colleague" when there is none.
func nameOrColleague(s string) string {
	if s == "" {
		return "your colleague"
	}
	return quotedName(s)
}

// shellSafe reports whether s, typed as a command's argument, reaches the command as written:
// letters, digits and the marks a key or a name with the end of a key holds, none of which a shell
// reads as anything but itself, and nothing a person cannot see. A name a colleague chose may hold
// a mark a shell expands or acts on, and Claude Code puts what the user types after a command into
// the command's shell line before the shell reads it.
func shellSafe(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if unseen(r) {
			return false
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("._-:@"+standInMark, r) {
			continue
		}
		return false
	}
	return true
}

// typedName is how a command line suggested to the user names peer: by the name they are shown
// by when a shell passes it on as written, and otherwise by their key, which nobody chooses and
// which a command takes in place of a name (D-476, a command line suggested to the user never
// carries a name in a form a shell would change).
func (m *Membership) typedName(peer string) string {
	if n := m.calledOrKey(peer); shellSafe(n) {
		return n
	}
	return peer
}

// inviteName is how a suggested invitation command names peer, whom the user is to invite again
// under a name: the name the user gave them when a shell passes it on as written, and otherwise a
// place for the user to write one (D-476, a command line suggested to the user never carries a name
// in a form a shell would change).
func (m *Membership) inviteName(peer string) string {
	if n := m.Label(peer); shellSafe(n) {
		return n
	}
	return "<what you call them>"
}
