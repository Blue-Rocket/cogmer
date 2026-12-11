package main

// A relay forwards a dial, and a wake request, to the relay of another domain the root certifies,
// so that a daemon reaches a colleague on another domain while contacting only its own (D-408, a
// daemon reaches a machine on another domain through its own domain's relay, which forwards to
// that domain's relay).
//
// A daemon whose colleague's relay is relay.<d> dials its own relay's /dial with via=<d>. Its relay
// checks that the root certified <d> for an operator whose certificate counts now and whose key the
// revocation list the relay holds does not name (D-356, the root certifies an operator's domain
// and key for a period; D-358, the root signs a numbered list of revoked operator keys), opens
// the same dial at relay.<d>, and copies binary messages both ways without reading them. Peer TLS
// pinned to the machine key (D-101) runs end to end inside. A wake request goes the same way:
// /wake?via=<d>&name=<public name> at the daemon's relay, then /wake?name=<public name> at
// relay.<d>, which posts to its own domain's wake host (D-350, a sender wakes a hosted machine before
// a request that must reach it).
//
// A relay that holds a key its operator's key certifies says so on each request it forwards, in
// the Cogmer-Relay-Peer header, and the receiving relay counts it as that operator's relay, with
// limits of its own, rather than as one more network address (D-339, the relay limits
// connections, new connections, dials to one key, message size and bytes).

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/coder/websocket"
)

// relayCertScheme is the scheme of a relay certificate (D-058, signature schemes are kept, never
// replaced).
const relayCertScheme = 1

// RelayCert is an operator key's certificate that a relay key is the relay of its domain, for a
// period.
type RelayCert struct {
	Scheme    int    `json:"scheme"`
	Operator  string `json:"operator"` // the operator's domain
	Relay     string `json:"relay"`    // the relay's Ed25519 key, as a peer identifier writes one
	NotBefore string `json:"notBefore"`
	NotAfter  string `json:"notAfter"`
	Signature string `json:"signature"`
}

func (c RelayCert) signingBytes() ([]byte, error) {
	switch c.Scheme {
	case relayCertScheme:
		var b idBytes
		b.str(protocolNamespace + "/relay-cert/v1")
		b.num(uint64(c.Scheme))
		b.str(c.Operator)
		b.str(c.Relay)
		b.str(c.NotBefore)
		b.str(c.NotAfter)
		return b, nil
	default:
		return nil, unknownScheme(fmt.Sprintf("relay certificate of %.64q", c.Operator), c.Scheme)
	}
}

// CertifyRelay has an operator's key certify relay as the relay of its domain from from until
// until.
func CertifyRelay(operatorKey ed25519.PrivateKey, domain string, relay ed25519.PublicKey, from, until time.Time) RelayCert {
	c := RelayCert{Scheme: relayCertScheme, Operator: domain, Relay: PeerIDFromPublic(relay),
		NotBefore: from.UTC().Truncate(time.Second).Format(time.RFC3339),
		NotAfter:  until.UTC().Truncate(time.Second).Format(time.RFC3339)}
	msg, _ := c.signingBytes()
	c.Signature = signID(operatorKey, msg)
	return c
}

// relayCredentials is what a relay presents to another: the root's certificate of its operator,
// and its operator key's certificate of the relay's key.
type relayCredentials struct {
	Operator OperatorCert `json:"operator"`
	Relay    RelayCert    `json:"relay"`
}

// verifyAt checks that the root certified the operator for a period that holds at now, that
// revoked does not name the operator's key, and that the operator's key certified the relay's key
// for its domain for a period that holds at now. It returns the relay's key.
func (rc relayCredentials) verifyAt(now time.Time, revoked *RevocationList) (ed25519.PublicKey, error) {
	op, c := rc.Operator, rc.Relay
	if err := op.certifiesDomainAt(op.Domain, now, revoked); err != nil {
		return nil, err
	}
	if c.Operator != op.Domain {
		return nil, fmt.Errorf("the relay certificate is for %.64q and the operator certificate for %.64q", c.Operator, op.Domain)
	}
	msg, err := c.signingBytes()
	if err != nil {
		return nil, err
	}
	opKey, _ := PublicFromPeerID(op.Key)
	if err := checkID(opKey, msg, c.Signature, fmt.Sprintf("the key of the operator of %.64q", op.Domain)); err != nil {
		return nil, fmt.Errorf("relay certificate: %w", err)
	}
	from, err := parseCertTime("start", c.NotBefore)
	if err != nil {
		return nil, err
	}
	until, err := parseCertTime("end", c.NotAfter)
	if err != nil {
		return nil, err
	}
	if now.Before(from) || !now.Before(until) {
		return nil, fmt.Errorf("the relay certificate counts from %s to %s", c.NotBefore, c.NotAfter)
	}
	return PublicFromPeerID(c.Relay)
}

