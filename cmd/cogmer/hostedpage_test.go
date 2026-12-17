package main

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// hostedMachine is a hosted daemon whose user is a software passkey, serving its socket on a Unix
// socket of its own and registered with an in-process relay, as runDaemon serves them with
// COGMER_SOCKET set.
type hostedMachine struct {
	d       *Daemon
	room    Room
	post    func(promptReq)
	passkey *softPasskey
	socket  string
	relay   string
}

func newHostedMachine(t *testing.T) *hostedMachine {
	t.Helper()
	_, _, base := useTestRelay(t)
	d, room, post := promptRoom(t, false)
	// The machine speaks for a passkey user through a chain the passkey certified, as a hosted
	// machine does (D-309).
	u := newPasskeyUser(t, "hosted-"+t.Name())
	d.id.User = u.id(t)
	d.id.Chain = &Chain{Stamp: testStamp(t, u.id(t)), Custody: testCustodyNamed(t, u.key, u.id(t), d.id.private, "hosted")}
	d.id.Passkey = "Y3JlZGVudGlhbA"
	p := u.key
	d.pageStatic = x25519FromEd25519(d.id.private)

	dir, err := os.MkdirTemp("", "hp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "daemon.sock")
	l, _, err := listenLocalSocket(path)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: d.SocketHandler()}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })

	rl := listenRelay(base, d.id.private, true)
	t.Cleanup(func() { _ = rl.Close() })
	go d.ServeHostedView(rl.View())
	select {
	case <-rl.first:
	case <-time.After(5 * time.Second):
		t.Fatal("the hosted machine did not register with the relay")
	}
	return &hostedMachine{d: d, room: room, post: post, passkey: p, socket: path, relay: base}
}

// pageSession is a page's side of a session with a hosted machine, run in Go as the page runs it.
type pageSession struct {
	t    *testing.T
	c    *websocket.Conn
	send *noiseCipher
	recv *noiseCipher
	hash [32]byte
	buf  []byte
}

func openPageSession(t *testing.T, ctx context.Context, c *websocket.Conn, machine ed25519.PublicKey) *pageSession {
	t.Helper()
	c.SetReadLimit(4 << 20)
	rs, _ := ecdh.X25519().NewPublicKey(montgomeryFromEd25519(machine))
	in := newNoiseInitiator(rs)
	m1, _ := in.first()
	if err := c.Write(ctx, websocket.MessageBinary, m1); err != nil {
		t.Fatal(err)
	}
	_, m2, err := c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	send, recv, err := in.second(m2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	return &pageSession{t: t, c: c, send: send, recv: recv, hash: in.hash()}
}

// dialSocket opens a session at /session on the machine's socket, as the proxy relays a page's
// WebSocket from https://<id>.cogmer.ai/session.
func (h *hostedMachine) dialSocket(t *testing.T, ctx context.Context) *pageSession {
	t.Helper()
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", h.socket)
	}}}
	c, _, err := websocket.Dial(ctx, "ws://abc.example.test/session", &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		t.Fatal(err)
	}
	return openPageSession(t, ctx, c, h.d.id.private.Public().(ed25519.PublicKey))
}

