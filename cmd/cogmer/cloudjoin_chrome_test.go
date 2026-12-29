//go:build chrome

package main

import (
	"bufio"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// newCloudPageSite serves, on one loopback listener at https://<the test users' domain>, the signing
// page's directory as scripts/build-sign.sh builds it, with the hosted page's policy as its header,
// and forwards each path under /.cogmer/relay/ to the relay at base with the prefix taken off, as the
// domain's edge proxy does (D-382, a passkey user's cloud session's link opens a page on their domain
// that reads the room and signs the session's joining). While the site's asleep is set, a dial gets
// 404, as the relay answers a dial to a key no machine has registered, such as a session whose
// container paused (D-337, the relay refuses a dial to a key no machine has registered). While its
// dialAs is set, a dial reaches the machine registered at that key, whatever key the page dials.
func newCloudPageSite(t *testing.T, base string) *chromeSite {
	t.Helper()
	cert, spki := chromeCertificate(t)
	signing := signPagesHandler(t, base)
	s := &chromeSite{spki: spki}
	s.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "sign."+testDomain {
			http.Error(w, "nothing is served at "+r.Host, http.StatusNotFound)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/.cogmer/relay/") {
			s.mu.Lock()
			asleep, dialAs := s.asleep, s.dialAs
			s.mu.Unlock()
			if asleep {
				http.Error(w, "no machine is registered at this key", http.StatusNotFound)
				return
			}
			if dialAs != "" {
				q := r.URL.Query()
				q.Set("key", dialAs)
				r.URL.RawQuery = q.Encode()
			}
			w = &keptConns{ResponseWriter: w, site: s}
		}
		signing.ServeHTTP(w, r)
	}))
	// The relay's WebSocket is HTTP/1.1.
	s.srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{"http/1.1"}}
	s.srv.StartTLS()
	t.Cleanup(s.srv.Close)
	return s
}

// keptConns has the site keep each connection the relay's proxy takes over, so that pause can end it.
type keptConns struct {
	http.ResponseWriter
	site *chromeSite
}

func (k *keptConns) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	c, rw, err := http.NewResponseController(k.ResponseWriter).Hijack()
	if err == nil {
		k.site.mu.Lock()
		k.site.relayConns = append(k.site.relayConns, c)
		k.site.mu.Unlock()
	}
	return c, rw, err
}

func (k *keptConns) Unwrap() http.ResponseWriter { return k.ResponseWriter }

// pause ends every connection a page has through the site's relay and has the relay refuse each dial
// after, as when a cloud session's container pauses.
func (s *chromeSite) pause() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asleep = true
	for _, c := range s.relayConns {
		_ = c.Close()
	}
	s.relayConns = nil
}

// signRelease is the release document the signing host serves in a test, empty for none.
var signRelease struct {
	sync.Mutex
	doc string
}

// serveReleaseDocument has the signing host serve doc as its domain's release document for the rest
// of the test.
func serveReleaseDocument(t *testing.T, doc string) {
	signRelease.Lock()
	signRelease.doc = doc
	signRelease.Unlock()
	t.Cleanup(func() {
		signRelease.Lock()
		signRelease.doc = ""
		signRelease.Unlock()
	})
}

