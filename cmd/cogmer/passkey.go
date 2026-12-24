package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"strings"
)

// A user whose master key is a passkey (D-309, a user's master key is a passkey for
// their domain's site) is named by the passkey's P-256 public key and the domain the
// passkey belongs to, written p256:<point>@<domain> (D-368, a user's identifier names the
// domain their passkey belongs to), and each record the passkey signs carries a WebAuthn
// assertion whose challenge is the record's hash (D-330, a record the passkey signs is a
// WebAuthn assertion over the hash of its fields, its scheme among them). This file reads
// the identifier and checks an assertion; the records are in idrecords.go. cogmer's root
// keys are written p256:<point> with no domain, since the root's site is the program's own.

const p256Prefix = "p256:"

// The authenticator data's flags (WebAuthn Level 3, 6.1): the user was present, and
// the authenticator verified the user with a face, a fingerprint or a PIN.
const (
	flagUserPresent  = 0x01
	flagUserVerified = 0x04
)

// maxAssertionPart bounds each decoded part of an assertion, so that a record a
// colleague relays cannot make a receiver parse or hash an arbitrary amount. A
// browser's client data is a few hundred bytes and authenticator data with no
// attested credential is 37 bytes and its extensions.
const maxAssertionPart = 4096

var b64Strict = base64.RawURLEncoding.Strict()

// IsP256ID reports whether id is written as a P-256 key, without checking the key.
func IsP256ID(id string) bool { return strings.HasPrefix(id, p256Prefix) }

// CheckUserID reports whether id names a key a peer can be: the P-256 key of a passkey with its
// domain (D-309, a user's master key is a passkey for their domain's site), or an Ed25519 key, as a
// release before passkey identities named a peer by. Only a passkey user takes part with another
// machine (refuseColleagueWithoutPasskey).
func CheckUserID(id string) error {
	if IsP256ID(id) {
		_, _, err := UserKey(id)
		return err
	}
	_, err := PublicFromPeerID(id)
	return err
}

// keyBody is an identifier as written without the prefix that names its kind of key and
// without a passkey user's domain, which is the part that tells two keys apart: a user's, or a
// machine's or a task's Ed25519 key.
func keyBody(id string) string {
	if IsP256ID(id) {
		key, _, _ := strings.Cut(strings.TrimPrefix(id, p256Prefix), "@")
		return key
	}
	return strings.TrimPrefix(id, keyPrefix)
}

// splitUserID separates a passkey user's identifier into the key, written as a root key
// is, and the domain, refusing one with no domain or a domain that is not a host name in
// lower case.
func splitUserID(id string) (key, domain string, err error) {
	key, domain, ok := strings.Cut(id, "@")
	if !ok {
		return "", "", fmt.Errorf("passkey identifier %.24q names no domain", id)
	}
	if err := checkDomain(domain); err != nil {
		return "", "", fmt.Errorf("passkey identifier: %w", err)
	}
	return key, domain, nil
}

// UserIDFromPublic writes a passkey user: the key as P256IDFromPublic writes it, @, and the
// domain the passkey belongs to.
func UserIDFromPublic(pub *ecdsa.PublicKey, domain string) (string, error) {
	if err := checkDomain(domain); err != nil {
		return "", err
	}
	key, err := P256IDFromPublic(pub)
	if err != nil {
		return "", err
	}
	return key + "@" + domain, nil
}

// UserKey recovers the key and the domain a passkey user's identifier names, refusing an
// identifier that is not the one encoding of both, so that one key on one domain has one
// identifier.
func UserKey(id string) (*ecdsa.PublicKey, string, error) {
	key, domain, err := splitUserID(id)
	if err != nil {
		return nil, "", err
	}
	pub, err := P256FromID(key)
	if err != nil {
		return nil, "", err
	}
	return pub, domain, nil
}

// P256IDFromPublic writes pub as an identifier: the prefix and the 33-byte compressed
// point in base64url.
func P256IDFromPublic(pub *ecdsa.PublicKey) (string, error) {
	raw, err := pub.Bytes()
	if err != nil {
		return "", err
	}
	if pub.Curve != elliptic.P256() || len(raw) != 65 {
		return "", errors.New("the key is not on P-256")
	}
	comp := make([]byte, 33)
	comp[0] = 0x02 | raw[64]&1
	copy(comp[1:], raw[1:33])
	return p256Prefix + b64Strict.EncodeToString(comp), nil
}

