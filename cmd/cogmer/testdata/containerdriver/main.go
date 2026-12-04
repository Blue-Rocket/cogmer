// Command containerdriver runs inside a container of the container tests, where it
// does what a person's browser and a host's files would do on that machine.
//
// The daemon's local routes listen on loopback and require the header our own code
// sends, so a page act such as creating a user identity or confirming two words can
// only be made from inside the container. This program makes the same request the
// page makes, and prints the reply for the test to read. It knows no route of its
// own, so one build drives every version of the daemon.
//
// It is copied into an image built FROM scratch, which has no shell, so it also
// writes the files a test needs in the container, such as a session's transcript.
//
//	containerdriver post <path>   POST stdin as JSON to the daemon, print the reply
//	containerdriver get <path>    GET from the daemon, print the reply
//	containerdriver stream <path> GET a stream of the daemon's, print its first event's data
//	containerdriver write <file>  write stdin to a file, making its directory
//	containerdriver edge <routes> serve port 443 as the test's edge, routing by the routes file
//
// The edge stands where a domain's edge proxy stands, at every name under the domain that the
// containers resolve to it. It reads each connection's TLS ClientHello without ending TLS and
// passes the connection, unread, to the address the routes file names for its server name: a
// relay's name to the relay and a site's name, id.<domain> or wake.<domain>, to the server of the
// domain's sites, each of which ends TLS itself, and a hosted machine's public name, offered the
// peer protocol, to the machine's peer listener. It closes any other connection. Each line of
// the routes file is "<server name> relay|site|peer <host:port>", and the file is read again for each
// connection, so a test adds a machine's name while the edge runs. Each decision is logged.
package main

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	if len(os.Args) != 3 {
		fail("usage: containerdriver post|get <path> | write <file>")
	}
	switch os.Args[1] {
	case "post":
		body, err := io.ReadAll(os.Stdin)
		if err != nil {
			fail("reading stdin: %v", err)
		}
		request(http.MethodPost, os.Args[2], body)
	case "get":
		request(http.MethodGet, os.Args[2], nil)
	case "stream":
		firstEvent(os.Args[2])
	case "edge":
		edge(os.Args[2])
	case "write":
		body, err := io.ReadAll(os.Stdin)
		if err != nil {
			fail("reading stdin: %v", err)
		}
		if err := os.MkdirAll(filepath.Dir(os.Args[2]), 0o700); err != nil {
			fail("%v", err)
		}
		if err := os.WriteFile(os.Args[2], body, 0o600); err != nil {
			fail("%v", err)
		}
	default:
		fail("unknown act %q", os.Args[1])
	}
}

// request sends what the page's script sends: JSON, and the header a web page from
// another origin cannot send.
func request(method, path string, body []byte) {
	address := os.Getenv("COGMER_ADDR")
	if address == "" {
		address = "127.0.0.1:4782"
	}
	req, err := http.NewRequest(method, "http://"+address+path, bytes.NewReader(body))
	if err != nil {
		fail("%v", err)
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Cogmer", "1")
	}
	// Adding a machine waits up to three minutes for the other page's answer.
	client := &http.Client{Timeout: 4 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		fail("%v", err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		fail("%s: %s", resp.Status, bytes.TrimSpace(out))
	}
	_, _ = os.Stdout.Write(out)
}

// firstEvent reads the stream at path, as the page's EventSource does, and prints the data of
// its first event, which is the state the page draws first.
func firstEvent(path string) {
	address := os.Getenv("COGMER_ADDR")
	if address == "" {
		address = "127.0.0.1:4782"
	}
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Get("http://" + address + path)
	if err != nil {
		fail("%v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		out, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
		fail("%s: %s", resp.Status, bytes.TrimSpace(out))
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		if data, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
			_, _ = os.Stdout.WriteString(data)
			return
		}
	}
	fail("the stream ended with no event: %v", sc.Err())
}

// peerALPN is the protocol every peer connection offers, by which an edge tells a machine's peer
// connection from a browser loading its page.
const peerALPN = "cogmer-peer/1"

func edge(routes string) {
	l, err := net.Listen("tcp", ":443")
	if err != nil {
		fail("%v", err)
	}
	for {
		c, err := l.Accept()
		if err != nil {
			fail("%v", err)
		}
		go route(c, routes)
	}
}

var errHelloRead = errors.New("the ClientHello is read")

// helloConn lets a TLS server read a ClientHello and write nothing.
type helloConn struct {
	net.Conn
	r io.Reader
}

func (c helloConn) Read(p []byte) (int, error)  { return c.r.Read(p) }
func (c helloConn) Write(p []byte) (int, error) { return 0, errHelloRead }

func route(c net.Conn, routes string) {
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	var read bytes.Buffer
	var name string
	var peer bool
	_ = tls.Server(helloConn{Conn: c, r: io.TeeReader(c, &read)}, &tls.Config{
		GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) {
			name = h.ServerName
			for _, p := range h.SupportedProtos {
				peer = peer || p == peerALPN
			}
			return nil, errHelloRead
		},
	}).Handshake()
	_ = c.SetReadDeadline(time.Time{})
	to := ""
	if raw, err := os.ReadFile(routes); err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			f := strings.Fields(line)
			if len(f) == 3 && f[0] == name && (f[1] == "peer") == peer {
				to = f[2]
			}
		}
	}
	log.Printf("edge: from %s name %q peer %v routed to %q", c.RemoteAddr(), name, peer, to)
	if to == "" {
		return
	}
	up, err := net.DialTimeout("tcp", to, 5*time.Second)
	if err != nil {
		log.Printf("edge: %s did not answer: %v", to, err)
		return
	}
	defer up.Close()
	if _, err := up.Write(read.Bytes()); err != nil {
		return
	}
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(up, c); done <- struct{}{} }()
	go func() { _, _ = io.Copy(c, up); done <- struct{}{} }()
	<-done
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}
