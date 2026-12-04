package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"math/big"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// montgomeryFromEd25519 is the X25519 form of an Ed25519 public key, u = (1 + y) / (1 - y) mod
// 2^255 - 19, computed as the page computes it, so that the Go and the page's conversions are checked
// against each other through the static key the machine derives from its seed.
func montgomeryFromEd25519(pub ed25519.PublicKey) []byte {
	p := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 255), big.NewInt(19))
	le := make([]byte, 32)
	copy(le, pub)
	le[31] &= 0x7f
	be := make([]byte, 32)
	for i := range le {
		be[31-i] = le[i]
	}
	y := new(big.Int).SetBytes(be)
	num := new(big.Int).Add(big.NewInt(1), y)
	den := new(big.Int).Sub(big.NewInt(1), y)
	den.Mod(den, p)
	u := new(big.Int).Mul(num, new(big.Int).ModInverse(den, p))
	u.Mod(u, p)
	out := make([]byte, 32)
	b := u.Bytes()
	for i := range b {
		out[i] = b[len(b)-1-i]
	}
	return out
}

// The X25519 key a machine derives from its seed is the one a page derives from the machine key in
// the link (D-341).
func TestTheX25519FormsOfAMachineKeyAgree(t *testing.T) {
	for i := 0; i < 50; i++ {
		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
		if got, want := x25519FromEd25519(priv).PublicKey().Bytes(), montgomeryFromEd25519(pub); !bytes.Equal(got, want) {
			t.Fatalf("the key derived from the seed is %x and the converted public key %x", got, want)
		}
	}
}

// The two sides of the handshake agree, and a first message made for another key is refused.
func TestTheNoiseHandshakeAgreesAndRefusesAnotherKey(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	static := x25519FromEd25519(priv)
	in := newNoiseInitiator(static.PublicKey())
	m1, err := in.first()
	if err != nil {
		t.Fatal(err)
	}
	m2, rRecv, rSend, err := noiseResponder(static, m1)
	if err != nil {
		t.Fatal(err)
	}
	iSend, iRecv, err := in.second(m2)
	if err != nil {
		t.Fatal(err)
	}
	if p, err := rRecv.open(iSend.mustSeal([]byte("token\n"))); err != nil || string(p) != "token\n" {
		t.Fatalf("page to machine: %q %v", p, err)
	}
	if p, err := iRecv.open(rSend.mustSeal([]byte("200\n"))); err != nil || string(p) != "200\n" {
		t.Fatalf("machine to page: %q %v", p, err)
	}
	other, _ := ecdh.X25519().GenerateKey(rand.Reader)
	wrong := newNoiseInitiator(other.PublicKey())
	m1, _ = wrong.first()
	if _, _, _, err := noiseResponder(static, m1); err == nil {
		t.Fatal("a first message made for another key was accepted")
	}
}