// relayPeerHeader carries a forwarding relay's credentials and its signature over the request.
const relayPeerHeader = "Cogmer-Relay-Peer"

// relayPeerLabel begins what a forwarding relay signs: the label, the receiving relay's name,
// relay.<its domain>, the request's path and query, the time and a nonce, each on a line, so that a
// signature is good for one request to one relay, once, within relayPeerSkew of when it was made.
// The receiving relay checks the signature over its own name, whatever host the request names, and
// remembers each signature it took for twice relayPeerSkew, so that a relay that received a proof
// can use it at no other relay and no relay can use it twice.
const relayPeerLabel = "cogmer-relay-peer-v2"

const relayPeerSkew = 2 * time.Minute

// maxRelayProofsHeld bounds the signatures a relay remembers. A proof that would need one more is
// not taken, and its request is counted by its network address.
const maxRelayProofsHeld = 1 << 18

type relayPeerProof struct {
	relayCredentials
	At        string `json:"at"`
	Nonce     string `json:"nonce"`
	Signature string `json:"signature"`
}

func relayPeerMessage(relayName, requestURI, at, nonce string) []byte {
	return []byte(relayPeerLabel + "\n" + relayName + "\n" + requestURI + "\n" + at + "\n" + nonce)
}

// relayIdentity is a relay's key and the credentials that certify it.
type relayIdentity struct {
	priv  ed25519.PrivateKey
	creds relayCredentials
}

// countsAt says whether the relay certificate's period holds at now.
func (id *relayIdentity) countsAt(now time.Time) bool {
	from, err1 := parseCertTime("start", id.creds.Relay.NotBefore)
	until, err2 := parseCertTime("end", id.creds.Relay.NotAfter)
	return err1 == nil && err2 == nil && !now.Before(from) && now.Before(until)
}

// header is the value of relayPeerHeader for a request to u at the relay of domain.
func (id *relayIdentity) header(domain string, u *url.URL, now time.Time) string {
	at := now.UTC().Format(time.RFC3339)
	n := make([]byte, 16)
	_, _ = rand.Read(n)
	nonce := base64.RawURLEncoding.EncodeToString(n)
	p := relayPeerProof{relayCredentials: id.creds, At: at, Nonce: nonce,
		Signature: signID(id.priv, relayPeerMessage("relay."+domain, u.RequestURI(), at, nonce))}
	raw, _ := json.Marshal(p)
	return base64.RawURLEncoding.EncodeToString(raw)
}

