//go:build relayspike

package main

// Spike 2 of a relay cogmer runs, compiled only with the relayspike tag, so the default build holds none
// of it. It is material for the open item "A relay change would break addresses users already hold".
//
// An endpoint cr://<key> names a machine by its Ed25519 machine key alone, in base64url, and
// cr://<key>@<host:port> adds a name at which the machine can be dialed directly. The relay is the one
// COGMER_RELAY_URL names. A machine registers its key with the relay by signing the relay's challenge,
// and the relay joins each dialer's WebSocket to one the machine opens for it, reading nothing. Peer TLS
// pinned to the machine's key (D-101) runs inside the joined WebSocket as it runs over TCP, so the
// listener here is wrapped in the same tls.NewListener and serves the same routes.
//
// A dialer given a direct name dials it first and, when no connection is made within
// relayFallbackAfter, dials the relay as well, keeping whichever connects first. A machine that answered
// through the relay last time is dialed through the relay at once for relayRetryDirectAfter.

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const schemeRelay = "cr"

const relayRegisterLabel = "cogmer-relay-register-v1"

var (
	relayFallbackAfter    = time.Second
	relayRetryDirectAfter = 10 * time.Minute
	// relayDirectDial opens the direct connection; a test replaces it with one that never connects.
	relayDirectDial = func(ctx context.Context, hostport string) (net.Conn, error) {
		reachGuard(hostport)
		var d net.Dialer
		return d.DialContext(ctx, "tcp", hostport)
	}
)

func init() { RegisterDialer(schemeRelay, &relayDialer{viaRelay: map[string]time.Time{}}) }

func relayBase() (string, error) {
	v := strings.TrimRight(strings.TrimSpace(os.Getenv("COGMER_RELAY_URL")), "/")
	if v == "" {
		return "", errors.New("COGMER_RELAY_URL names no relay")
	}
	return v, nil
}

// relayKey is a machine's key as the relay names it.
func relayKey(pub ed25519.PublicKey) string { return base64.RawURLEncoding.EncodeToString(pub) }

type relayDialer struct {
	mu       sync.Mutex
	viaRelay map[string]time.Time // key -> when a dial last connected through the relay and not directly
	// last records which path each key's last dial took, "direct" or "relay", for the tests.
	last map[string]string
}

func (d *relayDialer) note(key, path string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.last == nil {
		d.last = map[string]string{}
	}
	d.last[key] = path
	if path == "relay" {
		d.viaRelay[key] = time.Now()
	} else {
		delete(d.viaRelay, key)
	}
}

func (d *relayDialer) lastPath(key string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.last[key]
}

func (d *relayDialer) Dial(ctx context.Context, e Endpoint) (net.Conn, error) {
	key, direct, _ := strings.Cut(e.Value, "@")
	d.mu.Lock()
	recent := time.Since(d.viaRelay[key]) < relayRetryDirectAfter
	d.mu.Unlock()
	if direct == "" || recent {
		c, err := dialThroughRelay(ctx, key)
		if err == nil {
			d.note(key, "relay")
		}
		return c, err
	}

	type result struct {
		c    net.Conn
		path string
		err  error
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan result, 2)
	go func() {
		c, err := relayDirectDial(ctx, direct)
		results <- result{c, "direct", err}
	}()
	timer := time.NewTimer(relayFallbackAfter)
	defer timer.Stop()
	started, pending := 1, 1
	startRelay := func() {
		if started == 2 {
			return
		}
		started, pending = 2, pending+1
		go func() {
			c, err := dialThroughRelay(ctx, key)
			results <- result{c, "relay", err}
		}()
	}
	var errs []error
	for pending > 0 {
		select {
		case <-timer.C:
			startRelay()
		case r := <-results:
			pending--
			if r.err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", r.path, r.err))
				startRelay() // a direct dial refused at once goes to the relay at once
				continue
			}
			d.note(key, r.path)
			// The slower path, if it connects, is closed: a dialer keeps one connection.
			go func(left int) {
				for ; left > 0; left-- {
					if o := <-results; o.c != nil {
						o.c.Close()
					}
				}
			}(pending)
			return r.c, nil
		}
	}
	return nil, errors.Join(errs...)
}

func dialThroughRelay(ctx context.Context, key string) (net.Conn, error) {
	base, err := relayBase()
	if err != nil {
		return nil, err
	}
	c, _, err := websocket.Dial(ctx, base+"/dial?key="+url.QueryEscape(key), nil)
	if err != nil {
		return nil, err
	}
	nc := websocket.NetConn(context.Background(), c, websocket.MessageBinary)
	c.SetReadLimit(1 << 20)
	return nc, nil
}

// relayListener is a machine's registration with the relay, as a net.Listener of the connections
// dialers open through it. It registers again after the relay connection ends.
type relayListener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
	cancel context.CancelFunc
	key    string
	// registered is closed the first time the relay accepts the registration.
	registered chan struct{}
	regOnce    sync.Once
}

func relayListen(base string, priv ed25519.PrivateKey) *relayListener {
	ctx, cancel := context.WithCancel(context.Background())
	l := &relayListener{conns: make(chan net.Conn), closed: make(chan struct{}), cancel: cancel,
		key: relayKey(priv.Public().(ed25519.PublicKey)), registered: make(chan struct{})}
	go func() {
		wait := time.Second
		for ctx.Err() == nil {
			err := l.register(ctx, base, priv)
			if ctx.Err() != nil {
				return
			}
			_ = err // the spike logs nothing; the daemon would say why at a slow repeat
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				return
			}
			wait = min(2*wait, 30*time.Second)
		}
	}()
	return l
}

func (l *relayListener) register(ctx context.Context, base string, priv ed25519.PrivateKey) error {
	u, err := url.Parse(base)
	if err != nil {
		return err
	}
	c, _, err := websocket.Dial(ctx, base+"/serve?key="+l.key, nil)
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
	if err := c.Write(ctx, websocket.MessageBinary, ed25519.Sign(priv, []byte(relayRegisterLabel+"\n"+u.Host+"\n"+nonce))); err != nil {
		return err
	}
	if _, msg, err = c.Read(ctx); err != nil {
		return err
	} else if string(msg) != "ok" {
		return fmt.Errorf("the relay refused the registration: %q", msg)
	}
	l.regOnce.Do(func() { close(l.registered) })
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
			a, _, err := websocket.Dial(ctx, base+"/accept?id="+url.QueryEscape(id), nil)
			if err != nil {
				return
			}
			nc := websocket.NetConn(context.Background(), a, websocket.MessageBinary)
			a.SetReadLimit(1 << 20)
			select {
			case l.conns <- nc:
			case <-l.closed:
				nc.Close()
			}
		}()
	}
}

func (l *relayListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *relayListener) Close() error {
	l.once.Do(func() { close(l.closed); l.cancel() })
	return nil
}

type relayAddr string

func (a relayAddr) Network() string { return schemeRelay }
func (a relayAddr) String() string  { return string(a) }

func (l *relayListener) Addr() net.Addr { return relayAddr(schemeRelay + "://" + l.key) }