// pageThroughRelay dials the machine with key priv through the relay at base as a page does, and
// returns a function that sends a line and reads what comes back, and one that reads a frame.
func pageThroughRelay(t *testing.T, ctx context.Context, base string, priv ed25519.PrivateKey) (send func(string), recv func() []byte) {
	t.Helper()
	q := url.Values{"key": {relayKey(priv.Public().(ed25519.PublicKey))}, "proto": {relayProtoNoise}}
	c, _, err := websocket.Dial(ctx, base+"/dial?"+q.Encode(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	c.SetReadLimit(4 << 20)
	rs, _ := ecdh.X25519().NewPublicKey(montgomeryFromEd25519(priv.Public().(ed25519.PublicKey)))
	in := newNoiseInitiator(rs)
	m1, _ := in.first()
	if err := c.Write(ctx, websocket.MessageBinary, m1); err != nil {
		t.Fatal(err)
	}
	_, m2, err := c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ws, wr, err := in.second(m2)
	if err != nil {
		t.Fatal(err)
	}
	send = func(line string) {
		if err := c.Write(ctx, websocket.MessageBinary, ws.mustSeal([]byte(line+"\n"))); err != nil {
			t.Fatal(err)
		}
	}
	recv = func() []byte {
		_, m, err := c.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		p, err := wr.open(m)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	return send, recv
}

// A page that dials a machine's key through the relay with the noise1 protocol reaches the lines the
// machine serves to a page, and the token decides what it reads, as on the overlay's port.
func TestAPageReadsTheRoomThroughTheRelayWithNoise(t *testing.T) {
	_, _, base := useTestRelay(t)
	d, room, post := promptRoom(t, false)
	d.cloud = &cloudSession{setup: &cloudSetup{key: ed25519.NewKeyFromSeed(bytesOf(7, ed25519.SeedSize))}}
	post(promptReq{Host: "claude", SessionID: "s", PromptID: "p1", Prompt: "a turn read through the relay"})
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	l := listenRelay(base, priv, true)
	t.Cleanup(func() { _ = l.Close() })
	go d.ServeView(l.View())
	select {
	case <-l.first:
	case <-time.After(5 * time.Second):
		t.Fatal("the machine did not register")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// A stream read whole, since the machine's side writes a status line and a body as it likes.
	read := func(recv func() []byte) (string, []byte) {
		var buf bytes.Buffer
		for {
			buf.Write(recv())
			r := bufio.NewReader(bytes.NewReader(buf.Bytes()))
			head, err := r.ReadString('\n')
			if err != nil {
				continue
			}
			f := strings.Fields(head)
			if len(f) != 3 {
				t.Fatalf("a status line %q", head)
			}
			n, _ := strconv.Atoi(f[2])
			if buf.Len()-len(head) >= n {
				return f[0], buf.Bytes()[len(head) : len(head)+n]
			}
		}
	}
	send, recv := pageThroughRelay(t, ctx, base, priv)
	send("not the token")
	if status, _ := read(recv); status != "401" {
		t.Errorf("a page without the token was answered %s", status)
	}
	// The token alone reads nothing, and a page whose key the session admitted signs the session in
	// with the key's proof over its handshake hash (D-422, a cloud session's page reads nothing until
	// the user's passkey signs in that browser).
	q := url.Values{"key": {relayKey(priv.Public().(ed25519.PublicKey))}, "proto": {relayProtoNoise}}
	ws, _, err := websocket.Dial(ctx, base+"/dial?"+q.Encode(), nil)
	if err != nil {
		t.Fatal(err)
	}
	page := openPageSession(t, ctx, ws, priv.Public().(ed25519.PublicKey))
	page.line(d.viewToken())
	path := "/snapshot?room=" + url.QueryEscape(room.RoomName)
	if status, body := page.get(path); status != "401" {
		t.Errorf("a page with the token alone asked for the room and got %s %q", status, body)
	}
	key := newPageKey(t)
	if err := d.admitPageKey(key.public(), cloudPageAddress(d.domain())); err != nil {
		t.Fatal(err)
	}
	if status, body := page.postJSON("/signin/key", viewKeyLine{Key: key.public(), Proof: key.proof(t, page.hash)}); status != "200" {
		t.Fatalf("a page with an admitted key signed in and got %s %q", status, body)
	}
	if status, body := page.get(path); status != "200" || !bytes.Contains(body, []byte("a turn read through the relay")) {
		t.Errorf("a signed-in page asked for the room and got %s %q", status, body)
	}
}

// A machine that serves no page closes a page's dial, and a dial for a protocol nobody speaks.
func TestAMachineThatServesNoPageClosesAPagesDial(t *testing.T) {
	_, _, base := useTestRelay(t)
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	l := listenRelay(base, priv, false)
	t.Cleanup(func() { _ = l.Close() })
	<-l.first
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	for _, proto := range []string{relayProtoNoise, "nothing9"} {
		q := url.Values{"key": {relayKey(priv.Public().(ed25519.PublicKey))}, "proto": {proto}}
		c, _, err := websocket.Dial(ctx, base+"/dial?"+q.Encode(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := c.Read(ctx); err == nil {
			t.Errorf("a %s dial to a machine that does not speak it was answered", proto)
		}
		c.CloseNow()
	}
}

// The page's client in web/view/relay-client.js reads a room through the relay from the daemon's side
// in noise.go, run in Node, so the JavaScript and Go handshakes and key conversions are checked
// against each other (D-341). It needs Node, which a machine that builds cogmer need not have, and
// skips without it.
func TestThePagesRelayClientReadsTheRoomInNode(t *testing.T) {
	if testing.Short() {
		t.Skip("runs Node")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node on PATH")
	}
	_, _, base := useTestRelay(t)
	d, room, post := promptRoom(t, false)
	d.cloud = &cloudSession{setup: &cloudSetup{key: ed25519.NewKeyFromSeed(bytesOf(7, ed25519.SeedSize))}}
	post(promptReq{Host: "claude", SessionID: "s", PromptID: "p1", Prompt: "a turn read by the page in node"})
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	l := listenRelay(base, priv, true)
	t.Cleanup(func() { _ = l.Close() })
	go d.ServeView(l.View())
	<-l.first
	absent, _, _ := ed25519.GenerateKey(rand.Reader)
	// The page signs the session in with a key the session admitted (D-422).
	key := newPageKey(t)
	if err := d.admitPageKey(key.public(), cloudPageAddress(d.domain())); err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key.key)
	if err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(node, "--test", "--test-reporter=tap", "relay-client.test.mjs")
	cmd.Dir = filepath.Join("..", "..", "web", "view")
	cmd.Env = append(os.Environ(),
		"COGMER_TEST_RELAY="+base,
		"COGMER_TEST_KEY="+relayKey(priv.Public().(ed25519.PublicKey)),
		"COGMER_TEST_ABSENT_KEY="+relayKey(absent),
		"COGMER_TEST_TOKEN="+d.viewToken(),
		"COGMER_TEST_PAGE_KEY="+b64Strict.EncodeToString(pkcs8),
		"COGMER_TEST_PAGE_PUBLIC="+key.public(),
		"COGMER_TEST_ROOM="+room.RoomName,
		"COGMER_TEST_TEXT=a turn read by the page in node")
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "# pass 10") {
		t.Fatalf("node --test: %v\n%s", err, out)
	}
}
