package main

// cogmer's relay, which `cogmer relay` runs on a server: it joins a dialer's WebSocket to one a
// machine opens for it, and reads nothing it carries (§4, networking).
//
// A machine keeps a control connection at /serve?key=K, where K is its Ed25519 machine key in
// base64url, and proves it holds K by signing the relay's challenge: relayRegisterLabel, the relay's
// host and the challenge, each on a line. A dialer, a page or another machine, opens
// /dial?key=K&proto=P; the relay tells the machine "dial <id> <P>", the machine opens
// /accept?id=<id>, and the relay copies binary messages both ways. A dial to a key no machine has
// registered is refused at once with 404 (D-337, the relay refuses a dial to a key no machine has
// registered at once, and holds no dial). The two ends encrypt what passes: a machine with TLS
// pinned to the other machine's key (D-101), a page with Noise to the machine key's X25519 form.
//
// The relay pings every connection it holds, closes one that does not answer, and limits
// connections, new connections, dials to one key, message size and bytes (D-339, the relay limits
// connections, new connections, dials to one key, message size and bytes). It keeps no log of
// connections, except with -verbose on a staging domain (D-407, the relay and the daemon log verbosely
// only when told to, and never for cogmer.ai).

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// relayRegisterLabel begins what a machine signs to register. The relay's host and the challenge
// follow it, each on a line, so a signature made for one relay or one connection is good for no
// other.
const relayRegisterLabel = "cogmer-relay-register-v1"

// The protocols a dial names. A machine answers a dial for a protocol it does not speak by closing
// it, so a later protocol is added beside these.
const (
	relayProtoTLS   = "tls1"   // peer TLS pinned to the machine's key (D-101)
	relayProtoNoise = "noise1" // a page's Noise_NK handshake to the key's X25519 form
)

// relayMessage is what a machine signs to register with the relay at host, for the challenge text
// the relay sent.
func relayMessage(host, challenge string) []byte {
	return []byte(relayRegisterLabel + "\n" + host + "\n" + challenge)
}

type relayConfig struct {
	pingEvery, pingWait time.Duration
	maxConns, maxPerIP  int
	maxPerKey           int
	newPerSecond        float64
	newBurst            float64
	readLimit           int64
	// bytesPerSecond and bytesBurst bound what one relayed connection carries, both ways together,
	// and keyBytesPerDay what all the relayed connections of one key carry in a UTC day.
	bytesPerSecond, bytesBurst float64
	keyBytesPerDay             int64
	// forwardedFor reads a dialer's address from the last X-Forwarded-For entry, which the proxy that
	// ends TLS in front of the relay sets. Without it, the address is the connection's.
	forwardedFor bool
	// answerWait is how long a dial waits for the machine to open its side.
	answerWait time.Duration
	// domain is the domain whose relay this is, and wakeBase its wake host. A dial or a wake
	// request that names another domain is forwarded to that domain's relay (D-408, a daemon
	// reaches a machine on another domain through its own domain's relay, which forwards to that
	// domain's relay).
	domain, wakeBase string
	// peerMaxConns, peerNewPerSecond and peerNewBurst limit the relay of another domain, which
	// proves its operator, in place of the limits of one address.
	peerMaxConns                   int
	peerNewPerSecond, peerNewBurst float64
	// wakePerSecond and wakeBurst limit the wake requests from one address. The relay of another
	// domain that proves its operator is limited only as a peer.
	wakePerSecond, wakeBurst float64
	// credsEvery is how often the relay reads its key and credentials again.
	credsEvery time.Duration
	// peerRelay is the https:// base of a domain's relay, certURL where the root's certificate of
	// a domain is fetched, certClient what fetches it, and client what forwarding and waking send
	// with; a test replaces them.
	peerRelay  func(domain string) string
	certURL    func(domain string) string
	certClient *http.Client
	client     *http.Client
}

