package main

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/flynn/noise"
)

// mustSeal seals p, for a test whose counter is nowhere near the last nonce.
func (c *noiseCipher) mustSeal(p []byte) []byte {
	m, err := c.seal(p)
	if err != nil {
		panic(err)
	}
	return m
}

// newNoiseInitiatorWith is the page's side with its ephemeral key given, so that a test can check
// the handshake against known bytes.
func newNoiseInitiatorWith(rs *ecdh.PublicKey, e *ecdh.PrivateKey) *noiseInitiator {
	return &noiseInitiator{s: newNoiseSymmetric(), rs: rs, e: e}
}

var flynnSuite = noise.NewCipherSuite(noise.DH25519, noise.CipherAESGCM, noise.HashSHA256)

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// noiseVector is testdata/noise_nk_vector.json: a handshake and transport messages of the page's
// profile (the prologue set and both handshake payloads empty), made by github.com/flynn/noise from
// fixed keys. No published vector has this profile. web/view/relay-client.test.mjs runs the page's
// client through the same file.
type noiseVector struct {
	Protocol         string `json:"protocol"`
	Prologue         string `json:"prologue"`
	MachineSeed      string `json:"machineSeed"`
	MachineKey       string `json:"machineKey"`
	MachineStatic    string `json:"machineStatic"`
	PageEphemeral    string `json:"pageEphemeral"`
	MachineEphemeral string `json:"machineEphemeral"`
	Message1         string `json:"message1"`
	Message2         string `json:"message2"`
	HandshakeHash    string `json:"handshakeHash"`
	ToMachine        []struct {
		Plain  string `json:"plain"`
		Cipher string `json:"cipher"`
	} `json:"toMachine"`
	ToPage []struct {
		Plain  string `json:"plain"`
		Cipher string `json:"cipher"`
	} `json:"toPage"`
}

