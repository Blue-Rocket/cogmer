// Package citetitle reads the citations of decisions in the repository's files, and
// checks or rewrites their few words, which docs/writing.md requires, in a new-form
// entry and for a new-form decision, to be words of the cited decision's title (W-45). The tests and the program that rewrites them
// share it, so that the program fixes what the tests report and nothing else.
package citetitle

import (
	"io/fs"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// A Head is what a citation of a decision needs to know about the decision.
type Head struct {
	Title     string
	NewForm   bool
	Tombstone bool
}

var (
	headingLine = regexp.MustCompile(`(?m)^# (D-\d{3}) — (.+)$`)
	// The field only the new form has, which marks an entry as in it.
	newFormLine = regexp.MustCompile(`(?m)^\*\*Why a decision\.\*\*`)
	statusLine  = regexp.MustCompile(`(?m)^\*\*Status:\*\*`)
	dateLine    = regexp.MustCompile(`(?m)^\*\*Date:\*\*[^\n]*`)
	quotedField = regexp.MustCompile(`(?m)^\*\*The maintainer's words\.\*\*`)
	fieldLine   = regexp.MustCompile(`(?m)^\*\*[A-Z][^*\n]*\*\*`)
	citation    = regexp.MustCompile(`\bD-\d{3}\b`)
	// The few words after a citation, "D-054 (verification gates synchronization)",
	// or after the citation and a comma inside parentheses, "(D-054, verification gates
	// synchronization)", which end at the parenthesis or at a semicolon that opens the
	// next citation in it, "(D-054, verification gates synchronization; D-219, a user is a
	// master key)".
	glossAfter = regexp.MustCompile(`^ \(([^()]*)\)`)
	glossComma = regexp.MustCompile(`^, ([^();]*)[);]`)
	titleWord  = regexp.MustCompile(`[a-z0-9]+(?:['-][a-z0-9]+)*`)
	// A line break with the comment marker that opens the next line, so that a
	// citation wrapped across a comment's lines reads as one.
	lineOpening = regexp.MustCompile(`[ \t]*\n[ \t]*(?://+|#+|\*)?[ \t]*`)
)

// An Entry is one decision in a log: its number, its head, and its bytes.
type Entry struct {
	ID         string
	Head       Head
	Start, End int
}

// Entries splits a log, or a single decision's file, at its decision headings.
func Entries(log string) []Entry {
	locs := headingLine.FindAllStringSubmatchIndex(log, -1)
	entries := make([]Entry, 0, len(locs))
	for i, l := range locs {
		end := len(log)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		body := log[l[1]:end]
		entries = append(entries, Entry{
			ID:    log[l[2]:l[3]],
			Start: l[0],
			End:   end,
			Head: Head{
				Title:     strings.TrimSpace(log[l[4]:l[5]]),
				NewForm:   newFormLine.MatchString(body),
				Tombstone: statusLine.MatchString(body),
			},
		})
	}
	return entries
}

// Heads returns the head of every decision in a log.
func Heads(log string) map[string]Head {
	heads := map[string]Head{}
	for _, e := range Entries(log) {
		heads[e.ID] = e.Head
	}
	return heads
}

// A Span is a part of a file whose citations are checked, and the entry it belongs
// to when the file holds decisions.
type Span struct {
	Start, End int
	Entry      string
	NewForm    bool
}

// Scope returns the parts of src whose citations W-45 governs. A file without
// decisions is one span. In a new-form entry the heading and the date line are left
// out, and so are the maintainer's words, which are quoted as they were said.
func Scope(src string) []Span {
	entries := Entries(src)
	if len(entries) == 0 {
		return []Span{{Start: 0, End: len(src)}}
	}
	var spans []Span
	if entries[0].Start > 0 {
		spans = append(spans, Span{Start: 0, End: entries[0].Start})
	}
	for _, e := range entries {
		if !e.Head.NewForm {
			spans = append(spans, Span{Start: e.Start, End: e.End, Entry: e.ID})
			continue
		}
		from := e.Start
		if d := dateLine.FindStringIndex(src[e.Start:e.End]); d != nil {
			from = e.Start + d[1]
		}
		if q := quotedField.FindStringIndex(src[from:e.End]); q != nil {
			quoteEnd := e.End
			if next := fieldLine.FindStringIndex(src[from+q[1] : e.End]); next != nil {
				quoteEnd = from + q[1] + next[0]
			}
			spans = append(spans, Span{Start: from, End: from + q[0], Entry: e.ID, NewForm: true})
			from = quoteEnd
		}
		spans = append(spans, Span{Start: from, End: e.End, Entry: e.ID, NewForm: true})
	}
	return spans
}

// A Citation is one citation of a decision, with the few words after it if it has
// them. Offsets are into the file's source.
type Citation struct {
	ID                   string
	Entry                string
	NewForm              bool
	At                   int
	HasGloss             bool
	Gloss                string
	GlossStart, GlossEnd int
	Quoted               bool
}

// Find returns the citations in the spans of src.
func Find(src string, spans []Span) []Citation {
	var found []Citation
	for _, s := range spans {
		joined, orig := join(src[s.Start:s.End])
		for _, at := range citation.FindAllStringIndex(joined, -1) {
			c := Citation{ID: joined[at[0]:at[1]], Entry: s.Entry, NewForm: s.NewForm, At: s.Start + orig[at[0]]}
			rest := joined[at[1]:]
			var g []int
			if m := glossAfter.FindStringSubmatchIndex(rest); m != nil {
				g = m[2:4]
			} else if m := glossComma.FindStringSubmatchIndex(rest); m != nil && opensParenthesis(joined[:at[0]]) {
				g = m[2:4]
			}
			if g != nil {
				gs, ge := at[1]+g[0], at[1]+g[1]
				c.HasGloss = true
				c.Gloss = strings.Join(strings.Fields(joined[gs:ge]), " ")
				c.GlossStart = s.Start + orig[gs]
				c.GlossEnd = c.GlossStart
				if ge > gs {
					c.GlossEnd = s.Start + orig[ge-1] + 1
				}
			}
			c.Quoted = quoted(src, c.At)
			found = append(found, c)
		}
	}
	return found
}

// opensParenthesis reports whether a citation that follows before is the first thing in a
// parenthesis, or follows a semicolon inside one, where the few words follow a comma.
func opensParenthesis(before string) bool {
	if strings.HasSuffix(before, "(") {
		return true
	}
	return strings.HasSuffix(before, "; ") && strings.LastIndex(before, "(") > strings.LastIndex(before, ")")
}

// join replaces each line break, with the comment marker opening the next line,
// by one space, and returns the offset in text of each byte of the result.
func join(text string) (string, []int) {
	var b strings.Builder
	orig := make([]int, 0, len(text))
	last := 0
	copyTo := func(to int) {
		for i := last; i < to; i++ {
			b.WriteByte(text[i])
			orig = append(orig, i)
		}
	}
	for _, m := range lineOpening.FindAllStringIndex(text, -1) {
		copyTo(m[0])
		b.WriteByte(' ')
		orig = append(orig, m[0])
		last = m[1]
	}
	copyTo(len(text))
	return b.String(), orig
}

// quoted reports whether at falls inside a quotation on its line.
func quoted(src string, at int) bool {
	line := src[strings.LastIndex(src[:at], "\n")+1 : at]
	return strings.Count(line, `"`)%2 == 1 || strings.Count(line, "“") > strings.Count(line, "”")
}

// TitleWords returns the words of s as W-45 compares them.
func TitleWords(s string) []string {
	s = strings.NewReplacer("’", "'", "`", "").Replace(strings.ToLower(s))
	return titleWord.FindAllString(s, -1)
}

// WordsOfTitle reports whether every word of gloss is a word of title, in order.
func WordsOfTitle(gloss, title string) bool {
	words, from := TitleWords(title), 0
	g := TitleWords(gloss)
	if len(g) == 0 {
		return false
	}
	for _, w := range g {
		for from < len(words) && words[from] != w {
			from++
		}
		if from == len(words) {
			return false
		}
		from++
	}
	return true
}

// The kinds of problem Check reports.
const (
	KindTombstone = "tombstone"
	KindMissing   = "missing"
	KindWords     = "words"
)

// A Problem is a citation that breaks W-45.
type Problem struct {
	Citation
	Kind    string
	Line    int
	Message string
}

// Check reports each citation in the spans of src that breaks W-45. In a new-form
// entry every citation is checked: the first citation of each decision carries the
// few words, and no citation names a tombstone. Elsewhere only the few words given
// for a new-form decision are checked.
func Check(src string, spans []Span, heads map[string]Head) []Problem {
	var problems []Problem
	glossed := map[string]bool{}
	for _, c := range Find(src, spans) {
		head, ok := heads[c.ID]
		if !ok {
			continue // TestCitationsNameThingsThatExist reports it
		}
		key := c.Entry + " " + c.ID
		p := Problem{Citation: c, Line: strings.Count(src[:c.At], "\n") + 1}
		switch {
		case c.NewForm && head.Tombstone:
			p.Kind, p.Message = KindTombstone, "cites "+c.ID+", which is a tombstone; cite the entry that holds it now (W-45)"
		case !c.HasGloss && c.NewForm && !glossed[key]:
			p.Kind, p.Message = KindMissing, "cites "+c.ID+" without the few words; give words of its title, \""+head.Title+"\" (W-45)"
		case c.HasGloss && (c.NewForm || head.NewForm) && !WordsOfTitle(c.Gloss, head.Title):
			p.Kind, p.Message = KindWords, "cites "+c.ID+" as \""+c.Gloss+"\", which are not words of its title, \""+head.Title+"\", in its order (W-45)"
		}
		if c.HasGloss {
			glossed[key] = true
		}
		if p.Kind != "" {
			problems = append(problems, p)
		}
	}
	return problems
}

// A Change is a citation Fix rewrote, or one it left, with the reason in Left.
type Change struct {
	Line     int
	ID       string
	From, To string
	Left     string
}

// Fix rewrites the few words of each citation in src that Check reports to the
// cited decision's title, or adds them where they are missing. With only set, it
// touches only citations of those decisions. A citation it cannot rewrite without a
// judgment is left as it is and listed with the reason: one of a tombstone, since
// which entry to cite instead is a choice; one inside a quotation, whose words are
// someone's; one whose title would not read as the few words; and, in a new-form
// entry, one whose title holds code or a number, which that entry may not (W-44).
func Fix(src string, heads map[string]Head, only map[string]bool) (string, []Change) {
	type edit struct {
		from, to int
		text     string
	}
	var edits []edit
	var changes []Change
	for _, p := range Check(src, Scope(src), heads) {
		if len(only) > 0 && !only[p.ID] {
			continue
		}
		title := midSentence(heads[p.ID].Title)
		ch := Change{Line: p.Line, ID: p.ID, From: p.Gloss, To: title}
		switch {
		case p.Kind == KindTombstone:
			ch.Left = "it cites a tombstone, and which entry to cite instead is a judgment"
		case p.Quoted:
			ch.Left = "it is inside a quotation"
		case strings.ContainsAny(title, "()"):
			ch.Left = "its title holds a parenthesis, which would end the few words early"
		case p.NewForm && strings.Contains(title, "`"):
			ch.Left = "its title holds code, which a new-form entry may not name"
		case p.NewForm && strings.ContainsAny(title, "0123456789"):
			ch.Left = "its title holds a number, which a new-form entry may not hold"
		case p.Kind == KindMissing:
			at := p.At + len(p.ID)
			edits = append(edits, edit{at, at, " (" + title + ")"})
		default:
			edits = append(edits, edit{p.GlossStart, p.GlossEnd, title})
		}
		if ch.Left != "" {
			ch.To = ""
		}
		changes = append(changes, ch)
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].from > edits[j].from })
	for _, e := range edits {
		src = src[:e.from] + e.text + src[e.to:]
	}
	return src, changes
}