func defaultRelayConfig() relayConfig {
	return relayConfig{
		pingEvery: 30 * time.Second, pingWait: 15 * time.Second,
		maxConns: 20000, maxPerIP: 1024, maxPerKey: 256,
		newPerSecond: 5, newBurst: 40,
		readLimit:      1 << 20,
		bytesPerSecond: 256 << 10, bytesBurst: 8 << 20,
		keyBytesPerDay: 2 << 30,
		answerWait:     10 * time.Second,
		peerMaxConns:   4096, peerNewPerSecond: 100, peerNewBurst: 400,
		wakePerSecond: 1, wakeBurst: 20,
		credsEvery: time.Minute,
		peerRelay:  func(domain string) string { return "https://relay." + domain },
		certURL:    func(domain string) string { return idBase(domain) + "/operator.json" },
		certClient: relayCertClient(),
		client:     &http.Client{Timeout: 30 * time.Second},
	}
}

// relayMachine is a registered machine's control connection. ready is closed once the machine has
// been sent "ok", or the attempt to send it has failed, and a dial writes to c only after it.
type relayMachine struct {
	c     *websocket.Conn
	ready chan struct{}
}

type relayBucket struct {
	tokens float64
	at     time.Time
}

// take removes n tokens and says how long to wait before they are there, refilling at rate up to
// burst.
func (b *relayBucket) take(now time.Time, n, rate, burst float64) time.Duration {
	b.tokens = min(burst, b.tokens+now.Sub(b.at).Seconds()*rate)
	b.at = now
	b.tokens -= n
	if b.tokens >= 0 {
		return 0
	}
	return time.Duration(-b.tokens / rate * float64(time.Second))
}

type relayDay struct {
	day   int64
	bytes int64
}

type relayServer struct {
	cfg      relayConfig
	mu       sync.Mutex
	conns    int
	perIP    map[string]int
	buckets  map[string]*relayBucket
	perKey   map[string]int
	keyDays  map[string]*relayDay
	machines map[string]*relayMachine
	waiting  map[string]relayPending
	relayed  int
	// v is the verbose log, nil unless -verbose turned it on for a staging domain.
	v *verboseLog
	// revoked is the newest revocation list the relay holds, ident the key and credentials it
	// presents to the relays it forwards to, and certs the certificates of the domains it forwards
	// to.
	revoked atomic.Pointer[RevocationList]
	ident   atomic.Pointer[relayIdentity]
	certMu  sync.Mutex
	certs   map[string]relayCertEntry
	// certFetching holds a channel for each domain whose certificate is being fetched, closed when
	// the fetch ends.
	certFetching map[string]chan struct{}
	// proofs are the signatures of the peer proofs the relay took, each with when, and proofsSwept
	// when the old ones were last dropped.
	proofMu     sync.Mutex
	proofs      map[string]time.Time
	proofsSwept time.Time
	// keyPath and certPath are the files of -key and -cert, which the relay reads again every
	// credsEvery, and credsLogged is when it last logged each kind of line about them.
	keyPath, certPath string
	credsMu           sync.Mutex
	credsLogged       map[string]time.Time
	// wakeBuckets hold each address's allowance of wake requests, and wakeSwept is when the full
	// ones were last dropped.
	wakeBuckets map[string]*relayBucket
	wakeSwept   time.Time
	// beforeRegister, when a test sets it, runs after a machine has proved its key and before the
	// key is entered in machines.
	beforeRegister func()
}

func newRelayServer(cfg relayConfig) *relayServer {
	return &relayServer{cfg: cfg, perIP: map[string]int{}, buckets: map[string]*relayBucket{},
		perKey: map[string]int{}, keyDays: map[string]*relayDay{}, machines: map[string]*relayMachine{},
		waiting: map[string]relayPending{}, certs: map[string]relayCertEntry{}, certFetching: map[string]chan struct{}{},
		credsLogged: map[string]time.Time{}, wakeBuckets: map[string]*relayBucket{}}
}

func (r *relayServer) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/serve", r.serve)
	mux.HandleFunc("/accept", r.accept)
	mux.HandleFunc("/dial", r.dial)
	mux.HandleFunc("/wake", r.wake)
	mux.HandleFunc("/healthz", r.health)
	return r.v.requests("relay", mux, r.verboseNames)
}

