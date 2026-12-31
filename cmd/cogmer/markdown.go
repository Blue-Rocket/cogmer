package main

import (
	"bytes"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
	"golang.org/x/net/idna"
)

// A turn in the view is Markdown written by someone else, and it is untrusted text
// (D-211). The daemon renders it, so a test can read the result, and the page puts
// the result in the feed as it is. Everything that could act in the reader's browser
// is decided here: no markup a colleague wrote reaches the page as markup, a link is
// followed only when it is an http or https address, and nothing is fetched on the
// reader's behalf.
var markdownRenderer = goldmark.New(
	goldmark.WithExtensions(extension.GFM),
	goldmark.WithParserOptions(parser.WithASTTransformers(util.Prioritized(safeNodes{}, 100))),
	// A line break inside a paragraph is kept. People type a turn as lines, and the
	// page showed each of them.
	goldmark.WithRendererOptions(html.WithHardWraps()),
)

// readerDomain carries the reader's domain to safeNodes, which decides which addresses act for
// the reader.
var readerDomain = parser.NewContextKey()

// renderMarkdown returns the HTML for one turn's text, for a reader with no domain.
func renderMarkdown(src string) string { return renderMarkdownFor(src, "") }

// renderMarkdownFor returns the HTML for one turn's text, for a reader whose domain is domain.
func renderMarkdownFor(src, domain string) string {
	var out bytes.Buffer
	pc := parser.NewContext()
	pc.Set(readerDomain, domain)
	if err := markdownRenderer.Convert([]byte(src), &out, parser.WithContext(pc)); err != nil {
		return "<p>" + escapeHTMLText(src) + "</p>"
	}
	return out.String()
}

func escapeHTMLText(s string) string {
	return string(util.EscapeHTML([]byte(s)))
}

// safeNodes rewrites the parts of a parsed turn that goldmark would otherwise leave to
// its own defaults. Those defaults drop raw HTML silently, which loses text such as
// "put a <div> there", and they refuse a short list of address schemes where only two
// are wanted.
type safeNodes struct{}

func (safeNodes) Transform(doc *ast.Document, reader text.Reader, pc parser.Context) {
	source := reader.Source()
	domain, _ := pc.Get(readerDomain).(string)
	var found []ast.Node
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			switch n.(type) {
			case *ast.RawHTML, *ast.HTMLBlock, *ast.Link, *ast.AutoLink, *ast.Image:
				found = append(found, n)
			}
		}
		return ast.WalkContinue, nil
	})
	for _, n := range found {
		parent := n.Parent()
		if parent == nil {
			continue
		}
		switch n := n.(type) {
		case *ast.RawHTML:
			// Shown as the characters the colleague typed.
			var raw []byte
			for i := 0; i < n.Segments.Len(); i++ {
				seg := n.Segments.At(i)
				raw = append(raw, seg.Value(source)...)
			}
			parent.ReplaceChild(parent, n, literal(raw))
		case *ast.HTMLBlock:
			// Shown as a block of code, which is how a reader expects markup to look.
			block := ast.NewCodeBlock()
			lines := n.Lines()
			if n.HasClosure() {
				lines.Append(n.ClosureLine)
			}
			block.SetLines(lines)
			parent.ReplaceChild(parent, n, block)
		case *ast.Image:
			// An image would load from an address the colleague chose, which tells them
			// when the reader looked. It is shown as its address and never fetched.
			alt := string(nodeText(n, source))
			label := "[image] "
			if alt != "" {
				label = "[image: " + alt + "] "
			}
			parent.ReplaceChild(parent, n, literal([]byte(label+string(n.Destination))))
		case *ast.Link:
			dest := string(n.Destination)
			if followable(dest, domain) {
				openAway(n)
				if string(nodeText(n, source)) != dest && dest != "" {
					parent.InsertAfter(parent, n, literal([]byte(" ("+dest+")")))
				}
				continue
			}
			// Any other address is shown beside the text and cannot be followed.
			for c := n.FirstChild(); c != nil; {
				next := c.NextSibling()
				parent.InsertBefore(parent, n, c)
				c = next
			}
			if dest != "" {
				parent.InsertBefore(parent, n, literal([]byte(" ("+dest+")")))
			}
			parent.RemoveChild(parent, n)
		case *ast.AutoLink:
			dest := string(n.URL(source))
			if n.AutoLinkType == ast.AutoLinkURL && followable(dest, domain) {
				openAway(n)
				continue
			}
			parent.ReplaceChild(parent, n, literal(n.Label(source)))
		}
	}
}

// literal is text that is written out escaped, exactly as it is.
func literal(b []byte) *ast.String {
	s := ast.NewString(b)
	s.SetRaw(true)
	return s
}

// openAway marks a link to open in a new tab and to tell the page it leads to nothing
// about the reader's.
func openAway(n ast.Node) {
	n.SetAttributeString("target", []byte("_blank"))
	n.SetAttributeString("rel", []byte("noopener noreferrer"))
}

