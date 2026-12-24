package main

// Reaching a machine through cogmer's relay (§4), the daemon's side of relayserver.go.
//
// A machine's relay address is cr://<key>, its Ed25519 machine key in base64url, which is the key
// its TLS certificate carries (D-335, a machine's address is its machine key, and cogmer's relay
// serves it unless the address names another). cr://<key>@relay.<domain> names the relay of a
// domain other than cogmer.ai.
// The daemon registers its key with its relay by signing the relay's challenge and keeps that
// registration for as long as it runs (D-336, a machine registers its key with the relay by signing
// the relay's challenge), and the relay joins each dialer to a WebSocket the daemon opens for it.
//
// Peer TLS pinned to the other machine's key (D-101) runs inside the joined WebSocket as it runs
// over TCP, so the relay listener is wrapped in the same peerListener and serves the same routes.
// A page's dial names the noise1 protocol and reaches the listener that serves the page (D-341, a
// page uses the same relay and dial, with a Noise handshake to the machine key's X25519 form).
//
// A dialer that knows a public name for a machine dials it there first and, when no connection is
// made within relayFallbackAfter, the relay as well, keeping whichever connects first, and dials a
// machine that answered through the relay, or whose peer handshake at its name failed, through the
// relay at once for relayRetryDirectAfter
// (D-338, a dialer reaches a machine through the relay by its key, and first at a public name when
// it knows one).