// verboseNames is what a relay request's line adds: the machine key and the protocol it names,
// which are all of its query a line may hold, since an accept's dial identifier lets whoever holds
// it take the machine's side of a dial.
func (r *relayServer) verboseNames(req *http.Request) string {
	out := "from-address=" + r.clientIP(req)
	if key, _, ok := relayKeyFrom(req); ok {
		out += " key=" + key
	}
	if p := req.URL.Query().Get("proto"); p != "" && len(p) <= 32 && !strings.ContainsAny(p, " \n") {
		out += " proto=" + p
	}
	return out
}

// runRelay is `cogmer relay`: it serves the relay on the address -listen names until it is stopped.
func runRelay(args []string) {
	fs := flag.NewFlagSet("relay", flag.ExitOnError)
	addr := fs.String("listen", "127.0.0.1:8091", "address to listen on; a proxy in front ends TLS")
	cfg := defaultRelayConfig()
	fs.DurationVar(&cfg.pingEvery, "ping", cfg.pingEvery, "how often each connection is pinged")
	fs.DurationVar(&cfg.pingWait, "ping-wait", cfg.pingWait, "how long a ping may wait for its answer")
	fs.IntVar(&cfg.maxConns, "max-conns", cfg.maxConns, "connections in all")
	fs.IntVar(&cfg.maxPerIP, "max-per-ip", cfg.maxPerIP, "connections from one address")
	fs.IntVar(&cfg.maxPerKey, "max-per-key", cfg.maxPerKey, "dials relayed for one key at once")
	fs.Float64Var(&cfg.newPerSecond, "new-per-second", cfg.newPerSecond, "new connections from one address each second, on average")
	fs.Float64Var(&cfg.newBurst, "new-burst", cfg.newBurst, "new connections from one address at once")
	fs.Int64Var(&cfg.readLimit, "read-limit", cfg.readLimit, "largest message, in bytes")
	fs.Float64Var(&cfg.bytesPerSecond, "bytes-per-second", cfg.bytesPerSecond, "bytes one relayed connection carries each second, on average")
	fs.Float64Var(&cfg.bytesBurst, "bytes-burst", cfg.bytesBurst, "bytes one relayed connection carries at once")
	fs.Int64Var(&cfg.keyBytesPerDay, "key-bytes-per-day", cfg.keyBytesPerDay, "bytes the relayed connections of one key carry in a UTC day")
	fs.Float64Var(&cfg.wakePerSecond, "wake-per-second", cfg.wakePerSecond, "wake requests from one address each second, on average")
	fs.Float64Var(&cfg.wakeBurst, "wake-burst", cfg.wakeBurst, "wake requests from one address at once")
	fs.BoolVar(&cfg.forwardedFor, "forwarded-for", false, "read a dialer's address from the last X-Forwarded-For entry, which the proxy in front sets")
	verbose := fs.Bool("verbose", false, "log each request, connection, registration and dial, for a staging domain; refused for "+verboseRefused)
	fs.StringVar(&cfg.domain, "domain", "", "the domain whose relay this is, which -verbose and waking need, and to which a dial is not forwarded")
	keyPath, certPath, revocationsURL := relayForwardFlags(fs, &cfg)
	_ = fs.Parse(args)
	domain := &cfg.domain
	r := newRelayServer(cfg)
	if err := r.startForwarding(*keyPath, *certPath, *revocationsURL); err != nil {
		fmt.Fprintf(os.Stderr, "cogmer relay: %v\n", err)
		os.Exit(2)
	}
	v, err := openVerbose(*verbose, "relay", *domain)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cogmer relay: %v\n", err)
		os.Exit(2)
	}
	r.v = v
	l, err := net.Listen("tcp", *addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cogmer relay: %v\n", err)
		os.Exit(1)
	}
	// The relay logs its start and its failures, and nothing about any connection unless -verbose
	// is on (D-407).
	log.Printf("relay listening on %s", l.Addr())
	if v != nil {
		log.Printf("relay logging verbosely for %s", *domain)
	}
	srv := &http.Server{Handler: r.handler(), ReadHeaderTimeout: 10 * time.Second, ConnState: v.connState("relay")}
	log.Fatal(srv.Serve(l))
}

