package main

// The machine's side of a page's session through the relay: Noise_NK_25519_AESGCM_SHA256, written
// against the Noise specification (revision 34) with the standard library, in which the page knows
// the machine's static key from its link and holds none of its own (D-341, a page uses the same
// relay and dial, with a Noise handshake to the machine key's X25519 form). The static key is the
// X25519 form of the machine key, so one key is the address, the TLS pin and the page's handshake.
// The page's side is web/view/relay-client.js, and TestThePagesRelayClientReadsTheRoomInNode runs it
// against this one.
//
// After the handshake each WebSocket message carries one sealed piece of a byte stream, which the
// page's lines run over as they run over any connection.

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"net"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const noiseProtocolName = "Noise_NK_25519_AESGCM_SHA256"

// noisePrologue is hashed into every handshake after the protocol's name, so that a handshake for
// a page is bound to this use of the machine key and to this protocol's version. The page's client
// hashes the same bytes.
const noisePrologue = "cogmer/page/noise1"

// noiseMaxMessage is the longest Noise message, and noiseMaxPlain the most plaintext one transport
// message carries, since the tag takes 16 bytes.
const (
	noiseMaxMessage = 65535
	noiseMaxPlain   = noiseMaxMessage - 16
)

// x25519FromEd25519 is the X25519 private key of an Ed25519 key: the first half of SHA-512 of the
// seed, which is the scalar Ed25519 signs with. Its public key is the Montgomery form of the Ed25519
// public key, which the page computes from the link.
//
// One scalar both signs and answers the page's Diffie-Hellman, which is safe only while each of
// these holds:
//
//   - The raw Diffie-Hellman output never leaves HKDF. Nothing logs it, returns it or uses it as a
//     key directly.
//   - The scalar multiplication stays in crypto/ecdh, which is constant-time. Anyone who can reach
//     the relay can make the machine multiply this scalar by a point they choose, so a hand-written
//     ladder here would leak it.
//   - The key signs only with standard Ed25519 (ed25519.Sign), never with a variant that takes a
//     caller's nonce or a prehash.
//   - A compromise of either use is a compromise of both: whoever learns this scalar can sign as
//     the machine, and the page's handshake cannot move to a new key without the machine's
//     identity moving with it.
func x25519FromEd25519(priv ed25519.PrivateKey) *ecdh.PrivateKey {
	h := sha512.Sum512(priv.Seed())
	k, err := ecdh.X25519().NewPrivateKey(h[:32]) // X25519 clamps the scalar itself
	if err != nil {
		panic(err) // any 32 bytes are an X25519 private key
	}
	return k
}

type noiseSymmetric struct {
	ck, h [32]byte
	k     []byte
	n     uint64
}

func newNoiseSymmetric() *noiseSymmetric {
	s := &noiseSymmetric{}
	copy(s.h[:], noiseProtocolName) // the name is 28 bytes, so it is padded with zeros
	s.ck = s.h
	s.mixHash([]byte(noisePrologue))
	return s
}

func (s *noiseSymmetric) mixHash(data []byte) {
	d := sha256.New()
	d.Write(s.h[:])
	d.Write(data)
	copy(s.h[:], d.Sum(nil))
}

func noiseHKDF2(ck, ikm []byte) (a, b []byte) {
	m := hmac.New(sha256.New, ck)
	m.Write(ikm)
	temp := m.Sum(nil)
	m = hmac.New(sha256.New, temp)
	m.Write([]byte{1})
	a = m.Sum(nil)
	m = hmac.New(sha256.New, temp)
	m.Write(a)
	m.Write([]byte{2})
	b = m.Sum(nil)
	return
}

func (s *noiseSymmetric) mixKey(ikm []byte) {
	ck, k := noiseHKDF2(s.ck[:], ikm)
	copy(s.ck[:], ck)
	s.k, s.n = k, 0
}

func noiseAEAD(k []byte) cipher.AEAD {
	b, err := aes.NewCipher(k)
	if err != nil {
		panic(err) // every key here is 32 bytes
	}
	g, err := cipher.NewGCM(b)
	if err != nil {
		panic(err)
	}
	return g
}

func noiseNonce(n uint64) []byte {
	var nonce [12]byte
	binary.BigEndian.PutUint64(nonce[4:], n)
	return nonce[:]
}

func (s *noiseSymmetric) encryptAndHash(p []byte) []byte {
	c := noiseAEAD(s.k).Seal(nil, noiseNonce(s.n), p, s.h[:])
	s.n++
	s.mixHash(c)
	return c
}

func (s *noiseSymmetric) decryptAndHash(c []byte) ([]byte, error) {
	p, err := noiseAEAD(s.k).Open(nil, noiseNonce(s.n), c, s.h[:])
	if err != nil {
		return nil, err
	}
	s.n++
	s.mixHash(c)
	return p, nil
}

