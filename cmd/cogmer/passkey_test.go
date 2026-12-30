package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"strings"
	"testing"
)

// softPasskey is a software authenticator: it makes assertions in the form a browser
// returns them, signed with a P-256 key it holds, so that the tests of what a receiver
// accepts run with no browser and no network. Its fields are what a test changes to
// make the assertion a browser or a hostile page could give.
type softPasskey struct {
	key *ecdsa.PrivateKey
	// domain is the domain the user's identifier names, and "" for a root key.
	domain string
	rpID   string
	origin string
	flags  byte
	// clientData, when set, writes the client data from the challenge in place of the
	// form Chrome gives.
	clientData func(challenge string) string
	// ext is appended to the authenticator data after the counter, as an authenticator
	// that returns extensions does, with the extensions flag set.
	ext []byte
}

func newSoftPasskey(t testing.TB) *softPasskey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p := &softPasskey{key: key, domain: testDomain, rpID: testDomain, origin: signBase(testDomain), flags: flagUserPresent | flagUserVerified}
	registerTestPasskey(p)
	return p
}

// testDomain is the domain of every test user's passkey. It is not cogmer.ai, so that a path
// that names cogmer.ai where it should take the user's domain fails a test (D-368, a user's
// identifier names the domain their passkey belongs to). TestMain gives it to every daemon a
// test runs as COGMER_DOMAIN.
const testDomain = "example.test"