// P256FromID recovers the key an identifier names. An identifier that does not
// decode to a point on the curve, or that decodes but is not the one encoding of
// its point, is refused, so that one key has one identifier.
func P256FromID(id string) (*ecdsa.PublicKey, error) {
	if strings.Contains(id, "@") {
		return nil, errors.New("a P-256 key with a domain is a user, read with UserKey")
	}
	if !IsP256ID(id) {
		return nil, fmt.Errorf("identifier %.16q is not a P-256 key (no %q prefix)", id, p256Prefix)
	}
	raw, err := b64Strict.DecodeString(strings.TrimPrefix(id, p256Prefix))
	if err != nil {
		return nil, fmt.Errorf("P-256 identifier is not valid base64url: %w", err)
	}
	if len(raw) != 33 {
		return nil, fmt.Errorf("P-256 identifier is %d bytes, want 33", len(raw))
	}
	x, y := elliptic.UnmarshalCompressed(elliptic.P256(), raw)
	if x == nil {
		return nil, errors.New("P-256 identifier is not a point on the curve")
	}
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), uncompressed(x, y))
	if err != nil {
		return nil, fmt.Errorf("P-256 identifier: %w", err)
	}
	if again, err := P256IDFromPublic(pub); err != nil || again != id {
		return nil, errors.New("P-256 identifier is not written in its one encoding")
	}
	return pub, nil
}

func uncompressed(x, y *big.Int) []byte {
	b := make([]byte, 65)
	b[0] = 4
	x.FillBytes(b[1:33])
	y.FillBytes(b[33:])
	return b
}

// Assertion is a WebAuthn assertion as a browser returns it, each part in base64url.
// The credential's identifier and the user handle are not carried: the key the record
// names is what a receiver checks the signature against.
type Assertion struct {
	AuthenticatorData string `json:"authenticatorData"`
	ClientDataJSON    string `json:"clientDataJSON"`
	Signature         string `json:"signature"`
	// FirstRun is the record the passkey signed when it signed this record with others in a
	// user's first run, which names this record's hash (D-397), and nil otherwise.
	FirstRun *FirstRun `json:"firstRun,omitempty"`
	// Restore is the record the passkey signed when it signed a restored machine's custody record
	// with the retirement of its old key, which names this record's hash (D-397), and nil otherwise.
	Restore *RestoreRecord `json:"restore,omitempty"`
	// Approval is the record the passkey signed when it approved a cloud task and signed in the
	// browser that approved it, which names this certificate's hash (D-460, one passkey tap approves
	// a cloud task and signs in the browser that approves it), and nil otherwise.
	Approval *TaskApproval `json:"approval,omitempty"`
}

// clientData is what a receiver reads of the client data. Every other member, such
// as a browser's note that more may be added, is ignored.
type clientData struct {
	Type        string  `json:"type"`
	Challenge   string  `json:"challenge"`
	Origin      string  `json:"origin"`
	CrossOrigin *bool   `json:"crossOrigin"`
	TopOrigin   *string `json:"topOrigin"`
}

// parseClientData reads client data as the signing page reads it: a JSON object whose member
// names are matched exactly, in which no name appears twice, so that no client data reads as one
// record to the daemon and as another to the page. A browser writes each member once, in the
// case WebAuthn gives it.
func parseClientData(cdj []byte) (clientData, error) {
	var cd clientData
	bad := func(why string) (clientData, error) {
		return clientData{}, fmt.Errorf("assertion client data is not a JSON object: %s", why)
	}
	dec := json.NewDecoder(bytes.NewReader(cdj))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return bad("it does not start with an object")
	}
	seen := map[string]bool{}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return bad(err.Error())
		}
		name, ok := t.(string)
		if !ok {
			return bad("a member has no name")
		}
		if seen[name] {
			return bad(fmt.Sprintf("it names %.32q twice", name))
		}
		seen[name] = true
		var target any
		switch name {
		case "type":
			target = &cd.Type
		case "challenge":
			target = &cd.Challenge
		case "origin":
			target = &cd.Origin
		case "crossOrigin":
			target = &cd.CrossOrigin
		case "topOrigin":
			target = &cd.TopOrigin
		default:
			target = new(json.RawMessage)
		}
		if err := dec.Decode(target); err != nil {
			return bad(fmt.Sprintf("member %.32q: %v", name, err))
		}
	}
	if t, err := dec.Token(); err != nil || t != json.Delim('}') {
		return bad("the object does not end")
	}
	if _, err := dec.Token(); err != io.EOF {
		return bad("something follows the object")
	}
	return cd, nil
}