// noiseCipher carries one direction of the transport after the handshake.
type noiseCipher struct {
	aead cipher.AEAD
	n    uint64
}

// errNoiseExhausted is a direction that has used every nonce Noise allows, 2^64 - 1 of them, since
// the last is reserved. Reusing one would expose what both messages say.
var errNoiseExhausted = errors.New("the session has sent all the messages it can; connect again")

func (c *noiseCipher) seal(p []byte) ([]byte, error) {
	if c.n == math.MaxUint64 {
		return nil, errNoiseExhausted
	}
	out := c.aead.Seal(nil, noiseNonce(c.n), p, nil)
	c.n++
	return out, nil
}

// open reads the next message, and leaves the counter where it was when the message does not open.
func (c *noiseCipher) open(m []byte) ([]byte, error) {
	if len(m) > noiseMaxMessage {
		return nil, errors.New("a Noise message is longer than 65535 bytes")
	}
	if c.n == math.MaxUint64 {
		return nil, errNoiseExhausted
	}
	p, err := c.aead.Open(nil, noiseNonce(c.n), m, nil)
	if err == nil {
		c.n++
	}
	return p, err
}

func (s *noiseSymmetric) split() (*noiseCipher, *noiseCipher) {
	a, b := noiseHKDF2(s.ck[:], nil)
	return &noiseCipher{aead: noiseAEAD(a)}, &noiseCipher{aead: noiseAEAD(b)}
}

// noiseResponder answers the first message of a handshake with the second, under static, and
// returns the ciphers for receiving from and sending to the initiator.
func noiseResponder(static *ecdh.PrivateKey, msg1 []byte) (msg2 []byte, recv, send *noiseCipher, err error) {
	msg2, recv, send, _, err = noiseResponderHash(static, msg1)
	return msg2, recv, send, err
}

// noiseResponderHash is noiseResponder that also returns the handshake hash, so that a key the page
// holds can sign for this session alone (D-345, a hosted page gets its authority from its session and
// a sign-in that admits a key the page keeps). The hash is public: it is computed from the messages
// the relay carries and the machine's public key, so the relay can compute it too. It is unique to
// the session, since each side's fresh ephemeral key goes into it, and it is never a secret.
func noiseResponderHash(static *ecdh.PrivateKey, msg1 []byte) (msg2 []byte, recv, send *noiseCipher, hash [32]byte, err error) {
	e, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, nil, hash, err
	}
	return noiseResponderWith(static, e, msg1)
}

// noiseResponderWith is noiseResponderHash with the responder's ephemeral key given, which only a
// test chooses.
func noiseResponderWith(static, e *ecdh.PrivateKey, msg1 []byte) (msg2 []byte, recv, send *noiseCipher, hash [32]byte, err error) {
	if len(msg1) != 32+16 {
		return nil, nil, nil, hash, errors.New("the first message of the handshake has the wrong length")
	}
	s := newNoiseSymmetric()
	s.mixHash(static.PublicKey().Bytes())
	re, err := ecdh.X25519().NewPublicKey(msg1[:32])
	if err != nil {
		return nil, nil, nil, hash, err
	}
	s.mixHash(msg1[:32])
	dh, err := static.ECDH(re)
	if err != nil {
		return nil, nil, nil, hash, err
	}
	s.mixKey(dh)
	if _, err := s.decryptAndHash(msg1[32:]); err != nil {
		return nil, nil, nil, hash, errors.New("the first message of the handshake was made for another key")
	}
	msg2 = append(msg2, e.PublicKey().Bytes()...)
	s.mixHash(e.PublicKey().Bytes())
	dh, err = e.ECDH(re)
	if err != nil {
		return nil, nil, nil, hash, err
	}
	s.mixKey(dh)
	msg2 = append(msg2, s.encryptAndHash(nil)...)
	recv, send = s.split()
	return msg2, recv, send, s.h, nil
}

// noiseInitiator is the page's side, here so that the tests run both ends in Go.
type noiseInitiator struct {
	s  *noiseSymmetric
	e  *ecdh.PrivateKey
	rs *ecdh.PublicKey
}

func newNoiseInitiator(rs *ecdh.PublicKey) *noiseInitiator {
	return &noiseInitiator{s: newNoiseSymmetric(), rs: rs}
}

// first makes the first message, with a fresh ephemeral key unless a test gave one.
func (i *noiseInitiator) first() ([]byte, error) {
	i.s.mixHash(i.rs.Bytes())
	if i.e == nil {
		e, err := ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		i.e = e
	}
	out := append([]byte(nil), i.e.PublicKey().Bytes()...)
	i.s.mixHash(out)
	dh, err := i.e.ECDH(i.rs)
	if err != nil {
		return nil, err
	}
	i.s.mixKey(dh)
	return append(out, i.s.encryptAndHash(nil)...), nil
}