// ID is the user identifier this passkey's key is written as.
func (p *softPasskey) ID(t testing.TB) string {
	t.Helper()
	if p.domain == "" {
		id, err := P256IDFromPublic(&p.key.PublicKey)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	id, err := UserIDFromPublic(&p.key.PublicKey, p.domain)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// assert signs challenge as navigator.credentials.get does: over the authenticator
// data followed by the SHA-256 of the client data, which carries the challenge.
func (p *softPasskey) assert(t testing.TB, challenge []byte) Assertion {
	t.Helper()
	a, err := p.assertion(challenge)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// assertion is assert for a caller with no test at hand, such as a helper that stands in for the
// signing page's tap.
func (p *softPasskey) assertion(challenge []byte) (Assertion, error) {
	site := sha256.Sum256([]byte(p.rpID))
	authData := append([]byte{}, site[:]...)
	flags := p.flags
	if len(p.ext) > 0 {
		flags |= 0x80
	}
	authData = append(authData, flags)
	authData = binary.BigEndian.AppendUint32(authData, 0) // a synced passkey's counter
	authData = append(authData, p.ext...)
	ch := base64.RawURLEncoding.EncodeToString(challenge)
	var cdj string
	if p.clientData != nil {
		cdj = p.clientData(ch)
	} else {
		cdj = `{"type":"webauthn.get","challenge":"` + ch + `","origin":"` + p.origin + `","crossOrigin":false}`
	}
	cdHash := sha256.Sum256([]byte(cdj))
	signed := sha256.Sum256(append(append([]byte{}, authData...), cdHash[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, p.key, signed[:])
	if err != nil {
		return Assertion{}, err
	}
	enc := base64.RawURLEncoding.EncodeToString
	return Assertion{AuthenticatorData: enc(authData), ClientDataJSON: enc([]byte(cdj)), Signature: enc(sig)}, nil
}

func TestAP256IdentifierIsTheCompressedKeyAndReadsBackToTheKey(t *testing.T) {
	p := newSoftPasskey(t)
	id := p.ID(t)
	if !strings.HasPrefix(id, "p256:") || len(id) != len("p256:")+44+len("@"+testDomain) || !strings.HasSuffix(id, "@"+testDomain) {
		t.Fatalf("identifier %q is not p256:, 33 bytes in base64url, @ and the domain", id)
	}
	pub, domain, err := UserKey(id)
	if err != nil {
		t.Fatal(err)
	}
	if !pub.Equal(&p.key.PublicKey) || domain != testDomain {
		t.Fatal("the identifier read back to another key or domain")
	}
	for _, bad := range []string{strings.TrimSuffix(id, "@"+testDomain), id + ".", strings.ToUpper(id[:5]) + id[5:], strings.TrimSuffix(id, testDomain) + "Example.test", strings.TrimSuffix(id, testDomain) + "localhost"} {
		if _, _, err := UserKey(bad); err == nil {
			t.Errorf("%q was read as a user", bad)
		}
	}
	if _, err := P256FromID(id); err == nil {
		t.Error("a user's identifier was read as a root key")
	}
}

func TestAP256IdentifierThatIsNotTheOneEncodingOfAPointIsRefused(t *testing.T) {
	p := newSoftPasskey(t)
	id := strings.TrimSuffix(p.ID(t), "@"+testDomain)
	raw, _ := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(id, "p256:"))
	full, _ := p.key.PublicKey.Bytes()
	enc := func(b []byte) string { return "p256:" + base64.RawURLEncoding.EncodeToString(b) }
	flipped := append([]byte{}, raw...)
	flipped[0] ^= 1 // the other point with this x
	notOnCurve := append([]byte{}, raw...)
	notOnCurve[0] = 0x05
	cases := map[string]string{
		"an Ed25519 identifier":     "ed25519:ebVWLo_mVPlAeLES6KmLp5AfhTrmlb7X4OORC60ElmQ",
		"the uncompressed point":    enc(full),
		"a prefix that is no point": enc(notOnCurve),
		"padding":                   id + "=",
		"no bytes":                  "p256:",
	}
	// Standard base64 differs from base64url only where the key's encoding has a + or
	// a /, so it is tried only for a key whose encoding has one.
	if std := "p256:" + base64.StdEncoding.EncodeToString(raw); std != id {
		cases["standard base64"] = std
	}
	for name, bad := range cases {
		if _, err := P256FromID(bad); err == nil {
			t.Errorf("%s was read as a key: %q", name, bad)
		}
	}
	if other, err := P256FromID(enc(flipped)); err == nil && other.Equal(&p.key.PublicKey) {
		t.Error("the other point with the same x read as this key")
	}
}

func TestAnAssertionOverTheRecordsHashFromTheSigningPageVerifies(t *testing.T) {
	p := newSoftPasskey(t)
	hash := sha256.Sum256([]byte("a record's signing bytes"))
	if err := p.assert(t, hash[:]).VerifyBy(p.ID(t), hash); err != nil {
		t.Fatalf("Chrome's form: %v", err)
	}
	// Safari leaves out crossOrigin, and a browser may add members a receiver ignores.
	p.clientData = func(ch string) string {
		return `{"type":"webauthn.get","challenge":"` + ch + `","origin":"` + signBase(testDomain) + `","other_keys_can_be_added_here":"do not compare clientDataJSON against a template"}`
	}
	p.ext = []byte{0xa0} // an empty CBOR map of extensions
	if err := p.assert(t, hash[:]).VerifyBy(p.ID(t), hash); err != nil {
		t.Fatalf("Safari's form with extensions: %v", err)
	}
}

// Each check a receiver makes refuses the assertion that fails only that check, and
// says which check it was.
func TestEveryCheckOfAnAssertionRefusesTheAssertionThatFailsIt(t *testing.T) {
	hash := sha256.Sum256([]byte("a record's signing bytes"))
	other := sha256.Sum256([]byte("another record"))
	type tc struct {
		name  string
		make  func(p *softPasskey) Assertion
		wants string
	}
	cases := []tc{
		{"another site", func(p *softPasskey) Assertion { p.rpID = "probe.example.test"; return p.assert(t, hash[:]) }, "site other than"},
		{"user not present", func(p *softPasskey) Assertion { p.flags = flagUserVerified; return p.assert(t, hash[:]) }, "not present"},
		{"user not verified", func(p *softPasskey) Assertion { p.flags = flagUserPresent; return p.assert(t, hash[:]) }, "did not verify"},
		{"a creation's client data", func(p *softPasskey) Assertion {
			p.clientData = func(ch string) string {
				return `{"type":"webauthn.create","challenge":"` + ch + `","origin":"https://sign.example.test"}`
			}
			return p.assert(t, hash[:])
		}, "not webauthn.get"},
		{"another record's hash", func(p *softPasskey) Assertion { return p.assert(t, other[:]) }, "not the record's hash"},
		{"a page on another name under the site", func(p *softPasskey) Assertion {
			p.origin = "https://u.example.test"
			return p.assert(t, hash[:])
		}, "not on https://sign.example.test"},
		{"the domain itself", func(p *softPasskey) Assertion { p.origin = "https://example.test"; return p.assert(t, hash[:]) }, "not on https://sign.example.test"},
		{"the signing page over http", func(p *softPasskey) Assertion { p.origin = "http://sign.example.test"; return p.assert(t, hash[:]) }, "not on https://sign.example.test"},
		{"a frame of another site", func(p *softPasskey) Assertion {
			p.clientData = func(ch string) string {
				return `{"type":"webauthn.get","challenge":"` + ch + `","origin":"https://sign.example.test","crossOrigin":true}`
			}
			return p.assert(t, hash[:])
		}, "frame of another site"},
		{"a top origin", func(p *softPasskey) Assertion {
			p.clientData = func(ch string) string {
				return `{"type":"webauthn.get","challenge":"` + ch + `","origin":"https://sign.example.test","crossOrigin":false,"topOrigin":"https://example.com"}`
			}
			return p.assert(t, hash[:])
		}, "frame of another site"},
		{"client data that is no object", func(p *softPasskey) Assertion {
			p.clientData = func(string) string { return `["webauthn.get"]` }
			return p.assert(t, hash[:])
		}, "not a JSON object"},
		{"another passkey's signature", func(p *softPasskey) Assertion { return newSoftPasskey(t).assert(t, hash[:]) }, "does not match"},
		{"client data changed after signing", func(p *softPasskey) Assertion {
			a := p.assert(t, hash[:])
			cd, _ := base64.RawURLEncoding.DecodeString(a.ClientDataJSON)
			a.ClientDataJSON = base64.RawURLEncoding.EncodeToString([]byte(strings.Replace(string(cd), `"crossOrigin":false`, `"crossOrigin":false `, 1)))
			return a
		}, "does not match"},
		{"authenticator data changed after signing", func(p *softPasskey) Assertion {
			a := p.assert(t, hash[:])
			ad, _ := base64.RawURLEncoding.DecodeString(a.AuthenticatorData)
			ad[36] ^= 1 // the counter
			a.AuthenticatorData = base64.RawURLEncoding.EncodeToString(ad)
			return a
		}, "does not match"},
		{"short authenticator data", func(p *softPasskey) Assertion {
			a := p.assert(t, hash[:])
			a.AuthenticatorData = base64.RawURLEncoding.EncodeToString(make([]byte, 36))
			return a
		}, "fewer than the 37"},
		{"padded base64", func(p *softPasskey) Assertion { a := p.assert(t, hash[:]); a.Signature += "=="; return a }, "not valid base64url"},
		{"oversized client data", func(p *softPasskey) Assertion {
			a := p.assert(t, hash[:])
			a.ClientDataJSON = strings.Repeat("A", 6000)
			return a
		}, "longer than"},
	}
	for _, c := range cases {
		p := newSoftPasskey(t)
		err := c.make(p).VerifyBy(p.ID(t), hash)
		if err == nil {
			t.Errorf("%s: the assertion verified", c.name)
			continue
		}
		if !strings.Contains(err.Error(), c.wants) {
			t.Errorf("%s: refused as %q, which does not say %q", c.name, err, c.wants)
		}
	}
}

func TestAnAssertionCarriesAsJSONWithItsThreePartsNamed(t *testing.T) {
	p := newSoftPasskey(t)
	hash := sha256.Sum256([]byte("r"))
	raw, err := json.Marshal(p.assert(t, hash[:]))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]string
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"authenticatorData", "clientDataJSON", "signature"} {
		if m[k] == "" {
			t.Errorf("the JSON of an assertion has no %q: %s", k, raw)
		}
	}
}