// followable is an address a reader may follow: http or https, with a host, that is neither the
// reader's own machine nor a page of a domain's that acts for the reader. Anything else, such as
// javascript:, data: or file:, is refused by what it is not and not by a list of what it is.
//
// An address on the reader's own machine, such as their cogmer's page at a loopback address, on a
// signing page, where their passkey answers, or on their own domain's account and hosted machine
// pages, opens a page of the reader's that acts for them, so a colleague's turn shows it as text and
// never as a link. A colleague's turn can carry such an address by accident, as when an assistant
// repeats its own user's signing address, and a reader who followed it would be asked to approve
// something they did not ask for. This stops that accident and is no boundary: an address that
// redirects to such a page, or a name such as one under nip.io that resolves to a loopback address,
// is followed. What protects the reader is the signing page's own checks, which name what the reader
// is asked to approve and refuse what the reader's own page did not ask for.
func followable(dest, domain string) bool {
	u, err := url.Parse(dest)
	if err != nil || u.Host == "" {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return !actsForReader(u, domain)
	}
	return false
}

// hostMapping writes a host as a browser looks it up, so that a host written in full-width
// characters or capitals is the host the browser reaches (UTS46).
var hostMapping = idna.New(idna.MapForLookup(), idna.Transitional(false), idna.CheckHyphens(false))

// actsForReader reports whether u is on the reader's own machine, on a domain's signing pages, or
// under the reader's own domain, whose account and hosted machine pages act for the reader. The host
// is read as a browser reads it: mapped by UTS46 first, and, when its last label is a number, as the
// IPv4 address a browser makes of it, so that 127.1, 2130706433, 0x7f000001 and 0177.0.0.1 are each
// the loopback address. A numeric host a browser could not read as an address is taken to act for
// the reader, since nothing here can say where it leads.
func actsForReader(u *url.URL, domain string) bool {
	host := browserHost(u)
	if strings.HasPrefix(host, "sign.") || domain != "" && strings.HasSuffix(host, "."+strings.ToLower(domain)) {
		return true
	}
	return onOwnMachine(host)
}

// browserHost is u's host as a browser looks it up: mapped by UTS46, in lower case, with no
// final full stop.
func browserHost(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	if mapped, err := hostMapping.ToASCII(host); err == nil {
		host = mapped
	}
	return strings.TrimSuffix(host, ".")
}

// onOwnMachine reports whether a host, as browserHost writes it, names the machine the browser
// runs on.
func onOwnMachine(host string) bool {
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback() || ip.IsUnspecified()
	}
	labels := strings.Split(host, ".")
	if numericLabel(labels[len(labels)-1]) {
		ip, ok := whatwgIPv4(labels)
		return !ok || ip.IsLoopback() || ip.IsUnspecified()
	}
	return false
}

// numericLabel reports whether a host's last label makes a browser read the host as an IPv4
// address: decimal digits, or 0x followed by hexadecimal digits or nothing.
func numericLabel(l string) bool {
	if l == "" {
		return false
	}
	if strings.HasPrefix(l, "0x") {
		l = l[2:]
		return strings.Trim(l, "0123456789abcdef") == ""
	}
	return strings.Trim(l, "0123456789") == ""
}

// whatwgIPv4 is the IPv4 address a browser makes of a host's labels, by the WHATWG URL standard:
// each label decimal, octal with a leading 0, or hexadecimal with 0x, the last label filling the
// bytes the others leave. It reports false for a host the standard refuses.
func whatwgIPv4(labels []string) (net.IP, bool) {
	if len(labels) > 1 && labels[len(labels)-1] == "" {
		labels = labels[:len(labels)-1]
	}
	if len(labels) == 0 || len(labels) > 4 {
		return nil, false
	}
	nums := make([]uint64, len(labels))
	for i, l := range labels {
		base := 10
		switch {
		case strings.HasPrefix(l, "0x"):
			l, base = l[2:], 16
		case len(l) > 1 && l[0] == '0':
			l, base = l[1:], 8
		}
		if l == "" {
			nums[i] = 0
			continue
		}
		n, err := strconv.ParseUint(l, base, 64)
		if err != nil {
			return nil, false
		}
		nums[i] = n
	}
	last := nums[len(nums)-1]
	for _, n := range nums[:len(nums)-1] {
		if n > 255 {
			return nil, false
		}
	}
	if last >= 1<<(8*(5-len(nums))) {
		return nil, false
	}
	v := last
	for i, n := range nums[:len(nums)-1] {
		v += n << (8 * (3 - i))
	}
	return net.IPv4(byte(v>>24), byte(v>>16), byte(v>>8), byte(v)), true
}

// nodeText is the plain text under a node.
func nodeText(n ast.Node, source []byte) []byte {
	var out []byte
	_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch c := c.(type) {
		case *ast.Text:
			out = append(out, c.Segment.Value(source)...)
		case *ast.String:
			out = append(out, c.Value...)
		}
		return ast.WalkContinue, nil
	})
	return out
}

// renderedTurnsKept bounds the turns whose rendering is remembered. A room's turns do not
// change once written, and the stream sends the whole room at every arrival, so without
// this a room of a thousand turns is rendered a thousand times for each one that comes.
const renderedTurnsKept = 4096

// renderedTurns remembers each turn's rendering by its event, and renders again if the
// text under an event, or the reader's domain, is ever different.
type renderedTurns struct {
	mu sync.Mutex
	by map[string]renderedTurn
}

type renderedTurn struct{ text, domain, html string }

func (r *renderedTurns) get(eventID, content, domain string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if t, ok := r.by[eventID]; ok && t.text == content && t.domain == domain {
		return t.html
	}
	html := renderMarkdownFor(content, domain)
	if r.by == nil || len(r.by) >= renderedTurnsKept {
		r.by = map[string]renderedTurn{}
	}
	r.by[eventID] = renderedTurn{content, domain, html}
	return html
}
