//go:build chrome

package main

// --- the hosted page and the signing page in a real browser ---
//
// These tests drive the hosted page (D-345, a hosted page gets its authority from its session with
// the machine and a passkey sign-in that admits a key the page keeps) and the signing page (D-309,
// a user's master key is a passkey for their domain's site) in headless Chrome, whose own WebAuthn
// code and virtual authenticator make and use the passkey. The other passkey tests sign with
// softPasskey, which this repository wrote, so a misreading of WebAuthn that softPasskey shares
// with the daemon passes them. Here the page's own navigator.credentials calls run, Chrome checks
// the origin against the RP ID, and the daemon verifies the client data and authenticator data
// Chrome writes.
//
// Each page is served at its address under the test users' domain, https://<id>.<domain> for the
// hosted page and https://sign.<domain>/sign/ for the signing page, since a machine takes a claim or a
// sign-in only for a hosted page under its user's domain and the signing page sends a signature back
// only to a page under its own (D-368, a user's identifier names the domain their passkey belongs
// to). One listener on loopback serves both, and Chrome reaches it through --host-resolver-rules. Chrome turns WebAuthn off on a page whose certificate fails, so
// the listener's certificate is trusted by its key's hash with --ignore-certificate-errors-spki-list,
// which Chrome counts as a valid certificate. Run with:
//
//	COGMER_CHROME=<chrome-headless-shell> go test -tags chrome -run Chrome ./cmd/cogmer

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/cdproto/storage"
	"github.com/chromedp/cdproto/webauthn"
	"github.com/chromedp/chromedp"
)

// chromePageHost is the hosted page's host name in these tests.
const chromePageHost = "abc." + testDomain

// chromeSite serves, on one loopback listener, every address under the test users' domain the two
// pages reach: the hosted page, its machine's key and its session at https://<id>.<domain>, the
// signing page at https://sign.<domain>/sign/, and, at the hosted page's /.cogmer/ paths, stand-ins for
// the account service and the wake endpoint as the operator's edge proxy forwards them (D-369, a
// hosted page reaches every service through its own origin). The relay's path answers nothing, so
// the page reaches its machine at its own address.
type chromeSite struct {
	srv  *httptest.Server
	spki string
	m    *hostedMachine

	mu     sync.Mutex
	claims []string
	// hosts are further names under the domain a test serves, such as the account service's.
	hosts map[string]http.Handler
	// asleep has the site refuse the page's session, as the proxy in front of a stopped machine does,
	// until a wake ping arrives, and wakes counts the pings.
	asleep bool
	wakes  int
	// relayConns are the connections a page holds through a cloud session's page's relay, which
	// pause ends.
	relayConns []net.Conn
	// dialAs is the key a cloud session's page's relay dials in place of the one the page asks for.
	dialAs string
}

// serve has the site answer at host with h.
func (s *chromeSite) serve(host string, h http.Handler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hosts == nil {
		s.hosts = map[string]http.Handler{}
	}
	s.hosts[host] = h
}

func newChromeSite(t *testing.T, m *hostedMachine) *chromeSite {
	t.Helper()
	cert, spki := chromeCertificate(t)
	pageDir := buildHostedPage(t)
	policy := strings.TrimSpace(string(mustRead(t, filepath.Join("..", "..", "web", "hosted", "policy.txt"))))
	pageFiles := http.FileServer(http.Dir(pageDir))
	signFiles := http.StripPrefix("/sign/", http.FileServer(http.Dir(filepath.Join("..", "..", "web", "sign"))))
	socket := m.d.SocketHandler()
	s := &chromeSite{spki: spki, m: m}
	s.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		extra := s.hosts[r.Host]
		s.mu.Unlock()
		if extra != nil {
			extra.ServeHTTP(w, r)
			return
		}
		switch r.Host {
		case chromePageHost:
			switch r.URL.Path {
			case "/.well-known/cogmer-machine":
				// The proxy names the machine for the page's host name (D-362, a hosted page asks its
				// own server for its machine's key).
				w.Header().Set("Cache-Control", "no-store")
				_ = json.NewEncoder(w).Encode(map[string]string{"machine": m.d.ownMachineKey(), "name": r.Host})
			case "/session":
				s.mu.Lock()
				asleep := s.asleep
				s.mu.Unlock()
				if asleep {
					http.Error(w, "the machine is stopped", http.StatusServiceUnavailable)
					return
				}
				socket.ServeHTTP(w, r)
			case "/.cogmer/account/api/claim":
				s.account(w, r)
			case "/.cogmer/wake", "/.cogmer/wake/" + chromePageHost:
				s.mu.Lock()
				s.wakes++
				s.asleep = false
				s.mu.Unlock()
				w.WriteHeader(http.StatusOK)
			default:
				if strings.HasPrefix(r.URL.Path, "/.cogmer/") {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Security-Policy", policy)
				pageFiles.ServeHTTP(w, r)
			}
		case "sign." + testDomain:
			if !strings.HasPrefix(r.URL.Path, "/sign/") {
				// The copy of the users' chains has none, so the signing page returns a signature
				// only to the page a passkey's user handle names.
				http.NotFound(w, r)
				return
			}
			signFiles.ServeHTTP(w, r)
		default:
			http.Error(w, "nothing is served at "+r.Host, http.StatusNotFound)
		}
	}))
	// The page's WebSocket is HTTP/1.1, as the daemon's socket takes it.
	s.srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{"http/1.1"}}
	s.srv.StartTLS()
	t.Cleanup(s.srv.Close)
	return s
}