// clientIP is the address the limits count a request against.
func (r *relayServer) clientIP(req *http.Request) string {
	if r.cfg.forwardedFor {
		if v := req.Header.Values("X-Forwarded-For"); len(v) > 0 {
			parts := strings.Split(v[len(v)-1], ",")
			if ip := strings.TrimSpace(parts[len(parts)-1]); ip != "" {
				return ip
			}
		}
	}
	ip, _, err := net.SplitHostPort(req.RemoteAddr)
	if err != nil {
		return req.RemoteAddr
	}
	return ip
}

// admit counts a new connection from the request's address against the limits, and returns the
// function that releases it, or false with the response already written.
func (r *relayServer) admit(w http.ResponseWriter, req *http.Request) (func(), bool) {
	return r.admitAs(w, req, r.peerDomain(req))
}

// admitAs is admit for a request whose proof of another domain's relay was already checked, and
// names that domain as peer, or "" for none.
func (r *relayServer) admitAs(w http.ResponseWriter, req *http.Request, peer string) (func(), bool) {
	// The relay of another domain that proves its operator is counted as that relay, under limits
	// of its own, so that every user of its domain is not counted as one address (D-408).
	ip, maxConns, rate, burst := r.clientIP(req), r.cfg.maxPerIP, r.cfg.newPerSecond, r.cfg.newBurst
	if peer != "" {
		ip, maxConns, rate, burst = "relay of "+peer, r.cfg.peerMaxConns, r.cfg.peerNewPerSecond, r.cfg.peerNewBurst
	}
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	b := r.buckets[ip]
	if b == nil {
		b = &relayBucket{tokens: burst, at: now}
		r.buckets[ip] = b
	}
	b.tokens = min(burst, b.tokens+now.Sub(b.at).Seconds()*rate)
	b.at = now
	switch {
	case b.tokens < 1:
		http.Error(w, "too many new connections from this address", http.StatusTooManyRequests)
		return nil, false
	case r.conns >= r.cfg.maxConns:
		http.Error(w, "the relay is full", http.StatusServiceUnavailable)
		return nil, false
	case r.perIP[ip] >= maxConns:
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
			// A full bucket holds nothing the next connection from the address needs.
			if bk := r.buckets[ip]; bk != nil && bk.tokens+time.Since(bk.at).Seconds()*rate >= burst {
				delete(r.buckets, ip)
			}
		}
		r.mu.Unlock()
	}, true
}