// peerDomain is the domain of the relay that signed req's relayPeerHeader for this relay, or ""
// when req carries none, one that does not verify, or one already taken, which leaves req counted
// by its network address.
func (r *relayServer) peerDomain(req *http.Request) string {
	v := req.Header.Get(relayPeerHeader)
	if v == "" || len(v) > 32<<10 || r.cfg.domain == "" {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(v)
	if err != nil {
		return ""
	}
	var p relayPeerProof
	if err := json.Unmarshal(raw, &p); err != nil || p.Nonce == "" || len(p.Nonce) > 64 {
		return ""
	}
	now := time.Now()
	at, err := parseCertTime("time", p.At)
	if err != nil || at.Sub(now).Abs() > relayPeerSkew {
		return ""
	}
	pub, err := p.verifyAt(now, r.revocations())
	if err != nil {
		r.v.printf("relay peer refused from-address=%s: %s", r.clientIP(req), verboseErr(err))
		return ""
	}
	if err := checkID(pub, relayPeerMessage("relay."+r.cfg.domain, req.URL.RequestURI(), p.At, p.Nonce), p.Signature, "the relay's key"); err != nil {
		return ""
	}
	if !r.takeProof(p.Signature, now) {
		r.v.printf("relay peer refused from-address=%s: a proof already taken", r.clientIP(req))
		return ""
	}
	return p.Operator.Domain
}

// takeProof records sig as taken at now and says whether it was not taken before. Signatures older
// than twice relayPeerSkew are dropped, since a proof that old is refused for its time.
func (r *relayServer) takeProof(sig string, now time.Time) bool {
	r.proofMu.Lock()
	defer r.proofMu.Unlock()
	if r.proofs == nil {
		r.proofs = map[string]time.Time{}
	}
	if now.Sub(r.proofsSwept) > relayPeerSkew {
		for k, at := range r.proofs {
			if now.Sub(at) > 2*relayPeerSkew {
				delete(r.proofs, k)
			}
		}
		r.proofsSwept = now
	}
	if _, seen := r.proofs[sig]; seen || len(r.proofs) >= maxRelayProofsHeld {
		return false
	}
	r.proofs[sig] = now
	return true
}

// --- the revocation list a relay holds ---

// holdRevocations keeps body as the relay's list when it verifies and its version is higher than
// the one held, as a daemon does (D-358).
func (r *relayServer) holdRevocations(body []byte) (bool, error) {
	l, err := listVerifies(body)
	if err != nil {
		return false, err
	}
	for {
		old := r.revoked.Load()
		if old != nil && old.Version >= l.Version {
			return false, nil
		}
		if err := checkRevocationsStep(l, revocationsBase(old)); err != nil {
			return false, err
		}
		if r.revoked.CompareAndSwap(old, &l) {
			return true, nil
		}
	}
}

func (r *relayServer) revocations() *RevocationList { return r.revoked.Load() }

// runRevocations fetches the list at url now and once a day after.
func (r *relayServer) runRevocations(url string) {
	client := &http.Client{Timeout: 30 * time.Second}
	for {
		func() {
			resp, err := client.Get(url)
			if err != nil {
				log.Printf("relay: the revocation list at %s: %v", url, err)
				return
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(io.LimitReader(resp.Body, maxRevocationsBody+1))
			if resp.StatusCode != http.StatusOK || len(body) > maxRevocationsBody {
				log.Printf("relay: the revocation list at %s answered %s", url, resp.Status)
				return
			}
			if took, err := r.holdRevocations(body); err != nil {
				log.Printf("relay: the revocation list at %s: %v", url, err)
			} else if took {
				log.Printf("relay: holding revocation list version %d", r.revocations().Version)
			}
		}()
		time.Sleep(revocationsEvery)
	}
}

// --- which domains a relay forwards to ---

const (
	// relayCertFresh is how long a relay keeps a domain's certificate before it fetches it again,
	// and relayRefusalFresh how long it keeps a failure to fetch or verify one.
	relayCertFresh    = time.Hour
	relayRefusalFresh = time.Minute
	// maxRelayCertFetches bounds the fetches of certificates a relay makes at once, and
	// maxRelayCertsHeld the domains whose certificate or failure it keeps.
	maxRelayCertFetches = 16
	maxRelayCertsHeld   = 10000
)

type relayCertEntry struct {
	cert OperatorCert
	err  error
	at   time.Time
}

// errRelayFetchesBusy is a certificate the relay did not fetch because maxRelayCertFetches were
// under way.
var errRelayFetchesBusy = errors.New("the relay is fetching as many certificates as it allows at once")

// certified checks that the root certified domain for an operator whose certificate counts now and
// is not revoked. It fetches the certificate from the domain's https://id.<domain>/operator.json
// (D-401, a daemon reaches its user's domain only at names under it), where every domain serves
// it, and keeps it for relayCertFresh, checking the period and the revocation list again at each
// use; a failure is kept for relayRefusalFresh. One fetch of a domain is made at a time, and at
// most maxRelayCertFetches at once, over a client that follows no redirect and reaches no private
// address (D-408, a daemon reaches a machine on another domain through its own domain's relay).
func (r *relayServer) certified(ctx context.Context, domain string) error {
	if err := checkPublicName(domain); err != nil {
		return err
	}
	now := time.Now()
	r.certMu.Lock()
	e, ok := r.certs[domain]
	fresh := ok && (e.err == nil && now.Sub(e.at) < relayCertFresh || e.err != nil && now.Sub(e.at) < relayRefusalFresh)
	if fresh {
		r.certMu.Unlock()
		if e.err != nil {
			return e.err
		}
		return e.cert.certifiesDomainAt(domain, now, r.revocations())
	}
	if wait, busy := r.certFetching[domain]; busy {
		r.certMu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return ctx.Err()
		}
		return r.certified(ctx, domain)
	}
	if len(r.certFetching) >= maxRelayCertFetches {
		r.certMu.Unlock()
		return errRelayFetchesBusy
	}
	done := make(chan struct{})
	r.certFetching[domain] = done
	r.certMu.Unlock()

	c, err := fetchDomainCertWith(ctx, r.cfg.certClient, r.cfg.certURL(domain))
	if err == nil {
		err = c.certifiesDomainAt(domain, now, r.revocations())
	}
	e = relayCertEntry{cert: c, err: err, at: now}
	r.certMu.Lock()
	delete(r.certFetching, domain)
	close(done)
	if len(r.certs) >= maxRelayCertsHeld {
		// Failures and stale entries go first, so that a flood of names that certify nothing does
		// not push out the certificates in use.
		for k, old := range r.certs {
			if old.err != nil || now.Sub(old.at) >= relayCertFresh {
				delete(r.certs, k)
			}
		}
	}
	if len(r.certs) < maxRelayCertsHeld {
		r.certs[domain] = e
	}
	r.certMu.Unlock()
	return err
}

// relayCertClient is the client a relay fetches another domain's certificate with: it follows no
// redirect and connects to no loopback, private, link-local or unspecified address, since the
// domain is whatever a client of the relay names.
func relayCertClient() *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second, Control: refusePrivateAddress}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	t.DialContext = dialer.DialContext
	return &http.Client{Timeout: 20 * time.Second, Transport: t,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// refusePrivateAddress refuses a connection to an address that is not a public one.
func refusePrivateAddress(network, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return err
	}
	ip = ip.Unmap()
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() || ip.IsMulticast() || ip.IsInterfaceLocalMulticast() || cgnat.Contains(ip) {
		return fmt.Errorf("%s is not a public address", ip)
	}
	return nil
}

