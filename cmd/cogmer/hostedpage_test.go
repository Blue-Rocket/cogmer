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
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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
	p := newSoftPasskey(t)
	d.id.User = p.ID(t)
	d.id.Passkey = "Y3JlZGVudGlhbA"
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
	c, _, err := websocket.Dial(ctx, "ws://abc.cogmer.ai/session", &websocket.DialOptions{HTTPClient: client})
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
	if err := s.c.Write(context.Background(), websocket.MessageBinary, s.send.seal(b)); err != nil {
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
	rec := PageSignIn{Scheme: pageSignInScheme, User: ch.User, Machine: ch.Machine, Page: "https://abc.cogmer.ai",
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
	if status, body := s.postJSON("/pair/new", pairNewRequest{Peer: testIdentity(t).PeerID, Name: "Bob"}); status != "200" || !bytes.Contains(body, []byte(`"/pair/`)) {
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

// A sign-in is refused when another passkey signed it, when its challenge was used or never issued,
// when it names another machine, or when its page key's proof is for another session.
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
		p.origin = "https://abc.cogmer.ai"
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
