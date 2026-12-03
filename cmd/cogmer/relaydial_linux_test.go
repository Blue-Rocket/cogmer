//go:build linux

package main

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"net"
	"net/netip"
	"syscall"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// blackHole listens on ip:port and fills its queue of connections nobody accepts, so that Linux
// drops each later connection's SYN, as an address that drops packets does.
func blackHole(t *testing.T, ip netip.Addr, port int) {
	t.Helper()
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Close(fd) })
	if err := syscall.Bind(fd, &syscall.SockaddrInet4{Port: port, Addr: ip.As4()}); err != nil {
		t.Skipf("binding %s:%d: %v", ip, port, err)
	}
	if err := syscall.Listen(fd, 0); err != nil {
		t.Fatal(err)
	}
	addr := netip.AddrPortFrom(ip, uint16(port)).String()
	for range 8 {
		c, err := net.DialTimeout("tcp", addr, 300*time.Millisecond)
		if err != nil {
			return
		}
		t.Cleanup(func() { c.Close() })
	}
	t.Fatalf("%s accepted 8 connections and dropped none", addr)
}

// useRelayResolver makes the daemon resolve name to addrs, in that order, through a DNS server of
// the test's own.
func useRelayResolver(t *testing.T, name string, addrs ...netip.Addr) {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	go func() {
		buf := make([]byte, 512)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			var p dnsmessage.Parser
			h, err := p.Start(buf[:n])
			if err != nil {
				continue
			}
			q, err := p.Question()
			if err != nil {
				continue
			}
			b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: h.ID, Response: true, Authoritative: true})
			b.EnableCompression()
			_ = b.StartQuestions()
			_ = b.Question(q)
			_ = b.StartAnswers()
			if q.Type == dnsmessage.TypeA && q.Name.String() == name+"." {
				for _, a := range addrs {
					_ = b.AResource(dnsmessage.ResourceHeader{Name: q.Name, Class: dnsmessage.ClassINET, TTL: 60},
						dnsmessage.AResource{A: a.As4()})
				}
			}
			out, err := b.Finish()
			if err == nil {
				_, _ = pc.WriteTo(out, from)
			}
		}
	}()
	saved := relayResolver
	relayResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "udp", pc.LocalAddr().String())
	}}
	t.Cleanup(func() { relayResolver = saved })
}

// A relay's name that resolves first to an address that drops packets reaches the next address
// once the first has had its share of the dial's deadline, here 2.5s of 5s standing for 10s of
// 20s, rather than after the two minutes Linux gives a connection that gets no answer (D-416, a
// daemon bounds the opening of each WebSocket to its relay at 20 seconds, shared among the relay
// name's addresses).
func TestARelayAddressThatDropsPacketsIsLeftForTheNextAtItsShareOfTheDeadline(t *testing.T) {
	saved := relayDialWait
	relayDialWait = 5 * time.Second
	t.Cleanup(func() { relayDialWait = saved })
	_, s, _ := startTestRelay(t, testRelayConfig())
	port := s.Listener.Addr().(*net.TCPAddr).Port
	blackHole(t, netip.MustParseAddr("127.0.0.2"), port)
	useRelayResolver(t, "relay.test", netip.MustParseAddr("127.0.0.2"), netip.MustParseAddr("127.0.0.1"))
	_, priv, _ := ed25519.GenerateKey(nil)
	start := time.Now()
	l := listenRelay(fmt.Sprintf("ws://relay.test:%d", port), priv, false)
	t.Cleanup(func() { _ = l.Close() })
	select {
	case <-l.first:
	case <-time.After(8 * time.Second):
		t.Fatal("the machine did not register at the second address within 8s")
	}
	if took := time.Since(start); took < 2*time.Second || took > 4*time.Second {
		t.Fatalf("the machine registered after %s, not after the first address's share of 5s", took)
	}
}

// A relay that drops packets at its only address is given up at the dial's deadline, and the
// daemon tries again.
func TestARelayThatDropsPacketsIsGivenUpAtTheDeadline(t *testing.T) {
	saved := relayDialWait
	relayDialWait = 500 * time.Millisecond
	t.Cleanup(func() { relayDialWait = saved })
	l0, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l0.Addr().(*net.TCPAddr).Port
	l0.Close()
	blackHole(t, netip.MustParseAddr("127.0.0.2"), port)
	useRelayResolver(t, "relay.test", netip.MustParseAddr("127.0.0.2"))
	_, priv, _ := ed25519.GenerateKey(nil)
	l := &relayListener{base: fmt.Sprintf("ws://relay.test:%d", port), key: relayKey(priv.Public().(ed25519.PublicKey)),
		client: relayHTTPClient, first: make(chan struct{})}
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := l.register(ctx, priv); err == nil {
		t.Fatal("a registration at an address that drops packets succeeded")
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("the dial was given up after %s, not at its deadline of 500ms", took)
	}
}