// signPagesHandler serves what https://sign.<the test users' domain> serves: the signing page's
// directory as scripts/build-sign.sh builds it under /sign/, the page of an invitation link and of
// its reply at /i and /r, each with the hosted page's policy as its header, and the relay at base
// under /.cogmer/relay/, with the prefix taken off as the domain's edge proxy does.
func signPagesHandler(t *testing.T, base string) http.Handler {
	t.Helper()
	dir := buildSignPage(t)
	policy := strings.TrimSpace(string(mustRead(t, "../../web/hosted/policy.txt")))
	files := http.StripPrefix("/sign/", http.FileServer(http.Dir(dir)))
	relay, err := url.Parse("http" + strings.TrimPrefix(base, "ws"))
	if err != nil {
		t.Fatal(err)
	}
	proxy := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(relay)
		r.Out.URL.Path = strings.TrimPrefix(r.In.URL.Path, "/.cogmer/relay")
		r.Out.Header.Del("Cookie")
	}}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/.cogmer/relay/"):
			proxy.ServeHTTP(w, r)
		case r.URL.Path == "/i" || r.URL.Path == "/r":
			// The domain serves the page of an invitation link and of its reply at these (D-404).
			w.Header().Set("Content-Security-Policy", policy)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(mustRead(t, filepath.Join(dir, "link.html")))
		case strings.HasPrefix(r.URL.Path, "/sign/"):
			w.Header().Set("Content-Security-Policy", policy)
			files.ServeHTTP(w, r)
		case r.URL.Path == "/release.json":
			// The domain's release document, which a test sets with serveReleaseDocument, and which
			// is missing otherwise (D-468, each domain publishes the distribution its users install
			// from beside the newest release's version).
			signRelease.Lock()
			doc := signRelease.doc
			signRelease.Unlock()
			if doc == "" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(doc))
		default:
			http.NotFound(w, r)
		}
	})
}

// A passkey user's cloud session's link opens its page on the user's domain in Chrome, which reaches
// the session through the domain's relay, reads the room, and draws the panel that asks the user to
// approve the session's joining it. The page's button has Chrome's own navigator.credentials.get sign
// the record with the user's passkey, the session keeps the record once it verifies, and the user's
// laptop then serves the session's requests for the room and stores its turns, the ones written
// before the approval among them (D-381, a passkey user's cloud session takes part in a room only
// with a record their passkey signs for that session and room; D-382).
func TestChromeApprovesACloudSessionsJoiningOnItsPage(t *testing.T) {
	a, c, p, room, base := cloudServing(t)
	site := newCloudPageSite(t, base)
	b := openChrome(t, site)
	credential := b64Strict.EncodeToString([]byte("the user's passkey"))
	b.importPasskey(p.key, credential, "cloud-user")

	// The session writes a turn while it waits, which the laptop does not store.
	say1(t, c, room, "WRITTEN BEFORE THE APPROVAL")
	before := cloudEventSaying(t, c, room, "WRITTEN BEFORE THE APPROVAL")
	a.d.mu.Lock()
	err := a.d.judgeEvent(&before)
	a.d.mu.Unlock()
	if !errors.Is(err, errNotJoined) {
		t.Fatalf("the laptop judged the waiting session's turn: %v", err)
	}
	if err := requestAs(t, a, c, room); err == nil || !strings.Contains(err.Error(), "has not signed") {
		t.Fatalf("the laptop served the waiting session the room, or refused it for another reason: %v", err)
	}

	var link viewLink
	c.local(t, "/view/link", map[string]string{"room": room.RoomName}, &link)
	if !strings.HasPrefix(link.URL, signBase(testDomain)+cloudPagePath+"#") || !link.WaitsForJoin {
		t.Fatalf("the session's link is %+v", link)
	}
	b.open(link.URL)
	// The task was approved elsewhere, so this browser signs in with a tap of its own before it reads
	// the room, as every browser but the approving one does (D-460, one passkey tap approves a cloud
	// task and signs in the browser that approves it).
	b.click("the page's sign-in button", `//button[normalize-space()="Sign in with my passkey"]`)
	b.waitFor("the session's turn read through the relay", `document.body.innerText.includes("WRITTEN BEFORE THE APPROVAL")`)
	b.waitFor("the panel asking to approve the session",
		`document.body.innerText.includes("This cloud session wants to join the room "+`+jsString(room.RoomName)+`)`+
			` && document.body.textContent.includes(`+jsString(room.RoomID)+`) && !document.body.innerText.includes(`+jsString(room.RoomID)+`)`+
			` && document.body.innerText.includes("Room: "+`+jsString(room.RoomName)+`) && document.body.innerText.includes("Technical details")`)
	b.waitFor("the panel's warning against a link someone sent",
		`document.body.innerText.includes("Approve only a link that your own cloud session printed for you.")`+
			` && document.body.innerText.includes("cogmer never sends this link to you, so if someone sent it to you, do not approve it.")`)
	b.click("the panel's button", `//button[normalize-space()="Approve with my passkey"]`)
	b.waitFor("the page saying the session is approved",
		`document.body.innerText.includes("You approved this session for the room "+`+jsString(room.RoomName)+`)`)

	c.d.mu.Lock()
	chain := *c.d.id.Chain
	c.d.mu.Unlock()
	if len(chain.Joins) != 1 || chain.Joins[0].Room != room.RoomID || chain.Joins[0].Session != c.d.id.PeerID {
		t.Fatalf("the session's chain carries %+v", chain.Joins)
	}
	if _, err := chain.Verify(c.d.id.User, c.d.id.PeerID); err != nil {
		t.Fatalf("the session's chain does not verify with the record Chrome's passkey signed: %v", err)
	}
	cd, _ := b64Strict.DecodeString(chain.Joins[0].Assertion.ClientDataJSON)
	var client struct {
		Type, Origin string
	}
	if json.Unmarshal(cd, &client) != nil || client.Type != "webauthn.get" || client.Origin != signBase(testDomain) {
		t.Errorf("Chrome's client data for the record is %s", cd)
	}
	t.Logf("Chrome's client data: %s", cd)
	held, err := webauthnUses(b)
	if err != nil || held != 2 {
		t.Errorf("Chrome's authenticator gave %d assertions, want 2: the sign-in and the join record (%v)", held, err)
	}

	// The laptop serves the session the room and stores its turns, the one written while it waited
	// once a turn carrying the record has reached the laptop.
	if err := requestAs(t, a, c, room); err != nil {
		t.Errorf("the laptop refused the approved session's request: %v", err)
	}
	say1(t, c, room, "WRITTEN AFTER THE APPROVAL")
	after := cloudEventSaying(t, c, room, "WRITTEN AFTER THE APPROVAL")
	a.d.mu.Lock()
	errAfter := a.d.judgeEvent(&after)
	errBefore := a.d.judgeEvent(&before)
	a.d.mu.Unlock()
	if errAfter != nil || errBefore != nil {
		t.Errorf("the laptop judged the approved session's turns: %v, and the earlier one: %v", errAfter, errBefore)
	}

	var again viewLink
	c.local(t, "/view/link", map[string]string{"room": room.RoomName}, &again)
	if again.WaitsForJoin {
		t.Error("the link says the approved session still waits")
	}
}