// cgnat is the shared address space of RFC 6598, which a provider's network uses inside itself.
var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// notCertifiedText is the refusal a client is sent for a domain the relay does not forward to. It
// carries nothing the relay fetched, which the relay's own log holds.
func notCertifiedText(via string) string {
	return fmt.Sprintf("this relay forwards only to a domain cogmer's root certifies now, and %s is not one", via)
}

// viaOf is the other domain a request asks the relay to forward to, or "" when it names none or
// names this relay's own.
func (r *relayServer) viaOf(req *http.Request) string {
	via := req.URL.Query().Get("via")
	if via == "" || via == r.cfg.domain {
		return ""
	}
	return via
}

// forwardDial opens a dial at the relay of domain via for key and proto, and copies binary
// messages between it and the dialer without reading them.
func (r *relayServer) forwardDial(w http.ResponseWriter, req *http.Request, key, proto, via string) {
	from := r.clientIP(req)
	id, err := r.forwardingIdentity()
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	r.mu.Lock()
	busy := r.perKey[key] >= r.cfg.maxPerKey
	r.mu.Unlock()
	switch {
	case busy:
		http.Error(w, "too many dials to that key", http.StatusTooManyRequests)
		return
	case r.keyOverToday(key):
		http.Error(w, "that key has carried what the relay allows it today", http.StatusTooManyRequests)
		return
	}
	// A dial is admitted before the relay fetches anything for it, so that the limits of an address
	// bound the fetches it causes.
	release, ok := r.admit(w, req)
	if !ok {
		return
	}
	defer release()
	if err := r.certified(req.Context(), via); err != nil {
		r.v.printf("forward refused key=%s via=%s from-address=%s: %s", key, via, from, verboseErr(err))
		http.Error(w, notCertifiedText(via), http.StatusForbidden)
		return
	}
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

	// The far side is opened first, so that its refusal, such as 404 for a key no machine has
	// registered (D-337), reaches the dialer as the same status.
	target, _ := url.Parse(wsOf(r.cfg.peerRelay(via)) + "/dial?" + url.Values{"key": {key}, "proto": {proto}}.Encode())
	hdr := http.Header{}
	if id != nil {
		hdr.Set(relayPeerHeader, id.header(via, target, time.Now()))
	}
	dctx, cancel := context.WithTimeout(req.Context(), r.cfg.answerWait+5*time.Second)
	far, resp, err := websocket.Dial(dctx, target.String(), &websocket.DialOptions{HTTPClient: r.cfg.client, HTTPHeader: hdr})
	cancel()
	if err != nil {
		status := http.StatusBadGateway
		if resp != nil && resp.StatusCode >= 400 && resp.StatusCode < 500 {
			status = resp.StatusCode
		}
		r.v.printf("forward failed key=%s via=%s from-address=%s: %s", key, via, from, verboseErr(err))
		http.Error(w, fmt.Sprintf("the relay of %s did not take the dial", via), status)
		return
	}
	defer far.CloseNow()
	far.SetReadLimit(r.cfg.readLimit)
	near, err := r.upgrade(w, req)
	if err != nil {
		return
	}
	defer near.CloseNow()
	ctx, stop := context.WithCancel(req.Context())
	defer stop()
	go r.keepalive(ctx, near)
	go r.keepalive(ctx, far)
	r.mu.Lock()
	r.relayed++
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.relayed--
		r.mu.Unlock()
	}()
	r.v.printf("forward joined key=%s via=%s from-address=%s", key, via, from)
	r.pipe(ctx, stop, near, far, key)
}