func (r *relayServer) upgrade(w http.ResponseWriter, req *http.Request) (*websocket.Conn, error) {
	// Any origin: the page that dials is served from elsewhere, and what it carries is encrypted end
	// to end, so the relay has nothing an origin check would protect.
	c, err := websocket.Accept(w, req, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err == nil {
		c.SetReadLimit(r.cfg.readLimit)
	}
	return c, err
}

// keepalive pings c until ctx ends, and closes c when a ping is not answered. A ping is answered
// only while something reads c, which every connection here has.
func (r *relayServer) keepalive(ctx context.Context, c *websocket.Conn) {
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

// relayKeyFrom reads the key a request names: an Ed25519 public key in base64url.
func relayKeyFrom(req *http.Request) (string, ed25519.PublicKey, bool) {
	text := req.URL.Query().Get("key")
	pub, err := base64.RawURLEncoding.DecodeString(text)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return "", nil, false
	}
	return text, ed25519.PublicKey(pub), true
}

func (r *relayServer) serve(w http.ResponseWriter, req *http.Request) {
	keyText, pub, ok := relayKeyFrom(req)
	if !ok {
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
	_, _ = rand.Read(nonce[:])
	challenge := base64.RawURLEncoding.EncodeToString(nonce[:])
	hctx, hcancel := context.WithTimeout(ctx, 10*time.Second)
	defer hcancel()
	if err := c.Write(hctx, websocket.MessageText, []byte("challenge "+challenge)); err != nil {
		return
	}
	_, sig, err := c.Read(hctx)
	if err != nil {
		r.v.printf("registration failed key=%s from-address=%s: %s", keyText, r.clientIP(req), verboseErr(err))
		return
	}
	if !ed25519.Verify(pub, relayMessage(req.Host, challenge), sig) {
		r.v.printf("registration refused key=%s from-address=%s: the signature does not prove the key", keyText, r.clientIP(req))
		c.Close(websocket.StatusPolicyViolation, "the signature does not prove the key")
		return
	}

	// The key is in the table before the machine is told "ok", since a machine that has its "ok"
	// is reached at once by whoever it tells, and a dial that found no key would be refused with
	// 404 (D-337). A dial that finds the key first waits for ready, so that the machine reads "ok"
	// before any "dial".
	if r.beforeRegister != nil {
		r.beforeRegister()
	}
	m := &relayMachine{c: c, ready: make(chan struct{})}
	r.mu.Lock()
	if old := r.machines[keyText]; old != nil {
		go old.c.Close(websocket.StatusGoingAway, "replaced by a newer registration of the key")
	}
	replaced := r.machines[keyText] != nil
	r.machines[keyText] = m
	r.mu.Unlock()
	r.v.printf("registered key=%s from-address=%s replaced-earlier=%t", keyText, r.clientIP(req), replaced)
	began := time.Now()
	defer func() {
		r.mu.Lock()
		if r.machines[keyText] == m {
			delete(r.machines, keyText)
		}
		r.mu.Unlock()
		r.v.printf("registration ended key=%s after=%s", keyText, time.Since(began).Round(time.Second))
	}()
	err = c.Write(hctx, websocket.MessageText, []byte("ok"))
	close(m.ready)
	if err != nil {
		return
	}
	go r.keepalive(ctx, c)
	for { // the machine sends nothing here; reading answers pings and notices when it goes
		if _, _, err := c.Read(ctx); err != nil {
			return
		}
	}
}

// relayPending is a dial waiting for the machine's side: the connection goes to conn, and done ends
// when the dial does, which is when the machine's side has to close.
type relayPending struct {
	conn chan *websocket.Conn
	done <-chan struct{}
}

func (r *relayServer) accept(w http.ResponseWriter, req *http.Request) {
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
		return
	}
	defer release()
	c, err := r.upgrade(w, req)
	if err != nil {
		return
	}
	defer c.CloseNow()
	select {
	case p.conn <- c:
	case <-p.done:
		return
	}
	// The dial's handler reads and writes the connection from here. This request stays open until
	// the dial ends, because returning would close the connection under it.
	select {
	case <-p.done:
	case <-req.Context().Done():
	}
}

// keyOverToday says whether key has carried its bytes for the day.
func (r *relayServer) keyOverToday(key string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.keyDays[key]
	return d != nil && d.day == relayToday() && d.bytes >= r.cfg.keyBytesPerDay
}

func relayToday() int64 { return time.Now().UTC().Unix() / 86400 }

// countKeyBytes adds n to what key has carried today, and says whether it is still under the limit.
// Each new day starts from nothing, and the days of other keys that ended are dropped as it starts.
func (r *relayServer) countKeyBytes(key string, n int) bool {
	today := relayToday()
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.keyDays[key]
	if d == nil || d.day != today {
		for k, o := range r.keyDays {
			if o.day != today {
				delete(r.keyDays, k)
			}
		}
		d = &relayDay{day: today}
		r.keyDays[key] = d
	}
	d.bytes += int64(n)
	return d.bytes <= r.cfg.keyBytesPerDay
}

func (r *relayServer) dial(w http.ResponseWriter, req *http.Request) {
	key, _, ok := relayKeyFrom(req)
	if !ok {
		http.Error(w, "the key is not an Ed25519 public key in base64url", http.StatusBadRequest)
		return
	}
	proto := req.URL.Query().Get("proto")
	if proto == "" || len(proto) > 32 || strings.ContainsAny(proto, " \n") {
		http.Error(w, "the dial names no protocol", http.StatusBadRequest)
		return
	}
	if via := r.viaOf(req); via != "" {
		r.forwardDial(w, req, key, proto, via)
		return
	}
	r.mu.Lock()
	m := r.machines[key]
	busy := r.perKey[key] >= r.cfg.maxPerKey
	r.mu.Unlock()
	from := r.clientIP(req)
	switch {
	case m == nil:
		// Refused at once and never held: a dialer whose machine is stopped dials again later.
		r.v.printf("dial refused key=%s proto=%s from-address=%s: no machine is registered at the key", key, proto, from)
		http.Error(w, "that machine is not connected", http.StatusNotFound)
		return
	case busy:
		r.v.printf("dial refused key=%s proto=%s from-address=%s: too many dials to the key", key, proto, from)
		http.Error(w, "too many dials to that key", http.StatusTooManyRequests)
		return
	case r.keyOverToday(key):
		r.v.printf("dial refused key=%s proto=%s from-address=%s: the key has carried its bytes for the day", key, proto, from)
		http.Error(w, "that key has carried what the relay allows it today", http.StatusTooManyRequests)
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

	// The dialer's messages are read from the start, so that its pings are answered while the
	// machine opens its side, and kept until that side exists. A dialer that sends more than a
	// handshake's worth before then waits, and stops answering pings, which ends it.
	type message struct {
		typ  websocket.MessageType
		data []byte
	}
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

	var raw [16]byte
	_, _ = rand.Read(raw[:])
	id := hex.EncodeToString(raw[:])
	ch := make(chan *websocket.Conn, 1)
	r.mu.Lock()
	r.waiting[id] = relayPending{conn: ch, done: ctx.Done()}
	r.mu.Unlock()
	wctx, cancel := context.WithTimeout(ctx, r.cfg.answerWait)
	select {
	case <-m.ready:
		err = m.c.Write(wctx, websocket.MessageText, []byte("dial "+id+" "+proto))
	case <-wctx.Done():
		err = wctx.Err()
	}
	cancel()
	var dc *websocket.Conn
	if err == nil {
		select {
		case dc = <-ch:
		case <-time.After(r.cfg.answerWait):
		case <-ctx.Done():
		}
	}
	if dc == nil {
		r.mu.Lock()
		delete(r.waiting, id)
		r.mu.Unlock()
		r.v.printf("dial unanswered key=%s proto=%s from-address=%s: %s", key, proto, from, verboseErr(err))
		b.Close(websocket.StatusTryAgainLater, "the machine did not answer")
		return
	}
	r.v.printf("dial joined key=%s proto=%s from-address=%s", key, proto, from)
	joined := time.Now()
	var carried atomic.Int64
	defer func() {
		r.v.printf("dial ended key=%s proto=%s after=%s bytes=%d", key, proto, time.Since(joined).Round(time.Millisecond), carried.Load())
	}()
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

	// One bucket for both directions of this connection, and the key's count for the day.
	var bucketMu sync.Mutex
	bucket := &relayBucket{tokens: r.cfg.bytesBurst, at: time.Now()}
	carry := func(n int) error {
		carried.Add(int64(n))
		if !r.countKeyBytes(key, n) {
			return errRelayKeyDay
		}
		bucketMu.Lock()
		wait := bucket.take(time.Now(), float64(n), r.cfg.bytesPerSecond, r.cfg.bytesBurst)
		bucketMu.Unlock()
		if wait > 0 {
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	}
	closeBoth := func(err error) {
		if errors.Is(err, errRelayKeyDay) {
			b.Close(websocket.StatusPolicyViolation, err.Error())
			dc.Close(websocket.StatusPolicyViolation, err.Error())
		}
		stop()
	}
	go func() {
		for msg := range fromB {
			if err := carry(len(msg.data)); err != nil {
				closeBoth(err)
				return
			}
			if err := dc.Write(ctx, msg.typ, msg.data); err != nil {
				stop()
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
		if err := carry(len(data)); err != nil {
			closeBoth(err)
			return
		}
		if err := b.Write(ctx, typ, data); err != nil {
			return
		}
	}
}

var errRelayKeyDay = errors.New("the key has carried what the relay allows it today")

// health answers that the relay is serving, with its counts, for whoever runs it.
func (r *relayServer) health(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	s := map[string]int{"conns": r.conns, "machines": len(r.machines), "relayed": r.relayed}
	r.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(s)
}
