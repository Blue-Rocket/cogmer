package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// testRoot is a root key every test's program takes beside cogmer's own, derived from a fixed
// value so that a binary built with the testroot tag takes the same key. It certifies each
// test domain, since a machine makes a passkey user only under a domain the root certified
// (D-356, the root certifies an operator's domain and key for a period).
func testRoot() *softPasskey {
	d := sha256.Sum256([]byte("cogmer test root"))
	c := elliptic.P256()
	k := new(big.Int).SetBytes(d[:])
	k.Mod(k, new(big.Int).Sub(c.Params().N, big.NewInt(1)))
	k.Add(k, big.NewInt(1))
	priv := &ecdsa.PrivateKey{D: k}
	priv.PublicKey.Curve = c
	priv.PublicKey.X, priv.PublicKey.Y = c.ScalarBaseMult(k.FillBytes(make([]byte, 32)))
	return &softPasskey{key: priv, rpID: rootParty.site, origin: rootParty.origin, flags: flagUserPresent | flagUserVerified}
}

// setupFailer is a testing.TB for signing before any test runs, which panics on a failure.
type setupFailer struct{ testing.TB }

func (setupFailer) Helper()                   {}
func (setupFailer) Fatal(args ...any)         { panic(fmt.Sprint(args...)) }
func (setupFailer) Fatalf(f string, a ...any) { panic(fmt.Sprintf(f, a...)) }

// testDomainCert is the test root's certificate of domain, counting from an hour ago for a
// year.
func testDomainCert(t testing.TB, domain string) OperatorCert {
	t.Helper()
	root := testRoot()
	now := time.Now()
	c := OperatorCert{Scheme: operatorCertScheme, Root: root.rootID(t),
		Key: stateKeyFrom("operator/" + domain).id, Domain: domain,
		NotBefore: certTime(now.Add(-time.Hour)), NotAfter: certTime(now.Add(365 * 24 * time.Hour))}
	h := c.Hash()
	a := root.assert(t, h[:])
	c.Assertion = &a
	return c
}

// testStampKey is the stamp key of every test, which the test root certifies.
var testStampKey = stateKeyFrom("stamp key")

// testStampKeyCert is the test root's certificate of testStampKey, counting from a day ago for
// a year.
func testStampKeyCert(t testing.TB) StampKeyCert {
	t.Helper()
	root := testRoot()
	now := time.Now()
	c := StampKeyCert{Scheme: stampKeyCertScheme, Root: root.rootID(t), Key: testStampKey.id,
		NotBefore: certTime(now.Add(-24 * time.Hour)), NotAfter: certTime(now.Add(365 * 24 * time.Hour))}
	h := c.Hash()
	a := root.assert(t, h[:])
	c.Assertion = &a
	return c
}

// testStamp is the test stamp key's stamp of user, for a fixture that builds a passkey user's
// chain itself (D-370, a passkey user counts only with a stamp from cogmer's stamp service).
func testStamp(t testing.TB, user string) *UserStamp {
	t.Helper()
	_, domain, err := splitUserID(user)
	if err != nil {
		t.Fatal(err)
	}
	s := SignStamp(testStampKey.priv, testStampKeyCert(t), domain, stampUserHash(user))
	return &s
}

// testStampHandler answers a request for a stamp as cogmer's stamp service does for a certified
// domain, stamping whatever domain it is asked for.
func testStampHandler(t testing.TB) http.Handler {
	cert := testStampKeyCert(t)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req stampRequest
		if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&req) != nil {
			http.Error(w, "not a request for a stamp", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(SignStamp(testStampKey.priv, cert, req.Domain, req.UserHash))
	})
}