// pipe copies messages between a and b until either ends, counting them against the bytes one
// connection and one key may carry (D-339).
func (r *relayServer) pipe(ctx context.Context, stop context.CancelFunc, a, b *websocket.Conn, key string) {
	var bucketMu sync.Mutex
	bucket := &relayBucket{tokens: r.cfg.bytesBurst, at: time.Now()}
	carry := func(n int) error {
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
	var once sync.Once
	end := func(err error) {
		once.Do(func() {
			if errors.Is(err, errRelayKeyDay) {
				a.Close(websocket.StatusPolicyViolation, err.Error())
				b.Close(websocket.StatusPolicyViolation, err.Error())
			} else {
				a.Close(websocket.StatusGoingAway, "the other side closed")
				b.Close(websocket.StatusGoingAway, "the other side closed")
			}
			stop()
		})
	}
	copyOne := func(from, to *websocket.Conn) {
		for {
			typ, data, err := from.Read(ctx)
			if err == nil {
				err = carry(len(data))
			}
			if err == nil {
				err = to.Write(ctx, typ, data)
			}
			if err != nil {
				end(err)
				return
			}
		}
	}
	go copyOne(b, a)
	copyOne(a, b)
	<-ctx.Done()
}

// wsOf is the WebSocket URL of an https:// or http:// base.
func wsOf(base string) string {
	if rest, ok := strings.CutPrefix(base, "https://"); ok {
		return "wss://" + rest
	}
	if rest, ok := strings.CutPrefix(base, "http://"); ok {
		return "ws://" + rest
	}
	return base
}

// httpOf is the https:// or http:// URL of a WebSocket base.
func httpOf(base string) string {
	if rest, ok := strings.CutPrefix(base, "wss://"); ok {
		return "https://" + rest
	}
	if rest, ok := strings.CutPrefix(base, "ws://"); ok {
		return "http://" + rest
	}
	return base
}

// relayWakeForHeader names, on a wake request the relay posts to its own domain's wake host, whom
// it posts for: the address of the client that asked, or relay.<domain> for the relay of another
// domain that proved its operator, so that the wake host counts each against an allowance of its
// own rather than counting them all as the relay's (D-410, a relay tells its own domain's wake host
// whom each wake request is for). A wake host takes it only from its own domain's relay.
const relayWakeForHeader = "Cogmer-Wake-For"

// wake is /wake: an empty POST that names a hosted machine's public name. With via naming another
// domain, the relay forwards it to that domain's relay once the root's certificate of the domain
// counts. Without, it posts to its own domain's wake host, for a public name under its domain,
// saying whom for. Each address may ask cfg.wakeBurst at once and then cfg.wakePerSecond.
func (r *relayServer) wake(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		http.Error(w, "a wake request is an empty POST", http.StatusMethodNotAllowed)
		return
	}
	name := req.URL.Query().Get("name")
	if err := checkPublicName(name); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	via := r.viaOf(req)
	// The name is checked against the domain it is woken under before anything is counted or
	// fetched for it.
	switch {
	case via != "" && !strings.HasSuffix(name, "."+via):
		http.Error(w, "the public name is not under "+via, http.StatusBadRequest)
		return
	case via == "" && (r.cfg.domain == "" || r.cfg.wakeBase == "" || !strings.HasSuffix(name, "."+r.cfg.domain)):
		http.Error(w, "this relay wakes only a machine under its own domain", http.StatusNotFound)
		return
	}
	peer := r.peerDomain(req)
	who := "relay." + peer
	if peer == "" {
		who = r.clientIP(req)
		if !r.wakeAllowed(who, time.Now()) {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "too many wake requests from this address", http.StatusTooManyRequests)
			return
		}
	}
	release, ok := r.admitAs(w, req, peer)
	if !ok {
		return
	}
	defer release()
	ctx, cancel := context.WithTimeout(req.Context(), wakePingTimeout)
	defer cancel()
	var target string
	hdr := http.Header{}
	if via != "" {
		id, err := r.forwardingIdentity()
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		if err := r.certified(ctx, via); err != nil {
			r.v.printf("wake forward refused name=%s via=%s: %s", name, via, verboseErr(err))
			http.Error(w, notCertifiedText(via), http.StatusForbidden)
			return
		}
		// The other domain's relay is told only which relay this is, never the client's address
		// (D-408).
		target = r.cfg.peerRelay(via) + "/wake?" + url.Values{"name": {name}}.Encode()
		if id != nil {
			u, _ := url.Parse(target)
			hdr.Set(relayPeerHeader, id.header(via, u, time.Now()))
		}
	} else {
		target = strings.TrimRight(r.cfg.wakeBase, "/") + "/" + name
		hdr.Set(relayWakeForHeader, who)
	}
	out, err := http.NewRequestWithContext(ctx, http.MethodPost, target, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	out.Header = hdr
	client := r.cfg.client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(out)
	if err != nil {
		r.v.printf("wake failed name=%s: %s", name, verboseErr(err))
		http.Error(w, "the wake request could not be passed on", http.StatusBadGateway)
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<10))
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		http.Error(w, "the wake request was answered "+resp.Status, http.StatusBadGateway)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// wakeAllowed takes one wake request from who's allowance, which holds cfg.wakeBurst and refills
// at cfg.wakePerSecond, and says whether there was one. An allowance that is full again is
// dropped within a minute, so the relay keeps no list of who asked.
func (r *relayServer) wakeAllowed(who string, now time.Time) bool {
	rate, burst := r.cfg.wakePerSecond, r.cfg.wakeBurst
	r.mu.Lock()
	defer r.mu.Unlock()
	if now.Sub(r.wakeSwept) > time.Minute {
		for k, b := range r.wakeBuckets {
			if b.tokens+now.Sub(b.at).Seconds()*rate >= burst {
				delete(r.wakeBuckets, k)
			}
		}
		r.wakeSwept = now
	}
	b := r.wakeBuckets[who]
	if b == nil {
		b = &relayBucket{tokens: burst, at: now}
		r.wakeBuckets[who] = b
	}
	if b.take(now, 1, rate, burst) > 0 {
		b.tokens++
		return false
	}
	return true
}

