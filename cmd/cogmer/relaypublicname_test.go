package main

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// sinkListener accepts every connection and reads and drops whatever arrives, answering nothing, as
// a sandbox does with a connection to a name that bypasses its egress proxy.
func sinkListener(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { _, _ = io.Copy(io.Discard, c); c.Close() }()
		}
	}()
	return l.Addr().String()
}

// connectProxy is an HTTP proxy that answers CONNECT for the targets in routes, tunnelling each to
// the address it maps to, and records every target it was asked for.
type connectProxy struct {
	mu     sync.Mutex
	asked  []string
	routes map[string]string
}

func (p *connectProxy) serve(t *testing.T) *url.URL {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go p.tunnel(c)
		}
	}()
	return &url.URL{Scheme: "http", Host: l.Addr().String()}
}

func (p *connectProxy) tunnel(c net.Conn) {
	defer c.Close()
	br := bufio.NewReader(c)
	req, err := http.ReadRequest(br)
	if err != nil || req.Method != http.MethodConnect {
		return
	}
	p.mu.Lock()
	p.asked = append(p.asked, req.Host)
	to, ok := p.routes[req.Host]
	p.mu.Unlock()
	if !ok {
		_, _ = io.WriteString(c, "HTTP/1.1 403 Forbidden\r\n\r\n")
		return
	}
	far, err := net.Dial("tcp", to)
	if err != nil {
		_, _ = io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\n\r\n")
		return
	}
	defer far.Close()
	_, _ = io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n")
	go func() { _, _ = io.Copy(far, br); far.Close() }()
	_, _ = io.Copy(c, far)
}

func (p *connectProxy) targets() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.asked...)
}

// A machine's public name is dialed through the proxy the environment names for it, as a cloud
// session's egress proxy is its only way out, where a connection that bypasses the proxy is accepted
// and carries nothing (D-401, a daemon reaches its user's domain only at names under it; D-338, a
// dialer reaches a machine through the relay by its key, and first at a public name when it knows
// one).
func TestAPublicNameIsDialedThroughTheProxyTheEnvironmentNames(t *testing.T) {
	_, _, base := useTestRelay(t)
	a := newOfflinePeer(t, "room-proxied", "proxied")
	b := newOfflinePeer(t, "room-proxied", "proxied")
	introduce(t, a, b, "room-proxied")
	atRelay := serveThroughRelay(t, base, a)
	key := keyOfRelayAddress(t, atRelay)
	name := sinkListener(t)
	proxy := &connectProxy{routes: map[string]string{name: servePeerListener(t, a.d)}}
	proxyURL := proxy.serve(t)
	savedProxy := relayDirectProxy
	relayDirectProxy = func(r *http.Request) (*url.URL, error) { return proxyURL, nil }
	d := theRelayDialer()
	d.setDirectName(key, name)
	d.mu.Lock()
	delete(d.viaRelay, key)
	d.mu.Unlock()
	t.Cleanup(func() { relayDirectProxy = savedProxy; d.setDirectName(key, "") })

	conf, err := b.d.clientConfig(a.d.id.PeerID)
	if err != nil {
		t.Fatal(err)
	}
	client, err := clientFor(atRelay, 5*time.Second, conf)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	resp, err := client.Get(peerURL("/healthz"))
	if err != nil {
		t.Fatalf("a machine whose public name is reached only through the proxy: %v", err)
	}
	resp.Body.Close()
	if got := d.lastPath(key); got != "direct" {
		t.Errorf("reached by %q, want its public name", got)
	}
	if got := proxy.targets(); len(got) == 0 || got[0] != name {
		t.Errorf("the proxy was asked for %v, want %s", got, name)
	}
}

// A connection to a public name whose peer handshake fails sends the next dial of that machine
// through the relay at once, so a name that accepts connections and carries nothing costs one
// failed request and not every one after it (D-338).
func TestAPublicNameWhoseHandshakeFailsSendsTheNextDialThroughTheRelay(t *testing.T) {
	_, _, base := useTestRelay(t)
	a := newOfflinePeer(t, "room-sink", "sink")
	b := newOfflinePeer(t, "room-sink", "sink")
	introduce(t, a, b, "room-sink")
	atRelay := serveThroughRelay(t, base, a)
	key := keyOfRelayAddress(t, atRelay)
	savedProxy := relayDirectProxy
	relayDirectProxy = func(*http.Request) (*url.URL, error) { return nil, nil }
	d := theRelayDialer()
	d.setDirectName(key, sinkListener(t))
	d.mu.Lock()
	delete(d.viaRelay, key)
	d.mu.Unlock()
	t.Cleanup(func() { relayDirectProxy = savedProxy; d.setDirectName(key, "") })

	health := func() error {
		conf, err := b.d.clientConfig(a.d.id.PeerID)
		if err != nil {
			t.Fatal(err)
		}
		client, err := clientFor(atRelay, 3*time.Second, conf)
		if err != nil {
			t.Fatal(err)
		}
		defer client.CloseIdleConnections()
		resp, err := client.Get(peerURL("/healthz"))
		if err != nil {
			return err
		}
		resp.Body.Close()
		return nil
	}
	if err := health(); err == nil {
		t.Fatal("a request over a name that answers nothing succeeded")
	}
	// The abandoned handshake ends a moment after the request gives up on it.
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		d.mu.Lock()
		marked := !d.viaRelay[key].IsZero()
		d.mu.Unlock()
		if marked {
			break
		}
	}
	if err := health(); err != nil {
		t.Fatalf("the request after a failed handshake at the name: %v", err)
	}
	if got := d.lastPath(key); got != "relay" {
		t.Errorf("the request after a failed handshake at the name went by %q, want the relay", got)
	}
}

// A proxy's refusal of a public name is the dial's failure, recorded as a host the proxy refused,
// and the dial goes to the relay at once.
func TestAPublicNameTheProxyRefusesGoesToTheRelay(t *testing.T) {
	_, _, base := useTestRelay(t)
	a := newOfflinePeer(t, "room-refused", "refused")
	b := newOfflinePeer(t, "room-refused", "refused")
	introduce(t, a, b, "room-refused")
	atRelay := serveThroughRelay(t, base, a)
	key := keyOfRelayAddress(t, atRelay)
	const name = "m-refused.service.test:443"
	proxy := &connectProxy{routes: map[string]string{}}
	proxyURL := proxy.serve(t)
	savedProxy := relayDirectProxy
	relayDirectProxy = func(*http.Request) (*url.URL, error) { return proxyURL, nil }
	d := theRelayDialer()
	d.setDirectName(key, name)
	d.mu.Lock()
	delete(d.viaRelay, key)
	d.mu.Unlock()
	t.Cleanup(func() {
		relayDirectProxy = savedProxy
		d.setDirectName(key, "")
		refusedHosts.note(name, http.StatusOK)
	})

	conf, err := b.d.clientConfig(a.d.id.PeerID)
	if err != nil {
		t.Fatal(err)
	}
	client, err := clientFor(atRelay, 5*time.Second, conf)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	start := time.Now()
	resp, err := client.Get(peerURL("/healthz"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got := d.lastPath(key); got != "relay" {
		t.Errorf("reached by %q, want the relay", got)
	}
	if took := time.Since(start); took >= relayFallbackAfter {
		t.Errorf("a name the proxy refused waited %s before the relay", took)
	}
	if got := strings.Join(refusedHosts.list(), " "); !strings.Contains(got, "m-refused.service.test") {
		t.Errorf("the refused hosts are %q, want the name the proxy refused", got)
	}
}