import (
	"bufio"
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const schemeRelay = "cr"

// defaultRelayURL is cogmer's relay network, which an address that names no relay means (D-335,
// a machine's relay address is its machine key, and cogmer's relay serves it unless the address
// names another).
const defaultRelayURL = "wss://relay.cogmer.ai"

var (
	relayFallbackAfter    = time.Second
	relayRetryDirectAfter = 10 * time.Minute
	// relayDirectDial opens a connection to a machine's public name, through the proxy the
	// environment names for it when it names one. A test replaces it.
	relayDirectDial = func(ctx context.Context, hostport string) (net.Conn, error) {
		reachGuard(hostport)
		proxy, err := relayDirectProxy(&http.Request{URL: &url.URL{Scheme: "https", Host: hostport}})
		if err != nil {
			return nil, err
		}
		target := hostport
		if proxy != nil {
			target = proxyHostPort(proxy)
		}
		var d net.Dialer
		c, err := d.DialContext(ctx, "tcp", target)
		if err != nil || proxy == nil {
			return c, err
		}
		return connectThrough(ctx, c, proxy, hostport)
	}
	// relayDirectProxy is the proxy a public name is dialed through, as every request to the user's
	// domain goes through the proxy the environment names (D-401, a daemon reaches its user's domain
	// only at names under it). A sandbox's egress proxy is its only way out: a connection it accepts
	// to the name without the proxy reaches nothing, so the name is dialed through the proxy with
	// CONNECT, as the relay's client reaches the relay. A test replaces it.
	relayDirectProxy = http.ProxyFromEnvironment
	// relayHTTPClient opens every WebSocket to a relay. It goes through the proxy the environment
	// names, as a cloud session's and a Cowork sandbox's traffic has to, and a test replaces it with
	// one that trusts its own relay's certificate or goes through a proxy of its own.
	relayHTTPClient = &http.Client{Transport: &http.Transport{
		Proxy:       http.ProxyFromEnvironment,
		DialContext: relayDial,
		// A proxy that refuses the relay's host is remembered, so that the user is told what to
		// allow (D-401, a daemon reaches its user's domain only at names under it).
		OnProxyConnectResponse: noteProxyConnect,
		TLSHandshakeTimeout:    10 * time.Second,
		IdleConnTimeout:        90 * time.Second,
		// HTTP/1.1 only: a WebSocket opens with an HTTP/1.1 upgrade, which a connection the
		// transport had agreed as HTTP/2 cannot carry.
		TLSNextProto: map[string]func(string, *tls.Conn) http.RoundTripper{},
	}}
	// relayRegisterEvery bounds the wait between attempts to register, which starts at a second and
	// doubles while the relay cannot be reached (D-417, a daemon waits a random part of a doubling
	// wait between registrations, which starts again after a registration that held).
	relayRegisterEvery = 30 * time.Second
	// relayHeldLong is how long a registration holds before the wait after its loss starts again at
	// a second.
	relayHeldLong = time.Minute
	// relayDialWait bounds the opening of each WebSocket to a relay, a registration's or an
	// accept's, and the TCP connection under it, which a name with several addresses shares among
	// them, so that an address that drops packets costs a share of it and the next is tried.
	relayDialWait = 20 * time.Second
	// relayPingEvery and relayPingWait are how often the daemon pings its relay over the
	// registration and how long it waits for the answer before it registers again.
	relayPingEvery = 30 * time.Second
	relayPingWait  = 15 * time.Second
	// relayResolver resolves a relay's name, the system's resolver when nil. A test replaces it.
	relayResolver *net.Resolver
)

// relayDial opens the TCP connection under a WebSocket to a relay, or to the proxy that reaches
// it. net/http dials with a context that carries no deadline of the request's, so the deadline is
// the dialer's own, which Go divides among the addresses a name resolves to, trying them in turn.
// It bounds only the dial: the connection, once open, lasts as long as the registration.
func relayDial(ctx context.Context, network, addr string) (net.Conn, error) {
	d := net.Dialer{Timeout: relayDialWait, Resolver: relayResolver}
	return d.DialContext(ctx, network, addr)
}

// proxyHostPort is the host and port of a proxy's URL, with the scheme's port when it names none.
func proxyHostPort(proxy *url.URL) string {
	if proxy.Port() != "" {
		return proxy.Host
	}
	port := "80"
	if proxy.Scheme == "https" {
		port = "443"
	}
	return net.JoinHostPort(proxy.Hostname(), port)
}

// connectThrough asks the proxy at the other end of c for a tunnel to hostport with CONNECT, and
// returns c once the proxy answers 200, or an error naming the proxy's answer. The proxy's answer
// is recorded, so that a refusal of the name tells the user what to allow (D-401). c is closed on
// any failure, and the context bounds the exchange.
func connectThrough(ctx context.Context, c net.Conn, proxy *url.URL, hostport string) (net.Conn, error) {
	if proxy.Scheme == "https" {
		tc := tls.Client(c, &tls.Config{ServerName: proxy.Hostname()})
		if err := tc.HandshakeContext(ctx); err != nil {
			c.Close()
			return nil, fmt.Errorf("the proxy at %s: %w", proxy.Host, err)
		}
		c = tc
	}
	stop := context.AfterFunc(ctx, func() { _ = c.SetDeadline(time.Unix(1, 0)) })
	fail := func(err error) (net.Conn, error) {
		stop()
		c.Close()
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return nil, fmt.Errorf("the proxy at %s: %w", proxy.Host, err)
	}
	req := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: hostport}, Host: hostport, Header: http.Header{}}
	if u := proxy.User; u != nil {
		pw, _ := u.Password()
		req.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(u.Username()+":"+pw)))
	}
	if err := req.Write(c); err != nil {
		return fail(err)
	}
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		return fail(err)
	}
	resp.Body.Close()
	refusedHosts.note(hostport, resp.StatusCode)
	if resp.StatusCode != http.StatusOK {
		return fail(fmt.Errorf("it answered %s to a connection to %s", resp.Status, hostport))
	}
	if !stop() {
		return fail(ctx.Err())
	}
	_ = c.SetDeadline(time.Time{})
	if br.Buffered() > 0 {
		return &readerConn{Conn: c, r: br}, nil
	}
	return c, nil
}