// properNames are the words a title may open with that keep their capital in a citation's few
// words, since a citation sits mid-sentence and every other opening word is written lower-case
// there.
var properNames = map[string]bool{
	"Anthropic": true, "ChatGPT": true, "Chrome": true, "Claude": true, "Codex": true, "Cowork": true,
	"Git": true, "GitHub": true, "Go": true, "Linux": true, "OpenAI": true, "Safari": true,
	"SQLite": true, "Windows": true,
}

// midSentence is a title as the few words of a citation: its first letter lower-case, unless the
// first word is a name or an abbreviation, which keeps its capitals.
func midSentence(title string) string {
	word := strings.FieldsFunc(title, func(r rune) bool { return r == ' ' || r == ',' || r == '\'' || r == '’' })
	if len(word) == 0 || properNames[word[0]] {
		return title
	}
	first := []rune(word[0])
	if !unicode.IsUpper(first[0]) || strings.IndexFunc(string(first[1:]), func(r rune) bool { return unicode.IsUpper(r) || unicode.IsDigit(r) }) >= 0 {
		return title
	}
	return string(unicode.ToLower(first[0])) + title[len(string(first[0])):]
}

// checkTests cite decisions that do not exist, as cases, and are not read.
var checkTests = map[string]bool{
	"cmd/cogmer/writing_test.go":   true,
	"cmd/cogmer/citations_test.go": true,
	"cmd/cogmer/structure_test.go": true,
}

// Sources returns the files, relative to root, whose citations of decisions, sections
// and behaviors the checks read: the documents, the decisions, the program's sources,
// the scripts and the plugin, but not the three check tests, whose cases cite things
// that do not exist.
func Sources(root string) ([]string, error) {
	var files []string
	add := func(rel string) {
		if !checkTests[rel] {
			files = append(files, rel)
		}
	}
	for _, pattern := range []string{"*.md", "docs/*.md", "docs/decisions/*.md", "docs/work/*.md", "cmd/cogmer/*.go", "scripts/*"} {
		matches, err := filepath.Glob(filepath.Join(root, pattern))
		if err != nil {
			return nil, err
		}
		for _, m := range matches {
			rel, _ := filepath.Rel(root, m)
			add(filepath.ToSlash(rel))
		}
	}
	err := filepath.WalkDir(filepath.Join(root, "plugin"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ext := filepath.Ext(path); !d.IsDir() && (ext == ".md" || ext == ".sh") {
			rel, _ := filepath.Rel(root, path)
			add(filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}