// --- the relay's key and certificate ---

// loadRelayKey reads the seed of a relay's Ed25519 key, base64url on one line.
func loadRelayKey(path string) (ed25519.PrivateKey, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	seed, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("%s holds no Ed25519 seed in base64url", path)
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// loadRelayIdentity reads a relay's key and its credentials, and checks that they verify now and
// name the key.
func loadRelayIdentity(keyPath, certPath string, revoked *RevocationList) (*relayIdentity, error) {
	return loadRelayIdentityAt(keyPath, certPath, time.Now(), revoked)
}

func loadRelayIdentityAt(keyPath, certPath string, now time.Time, revoked *RevocationList) (*relayIdentity, error) {
	priv, err := loadRelayKey(keyPath)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(certPath)
	if err != nil {
		return nil, err
	}
	var creds relayCredentials
	if err := decodeExactly(raw, &creds); err != nil {
		return nil, fmt.Errorf("%s: %w", certPath, err)
	}
	pub, err := creds.verifyAt(now, revoked)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", certPath, err)
	}
	if !pub.Equal(priv.Public()) {
		return nil, fmt.Errorf("%s certifies a key other than the one in %s", certPath, keyPath)
	}
	return &relayIdentity{priv: priv, creds: creds}, nil
}

// readOperatorKey reads an operator's Ed25519 private key: PEM PKCS #8, or its 32-byte seed or
// 64-byte key as raw bytes, base64, base64url or hex.
func readOperatorKey(path string) (ed25519.PrivateKey, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if block, _ := pem.Decode(raw); block != nil {
		k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if priv, ok := k.(ed25519.PrivateKey); ok {
			return priv, nil
		}
		return nil, fmt.Errorf("%s holds no Ed25519 key", path)
	}
	candidates := [][]byte{raw}
	text := strings.TrimSpace(string(raw))
	for _, dec := range []func(string) ([]byte, error){base64.RawURLEncoding.DecodeString, base64.URLEncoding.DecodeString,
		base64.StdEncoding.DecodeString, base64.RawStdEncoding.DecodeString, hex.DecodeString} {
		if b, err := dec(text); err == nil {
			candidates = append(candidates, b)
		}
	}
	for _, b := range candidates {
		switch len(b) {
		case ed25519.SeedSize:
			return ed25519.NewKeyFromSeed(b), nil
		case ed25519.PrivateKeySize:
			priv := ed25519.PrivateKey(b)
			if bytes.Equal(ed25519.NewKeyFromSeed(priv.Seed()), priv) {
				return priv, nil
			}
		}
	}
	return nil, fmt.Errorf("%s holds no Ed25519 private key this program reads", path)
}