// readerConn is a connection whose first bytes were read into r.
type readerConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *readerConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// relayWait is the wait between one registration's end and the next attempt. It starts at a
// second, doubles after each attempt up to relayRegisterEvery, and starts at a second again after
// a registration that held for relayHeldLong. Each wait is a random time between half and the
// whole of it, so that the machines a relay drops together do not return together.
type relayWait struct{ next time.Duration }

// after is the wait to take after a registration that held for held, which is 0 for one never made.
func (w *relayWait) after(held time.Duration) time.Duration {
	if w.next == 0 || held >= relayHeldLong {
		w.next = time.Second
	}
	d := w.next/2 + rand.N(w.next/2+1)
	w.next = min(2*w.next, relayRegisterEvery)
	return d
}

// relayBaseURL is the relay this daemon registers with, the relay of domain, its user's (D-368, a
// user's identifier names the domain their passkey belongs to). A daemon registers nowhere else.
func relayBaseURL(domain string) string { return relayHostURL("relay." + domain) }

// relayHostOf is the host a relay's URL names, which is what a machine signs when it registers
// there.
func relayHostOf(base string) string {
	u, err := url.Parse(base)
	if err != nil {
		return ""
	}
	return u.Host
}

// relayKey is a machine's key as the relay and a relay address name it.
func relayKey(pub ed25519.PublicKey) string { return base64.RawURLEncoding.EncodeToString(pub) }

// relayEndpoint is the address at which a machine with key pub is reached through the relay of
// domain, its user's: cr://<key> for cogmer.ai, whose relay an address names by naming none, and
// cr://<key>@relay.<domain> for another domain.
func relayEndpoint(pub ed25519.PublicKey, domain string) string {
	e := schemeRelay + "://" + relayKey(pub)
	if domain != defaultDomain {
		e += "@relay." + domain
	}
	return e
}

// relayURLFor is the URL of the relay an address names: cogmer's when it names none, and
// otherwise the relay at the host it names.
func relayURLFor(host string) string {
	if host == "" {
		host = relayHostOf(defaultRelayURL)
	}
	return relayHostURL(host)
}

// relayHostURL is the URL of the relay at host, a name of the form relay.<domain>, which a test
// replaces to reach a relay of its own.
var relayHostURL = func(host string) string { return "wss://" + host }

// relayDomainOf is the domain whose relay host is, or "" when host is not relay.<domain> for a
// domain name.
func relayDomainOf(host string) string {
	if host == "" {
		return defaultDomain
	}
	d, ok := strings.CutPrefix(host, "relay.")
	if !ok || checkPublicName(d) != nil {
		return ""
	}
	return d
}

// splitRelayValue reads what follows cr://: the key, and the relay's host when the address names
// one.
func splitRelayValue(v string) (key, host string, err error) {
	key, host, _ = strings.Cut(v, "@")
	raw, derr := base64.RawURLEncoding.DecodeString(key)
	if derr != nil || len(raw) != ed25519.PublicKeySize {
		return "", "", fmt.Errorf("a relay address names a machine key in base64url, and %q is not one", key)
	}
	return key, host, nil
}

func init() {
	RegisterDialer(schemeRelay, &relayDialer{viaRelay: map[string]time.Time{}, direct: map[string]string{}})
}

// theRelayDialer is the dialer every cr:// address is dialed with.
func theRelayDialer() *relayDialer { return dialers[schemeRelay].(*relayDialer) }

type relayDialer struct {
	mu       sync.Mutex
	viaRelay map[string]time.Time // key -> when a dial last connected through the relay and not directly
	// direct holds the public name a machine's record carries, by key, which is dialed before the
	// relay. A hosted machine has one, and a machine on a computer none.
	direct map[string]string
	// last records which path each key's last dial took, "direct" or "relay".
	last map[string]string
	// nameOf gives the host and port a machine's key is dialed at before the relay, or ""
	// for none, from what the daemon holds; it is asked before each dial and its answer
	// set with setDirectName. Nil leaves the names setDirectName was given.
	nameOf func(key string) string
	// ownBase and ownDomain are the relay this daemon registers with and its user's domain. A
	// machine whose relay is on another domain is dialed through ownBase, which forwards the dial,
	// and a public name outside ownDomain is never dialed (D-408, a daemon reaches a machine on
	// another domain through its own domain's relay, which forwards to that domain's relay). With
	// ownDomain empty, every address is dialed at the relay it names.
	ownBase, ownDomain string
}