func decodePart(name, s string) ([]byte, error) {
	if len(s) > b64Strict.EncodedLen(maxAssertionPart) {
		return nil, fmt.Errorf("assertion %s is longer than %d bytes", name, maxAssertionPart)
	}
	raw, err := b64Strict.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("assertion %s is not valid base64url: %w", name, err)
	}
	return raw, nil
}

// relyingParty is the site an assertion's authenticator data names and the one page
// whose assertions count for it.
type relyingParty struct{ site, origin string }

// userParty is where the passkeys of domain sign: the domain is the site, and the pages at
// https://sign.<domain> are the one origin whose assertions a receiver counts. A page on any other
// name under the site, the domain itself among them, can ask for the same passkey, so the origin is
// what limits the records that count to the ones the signing pages chose (D-330, a record the
// passkey signs is a WebAuthn assertion over the hash of its fields; D-411, a passkey's assertion
// counts only when made at sign.<domain>).
func userParty(domain string) relyingParty {
	return relyingParty{site: domain, origin: signBase(domain)}
}

// signBase is the origin of domain's signing pages, which every record its users' passkeys sign
// is signed at.
func signBase(domain string) string { return "https://sign." + domain }

// VerifyBy checks that the passkey of user, whose identifier names its key and its domain,
// signed hash on its domain's signing page, with the user verified (D-330, D-368). The
// signature counter is not read: a synced passkey reports 0, and no receiver sees every
// assertion a passkey gives.
func (a Assertion) VerifyBy(user string, hash [32]byte) error {
	return a.VerifyIn(user, hash, slotNone)
}

// VerifyIn is VerifyBy for a record that a first run may sign, in slot, the first-run record's
// field for the record's kind.
func (a Assertion) VerifyIn(user string, hash [32]byte, slot firstRunSlot) error {
	pub, domain, err := UserKey(user)
	if err != nil {
		return err
	}
	over, err := a.signedOver(hash, slot)
	if err != nil {
		return err
	}
	return a.verifyFor(userParty(domain), pub, over)
}

// verifyFor is VerifyOver for the relying party rp, which is the user's passkey or
// cogmer's root (D-361, cogmer's root is an AWS KMS key and a security key kept
// offline, either of which signs), so that both are checked by one verifier.
func (a Assertion) verifyFor(rp relyingParty, pub *ecdsa.PublicKey, hash [32]byte) error {
	authData, err := decodePart("authenticator data", a.AuthenticatorData)
	if err != nil {
		return err
	}
	cdj, err := decodePart("client data", a.ClientDataJSON)
	if err != nil {
		return err
	}
	sig, err := decodePart("signature", a.Signature)
	if err != nil {
		return err
	}
	if len(authData) < 37 {
		return fmt.Errorf("assertion authenticator data is %d bytes, fewer than the 37 every assertion has", len(authData))
	}
	site := sha256.Sum256([]byte(rp.site))
	if !bytes.Equal(authData[:32], site[:]) {
		return fmt.Errorf("assertion is for a site other than %s", rp.site)
	}
	flags := authData[32]
	if flags&flagUserPresent == 0 {
		return errors.New("assertion says the user was not present")
	}
	if flags&flagUserVerified == 0 {
		return errors.New("assertion says the authenticator did not verify the user")
	}
	cd, err := parseClientData(cdj)
	if err != nil {
		return err
	}
	if cd.Type != "webauthn.get" {
		return fmt.Errorf("assertion client data type is %.32q, not webauthn.get", cd.Type)
	}
	if cd.Challenge != b64Strict.EncodeToString(hash[:]) {
		return errors.New("assertion challenge is not the record's hash")
	}
	if cd.Origin != rp.origin {
		return fmt.Errorf("assertion was made on %.64q, not on %s", cd.Origin, rp.origin)
	}
	if cd.CrossOrigin != nil && *cd.CrossOrigin {
		return errors.New("assertion was made in a frame of another site")
	}
	if cd.TopOrigin != nil {
		return errors.New("assertion was made in a frame of another site")
	}
	cdHash := sha256.Sum256(cdj)
	signed := sha256.Sum256(append(append([]byte{}, authData...), cdHash[:]...))
	if !ecdsa.VerifyASN1(pub, signed[:], sig) {
		return errors.New("assertion signature does not match the passkey the record names")
	}
	return nil
}