func (i *noiseInitiator) second(msg2 []byte) (send, recv *noiseCipher, err error) {
	if len(msg2) != 32+16 {
		return nil, nil, errors.New("the second message of the handshake has the wrong length")
	}
	re, err := ecdh.X25519().NewPublicKey(msg2[:32])
	if err != nil {
		return nil, nil, err
	}
	i.s.mixHash(msg2[:32])
	dh, err := i.e.ECDH(re)
	if err != nil {
		return nil, nil, err
	}
	i.s.mixKey(dh)
	if _, err := i.s.decryptAndHash(msg2[32:]); err != nil {
		return nil, nil, err
	}
	send, recv = i.s.split()
	return send, recv, nil
}

// hash is the handshake hash once second has run.
func (i *noiseInitiator) hash() [32]byte { return i.s.h }

// noiseRespond runs the machine's side of the handshake on c and returns the session as a
// connection. A text message before the first is a relay's word to the dialer, which never reaches
// a machine, and is skipped. A WebSocket message longer than a Noise message closes c.
func noiseRespond(ctx context.Context, c *websocket.Conn, static *ecdh.PrivateKey) (net.Conn, error) {
	if static == nil {
		return nil, errors.New("this machine serves no page")
	}
	c.SetReadLimit(noiseMaxMessage)
	for {
		typ, msg1, err := c.Read(ctx)
		if err != nil {
			return nil, err
		}
		if typ != websocket.MessageBinary {
			continue
		}
		msg2, recv, send, hash, err := noiseResponderHash(static, msg1)
		if err != nil {
			return nil, err
		}
		if err := c.Write(ctx, websocket.MessageBinary, msg2); err != nil {
			return nil, err
		}
		return &noiseConn{c: c, recv: recv, send: send, hash: hash}, nil
	}
}

// noiseConn is a Noise session over a WebSocket, as a byte stream.
type noiseConn struct {
	c *websocket.Conn
	// hash is the handshake hash, which a hosted page's key signs to prove it holds this session.
	hash [32]byte

	rmu  sync.Mutex
	recv *noiseCipher
	buf  []byte

	wmu  sync.Mutex
	send *noiseCipher

	dmu                         sync.Mutex
	readDeadline, writeDeadline time.Time
}

func (n *noiseConn) ctxFor(deadline time.Time) (context.Context, context.CancelFunc) {
	if deadline.IsZero() {
		return context.WithCancel(context.Background())
	}
	return context.WithDeadline(context.Background(), deadline)
}

func (n *noiseConn) Read(p []byte) (int, error) {
	n.rmu.Lock()
	defer n.rmu.Unlock()
	for len(n.buf) == 0 {
		n.dmu.Lock()
		ctx, cancel := n.ctxFor(n.readDeadline)
		n.dmu.Unlock()
		typ, m, err := n.c.Read(ctx)
		cancel()
		if err != nil {
			if websocket.CloseStatus(err) != -1 {
				return 0, io.EOF
			}
			return 0, err
		}
		if typ != websocket.MessageBinary {
			continue
		}
		plain, err := n.recv.open(m)
		if err != nil {
			n.c.Close(websocket.StatusPolicyViolation, "a message failed to open")
			return 0, err
		}
		n.buf = plain
	}
	k := copy(p, n.buf)
	n.buf = n.buf[k:]
	return k, nil
}

func (n *noiseConn) Write(p []byte) (int, error) {
	n.wmu.Lock()
	defer n.wmu.Unlock()
	n.dmu.Lock()
	ctx, cancel := n.ctxFor(n.writeDeadline)
	n.dmu.Unlock()
	defer cancel()
	written := 0
	for len(p) > 0 {
		k := min(len(p), noiseMaxPlain)
		m, err := n.send.seal(p[:k])
		if err != nil {
			n.c.Close(websocket.StatusPolicyViolation, err.Error())
			return written, err
		}
		if err := n.c.Write(ctx, websocket.MessageBinary, m); err != nil {
			return written, err
		}
		written += k
		p = p[k:]
	}
	return written, nil
}

func (n *noiseConn) Close() error { return n.c.Close(websocket.StatusNormalClosure, "") }

func (n *noiseConn) LocalAddr() net.Addr  { return relayAddr(schemeRelay) }
func (n *noiseConn) RemoteAddr() net.Addr { return relayAddr(schemeRelay) }

func (n *noiseConn) SetDeadline(t time.Time) error {
	n.dmu.Lock()
	n.readDeadline, n.writeDeadline = t, t
	n.dmu.Unlock()
	return nil
}

func (n *noiseConn) SetReadDeadline(t time.Time) error {
	n.dmu.Lock()
	n.readDeadline = t
	n.dmu.Unlock()
	return nil
}

func (n *noiseConn) SetWriteDeadline(t time.Time) error {
	n.dmu.Lock()
	n.writeDeadline = t
	n.dmu.Unlock()
	return nil
}