// cloudEventSaying is the event in c's store of room whose content is say.
func cloudEventSaying(t *testing.T, c *machine, room Room, say string) Event {
	t.Helper()
	store, err := c.d.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	evs, err := store.EventsSince(room.RoomID, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range evs {
		if ev.Content == say {
			return ev
		}
	}
	t.Fatalf("the session's store holds no event saying %q", say)
	return Event{}
}

// requestAs is a's judgment of a sync request c signs for room.
func requestAs(t *testing.T, a, c *machine, room Room) error {
	t.Helper()
	c.d.mu.Lock()
	creds, err := signRequestAs(c.d.id, room.RoomID, "")
	c.d.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	return a.d.verifyRequest(syncRequest{Protocol: wireVersion, RoomID: room.RoomID, PeerID: creds.PeerID,
		Timestamp: creds.Timestamp, Nonce: creds.Nonce, Signature: creds.Signature, Signer: creds.Signer, Chain: creds.Chain}, room.RoomID)
}

// webauthnUses is how many assertions Chrome's authenticator has given, waiting a moment for the
// event that counts the last one.
func webauthnUses(b *chromeBrowser) (int, error) {
	deadline := time.Now().Add(2 * time.Second)
	for {
		b.mu.Lock()
		used := b.used
		b.mu.Unlock()
		if used > 0 || time.Now().After(deadline) {
			return used, nil
		}
		time.Sleep(50 * time.Millisecond)
	}
}