// installTestRoot adds the test root to the program's root keys, serves its certificate of
// testDomain where every daemon a test runs fetches it, and stamps every user a daemon makes,
// for the whole run.
func installTestRoot() {
	f := setupFailer{}
	testRootKeys = append(testRootKeys, testRoot().rootID(f))
	body, _ := json.Marshal(testDomainCert(f, testDomain))
	stamps := testStampHandler(f)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/stamp" {
			stamps.ServeHTTP(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	domainCertURL = func(string) string { return srv.URL + "/operator.json" }
	stampURL = func(string) string { return srv.URL + "/stamp" }
}

// domainCertAt has every daemon of this process fetch its domain's certificate from url until t
// ends.
func domainCertAt(t *testing.T, url string) {
	t.Helper()
	saved := domainCertURL
	domainCertURL = func(string) string { return url }
	t.Cleanup(func() { domainCertURL = saved })
}

// stampAt has every daemon of this process ask url for a stamp until t ends.
func stampAt(t *testing.T, url string) {
	t.Helper()
	saved := stampURL
	stampURL = func(string) string { return url }
	t.Cleanup(func() { stampURL = saved })
}

// certifyDomainIn keeps the test root's certificate of domain in a state directory, as a
// machine making a user of that domain does.
func certifyDomainIn(t testing.TB, home, domain string) {
	t.Helper()
	raw, _ := json.Marshal(testDomainCert(t, domain))
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, domainCertFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// The binary the container tests build with the testroot tag takes the key testRoot derives.
func TestTheTestRootTagNamesTheTestRootsKey(t *testing.T) {
	src, err := os.ReadFile("testroot.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), `"`+testRoot().rootID(t)+`"`) {
		t.Fatalf("testroot.go does not name %s", testRoot().rootID(t))
	}
}

// A machine makes a passkey user only under a domain the root certified: it refuses when the
// domain serves no certificate, or one that has ended, is for another domain or names a key
// the revocation list it holds revokes, and starts the user under a current one, which it
// keeps (D-356, the root certifies an operator's domain and key for a period).
func TestAMachineMakesAUserOnlyUnderADomainTheRootCertified(t *testing.T) {
	root := testRoot()
	now := time.Now()
	sign := func(domain, key string, from, until time.Time) OperatorCert {
		c := OperatorCert{Scheme: operatorCertScheme, Root: root.rootID(t), Key: key,
			Domain: domain, NotBefore: certTime(from), NotAfter: certTime(until)}
		h := c.Hash()
		a := root.assert(t, h[:])
		c.Assertion = &a
		return c
	}
	revokedKey := stateKeyFrom("operator/revoked").id
	for _, c := range []struct {
		name  string
		serve *OperatorCert
		ok    bool
	}{
		{"no certificate", nil, false},
		{"an ended certificate", ptr(sign(testDomain, stateKeyFrom("operator/a").id, now.Add(-2*time.Hour), now.Add(-time.Hour))), false},
		{"another domain's certificate", ptr(sign("other.test", stateKeyFrom("operator/b").id, now.Add(-time.Hour), now.Add(time.Hour))), false},
		{"a revoked operator's certificate", ptr(sign(testDomain, revokedKey, now.Add(-time.Hour), now.Add(time.Hour))), false},
		{"a current certificate", ptr(sign(testDomain, stateKeyFrom("operator/c").id, now.Add(-time.Hour), now.Add(time.Hour))), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			d, _ := testDaemon(t)
			d.id = bareMachine(t) // a machine before its user signs in
			if took, err := d.members.HoldRevocations(signRevocations(t, root, 1, revokedKey)); err != nil || !took {
				t.Fatalf("the revocation list was not taken: %v", err)
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if c.serve == nil {
					http.NotFound(w, r)
					return
				}
				_ = json.NewEncoder(w).Encode(c.serve)
			}))
			t.Cleanup(srv.Close)
			domainCertAt(t, srv.URL+"/operator.json")
			rec := httptest.NewRecorder()
			d.handlePasskeyCreate(rec, httptest.NewRequest(http.MethodPost, "/identity/passkey/create",
				strings.NewReader(`{"displayName":"Ann","machineName":"laptop"}`)))
			var page passkeyPage
			_ = json.Unmarshal(rec.Body.Bytes(), &page)
			_, kept := os.Stat(filepath.Join(d.homeDirectory(), domainCertFile))
			if c.ok {
				if page.Error != "" || page.Status != "create" || kept != nil {
					t.Fatalf("a machine whose domain serves a current certificate did not start a user, or kept no certificate: %+v, %v", page, kept)
				}
				return
			}
			if !strings.Contains(page.Error, "is not certified by cogmer's root") || kept == nil {
				t.Fatalf("a machine whose domain serves %s started a user, or was refused for another reason: %+v", c.name, page)
			}
		})
	}
}

func ptr[T any](v T) *T { return &v }