// account is the account service's claim route, which takes the claim the page sends once the
// identity is made (D-360, a new hosted machine makes its first identity only for the page that
// holds its claim token), from the page's own origin only.
func (s *chromeSite) account(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") != "https://"+chromePageHost {
		http.Error(w, "only the machine's own page claims it", http.StatusForbidden)
		return
	}
	var req struct {
		Claim string `json:"claim"`
		Chain Chain  `json:"chain"`
	}
	if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&req) != nil {
		http.Error(w, "not a claim", http.StatusBadRequest)
		return
	}
	if _, err := req.Chain.Verify(req.Chain.UserID(), s.m.d.id.PeerID); err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	s.mu.Lock()
	s.claims = append(s.claims, req.Claim)
	s.mu.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "claimed"})
}

// chromeCertificate makes a certificate for the test users' domain and every name under it, and
// gives the base64 SHA-256 of its public key, as --ignore-certificate-errors-spki-list
// takes it.
func chromeCertificate(t *testing.T) (tls.Certificate, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: testDomain},
		DNSNames:     []string{testDomain, "*." + testDomain},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(leaf.RawSubjectPublicKeyInfo)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, base64.StdEncoding.EncodeToString(sum[:])
}

// chromeBrowser is one tab of headless Chrome with a virtual authenticator that holds passkeys
// as a phone or a laptop does: resident, verifying the user, and synced.
type chromeBrowser struct {
	t     *testing.T
	ctx   context.Context
	auth  webauthn.AuthenticatorID
	mu    sync.Mutex
	made  int
	used  int
	hands []string // the fragments the signing page sent back, which carry what the passkey gave
	// thrown is every exception a page threw that nothing caught.
	thrown []string
}

// exceptions is every exception a page threw that nothing caught, so far.
func (b *chromeBrowser) exceptions() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string{}, b.thrown...)
}

