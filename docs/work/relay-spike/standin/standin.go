// Package standin is a stand-in daemon's side of a page's session: the Noise NK handshake under the
// machine's static key, then D-301's lines, a token line and then a path line for each request, answered
// by "<status> <media type> <length>" and the body, each sent as one encrypted message.
package standin

import (
	"context"
	"crypto/ecdh"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/coder/websocket"
	"relayspike/noise"
)

// Session answers one page on c until the page or ctx ends it.
func Session(ctx context.Context, c *websocket.Conn, static *ecdh.PrivateKey, token string, room []byte) {
	for {
		typ, m1, err := c.Read(ctx)
		if err != nil {
			return
		}
		if typ == websocket.MessageText { // a relay's own word to the dialer never reaches a machine
			continue
		}
		m2, recv, send, err := noise.Responder(static, m1)
		if err != nil {
			return
		}
		if err := c.Write(ctx, websocket.MessageBinary, m2); err != nil {
			return
		}
		read := func() (string, error) {
			_, m, err := c.Read(ctx)
			if err != nil {
				return "", err
			}
			p, err := recv.Open(m)
			return strings.TrimRight(string(p), "\n"), err
		}
		write := func(b []byte) error { return c.Write(ctx, websocket.MessageBinary, send.Seal(b)) }
		if tok, err := read(); err != nil || tok != token {
			return
		}
		for {
			path, err := read()
			if err != nil {
				return
			}
			body, status := room, 200
			switch path {
			case "/room":
			case "/ping":
				body = []byte("pong\n")
			default:
				body, status = []byte("not found\n"), 404
			}
			write([]byte(fmt.Sprintf("%d application/json %d\n", status, len(body))))
			write(body)
		}
	}
}

// SampleRoom is one room of 40 turns, 24,582 bytes.
func SampleRoom() []byte {
	type turn struct {
		Who, Prompt, Response string
		At                    time.Time
	}
	var turns []turn
	for i := 0; i < 40; i++ {
		turns = append(turns, turn{
			Who:      []string{"Alice", "Ben"}[i%2],
			Prompt:   fmt.Sprintf("Turn %d: a prompt of ordinary length about the work in this room.", i+1),
			Response: strings.Repeat("A response of the length an assistant's answer usually has. ", 8),
			At:       time.Date(2026, 11, 27, 9, i, 0, 0, time.UTC),
		})
	}
	b, _ := json.Marshal(map[string]any{"room": "spike-room", "turns": turns})
	return b
}
