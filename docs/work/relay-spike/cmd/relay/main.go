// Command relay joins a dialer's WebSocket to a machine's, for the relay spikes. A machine keeps a control
// connection at /serve?key=K, where K is its Ed25519 public key in base64url, and proves it holds K by
// signing the relay's challenge. A dialer, a page or another machine, opens /dial?key=K; the relay tells
// the machine "dial <id>", the machine opens /accept?id=<id>, and the relay copies binary messages both
// ways and reads none of them, which the two ends encrypt: a page with Noise, a machine with TLS pinned to
// the other machine's key. It keeps no log of who connects.
//
// A dial that asks for it with hold=1, as a page does, to a key that no machine has registered is held,
// and the relay sends the dialer the text message "waiting", until the machine registers or -hold ends.
// Any other dial to such a key, such as a machine's poll, is refused at once with 404.
//
// The relay pings every connection it holds, closes one that does not answer, and limits connections in
// all, from one address, waiting on one key, and new connections from one address each second.
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"log"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// RegisterLabel begins what a machine signs to register. The relay's host and the challenge follow it,
// so a signature made for one relay or one connection is good for no other.
const RegisterLabel = "cogmer-relay-register-v1"

type config struct {
	pingEvery, pingWait time.Duration
	hold                time.Duration
	maxConns, maxPerIP  int
	maxPerKey           int
	newPerSecond        float64
	newBurst            float64
	readLimit           int64
}

type machine struct {
	c *websocket.Conn
}

type bucket struct {
	tokens float64
	at     time.Time
}

type relay struct {
	cfg      config
	mu       sync.Mutex
	conns    int
	perIP    map[string]int
	buckets  map[string]*bucket
	perKey   map[string]int
	machines map[string]*machine
	waiting  map[string]pending
	arrived  map[string]chan struct{} // closed when a machine registers the key
	held     int
	relayed  int
}

func main() {
	addr := flag.String("listen", "127.0.0.1:8091", "address to listen on")
	var cfg config
	flag.DurationVar(&cfg.pingEvery, "ping", 30*time.Second, "how often each connection is pinged")
	flag.DurationVar(&cfg.pingWait, "ping-wait", 15*time.Second, "how long a ping may wait for its answer")
	flag.DurationVar(&cfg.hold, "hold", 0, "how long a dial that asks to be held is held while no machine has registered its key; 0 holds none")
	flag.IntVar(&cfg.maxConns, "max-conns", 20000, "connections in all")
	flag.IntVar(&cfg.maxPerIP, "max-per-ip", 64, "connections from one address")
	flag.IntVar(&cfg.maxPerKey, "max-per-key", 256, "dials relayed or held for one key at once")
	flag.Float64Var(&cfg.newPerSecond, "new-per-second", 5, "new connections from one address each second, on average")
	flag.Float64Var(&cfg.newBurst, "new-burst", 40, "new connections from one address at once")
	flag.Int64Var(&cfg.readLimit, "read-limit", 1<<20, "largest message")
	flag.Parse()
	r := newRelay(cfg)
	mux := http.NewServeMux()
	mux.HandleFunc("/serve", r.serve)
	mux.HandleFunc("/accept", r.accept)
	mux.HandleFunc("/dial", r.dial)
	mux.HandleFunc("/stats", r.stats)
	l, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("relay listening on %s", l.Addr())
	log.Fatal(http.Serve(l, mux))
}

func newRelay(cfg config) *relay {
	return &relay{cfg: cfg, perIP: map[string]int{}, buckets: map[string]*bucket{}, perKey: map[string]int{},
		machines: map[string]*machine{}, waiting: map[string]pending{}, arrived: map[string]chan struct{}{}}
}

// admit counts a new connection from the request's address against the limits, and returns the function
// that releases it, or false with the response already written.
func (r *relay) admit(w http.ResponseWriter, req *http.Request) (func(), bool) {
	ip, _, _ := net.SplitHostPort(req.RemoteAddr)
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	b := r.buckets[ip]
	if b == nil {
		b = &bucket{tokens: r.cfg.newBurst, at: now}
		r.buckets[ip] = b
	}
	b.tokens = min(r.cfg.newBurst, b.tokens+now.Sub(b.at).Seconds()*r.cfg.newPerSecond)
	b.at = now
	switch {
	case b.tokens < 1:
		http.Error(w, "too many new connections from this address", http.StatusTooManyRequests)
		return nil, false
	case r.conns >= r.cfg.maxConns:
		http.Error(w, "the relay is full", http.StatusServiceUnavailable)
		return nil, false
	case r.perIP[ip] >= r.cfg.maxPerIP:
		http.Error(w, "too many connections from this address", http.StatusTooManyRequests)
		return nil, false
	}
	b.tokens--
	r.conns++
	r.perIP[ip]++
	return func() {
		r.mu.Lock()
		r.conns--
		if r.perIP[ip]--; r.perIP[ip] == 0 {
			delete(r.perIP, ip)
		}
		r.mu.Unlock()
	}, true
}