func openChrome(t *testing.T, site *chromeSite) *chromeBrowser {
	t.Helper()
	path := os.Getenv("COGMER_CHROME")
	if path == "" {
		t.Skip("COGMER_CHROME names no Chrome")
	}
	addr := site.srv.Listener.Addr().String()
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(path),
		// The sandbox needs user namespaces, which a test machine may not allow, and these pages are
		// the test's own.
		chromedp.NoSandbox,
		chromedp.Flag("host-resolver-rules", fmt.Sprintf("MAP %s %s, MAP *.%s %s", testDomain, addr, testDomain, addr)),
		chromedp.Flag("ignore-certificate-errors-spki-list", site.spki),
	)
	actx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
	t.Cleanup(cancelAlloc)
	ctx, cancelTab := chromedp.NewContext(actx)
	t.Cleanup(cancelTab)
	b := &chromeBrowser{t: t, ctx: ctx}
	err := chromedp.Listen(ctx, func(ev any) {
		switch ev := ev.(type) {
		case *runtime.EventConsoleAPICalled:
			var parts []string
			for _, a := range ev.Args {
				if len(a.Value) > 0 {
					parts = append(parts, string(a.Value))
				} else {
					parts = append(parts, a.Description)
				}
			}
			t.Logf("console.%s: %s", ev.Type, strings.Join(parts, " "))
		case *runtime.EventExceptionThrown:
			d := ev.ExceptionDetails
			text := d.Text
			if d.Exception != nil {
				text = d.Exception.Description
			}
			t.Logf("exception: %s", text)
			b.mu.Lock()
			b.thrown = append(b.thrown, text)
			b.mu.Unlock()
		case *webauthn.EventCredentialAdded:
			b.mu.Lock()
			b.made++
			b.mu.Unlock()
		case *webauthn.EventCredentialAsserted:
			b.mu.Lock()
			b.used++
			b.mu.Unlock()
		case *page.EventFrameNavigated:
			if ev.Frame.ParentID == "" && strings.Contains(ev.Frame.URLFragment, "authenticatorData") {
				b.mu.Lock()
				b.hands = append(b.hands, strings.TrimPrefix(ev.Frame.URLFragment, "#"))
				b.mu.Unlock()
			}
		}
	})
	if err != nil {
		t.Fatalf("starting Chrome: %v", err)
	}
	if _, err := chromedp.Call(ctx, webauthn.Enable, webauthn.EnableParams{}); err != nil {
		t.Fatalf("enabling Chrome's WebAuthn domain: %v", err)
	}
	added, err := chromedp.Call(ctx, webauthn.AddVirtualAuthenticator, webauthn.AddVirtualAuthenticatorParams{
		Options: &webauthn.VirtualAuthenticatorOptions{
			Protocol:                    webauthn.AuthenticatorProtocolCtap2,
			Ctap2version:                webauthn.Ctap2versionCtap21,
			Transport:                   webauthn.AuthenticatorTransportInternal,
			HasResidentKey:              true,
			HasUserVerification:         true,
			IsUserVerified:              true,
			AutomaticPresenceSimulation: true,
			DefaultBackupEligibility:    true,
			DefaultBackupState:          true,
		},
	})
	if err != nil {
		t.Fatalf("adding a virtual authenticator: %v", err)
	}
	b.auth = added.AuthenticatorID
	return b
}

// do runs the steps in the tab, and fails the test when one fails or 30s pass.
func (b *chromeBrowser) do(what string, steps ...chromedp.Action[chromedp.Void]) {
	b.t.Helper()
	ctx, cancel := context.WithTimeout(b.ctx, 30*time.Second)
	defer cancel()
	if err := chromedp.Do(ctx, steps...); err != nil {
		b.t.Fatalf("%s: %v", what, err)
	}
}

func (b *chromeBrowser) open(address string) {
	b.t.Helper()
	b.do("opening "+address, chromedp.Navigate(address))
}

// click clicks the button an XPath query selects, with the mouse, so that the page has the user's
// gesture.
func (b *chromeBrowser) click(what, xpath string) {
	b.t.Helper()
	b.do("clicking "+what, chromedp.Click(chromedp.Search(xpath), chromedp.NodeVisible))
}

// eval runs expression in the page and gives its value, waiting for a promise to settle, as a
// script the user's click started.
func eval[T any](b *chromeBrowser, expression string) (T, error) {
	ctx, cancel := context.WithTimeout(b.ctx, 30*time.Second)
	defer cancel()
	yes := true
	return chromedp.Run(ctx, chromedp.Evaluate[T](expression, func(p *runtime.EvaluateParams) {
		p.AwaitPromise, p.UserGesture = &yes, &yes
	}))
}