// dialRelay opens a session through the relay, at the machine's key with the noise1 protocol.
func (h *hostedMachine) dialRelay(t *testing.T, ctx context.Context) *pageSession {
	t.Helper()
	pub := h.d.id.private.Public().(ed25519.PublicKey)
	q := url.Values{"key": {relayKey(pub)}, "proto": {relayProtoNoise}}
	c, _, err := websocket.Dial(ctx, h.relay+"/dial?"+q.Encode(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return openPageSession(t, ctx, c, pub)
}

func (s *pageSession) write(b []byte) {
	s.t.Helper()
	if err := s.c.Write(context.Background(), websocket.MessageBinary, s.send.mustSeal(b)); err != nil {
		s.t.Fatal(err)
	}
}

func (s *pageSession) line(l string) { s.write([]byte(l + "\n")) }

// reply reads one answer, or reports "closed" when the machine ended the session first.
func (s *pageSession) reply() (string, []byte) {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for {
		if nl := bytes.IndexByte(s.buf, '\n'); nl >= 0 {
			f := strings.Fields(string(s.buf[:nl]))
			if len(f) != 3 {
				s.t.Fatalf("a status line %q", s.buf[:nl])
			}
			n, _ := strconv.Atoi(f[2])
			if len(s.buf)-nl-1 >= n {
				body := append([]byte(nil), s.buf[nl+1:nl+1+n]...)
				s.buf = s.buf[nl+1+n:]
				return f[0], body
			}
		}
		_, m, err := s.c.Read(ctx)
		if err != nil {
			return "closed", nil
		}
		p, err := s.recv.open(m)
		if err != nil {
			s.t.Fatal(err)
		}
		s.buf = append(s.buf, p...)
	}
}

func (s *pageSession) get(path string) (string, []byte) {
	s.line(path)
	return s.reply()
}

func (s *pageSession) postJSON(path string, v any) (string, []byte) {
	body, _ := json.Marshal(v)
	s.write(append([]byte(fmt.Sprintf("POST %s %d\n", path, len(body))), body...))
	return s.reply()
}

// pageKey is the key a page makes and keeps, and signs each session's handshake hash with.
type pageKey struct{ key *ecdsa.PrivateKey }

func newPageKey(t *testing.T) pageKey {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pageKey{k}
}

func (k pageKey) public() string {
	raw, _ := k.key.PublicKey.Bytes()
	return b64Strict.EncodeToString(raw)
}

// proof signs the handshake hash as WebCrypto's ECDSA does: r and s, 32 bytes each.
func (k pageKey) proof(t *testing.T, hash [32]byte) string {
	digest := sha256.Sum256(pageSessionMessage(hash))
	r, s, err := ecdsa.Sign(rand.Reader, k.key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return b64Strict.EncodeToString(sig)
}

// challenge asks the machine for a challenge on a session of its own, as a page does before it
// sends the user to the signing page.
func (h *hostedMachine) challenge(t *testing.T, ctx context.Context) pageChallengeReply {
	t.Helper()
	s := h.dialSocket(t, ctx)
	status, body := s.get("challenge")
	if status != "200" {
		t.Fatalf("a page that asked for a challenge was answered %s %s", status, body)
	}
	var ch pageChallengeReply
	if err := json.Unmarshal(body, &ch); err != nil {
		t.Fatal(err)
	}
	if next, _ := s.get("/rooms"); next != "closed" {
		t.Errorf("a session that only asked for a challenge was answered %s for a request", next)
	}
	return ch
}

// signInLine is what a page sends after the user signed in with passkey p on the signing page.
func signInLine(t *testing.T, ch pageChallengeReply, p *softPasskey, k pageKey, hash [32]byte) string {
	t.Helper()
	return signInLineFor(t, "https://abc.example.test", ch, p, k, hash)
}

// signInLineFor is signInLine for the page at page.
func signInLineFor(t *testing.T, page string, ch pageChallengeReply, p *softPasskey, k pageKey, hash [32]byte) string {
	t.Helper()
	rec := PageSignIn{Scheme: pageSignInScheme, User: ch.User, Machine: ch.Machine, Page: page,
		PageKey: k.public(), Challenge: ch.Challenge}
	h := rec.Hash()
	line, _ := json.Marshal(pageSignInLine{Record: rec, Assertion: p.assert(t, h[:]), Proof: k.proof(t, hash)})
	return "signin " + string(line)
}

// A hosted page signs in with the user's passkey over a challenge the machine issued, inside its
// session at the machine's socket, then reads the room and acts in it, and a later session through
// the relay signs in with the key the page keeps (D-345).
func TestAHostedPageSignsInWithItsPasskeyAndReadsAndActsInItsSession(t *testing.T) {
	h := newHostedMachine(t)
	h.post(promptReq{Host: "claude", SessionID: "s", PromptID: "p1", Prompt: "a turn a hosted page reads"})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	ch := h.challenge(t, ctx)
	if ch.User != h.d.id.User || ch.Machine != h.d.ownMachineKey() || ch.Credential != h.d.id.Passkey {
		t.Errorf("the challenge names %+v", ch)
	}
	k := newPageKey(t)
	s := h.dialSocket(t, ctx)
	if status, body := s.get(signInLine(t, ch, h.passkey, k, s.hash)); status != "200" {
		t.Fatalf("a page signed in with the user's passkey was answered %s %s", status, body)
	}
	status, body := s.get("/snapshot?room=" + url.QueryEscape(h.room.RoomName))
	if status != "200" || !bytes.Contains(body, []byte("a turn a hosted page reads")) {
		t.Fatalf("a signed-in page asked for the room and got %s %.200s", status, body)
	}
	if status, body := s.postJSON("/pair/new", pairNewRequest{Peer: newTestUser(t).id, Name: "Bob"}); status != "200" || !bytes.Contains(body, []byte(`"/pair/`)) {
		t.Errorf("a signed-in page that began a pairing was answered %s %s", status, body)
	}
	if status, _ := s.get("/pair/new"); status != "405" {
		t.Errorf("an action asked for as a read was answered %s", status)
	}
	if status, _ := s.get("/hook/prompt"); status != "404" {
		t.Errorf("a hook route in a hosted session was answered %s", status)
	}

	r := h.dialRelay(t, ctx)
	if status, body := r.get("key " + k.public() + " " + k.proof(t, r.hash)); status != "200" {
		t.Fatalf("a page that signed in before was answered %s %s through the relay", status, body)
	}
	if status, body := r.get("/rooms"); status != "200" || !bytes.Contains(body, []byte(h.room.RoomName)) {
		t.Errorf("a page signed in with its key asked for the rooms and got %s %s", status, body)
	}
	if raw, err := os.ReadFile(pageKeysPath()); err != nil || !bytes.Contains(raw, []byte(k.public())) {
		t.Errorf("the admitted page key is not on disk: %v %s", err, raw)
	}
}

// A connection that reaches the socket or the relay and proves nothing gets nothing: no room, no
// action, and no answer to a request after it asked for a challenge (D-325).
func TestAnUnauthenticatedHostedSessionGetsNothing(t *testing.T) {
	h := newHostedMachine(t)
	h.post(promptReq{Host: "claude", SessionID: "s", PromptID: "p1", Prompt: "nobody signed in reads this"})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	k := newPageKey(t)
	for name, dial := range map[string]func(*testing.T, context.Context) *pageSession{"socket": h.dialSocket, "relay": h.dialRelay} {
		for _, first := range []string{
			"/snapshot?room=" + url.QueryEscape(h.room.RoomName),
			"/rooms",
			"POST /pair/new 2",
			"key",
			"signin {}",
			"",
		} {
			s := dial(t, ctx)
			if first == "key" {
				first = "key " + k.public() + " " + k.proof(t, s.hash) // a key the machine never admitted
			}
			status, body := s.get(first)
			if status != "401" || bytes.Contains(body, []byte("nobody signed in reads this")) {
				t.Errorf("%s: a session that opened with %.40q was answered %s %s", name, first, status, body)
			}
			if next, body := s.get("/rooms"); next != "closed" {
				t.Errorf("%s: after a refusal a request was answered %s %s", name, next, body)
			}
		}
	}
	s := h.dialSocket(t, ctx)
	s.line("challenge")
	if status, body := s.reply(); status != "200" || bytes.Contains(body, []byte("nobody signed in reads this")) {
		t.Errorf("a challenge was answered %s %s", status, body)
	}
}

// A sign-in is refused when another passkey signed it, when its challenge was used, expired, altered
// or never issued, when it names another machine, or when its page key's proof is for another
// session.
func TestAHostedPagesSignInWithAWrongPasskeyIsRefused(t *testing.T) {
	h := newHostedMachine(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	k := newPageKey(t)

	try := func(name string, line func(s *pageSession) string) {
		t.Helper()
		s := h.dialSocket(t, ctx)
		if status, body := s.get(line(s)); status != "401" {
			t.Errorf("%s: a sign-in was answered %s %s", name, status, body)
		}
	}
	other := newSoftPasskey(t)
	try("another passkey", func(s *pageSession) string { return signInLine(t, h.challenge(t, ctx), other, k, s.hash) })
	try("a challenge never issued", func(s *pageSession) string {
		ch := h.challenge(t, ctx)
		ch.Challenge = b64Strict.EncodeToString(make([]byte, 32))
		return signInLine(t, ch, h.passkey, k, s.hash)
	})
	try("an expired challenge", func(s *pageSession) string {
		ch := h.challenge(t, ctx)
		var err error
		if ch.Challenge, err = h.d.makePageChallenge(time.Now().Add(-time.Second)); err != nil {
			t.Fatal(err)
		}
		return signInLine(t, ch, h.passkey, k, s.hash)
	})
	try("a challenge whose expiry was moved", func(s *pageSession) string {
		ch := h.challenge(t, ctx)
		raw, _ := b64Strict.DecodeString(ch.Challenge)
		raw[6]++ // about 18 hours later
		ch.Challenge = b64Strict.EncodeToString(raw)
		return signInLine(t, ch, h.passkey, k, s.hash)
	})
	try("another machine", func(s *pageSession) string {
		ch := h.challenge(t, ctx)
		_, priv, _ := ed25519.GenerateKey(rand.Reader)
		ch.Machine = relayKey(priv.Public().(ed25519.PublicKey))
		return signInLine(t, ch, h.passkey, k, s.hash)
	})
	try("a proof for another session", func(s *pageSession) string {
		return signInLine(t, h.challenge(t, ctx), h.passkey, k, [32]byte{1})
	})
	try("an assertion made on another page", func(s *pageSession) string {
		p := *h.passkey
		p.origin = "https://abc.example.test"
		return signInLine(t, h.challenge(t, ctx), &p, k, s.hash)
	})

	ch := h.challenge(t, ctx)
	s := h.dialSocket(t, ctx)
	if status, body := s.get(signInLine(t, ch, h.passkey, k, s.hash)); status != "200" {
		t.Fatalf("the right sign-in was answered %s %s", status, body)
	}
	try("a challenge used once already", func(s *pageSession) string { return signInLine(t, ch, h.passkey, newPageKey(t), s.hash) })
	if strings.Contains(string(mustRead(t, pageKeysPath())), "\"page\": \"\"") {
		t.Error("a page key was admitted without its page")
	}
}

// A machine whose operator's certificate names its public name takes a sign-in only for the page at
// that name, so a sign-in signed for another user's page admits no key here (D-345).
func TestAHostedMachineTakesASignInOnlyForThePageAtItsPublicName(t *testing.T) {
	h := newHostedMachine(t)
	h.d.mu.Lock()
	chain := *h.d.id.Chain
	chain.Hosting = &Hosting{Machine: HostedCert{PublicName: "k3x9q.example.test"}}
	h.d.id.Chain = &chain
	h.d.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	k := newPageKey(t)
	s := h.dialSocket(t, ctx)
	if status, body := s.get(signInLineFor(t, "https://abc.example.test", h.challenge(t, ctx), h.passkey, k, s.hash)); status != "401" {
		t.Errorf("a sign-in for a page at another name was answered %s %s", status, body)
	}
	s = h.dialSocket(t, ctx)
	if status, body := s.get(signInLineFor(t, "https://k3x9q.example.test", h.challenge(t, ctx), h.passkey, k, s.hash)); status != "200" {
		t.Errorf("a sign-in for the page at the machine's public name was answered %s %s", status, body)
	}
}

// A turn whose text holds a script or markup reaches the hosted page as escaped text inside the
// HTML the daemon wrote, so that the page puts nothing a colleague typed into the page as markup.
func TestATurnThatHoldsMarkupReachesAHostedPageInert(t *testing.T) {
	h := newHostedMachine(t)
	hostile := `<script>alert(1)</script><img src=x onerror="alert(2)"><a href="javascript:alert(3)">x</a>`
	h.post(promptReq{Host: "claude", SessionID: "s", PromptID: "p1", Prompt: hostile})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	k := newPageKey(t)
	s := h.dialSocket(t, ctx)
	if status, body := s.get(signInLine(t, h.challenge(t, ctx), h.passkey, k, s.hash)); status != "200" {
		t.Fatalf("sign-in: %s %s", status, body)
	}
	status, body := s.get("/snapshot?room=" + url.QueryEscape(h.room.RoomName))
	if status != "200" {
		t.Fatalf("snapshot: %s", status)
	}
	var st struct {
		Events []struct {
			HTML string `json:"html"`
		} `json:"events"`
	}
	if err := json.Unmarshal(body, &st); err != nil || len(st.Events) == 0 {
		t.Fatalf("snapshot: %v %s", err, body)
	}
	html := st.Events[len(st.Events)-1].HTML
	for _, bad := range []string{"<script", "<img", "onerror=\"", "href=\"javascript"} {
		if strings.Contains(html, bad) {
			t.Errorf("the turn's HTML holds %q: %s", bad, html)
		}
	}
	if !strings.Contains(html, "&lt;script&gt;") {
		t.Errorf("the turn's script is not shown as text: %s", html)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// buildHostedPage runs scripts/build-hosted.sh into a directory of the test's own.
func buildHostedPage(t *testing.T) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "page")
	cmd := exec.Command("bash", filepath.Join("..", "..", "scripts", "build-hosted.sh"), out)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build-hosted.sh: %v\n%s", err, b)
	}
	return out
}

// The hosted page's own scripts, as scripts/build-hosted.sh builds them, sign in with a passkey,
// read the room, poll it as the view does, take an action and sign in again with the key they keep,
// against a hosted daemon over its session at /session and through the relay, in Node, so that the
// page's JavaScript and the daemon's Go are checked against each other (D-345). The page learns its
// machine from a stand-in for the proxy that serves it, and the wake ping goes to a stand-in for the
// wake endpoint. It needs Node and skips without it.
func TestTheHostedPagesScriptsSignInReadAndActInNode(t *testing.T) {
	if testing.Short() {
		t.Skip("runs Node")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node on PATH")
	}
	var mu sync.Mutex
	b, bAddr := pairingColleague(t)
	// A new machine its operator has just made, which the page claims, and the account service the
	// page then sends the claim, the chains and the credential to, or, for a claim whose answer was
	// lost, the chains and the credential with an assertion the passkey made on the page over the
	// account service's challenge, which the account service takes only from the machine's own page
	// (D-360).
	fresh := newUnclaimedMachine(t, "the token from the sign-up")
	freshDirect := httptest.NewServer(fresh.d.SocketHandler())
	t.Cleanup(freshDirect.Close)
	const freshPage = "https://abc.example.test"
	var claims, finished []string
	var challenge [32]byte
	account := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		refuse := func(code int, why string) {
			w.WriteHeader(code)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": why})
		}
		if r.Method != http.MethodPost {
			refuse(http.StatusMethodNotAllowed, r.Method)
			return
		}
		if r.URL.Path == "/api/claim/begin" {
			switch {
			case r.Header.Get("Origin") != freshPage:
				refuse(http.StatusForbidden, "only the machine's own page begins a claim")
			case len(finished) > 0:
				refuse(http.StatusConflict, "this machine is certified")
			default:
				_, _ = rand.Read(challenge[:])
				_ = json.NewEncoder(w).Encode(map[string]string{"challenge": b64Strict.EncodeToString(challenge[:]), "rpId": testDomain})
			}
			return
		}
		var req struct {
			Claim      string          `json:"claim"`
			Chain      Chain           `json:"chain"`
			Custody    *MachineCustody `json:"custody"`
			Credential string          `json:"credential"`
			Assertion  Assertion       `json:"assertion"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		_, err := req.Chain.Verify(req.Chain.UserID(), fresh.d.id.PeerID)
		switch {
		case err != nil:
			refuse(http.StatusForbidden, err.Error())
		case req.Custody == nil || req.Custody.VerifyFor(req.Chain.UserID(), fresh.d.id.PeerID) != nil || req.Credential != fresh.d.id.Passkey:
			refuse(http.StatusForbidden, "the custody record or the credential is not the machine's")
		case r.URL.Path == "/api/claim":
			claims = append(claims, req.Claim)
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "claimed"})
		case r.URL.Path == "/api/claim/passkey":
			pub, _, err := UserKey(req.Chain.UserID())
			if err == nil {
				err = req.Assertion.verifyFor(relyingParty{site: testDomain, origin: freshPage}, pub, challenge)
			}
			switch {
			case r.Header.Get("Origin") != freshPage:
				refuse(http.StatusForbidden, "only the machine's own page finishes a claim")
			case err != nil:
				refuse(http.StatusForbidden, "the assertion: "+err.Error())
			case req.Assertion.VerifyBy(req.Chain.UserID(), challenge) == nil:
				refuse(http.StatusInternalServerError, "an assertion made on the page counted as a record of the user's")
			default:
				finished = append(finished, req.Credential)
				_ = json.NewEncoder(w).Encode(map[string]string{"status": "claimed"})
			}
		default:
			refuse(http.StatusNotFound, r.URL.Path)
		}
	}))
	t.Cleanup(account.Close)
	h := newHostedMachine(t)
	h.post(promptReq{Host: "claude", SessionID: "s", PromptID: "p1", Prompt: "a turn the hosted page reads in node"})
	theirWords := colleagueRunsTheirSide(t, b, h.d)
	wordsFile := filepath.Join(t.TempDir(), "words")
	direct := httptest.NewServer(h.d.SocketHandler())
	t.Cleanup(direct.Close)
	// dead is an address where no WebSocket opens: a listener that closes every connection it takes.
	// It holds its port for the whole test, where a closed server's port can be given to the next
	// server the test starts, such as the wake endpoint's, which then answers the page's dial.
	dead, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dead.Close() })
	go func() {
		for {
			c, err := dead.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	var wakes []string
	wakeStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		wakes = append(wakes, r.Method+" "+r.URL.Path)
		mu.Unlock()
	}))
	t.Cleanup(wakeStub.Close)
	pkcs8, err := x509.MarshalPKCS8PrivateKey(h.passkey.key)
	if err != nil {
		t.Fatal(err)
	}
	absent, _, _ := ed25519.GenerateKey(rand.Reader)

	dir := buildHostedPage(t)
	for src, name := range map[string]string{"../../web/hosted/session.test.mjs": "session.test.mjs", "../../web/sign/record.js": "record.js"} {
		if err := os.WriteFile(filepath.Join(dir, name), mustRead(t, src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	machine := h.d.ownMachineKey()
	// A stand-in for the proxy that serves the page, which names the machine for the page's host
	// name at the page's fixed path (D-362, a hosted page asks its own server for its machine's key).
	var machineAsked int
	pageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/cogmer-machine" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		machineAsked++
		mu.Unlock()
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]string{"machine": machine, "name": r.Host})
	}))
	t.Cleanup(pageServer.Close)
	cmd := exec.Command(node, "--test", "--test-reporter=tap", "session.test.mjs")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"COGMER_TEST_RELAY="+h.relay,
		"COGMER_TEST_DIRECT=ws"+strings.TrimPrefix(direct.URL, "http")+"/session",
		"COGMER_TEST_DEAD=ws://"+dead.Addr().String()+"/session",
		"COGMER_TEST_KEY="+machine,
		"COGMER_TEST_PAGE="+pageServer.URL,
		"COGMER_TEST_ABSENT_KEY="+relayKey(absent),
		"COGMER_TEST_PASSKEY="+b64Strict.EncodeToString(pkcs8),
		"COGMER_TEST_WAKE="+wakeStub.URL,
		"COGMER_TEST_ROOM="+h.room.RoomName,
		"COGMER_TEST_PEER="+newTestUser(t).id,
		"COGMER_TEST_TEXT=a turn the hosted page reads in node",
		"COGMER_TEST_SELF="+h.d.id.Peer(),
		"COGMER_TEST_PAIR_STRING="+pairingString(b.id.Peer(), bAddr, "Bob"),
		"COGMER_TEST_WORDS="+wordsFile,
		"COGMER_TEST_CLAIM_DIRECT=ws"+strings.TrimPrefix(freshDirect.URL, "http")+"/session",
		"COGMER_TEST_CLAIM_KEY="+fresh.d.ownMachineKey(),
		"COGMER_TEST_CLAIM_TOKEN=the token from the sign-up",
		"COGMER_TEST_ACCOUNT="+account.URL,
		"COGMER_TEST_CLAIM_PAGE="+freshPage)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "# pass 17") {
		t.Fatalf("node --test: %v\n%s", err, out)
	}
	mu.Lock()
	defer mu.Unlock()
	if machineAsked != 2 {
		t.Errorf("the page's server was asked for the machine %d times, want twice: for its own host name and for another", machineAsked)
	}
	if len(wakes) != 1 || wakes[0] != "POST /"+machine {
		t.Errorf("the wake endpoint was sent %q, want one POST naming the machine", wakes)
	}
	if got, want := string(mustRead(t, wordsFile)), <-theirWords; got != want {
		t.Errorf("the page compared %q and the colleague %q", got, want)
	}
	if !h.d.members.IsVerified(b.id.Peer()) {
		t.Error("the colleague the page paired with is not verified")
	}
	if len(claims) != 1 || claims[0] != "the token from the sign-up" || !fresh.d.id.HasUser() {
		t.Errorf("the account service was sent the claims %q, and the new machine has a user: %v", claims, fresh.d.id.HasUser())
	}
	if len(finished) != 1 {
		t.Errorf("the account service finished the claims of %q, want one", finished)
	}
}

// The hosted page's files name no domain, so that the files a release hashes are the ones every
// operator serves at its own domain, and the page reaches every service through its own origin
// (D-369, a hosted page reaches every service through its own origin).
func TestTheHostedPagesFilesNameNoDomain(t *testing.T) {
	dir := buildHostedPage(t)
	for name, b := range hostedPageFiles(t, dir) {
		for _, domain := range []string{"cogmer.ai", "cogmer.dev"} {
			if i := strings.Index(string(b), domain); i >= 0 {
				t.Errorf("%s names %s: %.80q", name, domain, string(b)[max(0, i-40):])
			}
		}
	}
}

// hostedPageFiles is every file of the hosted page built in dir, by its path there, its fonts
// under fonts/ among them.
func hostedPageFiles(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	err := filepath.WalkDir(dir, func(path string, e os.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = mustRead(t, path)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// The hosted page carries a policy that runs only its own scripts, loads no image from an address,
// allows no style but its own and the table alignments the daemon writes, and contacts nothing but
// its own origin (D-348, D-369). The page holds no inline script and no
// inline handler, so that markup a renderer let through could not run even if the policy did not
// stop it.
func TestTheHostedPageIsBuiltWithAStrictPolicyAndNoInlineScript(t *testing.T) {
	dir := buildHostedPage(t)
	page := string(mustRead(t, filepath.Join(dir, "index.html")))
	header := strings.TrimSpace(string(mustRead(t, "../../web/hosted/policy.txt")))
	// The header the page is served with also forbids framing it, which a meta tag cannot say.
	if !strings.HasSuffix(header, "; frame-ancestors 'none'") {
		t.Errorf("the header policy does not forbid framing the page: %s", header)
	}
	policy := strings.TrimSuffix(header, "; frame-ancestors 'none'")
	if want := "<!doctype html>\n<meta charset=\"utf-8\">\n<meta http-equiv=\"Content-Security-Policy\" content=\"" + policy + "\">\n"; !strings.HasPrefix(page, want) {
		t.Errorf("the page does not open with its policy, before anything it governs:\n%.400s", page)
	}
	for _, want := range []string{
		"default-src 'none'", "script-src 'self';", "img-src blob:;", "base-uri 'none'", "form-action 'none'",
		"connect-src 'self';",
	} {
		if !strings.Contains(policy, want) {
			t.Errorf("the policy lacks %q: %s", want, policy)
		}
	}
	for _, banned := range []string{"'unsafe-inline'", "'unsafe-eval'", "'wasm-unsafe-eval'", "*", "data:", "http:", "wss: ", "tailcat"} {
		if strings.Contains(policy, banned) {
			t.Errorf("the policy holds %q: %s", banned, policy)
		}
	}
	// The only styles allowed in an attribute are the alignments the renderer writes in a table.
	for _, align := range []string{"left", "center", "right"} {
		sum := sha256.Sum256([]byte("text-align:" + align))
		if h := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"; !strings.Contains(policy, h) {
			t.Errorf("the policy does not allow text-align:%s by its hash %s", align, h)
		}
	}
	if n := strings.Count(policy, "'sha256-"); n != 3 {
		t.Errorf("the policy allows %d hashed styles, want the 3 alignments", n)
	}
	scripts := regexp.MustCompile(`<script[^>]*>`).FindAllString(page, -1)
	if len(scripts) != 3 {
		t.Errorf("the page has %d scripts: %q", len(scripts), scripts)
	}
	for _, s := range scripts {
		if !strings.Contains(s, ` src="`) {
			t.Errorf("an inline script: %s", s)
		}
	}
	if m := regexp.MustCompile(`(?i)\son[a-z]+=`).FindString(page); m != "" {
		t.Errorf("the page holds an inline handler %q", m)
	}
	if strings.Contains(page, "<style") || strings.Contains(page, " style=") {
		t.Error("the page holds a style of its own, which its policy refuses")
	}
}

// Two builds of the hosted page in different places are the same bytes, so the hashes a release
// publishes name files anyone can rebuild (D-349).
func TestTheHostedPageBuildsToTheSameBytesInAnotherPlace(t *testing.T) {
	a, b := buildHostedPage(t), buildHostedPage(t)
	files := func(dir string) map[string]string {
		out := map[string]string{}
		for name, body := range hostedPageFiles(t, dir) {
			out[name] = fmt.Sprintf("%x", sha256.Sum256(body))
		}
		return out
	}
	fa, fb := files(a), files(b)
	if len(fa) != 14 || fmt.Sprint(fa) != fmt.Sprint(fb) {
		t.Errorf("two builds differ:\n%v\n%v", fa, fb)
	}
}

// A release's hashes of a page a domain serves are checked by rebuilding the page from the release's
// commit, and against what an address serves: scripts/check-page.sh passes for the page as built and
// served, and fails for a served file that differs and for a commit whose page no longer matches its
// hashes. It does so for the hosted page and, with --sign, for the signing page and the cloud
// session's page beside it, at the address under /sign/ that a domain serves them at (D-349), and
// for the link's page that the domain serves at /i and /r (D-404).
func TestCheckPageComparesARebuiltAndAServedPageWithTheReleasesHashes(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the page and runs git")
	}
	for _, c := range []struct {
		name, flag, build, sums, under, script, source string
	}{
		{"hosted", "", "scripts/build-hosted.sh", "page-checksums.txt", "", "hosted.js", "cmd/cogmer/ui.html"},
		{"sign", "--sign", "scripts/build-sign.sh", "sign-checksums.txt", "sign", "cloud.js", "web/sign/sign.js"},
	} {
		t.Run(c.name, func(t *testing.T) {
			checkPageAgainstARelease(t, c.flag, c.build, c.sums, c.under, c.script, c.source)
		})
	}
}

// checkPageAgainstARelease releases the page that build builds in a repository of its own, checks it
// with check-page.sh and flag, as built and as served under the path under, and then changes script
// as served and source in a later commit, each of which the check has to report.
func checkPageAgainstARelease(t *testing.T, flag, build, sums, under, script, source string) {
	repo := t.TempDir()
	for _, f := range []string{
		"scripts/build-hosted.sh", "scripts/build-sign.sh", "scripts/check-page.sh", "scripts/page-checksums.sh", "cmd/cogmer/ui.html",
		"web/view/poll.js", "web/view/relay-client.js", "web/view/elsewhere.js", "web/hosted/session.js", "web/hosted/pairing.js", "web/hosted/machines.js", "web/hosted/hosted.js", "web/hosted/policy.txt",
		"web/sign/index.html", "web/sign/sign.js", "web/sign/record.js", "web/sign/hosting.js", "web/sign/cloud.js", "web/sign/cloud-join.js", "web/sign/cloud-task.js", "web/sign/cloud-signin.js", "web/sign/memory.js",
		"web/sign/link.html", "web/sign/link.js", "web/sign/link-confirm.js",
		"web/sign/fonts/quicksand.ttf", "web/sign/fonts/inter-latin.woff2", "web/sign/fonts/OFL-Quicksand.txt", "web/sign/fonts/OFL-Inter.txt",
	} {
		if err := os.MkdirAll(filepath.Join(repo, filepath.Dir(f)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := writeExecutable(filepath.Join(repo, f), mustRead(t, filepath.Join("..", "..", f)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	run := func(name string, args ...string) (string, error) {
		cmd := exec.Command(name, args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	must := func(name string, args ...string) string {
		t.Helper()
		out, err := run(name, args...)
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
		return out
	}
	commit := func(msg string) {
		must("git", "add", "-A")
		must("git", "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", msg)
	}
	must("git", "init", "-q")
	if err := os.MkdirAll(filepath.Join(repo, "plugin"), 0o755); err != nil {
		t.Fatal(err)
	}
	check := func(args ...string) []string {
		if flag != "" {
			return append([]string{"scripts/check-page.sh", flag}, args...)
		}
		return append([]string{"scripts/check-page.sh"}, args...)
	}
	sumsArgs := []string{"scripts/page-checksums.sh"}
	if flag != "" {
		sumsArgs = append(sumsArgs, flag)
	}
	hashes := must("bash", append(sumsArgs, "1.2.3")...)
	if err := os.WriteFile(filepath.Join(repo, "plugin", sums), []byte(hashes), 0o644); err != nil {
		t.Fatal(err)
	}
	commit("release")
	if out := must("bash", check()...); !strings.Contains(out, "matches") {
		t.Errorf("the release's own page: %s", out)
	}

	if _, err := exec.LookPath("curl"); err == nil {
		root := filepath.Join(t.TempDir(), "served")
		served := filepath.Join(root, under)
		must("bash", build, served)
		if flag == "--sign" {
			for _, p := range []string{"i", "r"} {
				if err := os.WriteFile(filepath.Join(root, p), mustRead(t, filepath.Join(served, "link.html")), 0o644); err != nil {
					t.Fatal(err)
				}
			}
		}
		srv := httptest.NewServer(http.FileServer(http.Dir(root)))
		t.Cleanup(srv.Close)
		address := srv.URL + "/" + under
		if out := must("bash", check("HEAD", address)...); !strings.Contains(out, "served   ok  index.html") || strings.Contains(out, "MISMATCH") {
			t.Errorf("the page as served: %s", out)
		}
		if flag == "--sign" {
			f, _ := os.OpenFile(filepath.Join(root, "r"), os.O_APPEND|os.O_WRONLY, 0)
			f.WriteString("\n<script src=https://elsewhere.example/x.js></script>\n")
			f.Close()
			if out, err := run("bash", check("HEAD", address)...); err == nil || !strings.Contains(out, "served   MISMATCH  /r as link.html") || !strings.Contains(out, "served   ok  /i as link.html") {
				t.Errorf("a reply page that differs from link.html passed: %v\n%s", err, out)
			}
			if err := os.WriteFile(filepath.Join(root, "r"), mustRead(t, filepath.Join(served, "link.html")), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		f, _ := os.OpenFile(filepath.Join(served, script), os.O_APPEND|os.O_WRONLY, 0)
		f.WriteString("\nfetch('https://elsewhere.example/');\n")
		f.Close()
		if out, err := run("bash", check("HEAD", address)...); err == nil || !strings.Contains(out, "served   MISMATCH  "+script) {
			t.Errorf("a served script that differs passed: %v\n%s", err, out)
		}
	}

	changed := filepath.Join(repo, source)
	if err := os.WriteFile(changed, append(mustRead(t, changed), "\n// changed\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	commit("a page its hashes do not name")
	if out, err := run("bash", check()...); err == nil || !strings.Contains(out, "built    MISMATCH  ") {
		t.Errorf("a page that differs from its commit's hashes passed: %v\n%s", err, out)
	}
}

// release.sh writes the hashes of the hosted page and of the signing pages beside the binaries' with
// the script that builds each page twice, so a release cannot publish hashes of a page that does not
// rebuild to them.
func TestReleaseWritesTheHashesOfThePagesDomainsServe(t *testing.T) {
	src := string(mustRead(t, "../../scripts/release.sh"))
	for _, want := range []string{
		`scripts/page-checksums.sh "$version"`, "> plugin/page-checksums.txt",
		`scripts/page-checksums.sh --sign "$version"`, "> plugin/sign-checksums.txt",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("release.sh lacks %q", want)
		}
	}
	if !strings.Contains(string(mustRead(t, "../../scripts/page-checksums.sh")), `diff -r "$work/one" "$work/a/second/place"`) {
		t.Error("page-checksums.sh does not compare two builds")
	}
}

// pairingColleague is a colleague's machine, a machine of a passkey user of its own, reachable at
// its peer address, which a hosted user pairs with on the page.
func pairingColleague(t *testing.T) (*Daemon, string) {
	t.Helper()
	return verifiableDaemon(t)
}

// colleagueRunsTheirSide runs the colleague's half of the two-word exchange, as the colleague does
// on the call, and gives the words they see.
func colleagueRunsTheirSide(t *testing.T, b *Daemon, hosted *Daemon) <-chan string {
	t.Helper()
	if err := b.members.Allow(hosted.id.Peer(), "Hosted"); err != nil {
		t.Fatal(err)
	}
	words := make(chan string, 1)
	go func() {
		w, err := b.RunVerification(hosted.id.Peer(), nil)
		if err != nil {
			t.Errorf("the colleague's side of the exchange: %v", err)
		}
		words <- w
	}()
	return words
}

// A hosted user pairs on the page: the session serves their own pairing string, reads a
// colleague's with the name the user gives them, and runs the two-word comparison (D-345).
func TestAHostedUserPairsInTheSession(t *testing.T) {
	b, bAddr := pairingColleague(t)
	h := newHostedMachine(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	k := newPageKey(t)
	s := h.dialSocket(t, ctx)
	if status, body := s.get(signInLine(t, h.challenge(t, ctx), h.passkey, k, s.hash)); status != "200" {
		t.Fatalf("sign-in: %s %s", status, body)
	}
	var mine struct{ String string }
	_, body := s.get("/pair/mine")
	if json.Unmarshal(body, &mine); !strings.HasPrefix(mine.String, h.d.id.Peer()) {
		t.Errorf("the user's own pairing string is %q", body)
	}
	theirs := pairingString(b.id.Peer(), bAddr, "Bob")
	var r pairStringResponse
	_, body = s.postJSON("/pair/string", pairStringRequest{String: theirs})
	if json.Unmarshal(body, &r); !r.NeedName || r.Claim != "Bob" {
		t.Errorf("a string with no name given was answered %s", body)
	}
	_, body = s.postJSON("/pair/string", pairStringRequest{String: mine.String, Name: "me"})
	if json.Unmarshal(body, &r); r.Error == "" {
		t.Errorf("the user's own string was taken as a colleague's: %s", body)
	}
	r = pairStringResponse{}
	_, body = s.postJSON("/pair/string", pairStringRequest{String: theirs, Name: "Bob"})
	if json.Unmarshal(body, &r); r.PairID == "" || r.Peer != "Bob" {
		t.Fatalf("a colleague's string was answered %s", body)
	}
	theirWords := colleagueRunsTheirSide(t, b, h.d)
	var started verifyStartResponse
	_, body = s.postJSON("/verify/start", map[string]string{"pairId": r.PairID})
	if json.Unmarshal(body, &started); started.Words == "" || started.Words != <-theirWords {
		t.Fatalf("the exchange was answered %s", body)
	}
	if _, body = s.postJSON("/verify/confirm", map[string]any{"pairId": r.PairID, "matched": true}); !h.d.members.IsVerified(b.id.Peer()) {
		t.Errorf("a match was answered %s and recorded nothing", body)
	}
}

// Asking for challenges takes none away, since the machine holds nothing for a challenge it issued:
// 33 asked for after the user's leave the user's usable (D-345, a hosted page gets its authority
// from its session with the machine and a passkey sign-in that admits a key the page keeps).
func TestManyChallengesLeaveTheFirstUsable(t *testing.T) {
	h := newHostedMachine(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	first := h.challenge(t, ctx)
	for i := 0; i < 33; i++ {
		h.challenge(t, ctx)
	}
	s := h.dialSocket(t, ctx)
	if status, body := s.get(signInLine(t, first, h.passkey, newPageKey(t), s.hash)); status != "200" {
		t.Errorf("after 33 more challenges the first was answered %s %s", status, body)
	}
}

// A sign-in whose passkey assertion fails spends nothing, so its challenge still signs the user in,
// and a sign-in that admits a key spends it.
func TestASignInWhosePasskeyFailsLeavesItsChallenge(t *testing.T) {
	h := newHostedMachine(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ch := h.challenge(t, ctx)
	k := newPageKey(t)
	s := h.dialSocket(t, ctx)
	if status, body := s.get(signInLine(t, ch, newSoftPasskey(t), k, s.hash)); status != "401" {
		t.Fatalf("a sign-in by another passkey was answered %s %s", status, body)
	}
	s = h.dialSocket(t, ctx)
	if status, body := s.get(signInLine(t, ch, h.passkey, k, s.hash)); status != "200" {
		t.Fatalf("the challenge a failed sign-in named was answered %s %s", status, body)
	}
	s = h.dialSocket(t, ctx)
	if status, body := s.get(signInLine(t, ch, h.passkey, k, s.hash)); status != "401" {
		t.Errorf("a challenge used once already was answered %s %s", status, body)
	}
}

// The secret challenges are made under is a file of its own, readable only by the account, and
// appears neither in what the machine sends a page that asks for a challenge nor in the admitted
// page keys.
func TestTheChallengeSecretIsAFileOfItsOwnThatNothingSends(t *testing.T) {
	h := newHostedMachine(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ch := h.challenge(t, ctx)
	s := h.dialSocket(t, ctx)
	if status, body := s.get(signInLine(t, ch, h.passkey, newPageKey(t), s.hash)); status != "200" {
		t.Fatalf("a sign-in was answered %s %s", status, body)
	}
	path := filepath.Join(h.d.homeDirectory(), pageChallengeKeyFile)
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o600 || fi.Size() != 32 {
		t.Fatalf("the challenge secret is %v %v", fi, err)
	}
	secret := mustRead(t, path)
	reply, _ := json.Marshal(ch)
	encodings := []string{hex.EncodeToString(secret), base64.RawURLEncoding.EncodeToString(secret),
		base64.StdEncoding.EncodeToString(secret), base64.RawStdEncoding.EncodeToString(secret)}
	for name, text := range map[string]string{"the challenge reply": string(reply), pageKeysFile: string(mustRead(t, pageKeysPath()))} {
		for _, enc := range encodings {
			if strings.Contains(text, enc) {
				t.Errorf("%s carries the challenge secret", name)
			}
		}
	}
}

// A page key's proof holds only for the session whose handshake hash it signs: made in one session
// and sent in another to the same machine, it is refused for a sign-in, for a key the machine
// admitted and for a claim, and the session it was made for is then answered.
func TestAProofFromOneSessionIsRefusedInAnother(t *testing.T) {
	h := newHostedMachine(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	k := newPageKey(t)
	ch := h.challenge(t, ctx)
	made, sent := h.dialSocket(t, ctx), h.dialSocket(t, ctx)
	if status, body := sent.get(signInLine(t, ch, h.passkey, k, made.hash)); status != "401" {
		t.Errorf("a sign-in with another session's proof was answered %s %s", status, body)
	}
	if status, body := made.get(signInLine(t, ch, h.passkey, k, made.hash)); status != "200" {
		t.Fatalf("the sign-in in its own session was answered %s %s", status, body)
	}

	made, sent = h.dialSocket(t, ctx), h.dialRelay(t, ctx)
	if status, body := sent.get("key " + k.public() + " " + k.proof(t, made.hash)); status != "401" {
		t.Errorf("an admitted key with another session's proof was answered %s %s", status, body)
	}
	if status, body := made.get("key " + k.public() + " " + k.proof(t, made.hash)); status != "200" {
		t.Errorf("an admitted key in its own session was answered %s %s", status, body)
	}

	u := newUnclaimedMachine(t, "the right token")
	made, sent = u.dialSocket(t, ctx), u.dialSocket(t, ctx)
	if status, body := sent.get(claimLine(t, "the right token", k, made.hash)); status != "401" {
		t.Errorf("a claim with another session's proof was answered %s %s", status, body)
	}
	if status, body := made.get(claimLine(t, "the right token", k, made.hash)); status != "200" {
		t.Errorf("a claim in its own session was answered %s %s", status, body)
	}
}
