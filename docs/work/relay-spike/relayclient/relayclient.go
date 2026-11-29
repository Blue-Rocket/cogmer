// Package relayclient is a machine's side of the spike relay in Go: it registers a key by signing the
// relay's challenge and accepts each dial the relay announces. cmd/cogmer's dialer under the relayspike
// tag speaks the same protocol with code of its own, since it cannot import this module.
package relayclient

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"net/url"
	"strings"

	"github.com/coder/websocket"
)

const registerLabel = "cogmer-relay-register-v1"

// Key is how the relay names a machine: its Ed25519 public key in base64url.
func Key(pub ed25519.PublicKey) string { return base64.RawURLEncoding.EncodeToString(pub) }

// Serve registers priv's key with the relay at base, a ws:// or wss:// URL, and calls handle in a
// goroutine of its own for each dial, with the machine's side of the dial. It returns when the control
// connection ends.
func Serve(ctx context.Context, base string, priv ed25519.PrivateKey, handle func(*websocket.Conn)) error {
	u, err := url.Parse(base)
	if err != nil {
		return err
	}
	pub := priv.Public().(ed25519.PublicKey)
	c, _, err := websocket.Dial(ctx, base+"/serve?key="+Key(pub), nil)
	if err != nil {
		return err
	}
	defer c.CloseNow()
	_, msg, err := c.Read(ctx)
	if err != nil {
		return err
	}
	nonce, ok := strings.CutPrefix(string(msg), "challenge ")
	if !ok {
		return errors.New("the relay sent no challenge")
	}
	sig := ed25519.Sign(priv, []byte(registerLabel+"\n"+u.Host+"\n"+nonce))
	if err := c.Write(ctx, websocket.MessageBinary, sig); err != nil {
		return err
	}
	if _, msg, err = c.Read(ctx); err != nil {
		return err
	} else if string(msg) != "ok" {
		return errors.New("the relay refused the registration: " + string(msg))
	}
	for {
		_, msg, err := c.Read(ctx)
		if err != nil {
			return err
		}
		id, ok := strings.CutPrefix(string(msg), "dial ")
		if !ok {
			continue
		}
		go func() {
			a, _, err := websocket.Dial(ctx, base+"/accept?id="+id, nil)
			if err != nil {
				return
			}
			a.SetReadLimit(1 << 20)
			defer a.CloseNow()
			handle(a)
		}()
	}
}