// setOwn records the relay this daemon registers with and its user's domain.
func (d *relayDialer) setOwn(base, domain string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ownBase, d.ownDomain = base, domain
}

// route is the relay a dial to an address naming host goes to, and the domain that relay
// forwards it to, "" for none: this daemon's own relay when the address names the relay of its
// user's domain, and otherwise the same relay, forwarding to the domain whose relay the address
// names. An address whose host is not relay.<domain> names no relay any daemon registers with, so
// it is not dialed.
func (d *relayDialer) route(host string) (base, via string, err error) {
	domain := relayDomainOf(host)
	if domain == "" {
		return "", "", fmt.Errorf("the address names the relay at %q, which is not the relay of a domain, so it cannot be dialed", host)
	}
	d.mu.Lock()
	ownBase, ownDomain := d.ownBase, d.ownDomain
	d.mu.Unlock()
	if ownDomain == "" || ownBase == "" {
		return relayURLFor(host), "", nil
	}
	if domain == ownDomain {
		return ownBase, "", nil
	}
	return ownBase, domain, nil
}

// outsideOwnDomain says whether a public name is one this daemon does not dial, since it is
// outside its user's domain and a sandbox reaches only names under that domain (D-408).
func (d *relayDialer) outsideOwnDomain(hostport string) bool {
	d.mu.Lock()
	own := d.ownDomain
	d.mu.Unlock()
	return own != "" && !strings.HasSuffix(hostOnly(hostport), "."+own)
}

// serverNameFor is the public name a relay address's machine is dialed at, without its
// port, or "" for an address of another kind or a machine with no public name.
func serverNameFor(e Endpoint) string {
	if e.Scheme != schemeRelay {
		return ""
	}
	key, _, err := splitRelayValue(e.Value)
	if err != nil {
		return ""
	}
	d, ok := dialers[schemeRelay].(*relayDialer)
	if !ok {
		return ""
	}
	d.mu.Lock()
	nameOf := d.nameOf
	d.mu.Unlock()
	if nameOf == nil {
		return ""
	}
	host, _, err := net.SplitHostPort(nameOf(key))
	if err != nil {
		return ""
	}
	return host
}

// setNameOf has the dialer ask f for each key's public name before it dials.
func (d *relayDialer) setNameOf(f func(key string) string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.nameOf = f
}

