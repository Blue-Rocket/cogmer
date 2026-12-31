package main

import (
	"bufio"
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// A cloud session's daemon serves the room to a page in the user's own browser, which dials it
// through the relay (D-301, D-382). Each connection opens with a token that only the task's own key
// can make, since the relay joins any dialer to the daemon's key.
const (
	// viewTokenLabel separates this token from every other value made from the task's key.
	viewTokenLabel = "cogmer-browser-view-v1"
)

// viewToken is the token a page sends, made from the task's own key, which its user's passkey
// certifies (D-386, a cloud task is certified by one passkey assertion that also approves it for its
// first room), or "" on a daemon that is no task's. The same key makes the same token after every
// wake, so a link a user holds stays good, and nothing is stored.
func (d *Daemon) viewToken() string {
	if d.cloud == nil {
		return ""
	}
	mac := hmac.New(sha256.New, d.id.private.Seed())
	mac.Write([]byte(viewTokenLabel))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// viewMux is the routes a page reaches through session s. Everything that shows a room, the room as
// the view draws it, the rooms, an image of a turn, the export and, for a passkey user's cloud
// session, the join record it asks the user to sign and the write that takes it (D-382), and the
// pausing and resuming of the session, is served
// only once the user's passkey has signed the page in (D-422, a cloud session's page reads nothing
// until the user's passkey signs in that browser, which admits a key the page keeps). The token alone
// reaches the sign-in, the daemon's version, a task's approval and its re-approval once that has run
// out, a task's user and their passkey's credential, the record a waiting or paused task asks the
// passkey to sign, with its expiry, command and room, the plugin's age and the sandbox's refused hosts.
func (d *Daemon) viewMux(s *viewSession) http.Handler {
	mux := http.NewServeMux()
	// A connection that is not signed in is told only that the daemon answers and its version, not the
	// session's peer identifier or how many rooms it holds.
	mux.HandleFunc("/healthz", sessionRead(func(w http.ResponseWriter, r *http.Request) {
		if s.signedIn {
			d.health(w, r)
			return
		}
		writeJSON(w, map[string]any{"ok": true, "version": version})
	}))
	mux.HandleFunc("/snapshot", s.needsSignIn(sessionRead(d.handleSnapshot)))
	mux.HandleFunc("/rooms", s.needsSignIn(sessionRead(d.handleRooms)))
	mux.HandleFunc("/image/", s.needsSignIn(sessionRead(d.handleImage)))
	mux.HandleFunc("/export", s.needsSignIn(sessionRead(d.handleExport)))
	mux.HandleFunc("/join", s.needsSignIn(sessionRead(d.handleJoinAsk)))
	mux.HandleFunc("/join/signed", s.needsSignIn(sessionAction(d.handleJoinSigned)))
	// The page's buttons pause and resume the session, as the commands typed in it do (D-462).
	mux.HandleFunc("/room/session/pause", s.needsSignIn(sessionAction(d.handleSharing(true))))
	mux.HandleFunc("/room/session/resume", s.needsSignIn(sessionAction(d.handleSharing(false))))
	// The page signs in: with the user's passkey over a challenge this daemon issued, which admits a
	// key the page keeps, or with that key's signature over this session's handshake hash.
	mux.HandleFunc("/signin/challenge", sessionRead(d.handleViewChallenge))
	mux.HandleFunc("/signin", sessionAction(func(w http.ResponseWriter, r *http.Request) { d.handleViewSignIn(s, w, r) }))
	mux.HandleFunc("/signin/key", sessionAction(func(w http.ResponseWriter, r *http.Request) { d.handleViewKey(s, w, r) }))
	// A cloud task asks the page for its user's passkey's certificate, and
	// takes it (D-386, a cloud task is certified by one passkey assertion). The task has no user to
	// sign in as until it takes it.
	// Once the task speaks for its user, the page is told what its command did only on the connection
	// that approved it or one signed in.
	mux.HandleFunc("/task", sessionRead(func(w http.ResponseWriter, r *http.Request) {
		d.answerTaskAsk(w, s.signedIn || s.approvedTask)
	}))
	// The approval's tap also signs this connection in, by a sign-in its approval record names (D-460,
	// one passkey tap approves a cloud task and signs in the browser that approves it).
	mux.HandleFunc("/task/signed", sessionAction(func(w http.ResponseWriter, r *http.Request) {
		d.handleTaskSigned(s, w, r)
	}))
	// The plugin's version and the newest release's, which the page shows the user when the plugin
	// is older (D-455, every daemon reads the newest release's version from its domain, and a cloud session or a user's own computer says when its plugin is older).
	mux.HandleFunc("/release", sessionRead(d.handleRelease))
	// The hosts the sandbox's proxy refused, with the message for whoever sets the allowed domains
	// (D-401, a daemon reaches its user's domain only at names under it).
	mux.HandleFunc("/egress", sessionRead(d.handleEgress))
	return mux
}

// viewSignInRefusal is the answer to a request for something only a signed-in page reads.
const viewSignInRefusal = "this page has to sign in with your passkey"

// viewSession is one connection of a cloud session's page. hash is the handshake hash of its Noise
// session, which a page key signs to prove it holds this session, and bound says the connection
// arrived through a handshake, so that the hash is one no other session has. A connection with no
// handshake is never signed in.
type viewSession struct {
	hash     [32]byte
	bound    bool
	signedIn bool
	// approvedTask says the task's approval arrived on this connection, which is then told what the
	// task's command did before the page signs in.
	approvedTask bool
}

// needsSignIn serves next only once the session is signed in.
func (s *viewSession) needsSignIn(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.signedIn {
			http.Error(w, viewSignInRefusal, http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

// cloudPageAddress is the address a sign-in record names for a cloud session's page on domain.
func cloudPageAddress(domain string) string { return "https://sign." + domain + cloudPagePath }

// handleViewChallenge gives the page a challenge to sign in with, and what the sign-in record names
// besides the page's own address and key. A task has no user to sign in as until its user approves it.
func (d *Daemon) handleViewChallenge(w http.ResponseWriter, r *http.Request) {
	if d.id == nil || !d.id.HasUser() || !IsP256ID(d.id.User) {
		http.Error(w, "this session has no user whose passkey signs in yet", http.StatusConflict)
		return
	}
	ch, err := d.issuePageChallenge()
	if err != nil {
		http.Error(w, "this session could not make a challenge", http.StatusInternalServerError)
		return
	}
	writeJSON(w, pageChallengeReply{Challenge: ch, User: d.id.User, Machine: d.ownMachineKey(), Credential: d.id.Passkey})
}

// handleViewSignIn takes a sign-in the user's passkey signed for this session's page, admits the page
// key it names and signs this session in.
func (d *Daemon) handleViewSignIn(s *viewSession, w http.ResponseWriter, r *http.Request) {
	if !s.bound {
		http.Error(w, "this connection has no handshake to sign in on", http.StatusUnauthorized)
		return
	}
	var in pageSignInLine
	if err := json.NewDecoder(io.LimitReader(r.Body, hostedMaxLine)).Decode(&in); err != nil {
		http.Error(w, "a sign-in does not read", http.StatusBadRequest)
		return
	}
	err := d.checkSignIn(in, s.hash, func(page string) error {
		if page != cloudPageAddress(d.domain()) {
			return errors.New("the sign-in names a page other than this session's page")
		}
		return nil
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}
	s.signedIn = true
	writeJSON(w, map[string]bool{"signedIn": true})
}

// viewKeyLine is what a page whose key this daemon admitted sends to sign a later session in.
type viewKeyLine struct {
	Key   string `json:"key"`
	Proof string `json:"proof"`
}

// handleViewKey signs this session in for a page whose key this daemon admitted, by that key's
// signature over this session's handshake hash.
func (d *Daemon) handleViewKey(s *viewSession, w http.ResponseWriter, r *http.Request) {
	if !s.bound {
		http.Error(w, "this connection has no handshake to sign in on", http.StatusUnauthorized)
		return
	}
	var in viewKeyLine
	if err := json.NewDecoder(io.LimitReader(r.Body, hostedMaxLine)).Decode(&in); err != nil {
		http.Error(w, "a page key's line does not read", http.StatusBadRequest)
		return
	}
	pub, err := parsePageKey(in.Key)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}
	if err := verifyPageProof(pub, s.hash, in.Proof); err != nil {
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}
	if !d.pageKeyAdmitted(in.Key) {
		http.Error(w, "this browser is not signed in to this session; sign in with your passkey", http.StatusUnauthorized)
		return
	}
	s.signedIn = true
	writeJSON(w, map[string]bool{"signedIn": true})
}

// The port speaks lines, not HTTP, so that the page needs no HTTP client, and what it parses is a
// length (D-301). The connection opens with the token on a line. Each request after it is a path on
// a line, which is a read, or "POST <path> <length>" and the body, which a signed record or a sign-in
// is. Each answer is a line of the status, the media type and the length of the body, then the body.
const (
	viewMaxLine  = 4096
	viewIdle     = 2 * time.Minute
	viewMaxBody  = 32 << 20
	viewMaxConns = 16
)

// ServeView serves the page's connections on l until it closes, at most viewMaxConns at a time.
func (d *Daemon) ServeView(l net.Listener) {
	slots := make(chan struct{}, viewMaxConns)
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		select {
		case slots <- struct{}{}:
			go func() {
				defer func() { <-slots }()
				s := &viewSession{}
				if nc, ok := c.(*noiseConn); ok {
					s.hash, s.bound = nc.hash, true
				}
				d.serveViewConn(c, s)
			}()
		default:
			c.Close()
		}
	}
}

// viewReply is what a handler writes, held until it is sent with its length.
type viewReply struct {
	header http.Header
	status int
	body   bytes.Buffer
	over   bool
}

func (r *viewReply) Header() http.Header { return r.header }
func (r *viewReply) WriteHeader(s int)   { r.status = s }
func (r *viewReply) Write(b []byte) (int, error) {
	if r.body.Len()+len(b) > viewMaxBody {
		r.over = true
		return 0, errors.New("the answer is too large for the page")
	}
	return r.body.Write(b)
}

func readViewLine(r *bufio.Reader) (string, error) {
	line, err := r.ReadSlice('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimRight(string(line), "\r\n"), nil
}

func writeViewReply(c net.Conn, status int, mediaType string, body []byte) error {
	_ = c.SetWriteDeadline(time.Now().Add(viewIdle))
	if mediaType == "" {
		mediaType = "application/octet-stream"
	}
	if _, err := fmt.Fprintf(c, "%d %s %d\n", status, mediaType, len(body)); err != nil {
		return err
	}
	_, err := c.Write(body)
	return err
}

// serveViewConn serves one connection as session s: it refuses one that does not open with the
// token, and answers each path after that from the routes above.
func (d *Daemon) serveViewConn(c net.Conn, s *viewSession) {
	defer c.Close()
	r := bufio.NewReaderSize(c, viewMaxLine)
	_ = c.SetReadDeadline(time.Now().Add(viewIdle))
	given, err := readViewLine(r)
	want := d.viewToken()
	if err != nil || want == "" || !hmac.Equal([]byte(given), []byte(want)) {
		_ = writeViewReply(c, http.StatusUnauthorized, "text/plain", []byte("this page needs the link's token\n"))
		return
	}
	mux := d.viewMux(s)
	for {
		_ = c.SetReadDeadline(time.Now().Add(viewIdle))
		req, err := readSessionRequest(r)
		if errors.Is(err, errBadSessionRequest) {
			if writeViewReply(c, http.StatusBadRequest, "text/plain", []byte(err.Error()+"\n")) != nil {
				return
			}
			continue
		}
		if err != nil {
			return
		}
		reply := &viewReply{header: http.Header{}, status: http.StatusOK}
		mux.ServeHTTP(reply, req)
		if reply.over {
			reply = &viewReply{header: http.Header{"Content-Type": {"text/plain"}}, status: http.StatusRequestEntityTooLarge}
			reply.body.WriteString("the answer is too large for the page\n")
		}
		mediaType := strings.TrimSpace(strings.SplitN(reply.header.Get("Content-Type"), ";", 2)[0])
		if writeViewReply(c, reply.status, mediaType, reply.body.Bytes()) != nil {
			return
		}
	}
}

// cloudPagePath is where the user's domain serves the page of a passkey user's cloud session, beside
// the signing page, so that the page's own origin is the one whose passkey assertions count (D-382,
// a passkey user's cloud session's link opens a page on their domain that reads the room and signs
// the session's joining).
const cloudPagePath = "/sign/cloud.html"

// cloudPageURL is the link that opens a passkey user's cloud session's page on domain: the key the
// page dials through the relay, the token and the room, in the fragment.
func cloudPageURL(domain, key, token, room string) string {
	v := url.Values{}
	v.Set("m", key)
	v.Set("k", token)
	if room != "" {
		v.Set("r", room)
	}
	return signBase(domain) + cloudPagePath + "#" + v.Encode()
}

// ownLinkPlaceholder stands in a turn of the room for a link to this session's page (D-384, a cloud
// session's daemon puts a placeholder in place of each link to the session's page before a turn
// enters the room).
const ownLinkPlaceholder = "[link to this session's page]"

// ownLinkChars are the characters of a link to a session's page, which escapes its fragment's
// values with url.Values, so a link ends at the first character outside them.
const ownLinkChars = `[A-Za-z0-9\-._~%+=&#:/?]*`

// withoutOwnLinks is text with each link that carries token, and the token wherever else it
// appears, replaced by ownLinkPlaceholder. A Markdown link whose target carries the token is
// replaced whole, and a full stop after a link is left after the placeholder. Text that does not
// hold the token comes back as it is.
func withoutOwnLinks(text, token string) string {
	if token == "" || !strings.Contains(text, token) {
		return text
	}
	link := `(?:https?://` + ownLinkChars + `)?` + regexp.QuoteMeta(token) + ownLinkChars
	text = regexp.MustCompile(`\[[^\]\n]*\]\(\s*<?`+link+`>?\s*\)`).ReplaceAllString(text, ownLinkPlaceholder)
	return regexp.MustCompile(link).ReplaceAllStringFunc(text, func(m string) string {
		kept := strings.TrimRight(m, ".")
		return ownLinkPlaceholder + m[len(kept):]
	})
}

// heldBackAnswerPlaceholder takes the place of the answer of a turn in which the session ran a cogmer
// command, which is kept out of the room (D-209, a command in a session is no turn of the room).
const heldBackAnswerPlaceholder = "[answer kept out of the room, because the assistant ran a cogmer command in this turn]"

// Placeholders for the addresses of pages that act for a session's user, which take their place in a
// turn before it enters the room.
const (
	signLinkPlaceholder   = "[link to a signing page]"
	localLinkPlaceholder  = "[link to a cogmer page on its writer's computer]"
	hostedLinkPlaceholder = "[link to a hosted cogmer page]"
)

// issuedLink is an http or https address in a turn, its scheme possibly broken by characters drawn
// as nothing, its host in brackets when it is an IPv6 address, ending before a space, a quotation
// mark, a bracket or a backtick; markdownIssuedLink is a Markdown link whose target is one.
var (
	issuedLink         = regexp.MustCompile(`(?i)` + issuedLinkPattern)
	markdownIssuedLink = regexp.MustCompile(`(?i)\[[^\]\n]*\]\(\s*<?(` + issuedLinkPattern + `)>?\s*\)`)
)

var issuedLinkPattern = func() string {
	gap := `[\x{00AD}\x{200B}-\x{200F}\x{2060}-\x{2064}\x{FEFF}]*`
	return `h` + gap + `t` + gap + `t` + gap + `p` + gap + `(?:s` + gap + `)?:` + gap + `/` + gap + `/` +
		`(?:\[[0-9a-f:.]+\])?[^\s<>"'\x60()\[\]{}]*`
}()

// issuedURL reads an address in a turn as a browser would reach it: with the characters drawn as
// nothing removed, a backslash read as a slash, and the host's percent-encoding decoded.
func issuedURL(raw string) (*url.URL, error) {
	raw = strings.ReplaceAll(strings.Map(func(r rune) rune {
		if invisible(r) {
			return -1
		}
		return r
	}, raw), `\`, "/")
	if scheme, rest, ok := strings.Cut(raw, "://"); ok {
		end := strings.IndexAny(rest, "/?#")
		if end < 0 {
			end = len(rest)
		}
		if host, err := url.PathUnescape(rest[:end]); err == nil {
			raw = scheme + "://" + host + rest[end:]
		}
	}
	return url.Parse(raw)
}

// samePort reports whether two ports are one number, so that a port written with leading zeros is
// the port a browser reaches.
func samePort(a, b string) bool {
	x, errA := strconv.Atoi(a)
	y, errB := strconv.Atoi(b)
	return errA == nil && errB == nil && x == y
}

// withoutIssuedLinks is text with each address of a page the daemon gives its user, which acts for
// that user, replaced by a placeholder: the signing pages of domain, a hosted user's page at one name
// under domain, and this computer's cogmer page at local, a loopback host and port, however the host
// is spelled. A Markdown link whose target is
// one is replaced whole, and punctuation after an address is left after the placeholder. A colleague's
// view shows such an address only as text, and this keeps it out of every other route a turn takes,
// such as the block given to a colleague's assistant, from which it could be repeated as a link.
func withoutIssuedLinks(text, domain, local string) string {
	if !strings.ContainsRune(text, ':') {
		return text
	}
	_, port, _ := net.SplitHostPort(local)
	placeholder := func(raw string) string {
		u, err := issuedURL(raw)
		if err != nil || u.Host == "" {
			return ""
		}
		host := browserHost(u)
		switch {
		case domain != "" && host == "sign."+strings.ToLower(domain):
			return signLinkPlaceholder
		case port != "" && samePort(u.Port(), port) && onOwnMachine(host):
			return localLinkPlaceholder
		case domain != "" && hostedLabelRe.MatchString(strings.TrimSuffix(host, "."+strings.ToLower(domain))) &&
			strings.HasSuffix(host, "."+strings.ToLower(domain)):
			// A hosted user's page, at one name under the domain, which nothing tells from the
			// domain's other names of one label.
			return hostedLinkPlaceholder
		}
		return ""
	}
	text = markdownIssuedLink.ReplaceAllStringFunc(text, func(m string) string {
		if ph := placeholder(markdownIssuedLink.FindStringSubmatch(m)[1]); ph != "" {
			return ph
		}
		return m
	})
	return issuedLink.ReplaceAllStringFunc(text, func(m string) string {
		kept := strings.TrimRight(m, ".,;:!?")
		if ph := placeholder(kept); ph != "" {
			return ph + m[len(kept):]
		}
		return m
	})
}

// handleViewLink answers the commands of a cloud session with the link to its room. The link holds
// the token, so the route is the local daemon's alone, as the others that read a secret are.
func (d *Daemon) handleViewLink(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Room string `json:"room"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	token := d.viewToken()
	switch {
	case token != "" && d.viewKey != "":
		// A passkey user's session, whose page signs its joining as well as reading the room, and
		// says whether the session waits for that.
		d.mu.Lock()
		waits := false
		if room, ok := d.roomFromPath("/room/" + req.Room); ok {
			waits = d.needsJoin(room.RoomID)
		}
		d.mu.Unlock()
		writeJSON(w, viewLink{URL: cloudPageURL(d.domain(), d.viewKey, token, req.Room), WaitsForJoin: waits})
	default:
		http.Error(w, "this daemon serves no page: it is no cloud session's, or it is not reachable through the relay", http.StatusServiceUnavailable)
	}
}

// viewLink is the link to a cloud session's page, and whether the session waits for its user to
// approve it for the room on that page.
type viewLink struct {
	URL          string `json:"url"`
	WaitsForJoin bool   `json:"waitsForJoin,omitempty"`
}

// cloudWatchLine is the line that says where to read the room from a cloud session, whose own
// page no browser outside its container reaches. It asks the daemon for the link, and says why
// when the daemon cannot make one.
func cloudWatchLine(room string) string {
	body, _ := json.Marshal(map[string]string{"room": room})
	resp, err := localPost(localClient(3*time.Second), "http://"+addr()+"/view/link", body)
	if err != nil {
		return "the room's page is in this cloud workspace and no browser of yours reaches it, and the link for yours could not be made because the daemon did not answer"
	}
	defer resp.Body.Close()
	var out viewLink
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&out) != nil || out.URL == "" {
		return "the room's page is in this cloud workspace and no browser of yours reaches it, and the link for yours could not be made yet; try again in a moment"
	}
	if out.WaitsForJoin {
		return fmt.Sprintf("Approve this session for the room with your passkey, and read the room, in your browser: %s\n"+
			"Until you approve it there, neither your colleagues' machines nor your own take part with this session in the room, and its turns are not shared.\n"+
			"The page shows the room only once your passkey signs you in on that browser, so the link alone reads nothing.", out.URL)
	}
	return fmt.Sprintf("Read this room in your browser: %s\nThe page shows the room only once your passkey signs you in on that browser, so the link alone reads nothing.", out.URL)
}

// The static page is sent a page of a room's turns and not all of them (D-308): the newest turns, up
// to pageTurns, stopping once their text comes to pageBytes when there are pageMinTurns, and then, when
// it asks, the turns before the oldest it holds in pages of the same size. They are variables so that
// a test can use small ones.
var (
	pageTurns    = 20
	pageBytes    = 300 << 10
	pageMinTurns = 10
)

// pageStart is where the page of turns that ends at end begins in all, counting back from the newest.
// A turn counts for its text and the Markdown made from it.
func pageStart(all []uiEvent, end int) int {
	start, size := end, 0
	for start > 0 {
		n := end - start
		if n >= pageTurns || (n >= pageMinTurns && size >= pageBytes) {
			break
		}
		start--
		size += len(all[start].Content)*2 + 300
	}
	return start
}

// handleSnapshot is one message of the view's stream, for a page that asks for it again in place
// of holding a stream open. It answers with the newest page of the room, or with the page before the
// turn a request names, and with the hash of the page when the page already holds it (D-307, D-308).
func (d *Daemon) handleSnapshot(w http.ResponseWriter, r *http.Request) {
	room, ok := d.roomFromPath("/room/" + r.URL.Query().Get("room"))
	if !ok {
		http.Error(w, "no such room", http.StatusNotFound)
		return
	}
	// A page that opens the room is about to need what colleagues wrote (D-305). A page that asks again
	// with the hash it holds, or for earlier turns, is already reading it, and waking the room at each
	// of its polls would keep a quiet room polled every second.
	if r.URL.Query().Get("since") == "" && r.URL.Query().Get("before") == "" {
		d.roomOpened(room.RoomID)
	}
	st, err := d.snapshot(room)
	if err != nil {
		http.Error(w, "could not read the room", http.StatusInternalServerError)
		return
	}
	all := st.Events
	if pageRunsNoSessions(r) {
		st.RunsNoSessions = true
		for i := range all {
			all[i].NotInSession = false
		}
	}
	if before := r.URL.Query().Get("before"); before != "" {
		end := 0
		for end < len(all) && all[end].key < before {
			end++
		}
		start := pageStart(all, end)
		page := all[start:end]
		d.renderTurns(room, page)
		for i := range page {
			page[i].Order = page[i].key
		}
		writeJSON(w, uiState{Room: st.Room, RoomName: st.RoomName, Events: page, Paged: true, Earlier: true, HasEarlier: start > 0})
		return
	}
	notGiven := 0
	for _, e := range all {
		if e.NotInSession {
			notGiven++
		}
	}
	start := pageStart(all, len(all))
	st.Events = all[start:]
	d.renderTurns(room, st.Events)
	for i := range st.Events {
		st.Events[i].Order = st.Events[i].key
	}
	st.Paged, st.Total, st.NotGiven, st.HasEarlier = true, len(all), notGiven, start > 0
	st.Hidden = st.hidden
	for _, e := range all {
		if e.Marked != "" {
			if st.Marks == nil {
				st.Marks = map[string]string{}
			}
			st.Marks[e.EventID] = e.Marked
		}
	}
	lists := st.Lists
	st.Lists = nil
	raw, err := json.Marshal(st)
	if err != nil {
		http.Error(w, "could not read the room", http.StatusInternalServerError)
		return
	}
	sum := sha256.Sum256(raw)
	st.Etag = hex.EncodeToString(sum[:8])
	if since := r.URL.Query().Get("since"); since != "" && since == st.Etag {
		// The page holds this state, and only the age of the lists moves while a room is quiet.
		writeJSON(w, map[string]any{"unchanged": true, "lists": lists})
		return
	}
	st.Lists = lists
	writeJSON(w, st)
}

// servesView says whether this daemon serves the page's port, which a cloud session's daemon does.
func (d *Daemon) servesView() bool { return d.inCloud() }

// inCloud says whether this daemon is a cloud session's: it runs in a cloud container, or it is a
// task's.
func (d *Daemon) inCloud() bool {
	return inCloudContainer() || d.cloud != nil
}

// cloudUploadsDir is the folder a cloud container saves a user's attachments in (D-304), which
// COGMER_UPLOADS_DIR names where a test needs another.
func cloudUploadsDir() string {
	if dir := os.Getenv("COGMER_UPLOADS_DIR"); dir != "" {
		return dir
	}
	return "/mnt/user-data/uploads"
}