// waitFor waits until expression is true in the page, through any navigation on the way, and
// fails the test with what the page shows when it is not true within 20s.
func (b *chromeBrowser) waitFor(what, expression string) {
	b.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if ok, err := eval[bool](b, expression); err == nil && ok {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	at, _ := eval[string](b, "location.href")
	shows, _ := eval[string](b, `(() => { const ban = document.getElementById('cogmerHostedBanner');
		return (ban && !ban.hidden ? '[banner] ' + ban.innerText + ' ' : '') + (document.body ? document.body.innerText : ''); })()`)
	b.t.Fatalf("the page did not come to %s; it is at %s and shows %q", what, at, shows)
}

// bannerSays is a page expression that is true when the hosted page's banner shows text holding s.
func bannerSays(s string) string {
	return `(() => { const b = document.getElementById('cogmerHostedBanner'); return !!b && !b.hidden && b.innerText.includes(` + jsString(s) + `); })()`
}

// signedInShowing is a page expression that is true when the hosted page has no banner and holds
// the text s.
func signedInShowing(s string) string {
	return `(() => { const b = document.getElementById('cogmerHostedBanner'); return !!b && b.hidden && document.body.textContent.includes(` + jsString(s) + `); })()`
}

func jsString(s string) string {
	q, _ := json.Marshal(s)
	return string(q)
}

// signInOnTheSigningPage takes a hosted page that asks the user to sign in to the signing page,
// where the user signs the record with the passkey, which sends the user back.
func (b *chromeBrowser) signInOnTheSigningPage() {
	b.t.Helper()
	b.waitFor("asking the user to sign in", bannerSays("Sign in on this browser"))
	b.click("the hosted page's sign-in button", `//div[@id="cogmerHostedBanner"]/button[normalize-space()="Sign in with your passkey"]`)
	b.waitFor("the signing page showing the sign-in", `location.origin === "`+signBase(testDomain)+`" && document.body.innerText.includes("Signing in to your page on this browser")`)
	b.click("the signing page's button", `//button[@id="go" and normalize-space()="Sign with my passkey"]`)
}

// importPasskey replaces the authenticator's passkeys with one for the test users' domain with key, under the
// credential the machine names, carrying the user handle a passkey made for the page <handle>
// carries.
func (b *chromeBrowser) importPasskey(key *ecdsa.PrivateKey, credential, handle string) {
	b.t.Helper()
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		b.t.Fatal(err)
	}
	id, err := b64Strict.DecodeString(credential)
	if err != nil {
		b.t.Fatal(err)
	}
	if _, err := chromedp.Call(b.ctx, webauthn.ClearCredentials, webauthn.ClearCredentialsParams{AuthenticatorID: b.auth}); err != nil {
		b.t.Fatal(err)
	}
	// cdproto's Credential always sends generateCmtgKeyOnNextOperation, which Chrome refuses for an
	// authenticator without the cmtgKey extension, so the command is sent with the fields it needs.
	type passkey struct {
		CredentialID         []byte `json:"credentialId"`
		IsResidentCredential bool   `json:"isResidentCredential"`
		RpID                 string `json:"rpId"`
		PrivateKey           []byte `json:"privateKey"`
		UserHandle           []byte `json:"userHandle"`
		SignCount            int    `json:"signCount"`
		BackupEligibility    bool   `json:"backupEligibility"`
		BackupState          bool   `json:"backupState"`
	}
	type params struct {
		AuthenticatorID webauthn.AuthenticatorID `json:"authenticatorId"`
		Credential      passkey                  `json:"credential"`
	}
	addCredential := cdp.Command[params, cdp.Empty]{Method: webauthn.CommandAddCredential}
	_, err = chromedp.Call(b.ctx, addCredential, params{AuthenticatorID: b.auth, Credential: passkey{
		CredentialID: id, IsResidentCredential: true, RpID: testDomain, PrivateKey: pkcs8,
		UserHandle: []byte(handle), BackupEligibility: true, BackupState: true,
	}})
	if err != nil {
		b.t.Fatalf("importing a passkey: %v", err)
	}
}

// logWhatThePasskeyGave logs the client data and authenticator data Chrome gave in each assertion
// the signing page handed back, beside what softPasskey writes in their place.
func (b *chromeBrowser) logWhatThePasskeyGave() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, f := range b.hands {
		v, err := url.ParseQuery(f)
		if err != nil {
			continue
		}
		cd, _ := b64Strict.DecodeString(v.Get("clientDataJSON"))
		ad, _ := b64Strict.DecodeString(v.Get("authenticatorData"))
		b.t.Logf("Chrome's client data: %s", cd)
		if len(ad) >= 37 {
			b.t.Logf("Chrome's authenticator data: %d bytes, flags %#02x, counter %x", len(ad), ad[32], ad[33:37])
		}
	}
	b.t.Logf(`softPasskey writes {"type":"webauthn.get","challenge":…,"origin":"%s","crossOrigin":false}, 37 bytes, flags %#02x, counter 00000000`, signBase(testDomain), flagUserPresent|flagUserVerified)
}