// setDirectName records the public name, host:port, at which the machine with key is dialed
// before the relay, or forgets it when hostport is "".
func (d *relayDialer) setDirectName(key, hostport string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if hostport == "" {
		delete(d.direct, key)
		return
	}
	d.direct[key] = hostport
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

// Dial reaches the machine e names, and its verbose line says by which path, or why it could not.
func (d *relayDialer) Dial(ctx context.Context, e Endpoint) (net.Conn, error) {
	began := time.Now()
	c, err := d.dial(ctx, e)
	if vlog != nil {
		key, host, _ := splitRelayValue(e.Value)
		if host == "" {
			host = relayHostOf(defaultRelayURL)
		}
		if err != nil {
			vlog.printf("dial key=%s relay=%s failed after %s: %s", key, host, time.Since(began).Round(time.Millisecond), verboseErr(err))
		} else {
			vlog.printf("dial key=%s relay=%s by=%s took=%s", key, host, d.lastPath(key), time.Since(began).Round(time.Millisecond))
		}
	}
	return c, err
}

func (d *relayDialer) dial(ctx context.Context, e Endpoint) (net.Conn, error) {
	key, host, err := splitRelayValue(e.Value)
	if err != nil {
		return nil, err
	}
	base, via, err := d.route(host)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	nameOf := d.nameOf
	d.mu.Unlock()
	if nameOf != nil {
		d.setDirectName(key, nameOf(key))
	}
	d.mu.Lock()
	direct := d.direct[key]
	d.mu.Unlock()
	if direct != "" && d.outsideOwnDomain(direct) {
		direct = ""
	}
	d.mu.Lock()
	recent := time.Since(d.viaRelay[key]) < relayRetryDirectAfter
	d.mu.Unlock()
	if direct == "" || recent {
		c, err := dialRelayVia(ctx, base, key, relayProtoTLS, via)
		if err == nil {
			d.note(key, "relay")
			return c, nil
		}
		// A machine with a public name that the relay does not have may be a hosted machine
		// that is stopped, whose name can wake it while it owes something (D-351, a hosted
		// machine keeps a file that says whether any machine lacks what it holds), so its
		// name is dialed at once rather than after the window.
		var refused relayStatusError
		if direct == "" || !errors.As(err, &refused) || refused.status != http.StatusNotFound {
			return nil, err
		}
		d.mu.Lock()
		delete(d.viaRelay, key)
		d.mu.Unlock()
		dc, derr := relayDirectDial(ctx, direct)
		if derr != nil {
			return nil, errors.Join(fmt.Errorf("relay: %w", err), fmt.Errorf("direct: %w", derr))
		}
		d.note(key, "direct")
		return d.atName(key, dc), nil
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
			c, err := dialRelayVia(ctx, base, key, relayProtoTLS, via)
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
			if r.path == "direct" {
				r.c = d.atName(key, r.c)
			}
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

// directConn is a connection to a machine's public name, whose pathFailed the peer handshake over
// it calls when the handshake fails.
type directConn struct {
	net.Conn
	failed func()
}

func (c *directConn) pathFailed() { c.failed() }

// atName wraps a connection made to key's public name, so that a peer handshake that fails on it
// sends the next dials of key through the relay at once, as a dial whose name did not connect does
// (D-338, a dialer reaches a machine through the relay by its key, and first at a public name when
// it knows one). A connection made to the name has not reached the machine until its handshake
// completes: a sandbox can accept a connection to any name and carry nothing over it, and a proxy
// can end TLS itself, and without this every dial would take the name again and fail the same way.
func (d *relayDialer) atName(key string, c net.Conn) net.Conn {
	return &directConn{Conn: c, failed: func() {
		d.mu.Lock()
		d.viaRelay[key] = time.Now()
		d.mu.Unlock()
		if vlog != nil {
			vlog.printf("dial key=%s by=direct: the handshake failed, so the relay is dialed first", key)
		}
	}}
}

// relayStatusError is a relay's refusal of a dial, such as 404 for a key no machine has registered.
type relayStatusError struct{ status int }

func (e relayStatusError) Error() string {
	if e.status == http.StatusNotFound {
		return "the relay has no machine registered at that key, so it is not running or cannot reach the relay"
	}
	return fmt.Sprintf("the relay refused the dial (%d %s)", e.status, http.StatusText(e.status))
}

// dialThroughRelay asks the relay at base for a connection to the machine registered at key, for
// proto, and returns the joined WebSocket as a connection.
func dialThroughRelay(ctx context.Context, base, key, proto string) (net.Conn, error) {
	return dialRelayVia(ctx, base, key, proto, "")
}

// dialRelayVia is dialThroughRelay with the relay at base asked to forward the dial to the relay of
// domain via, when via is not "".
func dialRelayVia(ctx context.Context, base, key, proto, via string) (net.Conn, error) {
	c, err := dialRelayOnce(ctx, base, key, proto, via)
	// A relay forwards only to a domain the root certifies now, so a colleague whose domain's
	// certificate ended or was revoked is dialed at that domain's relay itself, which a computer
	// reaches and a sandbox refuses (D-408, a daemon reaches a machine on another domain through its own domain's relay; D-368, a
	// user's identifier names the domain their passkey belongs to).
	var refused relayStatusError
	if via != "" && errors.As(err, &refused) && refused.status == http.StatusForbidden {
		return dialRelayOnce(ctx, relayURLFor("relay."+via), key, proto, "")
	}
	return c, err
}

func dialRelayOnce(ctx context.Context, base, key, proto, via string) (net.Conn, error) {
	q := url.Values{"key": {key}, "proto": {proto}}
	if via != "" {
		q.Set("via", via)
	}
	c, resp, err := websocket.Dial(ctx, base+"/dial?"+q.Encode(), &websocket.DialOptions{HTTPClient: relayHTTPClient})
	if err != nil {
		if resp != nil && resp.StatusCode != http.StatusSwitchingProtocols {
			return nil, relayStatusError{resp.StatusCode}
		}
		return nil, fmt.Errorf("the relay at %s: %w", relayHostOf(base), err)
	}
	c.SetReadLimit(1 << 20)
	return newRelayStream(websocket.NetConn(context.Background(), c, websocket.MessageBinary)), nil
}

// relayListener is a machine's registration with a relay, as a net.Listener of the connections
// dialers open through it for peer TLS. A page's dials go to the listener View returns, and a dial
// for any other protocol is closed. It registers again whenever the relay connection ends.
type relayListener struct {
	base   string
	conns  chan net.Conn
	view   *connListener // nil when this daemon serves no page
	closed chan struct{}
	once   sync.Once
	cancel context.CancelFunc
	key    string
	static *ecdh.PrivateKey // the machine key's X25519 form, which a page's handshake names
	// client is relayHTTPClient as it was when the registration began.
	client *http.Client

	mu         sync.Mutex
	registered bool
	since      time.Time // when the registration began, or when it was last lost
	lastErr    error
	reported   time.Time
	// first is closed the first time the relay accepts the registration.
	first     chan struct{}
	firstOnce sync.Once
}

// listenRelay registers priv's key with the relay at base and keeps the registration. With view
// set, a page's dials are served on the listener View returns.
func listenRelay(base string, priv ed25519.PrivateKey, view bool) *relayListener {
	ctx, cancel := context.WithCancel(context.Background())
	l := &relayListener{base: base, conns: make(chan net.Conn), closed: make(chan struct{}), cancel: cancel,
		key: relayKey(priv.Public().(ed25519.PublicKey)), first: make(chan struct{}), since: time.Now(), client: relayHTTPClient}
	if view {
		l.static = x25519FromEd25519(priv)
		l.view = &connListener{conns: make(chan net.Conn), closed: make(chan struct{}), addr: l.Addr()}
	}
	go func() {
		var wait relayWait
		for ctx.Err() == nil {
			held, err := l.register(ctx, priv)
			if ctx.Err() != nil {
				return
			}
			l.lost(err)
			select {
			case <-time.After(wait.after(held)):
			case <-ctx.Done():
				return
			}
		}
	}()
	return l
}

// lost records that the registration ended or could not be made, and logs it at the start of an
// outage and then at the slow repeat, since a daemon nobody can reach hands its turns to nobody.
func (l *relayListener) lost(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.registered {
		l.registered, l.since = false, time.Now()
	}
	l.lastErr = err
	vlog.printf("relay registration with %s lost key=%s: %s", relayHostOf(l.base), l.key, verboseErr(err))
	if time.Since(l.since) < 5*time.Second || time.Since(l.reported) < downRepeat {
		return
	}
	l.reported = time.Now()
	log.Printf("relay: not registered with %s for %s, so colleagues cannot reach this machine through it (%s)",
		relayHostOf(l.base), roughDuration(time.Since(l.since)), shortReason(fmt.Sprint(err)))
}

// register holds one registration with the relay until it ends, and says how long it held, 0
// when it was never made.
func (l *relayListener) register(ctx context.Context, priv ed25519.PrivateKey) (time.Duration, error) {
	dctx, dcancel := context.WithTimeout(ctx, relayDialWait)
	c, _, err := websocket.Dial(dctx, l.base+"/serve?key="+l.key, &websocket.DialOptions{HTTPClient: l.client})
	dcancel()
	if err != nil {
		return 0, err
	}
	defer c.CloseNow()
	hctx, hcancel := context.WithTimeout(ctx, 15*time.Second)
	defer hcancel()
	_, msg, err := c.Read(hctx)
	if err != nil {
		return 0, err
	}
	challenge, ok := strings.CutPrefix(string(msg), "challenge ")
	if !ok {
		return 0, errors.New("the relay sent no challenge")
	}
	if err := c.Write(hctx, websocket.MessageBinary, ed25519.Sign(priv, relayMessage(relayHostOf(l.base), challenge))); err != nil {
		return 0, err
	}
	if _, msg, err = c.Read(hctx); err != nil {
		return 0, fmt.Errorf("the relay refused the registration: %w", err)
	} else if string(msg) != "ok" {
		return 0, fmt.Errorf("the relay refused the registration: %q", msg)
	}
	began := time.Now()
	l.mu.Lock()
	if !l.registered && !l.reported.IsZero() {
		log.Printf("relay: registered with %s again after %s", relayHostOf(l.base), roughDuration(time.Since(l.since)))
	}
	l.registered, l.since, l.lastErr, l.reported = true, time.Now(), nil, time.Time{}
	l.mu.Unlock()
	vlog.printf("relay registered with %s key=%s", relayHostOf(l.base), l.key)
	l.firstOnce.Do(func() { close(l.first) })
	pctx, pcancel := context.WithCancel(ctx)
	defer pcancel()
	unanswered := make(chan error, 1)
	go pingRelay(pctx, c, unanswered)
	for {
		_, msg, err := c.Read(ctx)
		if err != nil {
			select {
			case err = <-unanswered:
			default:
			}
			return time.Since(began), err
		}
		// A dial is acted on by its first three words, so that a relay can add words to it that a
		// daemon reading only three passes over.
		f := strings.Fields(string(msg))
		if len(f) < 3 || f[0] != "dial" {
			continue
		}
		vlog.printf("relay dial to this machine proto=%s", f[2])
		go l.answer(ctx, f[1], f[2])
	}
}

// pingRelay pings the relay over a registration every relayPingEvery and, when an answer does not
// come within relayPingWait, says so on unanswered and closes the connection, so that the daemon
// registers again. A relay that is gone without closing would otherwise hold the registration for
// as long as TCP or a proxy between them takes to notice. The pong arrives through the read loop.
func pingRelay(ctx context.Context, c *websocket.Conn, unanswered chan<- error) {
	t := time.NewTicker(relayPingEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			pctx, cancel := context.WithTimeout(ctx, relayPingWait)
			err := c.Ping(pctx)
			cancel()
			if err != nil && ctx.Err() == nil {
				unanswered <- fmt.Errorf("the relay answered no ping within %s", relayPingWait)
				c.CloseNow()
				return
			}
		}
	}
}

// answer opens this machine's side of one dial and hands it to the listener for its protocol.
func (l *relayListener) answer(ctx context.Context, id, proto string) {
	target := l.conns
	switch {
	case proto == relayProtoTLS:
	case proto == relayProtoNoise && l.view != nil:
		target = l.view.conns
	default:
		return // the dial is closed by the relay when this side never opens
	}
	dctx, dcancel := context.WithTimeout(ctx, relayDialWait)
	a, _, err := websocket.Dial(dctx, l.base+"/accept?id="+url.QueryEscape(id), &websocket.DialOptions{HTTPClient: l.client})
	dcancel()
	if err != nil {
		return
	}
	a.SetReadLimit(1 << 20)
	var nc net.Conn
	if proto == relayProtoNoise {
		// The handshake comes first, so that the page's lines run only inside a session with this
		// machine's key. NK authenticates the machine and not the page: anyone who knows the
		// machine key completes the handshake, and the token or a hosted page's sign-in decides
		// what the session reads.
		hctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		nc, err = noiseRespond(hctx, a, l.static)
		cancel()
		if err != nil {
			a.CloseNow()
			return
		}
	} else {
		nc = newRelayStream(websocket.NetConn(context.Background(), a, websocket.MessageBinary))
	}
	select {
	case target <- nc:
	case <-l.closed:
		nc.Close()
	}
}

// Registered reports whether the relay holds this machine's registration now, and the relay's host,
// which the daemon's watch reads every minute without opening a connection.
func (l *relayListener) Registered() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.registered {
		return ""
	}
	return relayHostOf(l.base)
}

// View is the listener a page's dials arrive on, or nil when this daemon serves no page.
func (l *relayListener) View() net.Listener {
	if l.view == nil {
		return nil
	}
	return l.view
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
	l.once.Do(func() {
		close(l.closed)
		l.cancel()
		if l.view != nil {
			l.view.Close()
		}
	})
	return nil
}

type relayAddr string

func (a relayAddr) Network() string { return schemeRelay }
func (a relayAddr) String() string  { return string(a) }

func (l *relayListener) Addr() net.Addr { return relayAddr(schemeRelay + "://" + l.key) }

// relaySelfCheck dials this machine's own key through the relay, as a colleague does, once the
// registration is held, so a pass means a colleague can get this far (D-196, a relay address is
// reachable when a connection from outside gets through it). The dial reaches this daemon's own listener,
// which ends it at the TLS handshake, since this side presents nothing.
func relaySelfCheck(l *relayListener) func(context.Context) SelfCheck {
	return func(ctx context.Context) SelfCheck {
		sc := SelfCheck{Overlay: true}
		for {
			if sc.Relay = l.Registered(); sc.Relay != "" {
				break
			}
			select {
			case <-ctx.Done():
				sc.Error = "not registered with the relay"
				l.mu.Lock()
				if l.lastErr != nil {
					sc.Error += ": " + l.lastErr.Error()
				}
				l.mu.Unlock()
				return sc
			case <-time.After(100 * time.Millisecond):
			}
		}
		start := time.Now()
		c, err := dialThroughRelay(ctx, l.base, l.key, relayProtoTLS)
		sc.TookMs = time.Since(start).Milliseconds()
		if err != nil {
			sc.Error = err.Error()
			return sc
		}
		_ = c.Close()
		sc.Reached = true
		return sc
	}
}

// SelfCheck says whether this daemon can be reached through its relay. Without asking, a daemon
// that never registered with its relay would hand out an address that leads nowhere and report it
// as reachable (D-196).
type SelfCheck struct {
	// Overlay is false when this daemon holds no registration with a relay. The name is the one
	// earlier programs read in the answer.
	Overlay bool `json:"overlay"`
	// Relay is the relay the daemon is registered with, empty until it is.
	Relay string `json:"relay,omitempty"`
	// Reached is whether a connection made from outside, through the relay, got to
	// this daemon.
	Reached bool   `json:"reached"`
	TookMs  int64  `json:"tookMs,omitempty"`
	Error   string `json:"error,omitempty"`
	// FailingFor is how long the daemon has been failing this check, empty while it
	// passes. The daemon fills it in, since only it remembers earlier answers.
	FailingFor string `json:"failingFor,omitempty"`
}

// connListener is a net.Listener fed connections from elsewhere, here the dials a page opens through
// the relay, so that one http.Serve over one set of routes serves them.
type connListener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
	addr   net.Addr
}

func (l *connListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *connListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *connListener) Addr() net.Addr { return l.addr }