func (r *relay) upgrade(w http.ResponseWriter, req *http.Request) (*websocket.Conn, error) {
	c, err := websocket.Accept(w, req, &websocket.AcceptOptions{InsecureSkipVerify: true}) // any origin: the page is elsewhere
	if err == nil {
		c.SetReadLimit(r.cfg.readLimit)
	}
	return c, err
}

// keepalive pings c until ctx ends, and closes c when a ping is not answered. A ping is answered only
// while something reads c, which every connection here has.
func (r *relay) keepalive(ctx context.Context, c *websocket.Conn) {
	t := time.NewTicker(r.cfg.pingEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			pctx, cancel := context.WithTimeout(ctx, r.cfg.pingWait)
			err := c.Ping(pctx)
			cancel()
			if err != nil {
				c.CloseNow() // a side that answers no ping would not answer a close either
				return
			}
		}
	}
}

func (r *relay) serve(w http.ResponseWriter, req *http.Request) {
	keyText := req.URL.Query().Get("key")
	pub, err := base64.RawURLEncoding.DecodeString(keyText)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		http.Error(w, "the key is not an Ed25519 public key in base64url", http.StatusBadRequest)
		return
	}
	release, ok := r.admit(w, req)
	if !ok {
		return
	}
	defer release()
	c, err := r.upgrade(w, req)
	if err != nil {
		return
	}
	defer c.CloseNow()
	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()

	// The machine proves it holds the key before anything is sent to it for that key.
	var nonce [32]byte
	rand.Read(nonce[:])
	hctx, hcancel := context.WithTimeout(ctx, 10*time.Second)
	defer hcancel()
	if err := c.Write(hctx, websocket.MessageText, []byte("challenge "+base64.RawURLEncoding.EncodeToString(nonce[:]))); err != nil {
		return
	}
	_, sig, err := c.Read(hctx)
	if err != nil {
		return
	}
	if !ed25519.Verify(pub, RegisterMessage(req.Host, nonce[:]), sig) {
		c.Close(websocket.StatusPolicyViolation, "the signature does not prove the key")
		return
	}
	if err := c.Write(hctx, websocket.MessageText, []byte("ok")); err != nil {
		return
	}

	m := &machine{c: c}
	r.mu.Lock()
	if old := r.machines[keyText]; old != nil {
		old.c.Close(websocket.StatusGoingAway, "replaced by a newer registration of the key")
	}
	r.machines[keyText] = m
	if ch := r.arrived[keyText]; ch != nil {
		close(ch)
		delete(r.arrived, keyText)
	}
	r.mu.Unlock()
	go r.keepalive(ctx, c)
	for { // the machine sends nothing here; reading answers pings and notices when it goes
		if _, _, err := c.Read(ctx); err != nil {
			break
		}
	}
	r.mu.Lock()
	if r.machines[keyText] == m {
		delete(r.machines, keyText)
	}
	r.mu.Unlock()
}

// RegisterMessage is what a machine signs to register with the relay at host, for the challenge nonce.
func RegisterMessage(host string, nonce []byte) []byte {
	return []byte(RegisterLabel + "\n" + host + "\n" + base64.RawURLEncoding.EncodeToString(nonce))
}

// pending is a dial waiting for the machine's side: the connection goes to conn, and done ends when the
// dial does, which is when the machine's side has to close.
type pending struct {
	conn chan *websocket.Conn
	done <-chan struct{}
}

func (r *relay) accept(w http.ResponseWriter, req *http.Request) {
	id := req.URL.Query().Get("id")
	r.mu.Lock()
	p, found := r.waiting[id]
	delete(r.waiting, id)
	r.mu.Unlock()
	if !found {
		http.Error(w, "no such dial", http.StatusNotFound)
		return
	}
	release, ok := r.admit(w, req)
	if !ok {
		close(p.conn)
		return
	}
	defer release()
	c, err := r.upgrade(w, req)
	if err != nil {
		close(p.conn)
		return
	}
	defer c.CloseNow()
	select {
	case p.conn <- c:
	case <-p.done:
		return
	}
	// The dial's handler reads and writes the connection from here. This request stays open until the
	// dial ends, because returning would close the connection under it.
	select {
	case <-p.done:
	case <-req.Context().Done():
	}
}