// certifiedAtThePage gives d's chain its operator's certificate for the page's name (D-357, a hosted
// machine is marked by a certificate from its operator's key), so that the page offers nothing more
// to set the machine up, and the machine takes a sign-in only for that page.
func certifiedAtThePage(d *Daemon) {
	d.mu.Lock()
	defer d.mu.Unlock()
	chain := *d.id.Chain
	chain.Hosting = &Hosting{Machine: HostedCert{PublicName: chromePageHost}}
	d.id.Chain = &chain
}

// A new hosted machine is claimed on its page in Chrome: the page sends the user straight to the
// signing page, which asks the name colleagues will see, as it does for a computer, and whose one
// press makes the user's passkey with navigator.credentials.create; the passkey signs where the
// machine runs there (D-373, the user's passkey attests where each of their machines runs), the
// machine becomes the passkey's user under that name, and the account service is sent the claim
// (D-360). Nothing on the hosted page asks for a press before the signing page's (D-426, the signing
// page asks whether the user is new to cogmer before it asks for a passkey). A browser that then
// loses the key the page kept signs in again with that passkey on the signing page, and the page
// reads and acts in its session (D-345).
func TestChromeMakesAPasskeyOnTheHostedPageClaimsTheMachineAndSignsInWithIt(t *testing.T) {
	const token = "the token from the sign-up"
	m := newUnclaimedMachine(t, token)
	site := newChromeSite(t, m)
	b := openChrome(t, site)

	b.open("https://" + chromePageHost + "/#claim=" + url.QueryEscape(token))
	b.waitFor("the signing page asking the name colleagues will see", `location.origin === "`+signBase(testDomain)+`" && !!document.getElementById("name") && document.getElementById("title").innerText === "What should colleagues call you?"`)
	if v, _ := eval[string](b, `document.getElementById("name").value`); v != "" {
		t.Errorf("the name field starts with %q, want it empty, since no name was chosen yet", v)
	}
	b.do("typing a name", chromedp.SendKeys(chromedp.CSS(`#name`), "Ada"))
	b.click("the signing page's button", `//button[@id="go" and normalize-space()="Make my passkey"]`)
	b.waitFor("the signing page signing where the machine runs", `location.origin === "`+signBase(testDomain)+`" && document.body.innerText.includes("Your new machine, hosted by")`+
		// The card names the machine on one line, by the operator's domain that hosts it, since the
		// user named it nothing.
		` && /(^|\n)Name: `+regexp.QuoteMeta(hostedMachineName(testDomain))+`(\n|$)/.test(document.body.innerText)`)
	// One tap signs the first run's records together (D-397, a first run's records are signed by one passkey assertion over a record that names each of their hashes).
	b.click("the signing page's button", `//button[@id="go" and normalize-space()="Sign with my passkey"]`)
	b.waitFor("the claimed machine's rooms", signedInShowing("No rooms yet"))

	held, err := chromedp.Call(b.ctx, webauthn.GetCredentials, webauthn.GetCredentialsParams{AuthenticatorID: b.auth})
	if err != nil {
		t.Fatal(err)
	}
	creds := held.Credentials
	if len(creds) != 1 {
		t.Fatalf("the authenticator holds %d passkeys, want the one the page made", len(creds))
	}
	c := creds[0]
	if c.RpID != testDomain || string(c.UserHandle) != "abc" {
		t.Errorf("the passkey is for %q with the user handle %q, want %s and the page's id", c.RpID, c.UserHandle, testDomain)
	}
	k, err := x509.ParsePKCS8PrivateKey(c.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	user, err := UserIDFromPublic(&k.(*ecdsa.PrivateKey).PublicKey, testDomain)
	if err != nil {
		t.Fatal(err)
	}
	if m.d.id.User != user || m.d.id.Passkey != b64Strict.EncodeToString(c.CredentialID) {
		t.Errorf("the machine's user is %q with the credential %q, want the passkey Chrome made, %q", m.d.id.User, m.d.id.Passkey, user)
	}
	if m.d.id.UserDisplayName != "Ada" {
		t.Errorf("the machine's user is called %q, want the name given on the signing page", m.d.id.UserDisplayName)
	}
	if cust := m.d.id.Chain.Custody; cust == nil || cust.User != user || cust.Machine != m.d.id.PeerID || cust.Assertion == nil {
		t.Errorf("the machine's chain carries the custody record %+v, want one Chrome's passkey signed for this machine", cust)
	}
	site.mu.Lock()
	claims := append([]string(nil), site.claims...)
	site.mu.Unlock()
	if len(claims) != 1 || claims[0] != token {
		t.Errorf("the account service was sent the claims %q", claims)
	}

	// The operator certifies the machine, as the account service has it do once it takes the claim.
	certifiedAtThePage(m.d)

	// The browser loses the key its page kept, and signs in with the passkey.
	if _, err := chromedp.Call(b.ctx, storage.ClearDataForOrigin, storage.ClearDataForOriginParams{Origin: "https://" + chromePageHost, StorageTypes: "all"}); err != nil {
		t.Fatal(err)
	}
	b.open("https://" + chromePageHost + "/")
	b.signInOnTheSigningPage()
	b.waitFor("the signed-in page's rooms", signedInShowing("No rooms yet"))
	peer := newTestUser(t).id
	answer, err := eval[map[string]string](b, `window.cogmerView.post('/names/later', {peer: `+jsString(peer)+`})`)
	if err != nil {
		t.Fatal(err)
	}
	if answer["status"] != "later" {
		t.Errorf("the signed-in page put off naming a colleague and was answered %v", answer)
	}
	b.mu.Lock()
	made, used := b.made, b.used
	b.mu.Unlock()
	if made != 1 || used != 2 {
		t.Errorf("Chrome's authenticator made %d passkeys and gave %d assertions, want 1 and 2: the first run's records and the sign-in (D-397, a first run's records are signed by one passkey assertion over a record that names each of their hashes)", made, used)
	}
	b.logWhatThePasskeyGave()
}

// The signing page a new hosted machine's page sends the user to puts the name colleagues will see,
// the advice on where to save the passkey and its one button first, and keeps behind its one closed
// control, beside who serves it, what the hosted machine and its page send once the passkey has
// signed, which the hosted page that asked for nothing no longer says (D-428, the passkey pages put
// the action first, and what they disclose below it behind one control). A computer's first run is
// not told it.
func TestChromeTheSigningPageSaysWhatANewHostedMachineSendsBehindItsControl(t *testing.T) {
	const token = "the token from the sign-up"
	m := newUnclaimedMachine(t, token)
	site := newChromeSite(t, m)
	b := openChrome(t, site)

	b.open("https://" + chromePageHost + "/#claim=" + url.QueryEscape(token))
	b.waitFor("the signing page's name screen", `location.origin === "`+signBase(testDomain)+`" && !!document.getElementById("name")`)
	if ask, _ := eval[string](b, `document.getElementById("ask").innerText`); !strings.Contains(ask, "When your browser asks where to save your passkey, choose a store that syncs to all your devices") {
		t.Errorf("the name screen says %q, want the advice on where to save the passkey", ask)
	}
	d := testDomain
	disclosed := []string{
		"Your new machine sends " + d + " the record your passkey signs of where it runs, so that a new machine of yours finds it from your passkey alone.",
		"Once your identity is made, your machine's page sends the account service of " + d + " the code from your sign-up, that record and your passkey's identifier, so that its operator certifies the machine as one it hosts for you.",
	}
	held, err := eval[string](b, `document.getElementById("about").textContent`)
	if err != nil {
		t.Fatal(err)
	}
	shown, _ := eval[string](b, `document.body.innerText`)
	for _, s := range append(disclosed, "What your hosted machine sends") {
		if !strings.Contains(held, s) {
			t.Errorf("the signing page's control does not hold %q", s)
		}
		if strings.Contains(shown, s) {
			t.Errorf("the signing page shows %q before its control is opened", s)
		}
	}
	b.click("the control that holds what the page discloses", `//details[@id="about"]/summary`)
	after, _ := eval[string](b, `document.body.innerText`)
	for _, s := range disclosed {
		if !strings.Contains(after, s) {
			t.Errorf("the opened control does not show %q", s)
		}
	}

	// A first run for a computer is sent from its own page, and is told nothing of a hosted machine. A
	// navigation that changes only the part after # loads no new page, so the browser leaves first.
	b.open("about:blank")
	b.open(signBase(testDomain) + "/sign/#" + url.Values{"mode": {"create"}, "return": {"http://127.0.0.1:4782/identity"},
		"templates": {base64.RawURLEncoding.EncodeToString([]byte(`[{"scheme":14,"machine":"m","name":"laptop","serial":1,"where":"controlled"}]`))}}.Encode())
	b.waitFor("the computer's choices", `document.body.innerText.includes("I am new to cogmer")`)
	// The page says in plain words what the passkey confirms, and what colleagues' machines check.
	if shown, _ := eval[string](b, `document.body.innerText`); !strings.Contains(shown, "It confirms that this machine, shown above, is yours") ||
		!strings.Contains(shown, "they check whether it is a computer of yours or a machine an operator hosts") ||
		strings.Contains(shown, "where this machine runs") || strings.Contains(shown, "take part with it") {
		t.Errorf("the computer's choices say %q", shown)
	}
	if held, _ := eval[string](b, `document.getElementById("about").textContent`); strings.Contains(held, "What your hosted machine sends") {
		t.Error("a computer's first run is told what a hosted machine sends")
	}
}

// The signing page a new hosted machine's page sends the user to, from a sign-up that began at an
// invitation link, says on the name screen that the invitation comes with the user, as every screen
// before the tap says, by who sent it and its room (D-404, an invitation link and its reply verify two
// colleagues over a channel they trust, with no call).
func TestChromeTheHostedClaimsNameScreenSaysTheInvitationIsCarriedThrough(t *testing.T) {
	const token = "the token from the sign-up"
	m := newUnclaimedMachine(t, token)
	site := newChromeSite(t, m)
	b := openChrome(t, site)
	// The invitation's page keeps the acceptance at the signing page's origin before it sends the user
	// to the account service.
	b.open(signBase(testDomain) + "/sign/")
	kept, _ := json.Marshal(map[string]any{"record": map[string]any{"scheme": 11, "kind": "i", "link": "x"}, "inviter": "Sasha", "roomName": "damp-islet"})
	if _, err := eval[any](b, `localStorage.setItem('cogmer.pendingAccept', `+jsString(string(kept))+`)`); err != nil {
		t.Fatal(err)
	}
	b.open("https://" + chromePageHost + "/#" + url.Values{"claim": {token}, "invitation-from": {"Sasha"}, "invitation-room": {"damp-islet"}}.Encode())
	b.waitFor("the signing page's name screen", `location.origin === "`+signBase(testDomain)+`" && !!document.getElementById("name")`)
	if shown, _ := eval[string](b, `document.getElementById("ask").innerText`); !strings.Contains(shown, "Sasha’s invitation to damp-islet comes with you: the second tap, which signs for your new identity, also accepts it.") {
		t.Errorf("the name screen says %q, want that the invitation comes with the user", shown)
	}
}

// A hosted page signs in with a passkey Chrome holds, here the user's key put into the
// authenticator, and then reads its room's turns and takes an action in its session (D-345).
func TestChromeSignsInToAHostedPageAndReadsAndActsInItsSession(t *testing.T) {
	h := newHostedMachine(t)
	h.post(promptReq{Host: "claude", SessionID: "s", PromptID: "p1", Prompt: "a turn Chrome reads on the hosted page"})
	certifiedAtThePage(h.d)
	site := newChromeSite(t, h)
	b := openChrome(t, site)
	b.importPasskey(h.passkey.key, h.d.id.Passkey, "abc")

	b.open("https://" + chromePageHost + "/#" + url.Values{"r": {h.room.RoomName}}.Encode())
	b.signInOnTheSigningPage()
	b.waitFor("the room's turn", signedInShowing("a turn Chrome reads on the hosted page"))
	peer := newTestUser(t).id
	answer, err := eval[map[string]string](b, `window.cogmerView.post('/names/later', {peer: `+jsString(peer)+`})`)
	if err != nil {
		t.Fatal(err)
	}
	if answer["status"] != "later" {
		t.Errorf("the signed-in page put off naming a colleague and was answered %v", answer)
	}
	b.mu.Lock()
	used := b.used
	b.mu.Unlock()
	if used != 1 {
		t.Errorf("Chrome's authenticator gave %d assertions, want 1: the sign-in", used)
	}
	b.logWhatThePasskeyGave()
}

// A sign-in Chrome makes with a passkey that is not the user's is refused by the daemon; a passkey
// whose user handle names another hosted page is refused by the signing page, which sends its
// signature nowhere; and an assertion of the user's own passkey that the hosted page made at its
// own origin, as it does for the account service, is refused, since only the signing page's count
// as the user's records (D-330). The user's passkey then signs in, so that each refusal is for the
// reason named and not for the test's setup.
func TestChromesSignInsThatAreNotTheUsersAreRefused(t *testing.T) {
	h := newHostedMachine(t)
	certifiedAtThePage(h.d)
	site := newChromeSite(t, h)
	b := openChrome(t, site)
	page := "https://" + chromePageHost + "/"

	// Another user's passkey, under the credential the machine names and made for this page.
	other, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	b.importPasskey(other, h.d.id.Passkey, "abc")
	b.open(page)
	b.signInOnTheSigningPage()
	b.waitFor("the machine refusing another user's passkey", bannerSays("does not match the passkey the record names"))

	// The user's passkey, made for another hosted page.
	b.importPasskey(h.passkey.key, h.d.id.Passkey, "xyz")
	b.open(page)
	b.signInOnTheSigningPage()
	b.waitFor("the signing page refusing a passkey made for another page",
		`location.origin === "`+signBase(testDomain)+`" && document.getElementById("out").innerText.includes("was not made for the page that sent you here")`)

	// The user's passkey, signing the sign-in on the hosted page. The page asks the machine for a
	// challenge and keeps the record, and goes to the signing page, where the user does not sign.
	b.importPasskey(h.passkey.key, h.d.id.Passkey, "abc")
	b.open(page)
	b.waitFor("asking the user to sign in", bannerSays("Sign in on this browser"))
	b.click("the hosted page's sign-in button", `//div[@id="cogmerHostedBanner"]/button[normalize-space()="Sign in with your passkey"]`)
	b.waitFor("the signing page", `location.origin === "`+signBase(testDomain)+`" && !document.getElementById("go").hidden`)
	b.open(page)
	kept, err := eval[string](b, `sessionStorage.getItem('cogmer.signin')`)
	if err != nil {
		t.Fatal(err)
	}
	var pending struct {
		Record PageSignIn `json:"record"`
	}
	if err := json.Unmarshal([]byte(kept), &pending); err != nil {
		t.Fatalf("the page kept %q as its sign-in: %v", kept, err)
	}
	hash := pending.Record.Hash()
	credential, _ := b64Strict.DecodeString(h.d.id.Passkey)
	// Chrome lets the hosted page ask for a passkey for their domain's site, since the page's name is
	// under the site.
	signed, err := eval[map[string]string](b, `(async () => {
		const b64 = (s) => Uint8Array.from(atob(s), (c) => c.charCodeAt(0));
		const u = (buf) => btoa(String.fromCharCode(...new Uint8Array(buf))).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
		const a = await navigator.credentials.get({ publicKey: {
			challenge: b64(`+jsString(base64.StdEncoding.EncodeToString(hash[:]))+`), rpId: `+jsString(testDomain)+`, userVerification: 'required',
			allowCredentials: [{ type: 'public-key', id: b64(`+jsString(base64.StdEncoding.EncodeToString(credential))+`) }] } });
		return { mode: 'signed', id: u(a.rawId), authenticatorData: u(a.response.authenticatorData),
			clientDataJSON: u(a.response.clientDataJSON), signature: u(a.response.signature) };
	})()`)
	if err != nil {
		t.Fatalf("the passkey did not sign on the hosted page: %v", err)
	}
	cd, _ := b64Strict.DecodeString(signed["clientDataJSON"])
	if !strings.Contains(string(cd), `"origin":"https://`+chromePageHost+`"`) {
		t.Fatalf("Chrome's client data on the hosted page is %s", cd)
	}
	v := url.Values{}
	for k, s := range signed {
		v.Set(k, s)
	}
	b.open("about:blank")
	b.open(page + "#" + v.Encode())
	b.waitFor("the machine refusing an assertion made on the hosted page", bannerSays("not on "+signBase(testDomain)))

	// The user's passkey, made for this page, signing on the signing page.
	b.open(page)
	b.signInOnTheSigningPage()
	b.waitFor("the user's passkey signing in", signedInShowing(h.room.RoomName))
}
