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
	"math/big"
	"strings"
)

// A user whose master key is a passkey (D-309, a user's master key is a passkey for
// their domain's site) is named by the passkey's P-256 public key, and each record the
// passkey signs carries a WebAuthn assertion whose challenge is the record's hash
// (D-330, a record the passkey signs is a WebAuthn assertion over the hash of its
// fields, its scheme among them). This file reads the identifier and checks an
// assertion; the records are in idrecords.go.

// passkeySite is the WebAuthn relying party every passkey of a user belongs to, and
// passkeyOrigin the one page whose assertions a receiver counts. A page on any other
// name under the site can ask for the same passkey, so the origin is what limits the
// records that count to the ones the signing page chose.
const (
	passkeySite   = "cogmer.ai"
	passkeyOrigin = "https://cogmer.ai"
	p256Prefix    = "p256:"
)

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

// CheckUserID reports whether id names a key a user can be: an Ed25519 master key, or
// the P-256 key of a passkey (D-309, a user's master key is a passkey for their
// domain's site). A machine, a shared key, a cloud key and a session key are only ever
// Ed25519, and are read with PublicFromPeerID.
func CheckUserID(id string) error {
	if IsP256ID(id) {
		_, err := P256FromID(id)
		return err
	}
	_, err := PublicFromPeerID(id)
	return err
}

// keyBody is an identifier as written without the prefix that names its kind of key.
func keyBody(id string) string {
	if IsP256ID(id) {
		return strings.TrimPrefix(id, p256Prefix)
	}
	return strings.TrimPrefix(id, keyPrefix)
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

// userParty is where a user's passkey signs (D-309, a user's master key is a passkey for
// their domain's site).
var userParty = relyingParty{site: passkeySite, origin: passkeyOrigin}

// VerifyOver checks that the passkey whose key is pub signed hash on the signing page,
// with the user verified (D-330). The signature counter is not read: a synced passkey
// reports 0, and no receiver sees every assertion a passkey gives.
func (a Assertion) VerifyOver(pub *ecdsa.PublicKey, hash [32]byte) error {
	return a.verifyFor(userParty, pub, hash)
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
	var cd clientData
	if err := json.Unmarshal(cdj, &cd); err != nil {
		return fmt.Errorf("assertion client data is not a JSON object: %w", err)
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