// runRelayCertify is `cogmer relay-certify`: with the operator's key and the root's certificate of
// the operator, it certifies a relay's key, making the key when its file does not exist, and
// writes the credentials `cogmer relay -cert` reads.
func runRelayCertify(args []string) {
	fs := flag.NewFlagSet("relay-certify", flag.ExitOnError)
	opKey := fs.String("operator-key", "", "file holding the operator's Ed25519 private key")
	opCert := fs.String("operator-cert", "", "file holding the root's certificate of the operator, as https://id.<domain>/operator.json serves it")
	keyPath := fs.String("key", "", "file holding the relay's key, made when it does not exist")
	out := fs.String("out", "", "file to write the relay's credentials to")
	days := fs.Int("days", 90, "days the relay's certificate counts for")
	_ = fs.Parse(args)
	fail := func(err error) {
		fmt.Fprintf(os.Stderr, "cogmer relay-certify: %v\n", err)
		os.Exit(1)
	}
	if *opKey == "" || *opCert == "" || *keyPath == "" || *out == "" || *days < 1 {
		fail(errors.New("-operator-key, -operator-cert, -key and -out are needed, and -days at least 1"))
	}
	priv, err := readOperatorKey(*opKey)
	if err != nil {
		fail(err)
	}
	raw, err := os.ReadFile(*opCert)
	if err != nil {
		fail(err)
	}
	var cert OperatorCert
	if err := decodeExactly(raw, &cert); err != nil {
		fail(fmt.Errorf("%s: %w", *opCert, err))
	}
	if err := cert.Verify(); err != nil {
		fail(err)
	}
	if cert.Key != PeerIDFromPublic(priv.Public().(ed25519.PublicKey)) {
		fail(fmt.Errorf("%s certifies a key other than the one in %s", *opCert, *opKey))
	}
	if _, err := os.Stat(*keyPath); errors.Is(err, os.ErrNotExist) {
		seed := make([]byte, ed25519.SeedSize)
		if _, err := rand.Read(seed); err != nil {
			fail(err)
		}
		if err := os.WriteFile(*keyPath, []byte(base64.RawURLEncoding.EncodeToString(seed)+"\n"), 0o600); err != nil {
			fail(err)
		}
	}
	relayKey, err := loadRelayKey(*keyPath)
	if err != nil {
		fail(err)
	}
	now := time.Now()
	creds := relayCredentials{Operator: cert,
		Relay: CertifyRelay(priv, cert.Domain, relayKey.Public().(ed25519.PublicKey), now, now.Add(time.Duration(*days)*24*time.Hour))}
	body, _ := json.MarshalIndent(creds, "", "  ")
	if err := os.WriteFile(*out, append(body, '\n'), 0o644); err != nil {
		fail(err)
	}
	fmt.Printf("certified the relay key of %s until %s\n", cert.Domain, creds.Relay.NotAfter)
}

// relayForwardFlags adds the flags of forwarding and of the limits a relay sets for another
// domain's relay to fs.
func relayForwardFlags(fs *flag.FlagSet, cfg *relayConfig) (keyPath, certPath, revocationsURL *string) {
	keyPath = fs.String("key", "", "file holding this relay's key, which -cert certifies, so that relays it forwards to count it as its operator's relay")
	certPath = fs.String("cert", "", "file holding this relay's credentials, which `cogmer relay-certify` writes")
	revocationsURL = fs.String("revocations-url", "", "where to fetch the root's revocation list each day, by default https://id.<domain>/operator-revocations.json, or off")
	fs.StringVar(&cfg.wakeBase, "wake-url", "", "the wake host of this relay's domain, by default https://wake.<domain>")
	fs.IntVar(&cfg.peerMaxConns, "peer-max-conns", cfg.peerMaxConns, "connections from the relay of one other domain")
	fs.Float64Var(&cfg.peerNewPerSecond, "peer-new-per-second", cfg.peerNewPerSecond, "new connections from the relay of one other domain each second, on average")
	fs.Float64Var(&cfg.peerNewBurst, "peer-new-burst", cfg.peerNewBurst, "new connections from the relay of one other domain at once")
	return
}