type message struct {
	typ  websocket.MessageType
	data []byte
}

func (r *relay) dial(w http.ResponseWriter, req *http.Request) {
	key := req.URL.Query().Get("key")
	r.mu.Lock()
	m := r.machines[key]
	if r.perKey[key] >= r.cfg.maxPerKey {
		r.mu.Unlock()
		http.Error(w, "too many dials to that key", http.StatusTooManyRequests)
		return
	}
	r.mu.Unlock()
	if m == nil && (r.cfg.hold == 0 || req.URL.Query().Get("hold") != "1") {
		http.Error(w, "that machine is not connected", http.StatusNotFound)
		return
	}
	release, ok := r.admit(w, req)
	if !ok {
		return
	}
	defer release()
	r.mu.Lock()
	r.perKey[key]++
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		if r.perKey[key]--; r.perKey[key] == 0 {
			delete(r.perKey, key)
		}
		r.mu.Unlock()
	}()
	b, err := r.upgrade(w, req)
	if err != nil {
		return
	}
	defer b.CloseNow()
	ctx, stop := context.WithCancel(req.Context())
	defer stop()
	go r.keepalive(ctx, b)

	// The dialer's messages are read from the start, so that its pings are answered while it is held, and
	// kept until the machine's side exists. A dialer that sends more than a handshake's worth before then
	// waits, and stops answering pings, which ends it.
	fromB := make(chan message, 8)
	go func() {
		defer stop()
		defer close(fromB)
		for {
			typ, data, err := b.Read(ctx)
			if err != nil {
				return
			}
			select {
			case fromB <- message{typ, data}:
			case <-ctx.Done():
				return
			}
		}
	}()

	if m == nil {
		m = r.waitFor(ctx, b, key)
		if m == nil {
			return
		}
	}
	var raw [16]byte
	rand.Read(raw[:])
	id := hex.EncodeToString(raw[:])
	ch := make(chan *websocket.Conn, 1)
	r.mu.Lock()
	r.waiting[id] = pending{conn: ch, done: ctx.Done()}
	r.mu.Unlock()
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	err = m.c.Write(wctx, websocket.MessageText, []byte("dial "+id))
	cancel()
	var dc *websocket.Conn
	if err == nil {
		select {
		case dc = <-ch:
		case <-time.After(10 * time.Second):
		case <-ctx.Done():
		}
	}
	if dc == nil {
		r.mu.Lock()
		delete(r.waiting, id)
		r.mu.Unlock()
		b.Close(websocket.StatusTryAgainLater, "the machine did not answer")
		return
	}
	defer dc.CloseNow()
	go r.keepalive(ctx, dc)
	r.mu.Lock()
	r.relayed++
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.relayed--
		r.mu.Unlock()
	}()
	go func() {
		defer stop()
		for msg := range fromB {
			if err := dc.Write(ctx, msg.typ, msg.data); err != nil {
				return
			}
		}
	}()
	for {
		typ, data, err := dc.Read(ctx)
		if err != nil {
			b.Close(websocket.StatusGoingAway, "the machine's side closed")
			return
		}
		if err := b.Write(ctx, typ, data); err != nil {
			return
		}
	}
}

// waitFor holds a dial to a key no machine has registered, telling the dialer once, until the machine
// registers, the hold ends or the dialer goes.
func (r *relay) waitFor(ctx context.Context, b *websocket.Conn, key string) *machine {
	r.mu.Lock()
	ch := r.arrived[key]
	if ch == nil {
		ch = make(chan struct{})
		r.arrived[key] = ch
	}
	r.held++
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.held--
		r.mu.Unlock()
	}()
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	err := b.Write(wctx, websocket.MessageText, []byte("waiting"))
	cancel()
	if err != nil {
		return nil
	}
	select {
	case <-ch:
	case <-time.After(r.cfg.hold):
		b.Close(websocket.StatusTryAgainLater, "the machine did not connect")
		return nil
	case <-ctx.Done():
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.machines[key]
}

func (r *relay) stats(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	s := map[string]int{"conns": r.conns, "machines": len(r.machines), "held": r.held, "relayed": r.relayed}
	r.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s)
}