func readNoiseVector(t *testing.T) noiseVector {
	t.Helper()
	var v noiseVector
	if err := json.Unmarshal(mustRead(t, "testdata/noise_nk_vector.json"), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// flynnHandshake runs both sides of the vector's handshake in github.com/flynn/noise and gives what
// each sends, so the file is checked against the library that made it.
func flynnHandshake(t *testing.T, v noiseVector) (m1, m2, hash []byte, toMachine, toPage *noise.CipherState) {
	t.Helper()
	x := func(priv []byte) noise.DHKey {
		k, err := ecdh.X25519().NewPrivateKey(priv)
		if err != nil {
			t.Fatal(err)
		}
		return noise.DHKey{Private: priv, Public: k.PublicKey().Bytes()}
	}
	h := sha512.Sum512(unhex(t, v.MachineSeed))
	static := x(h[:32])
	pro := unhex(t, v.Prologue)
	in, _ := noise.NewHandshakeState(noise.Config{CipherSuite: flynnSuite, Pattern: noise.HandshakeNK, Initiator: true,
		PeerStatic: static.Public, Prologue: pro, Random: bytes.NewReader(unhex(t, v.PageEphemeral))})
	re, _ := noise.NewHandshakeState(noise.Config{CipherSuite: flynnSuite, Pattern: noise.HandshakeNK,
		StaticKeypair: static, Prologue: pro, Random: bytes.NewReader(unhex(t, v.MachineEphemeral))})
	m1, _, _, err := in.WriteMessage(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := re.ReadMessage(nil, m1); err != nil {
		t.Fatal(err)
	}
	m2, _, _, err = re.WriteMessage(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, toMachine, toPage, err = in.ReadMessage(nil, m2)
	if err != nil {
		t.Fatal(err)
	}
	return m1, m2, in.ChannelBinding(), toMachine, toPage
}

// Both of noise.go's roles reproduce the vector byte for byte: the two handshake messages, the
// handshake hash, and transport messages each way past the first nonce. The vector is checked
// against github.com/flynn/noise first, and its prologue is the one both sides hash (D-341, a page
// uses the same relay and dial, with a Noise handshake to the machine key's X25519 form).
func TestNoiseMatchesTheKnownAnswerVectorInBothRoles(t *testing.T) {
	v := readNoiseVector(t)
	if v.Protocol != noiseProtocolName || string(unhex(t, v.Prologue)) != noisePrologue {
		t.Fatalf("the vector is for %s with prologue %q", v.Protocol, unhex(t, v.Prologue))
	}
	fm1, fm2, fhash, _, _ := flynnHandshake(t, v)
	if hex.EncodeToString(fm1) != v.Message1 || hex.EncodeToString(fm2) != v.Message2 || hex.EncodeToString(fhash) != v.HandshakeHash {
		t.Fatalf("github.com/flynn/noise no longer makes the vector's handshake from its keys: %x %x %x", fm1, fm2, fhash)
	}

	priv := ed25519.NewKeyFromSeed(unhex(t, v.MachineSeed))
	if hex.EncodeToString(priv.Public().(ed25519.PublicKey)) != v.MachineKey {
		t.Fatal("the vector's machine key is not its seed's")
	}
	static := x25519FromEd25519(priv)
	if hex.EncodeToString(static.PublicKey().Bytes()) != v.MachineStatic {
		t.Fatalf("the machine's X25519 key is %x", static.PublicKey().Bytes())
	}
	pe, _ := ecdh.X25519().NewPrivateKey(unhex(t, v.PageEphemeral))
	me, _ := ecdh.X25519().NewPrivateKey(unhex(t, v.MachineEphemeral))

	in := newNoiseInitiatorWith(static.PublicKey(), pe)
	m1, err := in.first()
	if err != nil || hex.EncodeToString(m1) != v.Message1 {
		t.Fatalf("the initiator's first message is %x %v", m1, err)
	}
	m2, rRecv, rSend, rHash, err := noiseResponderWith(static, me, m1)
	if err != nil || hex.EncodeToString(m2) != v.Message2 || hex.EncodeToString(rHash[:]) != v.HandshakeHash {
		t.Fatalf("the responder's second message is %x and its hash %x: %v", m2, rHash, err)
	}
	iSend, iRecv, err := in.second(m2)
	if err != nil {
		t.Fatal(err)
	}
	if h := in.hash(); hex.EncodeToString(h[:]) != v.HandshakeHash {
		t.Fatalf("the initiator's handshake hash is %x", h)
	}
	for i, m := range v.ToMachine {
		if c := iSend.mustSeal(unhex(t, m.Plain)); hex.EncodeToString(c) != m.Cipher {
			t.Errorf("the page's message %d is %x", i, c)
		}
		if p, err := rRecv.open(unhex(t, m.Cipher)); err != nil || hex.EncodeToString(p) != m.Plain {
			t.Errorf("the machine opened the page's message %d as %x: %v", i, p, err)
		}
	}
	for i, m := range v.ToPage {
		if c := rSend.mustSeal(unhex(t, m.Plain)); hex.EncodeToString(c) != m.Cipher {
			t.Errorf("the machine's message %d is %x", i, c)
		}
		if p, err := iRecv.open(unhex(t, m.Cipher)); err != nil || hex.EncodeToString(p) != m.Plain {
			t.Errorf("the page opened the machine's message %d as %x: %v", i, p, err)
		}
	}
}

// The symmetric state, HKDF, nonce and split of noise.go give the published
// Noise_NK_25519_AESGCM_SHA256 vector of cacophony
// (https://github.com/haskell-cryptography/cacophony, vectors/cacophony.txt), driven through the NK
// pattern with that vector's prologue and payloads, which the page's profile does not have.
func TestNoisePrimitivesMatchThePublishedNKVector(t *testing.T) {
	const (
		prologue   = "4a6f686e2047616c74"
		iEphemeral = "893e28b9dc6ca8d611ab664754b8ceb7bac5117349a4439a6b0569da977c464a"
		rStatic    = "4a3acbfdb163dec651dfa3194dece676d437029c62a408b4c5ea9114246e4893"
		rEphemeral = "bbdb4cdbd309f1a1f2e1456967fe288cadd6f712d65dc7b7793d5e63da6b375b"
		hash       = "f8a87aa8add4fea6e33365b89637486c2f6564546ce29d1df9ce9abf78c507d7"
	)
	messages := [][2]string{
		{"4c756477696720766f6e204d69736573", "ca35def5ae56cec33dc2036731ab14896bc4c75dbb07a61f879f8e3afa4c794475ab4d66d222457dd414bc5f296bc7b4078cc7d72af5192628b68bca7d28844b"},
		{"4d757272617920526f746862617264", "95ebc60d2b1fa672c1f46a8aa265ef51bfe38e7ccb39ec5be34069f14480884303c7d89310502baa8299520ba451624c3c0492e2698f8d457c32400b91fd8a"},
		{"462e20412e20486179656b", "304f70c37c93573099228016d54cb15213af94eb598d1b17df1153"},
		{"4361726c204d656e676572", "a1bf6c954529f29b31d8ae9f67d2c18dbd332aa1a0918690c6d80b"},
		{"4a65616e2d426170746973746520536179", "2e8f3e51888360b2b2d83a64dde9943c7dd3c5e84ac7c4b4e2d5cfc025b6c854d3"},
		{"457567656e2042f6686d20766f6e2042617765726b", "8498bf41212a8b87c9eeb408274c75b3558fd0530865b5a7932d4b3af812d85b3df27e6f33"},
	}
	rs, _ := ecdh.X25519().NewPrivateKey(unhex(t, rStatic))
	ie, _ := ecdh.X25519().NewPrivateKey(unhex(t, iEphemeral))
	re, _ := ecdh.X25519().NewPrivateKey(unhex(t, rEphemeral))

	s := &noiseSymmetric{}
	copy(s.h[:], noiseProtocolName)
	s.ck = s.h
	s.mixHash(unhex(t, prologue))
	s.mixHash(rs.PublicKey().Bytes())
	// -> e, es
	m1 := append([]byte(nil), ie.PublicKey().Bytes()...)
	s.mixHash(ie.PublicKey().Bytes())
	dh, _ := ie.ECDH(rs.PublicKey())
	s.mixKey(dh)
	m1 = append(m1, s.encryptAndHash(unhex(t, messages[0][0]))...)
	// <- e, ee
	m2 := append([]byte(nil), re.PublicKey().Bytes()...)
	s.mixHash(re.PublicKey().Bytes())
	dh, _ = ie.ECDH(re.PublicKey())
	s.mixKey(dh)
	m2 = append(m2, s.encryptAndHash(unhex(t, messages[1][0]))...)
	if hex.EncodeToString(m1) != messages[0][1] || hex.EncodeToString(m2) != messages[1][1] {
		t.Fatalf("the handshake messages are %x and %x", m1, m2)
	}
	if hex.EncodeToString(s.h[:]) != hash {
		t.Fatalf("the handshake hash is %x", s.h)
	}
	toResponder, toInitiator := s.split()
	for i, m := range messages[2:] {
		c := toResponder
		if i%2 == 1 {
			c = toInitiator
		}
		if got := c.mustSeal(unhex(t, m[0])); hex.EncodeToString(got) != m[1] {
			t.Errorf("transport message %d is %x", i, got)
		}
	}
}

// noise.go interoperates with github.com/flynn/noise in both roles, with random keys and the
// prologue, and the two agree on the handshake hash.
func TestNoiseInteroperatesWithAnotherImplementationInBothRoles(t *testing.T) {
	for i := 0; i < 20; i++ {
		_, priv, _ := ed25519.GenerateKey(rand.Reader)
		static := x25519FromEd25519(priv)
		hs, err := noise.NewHandshakeState(noise.Config{CipherSuite: flynnSuite, Pattern: noise.HandshakeNK, Initiator: true,
			PeerStatic: static.PublicKey().Bytes(), Prologue: []byte(noisePrologue)})
		if err != nil {
			t.Fatal(err)
		}
		m1, _, _, err := hs.WriteMessage(nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		m2, recv, send, hash, err := noiseResponderHash(static, m1)
		if err != nil {
			t.Fatalf("the machine refused another implementation's first message: %v", err)
		}
		_, toMachine, toPage, err := hs.ReadMessage(nil, m2)
		if err != nil {
			t.Fatalf("another implementation refused the machine's second message: %v", err)
		}
		if !bytes.Equal(hs.ChannelBinding(), hash[:]) {
			t.Fatal("the handshake hashes differ")
		}
		for j := 0; j < 3; j++ {
			c, _ := toMachine.Encrypt(nil, nil, []byte("page to machine"))
			if p, err := recv.open(c); err != nil || string(p) != "page to machine" {
				t.Fatalf("page to machine: %q %v", p, err)
			}
			if p, err := toPage.Decrypt(nil, nil, send.mustSeal([]byte("machine to page"))); err != nil || string(p) != "machine to page" {
				t.Fatalf("machine to page: %q %v", p, err)
			}
		}
	}

	kp, _ := flynnSuite.GenerateKeypair(rand.Reader)
	rs, _ := ecdh.X25519().NewPublicKey(kp.Public)
	in := newNoiseInitiator(rs)
	m1, _ := in.first()
	hs, _ := noise.NewHandshakeState(noise.Config{CipherSuite: flynnSuite, Pattern: noise.HandshakeNK,
		StaticKeypair: kp, Prologue: []byte(noisePrologue)})
	if _, _, _, err := hs.ReadMessage(nil, m1); err != nil {
		t.Fatalf("another implementation refused the page's first message: %v", err)
	}
	m2, toMachine, toPage, err := hs.WriteMessage(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	send, recv, err := in.second(m2)
	if err != nil {
		t.Fatalf("the page refused another implementation's second message: %v", err)
	}
	if h := in.hash(); !bytes.Equal(h[:], hs.ChannelBinding()) {
		t.Fatal("the handshake hashes differ")
	}
	if p, err := toMachine.Decrypt(nil, nil, send.mustSeal([]byte("x"))); err != nil || string(p) != "x" {
		t.Fatalf("page to machine: %q %v", p, err)
	}
	c, _ := toPage.Encrypt(nil, nil, []byte("y"))
	if p, err := recv.open(c); err != nil || string(p) != "y" {
		t.Fatalf("machine to page: %q %v", p, err)
	}
}

// A transport direction refuses the last nonce, which Noise reserves, on both sending and
// receiving, and refuses a message longer than a Noise message before opening it.
func TestNoiseTransportRefusesTheLastNonceAndAnOversizedMessage(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	static := x25519FromEd25519(priv)
	in := newNoiseInitiator(static.PublicKey())
	m1, _ := in.first()
	m2, recv, _, err := noiseResponder(static, m1)
	if err != nil {
		t.Fatal(err)
	}
	send, _, err := in.second(m2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := recv.open(make([]byte, noiseMaxMessage+1)); err == nil || !strings.Contains(err.Error(), "65535") {
		t.Errorf("a message of 65536 bytes was not refused for its length: %v", err)
	}
	if recv.n != 0 {
		t.Errorf("a refused message moved the counter to %d", recv.n)
	}
	if m := send.mustSeal(make([]byte, noiseMaxPlain)); len(m) != noiseMaxMessage {
		t.Errorf("the most plaintext a message carries sealed to %d bytes", len(m))
	} else if _, err := recv.open(m); err != nil {
		t.Errorf("a message of 65535 bytes was refused: %v", err)
	}
	send.n, recv.n = math.MaxUint64-1, math.MaxUint64-1
	if p, err := recv.open(send.mustSeal([]byte("the last"))); err != nil || string(p) != "the last" {
		t.Fatalf("the last nonce before the reserved one: %q %v", p, err)
	}
	if _, err := send.seal([]byte("one more")); err != errNoiseExhausted {
		t.Errorf("sealing under the reserved nonce gave %v", err)
	}
	if _, err := recv.open(make([]byte, 32)); err != errNoiseExhausted {
		t.Errorf("opening under the reserved nonce gave %v", err)
	}
}

// noiseRespondOn runs noiseRespond for each WebSocket a test opens, and gives the error it returned.
func noiseRespondOn(t *testing.T, static *ecdh.PrivateKey) (url string, result <-chan error) {
	t.Helper()
	errs := make(chan error, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		nc, err := noiseRespond(ctx, c, static)
		if err == nil {
			// Read once, so that a message after the handshake meets the read limit.
			_, err = nc.Read(make([]byte, 1))
			nc.Close()
		} else {
			c.CloseNow()
		}
		errs <- err
	}))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http"), errs
}

// The machine's side refuses a first message of 47 or 49 bytes and one whose ephemeral key is of
// low order, skips a text message before the first, and closes a session whose message is longer
// than a Noise message.
func TestTheMachinesSideRefusesABadFirstMessage(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	static := x25519FromEd25519(priv)
	url, result := noiseRespondOn(t, static)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	dial := func() *websocket.Conn {
		c, _, err := websocket.Dial(ctx, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.CloseNow() })
		return c
	}
	wait := func() error {
		select {
		case err := <-result:
			return err
		case <-ctx.Done():
			t.Fatal("the machine's side did not finish")
			return nil
		}
	}

	in := newNoiseInitiator(static.PublicKey())
	good, _ := in.first()
	lowOrder := []string{
		"0000000000000000000000000000000000000000000000000000000000000000",
		"0100000000000000000000000000000000000000000000000000000000000000",
		"e0eb7a7c3b41b8ae1656e3faf19fc46ada098deb9c32b1fd866205165f49b800",
		"5f9c95bca3508c24b1d0b1559c83ef5b04445cc4581c8e86d8224eddd09f1157",
		"ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
		"edffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
		"eeffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
	}
	cases := map[string][]byte{"47 bytes": good[:47], "49 bytes": append(append([]byte(nil), good...), 0)}
	for _, e := range lowOrder {
		cases["a low-order key "+e[:8]] = append(unhex(t, e), good[32:]...)
	}
	for name, m1 := range cases {
		c := dial()
		if err := c.Write(ctx, websocket.MessageBinary, m1); err != nil {
			t.Fatal(err)
		}
		err := wait()
		if err == nil {
			t.Errorf("%s: the machine answered the first message", name)
		} else if strings.HasPrefix(name, "a low-order") && !strings.Contains(err.Error(), "low order") {
			t.Errorf("%s: refused for another reason: %v", name, err)
		}
		if _, _, err := c.Read(ctx); err == nil {
			t.Errorf("%s: the machine sent something", name)
		}
	}

	// A text message before the first is skipped, and the handshake completes after it. A message
	// longer than a Noise message then ends the session.
	c := dial()
	in = newNoiseInitiator(static.PublicKey())
	m1, _ := in.first()
	if err := c.Write(ctx, websocket.MessageText, []byte("a relay's word")); err != nil {
		t.Fatal(err)
	}
	if err := c.Write(ctx, websocket.MessageBinary, m1); err != nil {
		t.Fatal(err)
	}
	_, m2, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("after a text message the machine did not answer the first: %v", err)
	}
	if _, _, err := in.second(m2); err != nil {
		t.Fatal(err)
	}
	go c.Read(ctx) // answers the machine's close, which it otherwise waits 5s for
	if err := c.Write(ctx, websocket.MessageBinary, make([]byte, noiseMaxMessage+1)); err != nil {
		t.Fatal(err)
	}
	if err := wait(); err == nil || !strings.Contains(err.Error(), "limit") {
		t.Errorf("a message of 65536 bytes was read: %v", err)
	}
}