// startForwarding readies what forwarding needs once the flags are read: the revocation list,
// the relay's identity and the wake host.
func (r *relayServer) startForwarding(keyPath, certPath, revocationsURL string) error {
	if len(bytes.TrimSpace(releasedRevocations)) > 0 {
		if _, err := r.holdRevocations(releasedRevocations); err != nil {
			log.Printf("relay: the revocation list this release carries does not verify: %v", err)
		}
	}
	if r.cfg.domain != "" && r.cfg.wakeBase == "" {
		r.cfg.wakeBase = "https://" + wakeHostOf(r.cfg.domain)
	}
	switch {
	case strings.EqualFold(revocationsURL, "off"):
	case revocationsURL != "":
		go r.runRevocations(revocationsURL)
	case r.cfg.domain != "":
		go r.runRevocations(idBase(r.cfg.domain) + "/operator-revocations.json")
	}
	if (keyPath == "") != (certPath == "") {
		return errors.New("-key and -cert go together")
	}
	if keyPath != "" {
		r.keyPath, r.certPath = keyPath, certPath
		r.checkCredentials(time.Now())
		go func() {
			for range time.Tick(r.cfg.credsEvery) {
				r.checkCredentials(time.Now())
			}
		}()
	}
	return nil
}

// relayCertWarn is how long before its certificate ends a relay starts to log that it ends, each
// hour. A certificate renewed on time is replaced with at least 28 of its 90 days left.
const relayCertWarn = 21 * 24 * time.Hour

// forwardingIdentity is the identity the relay presents to the relays it forwards to: nil with no
// error for a relay started without -key and -cert, which forwards as one more network address,
// and an error for one started with them that holds no certificate that counts now, which
// forwards nothing until it does, so that a daemon dials the other domain's relay itself (D-409, a
// relay reads its key and certificate again every minute and forwards only while one it holds
// counts).
func (r *relayServer) forwardingIdentity() (*relayIdentity, error) {
	id := r.ident.Load()
	if id != nil && id.countsAt(time.Now()) {
		return id, nil
	}
	if r.keyPath == "" && id == nil {
		return nil, nil
	}
	return nil, errors.New("this relay holds no certificate from its operator that counts now, so it forwards to no other domain")
}

// checkCredentials reads the relay's key and credentials again and presents them from now on when
// they verify and name the relay's domain. Otherwise it keeps presenting what it held while that
// still counts, and forwards nothing once it does not. It logs when it takes new credentials, and
// each hour while the files do not verify or what it presents ends within relayCertWarn, so that
// a renewal that keeps failing shows in its log weeks before forwarding stops (D-409). A relay
// serves its own domain's machines and dials whatever it holds.
func (r *relayServer) checkCredentials(now time.Time) {
	r.credsMu.Lock()
	defer r.credsMu.Unlock()
	id, err := loadRelayIdentityAt(r.keyPath, r.certPath, now, r.revocations())
	if err == nil && r.cfg.domain != "" && id.creds.Operator.Domain != r.cfg.domain {
		err = fmt.Errorf("%s certifies a relay of %s, not of %s", r.certPath, id.creds.Operator.Domain, r.cfg.domain)
	}
	held := r.ident.Load()
	if held != nil {
		if _, err := held.creds.verifyAt(now, r.revocations()); err != nil {
			held = nil
		}
	}
	switch {
	case err == nil:
		if held == nil || held.creds.Relay != id.creds.Relay {
			log.Printf("relay presenting its certificate from the operator of %s, until %s", id.creds.Operator.Domain, id.creds.Relay.NotAfter)
			r.credsLogged = map[string]time.Time{}
		}
		held = id
	case held != nil:
		r.credsLog(now, "kept", "relay: WARNING: %v; it keeps presenting its certificate until %s", err, held.creds.Relay.NotAfter)
	default:
		r.credsLog(now, "off", "relay: WARNING: forwarding to no other domain, since it holds no certificate from its operator that counts now: %v", err)
	}
	r.ident.Store(held)
	if held == nil {
		return
	}
	if until, err := parseCertTime("end", held.creds.Relay.NotAfter); err == nil && until.Sub(now) < relayCertWarn {
		r.credsLog(now, "ending", "relay: WARNING: its certificate from the operator of %s ends at %s, in %d days, after which it forwards to no other domain; renew it with cogmer relay-certify",
			held.creds.Operator.Domain, held.creds.Relay.NotAfter, int(until.Sub(now).Hours()/24))
	}
}

// credsLog logs a line of a kind at most once an hour.
func (r *relayServer) credsLog(now time.Time, kind, format string, args ...any) {
	if at, ok := r.credsLogged[kind]; ok && now.Sub(at) < time.Hour {
		return
	}
	r.credsLogged[kind] = now
	log.Printf(format, args...)
}
