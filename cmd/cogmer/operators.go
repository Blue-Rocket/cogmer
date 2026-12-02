package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// --- operators: who may run a hosted machine, and how every daemon knows ---
//
// cogmer's root, an AWS KMS key with a security key kept offline as its backup,
// signs each operator's certificate and the list of revoked operator keys (D-361,
// cogmer's root is an AWS KMS key and a security key kept offline, either of which
// signs). An operator's key certifies each machine
// it hosts (D-357, a hosted machine is marked by a certificate from its operator's
// key), and the machine carries both
// certificates in its chain. Every record the root signs carries its scheme among the
// bytes signed and a WebAuthn assertion over its hash, as a record the user's passkey
// signs does (D-330, a record the passkey signs is a WebAuthn assertion over the hash of
// its fields, its scheme among them).

// rootParty is the relying party the root's two keys sign for: the security key's
// credential belongs to it, and the KMS key's signing tool writes the authenticator data
// and client data a security key would give for it. No user's passkey belongs to it, so
// no assertion a user gives can pass as the root's.
var rootParty = relyingParty{site: "root.cogmer.ai", origin: "https://root.cogmer.ai"}

// rootKeys are the public keys of cogmer's root, each written as p256: and its point with
// no domain, since the root is not a user, and a record either one signs counts: the AWS
// KMS key, which does the routine signing, and the security key that backs it up, both made
// on 2026-12-01. A test sets it to keys of its own.
var rootKeys = []string{"p256:AnnOKlPCSGGNEV_N-d1Krp7gWMfoYrHrQTC8SJfk7TQG", "p256:Atb_kLbJEXrjMc9bnNS2-C9rr9U8OMVC09QsrJ1wzHSU"}

// testRootKeys are root keys a test adds beside cogmer's: a build with the testroot tag, which
// only the container tests make, and the tests of this package. A release adds none.
var testRootKeys []string

// The schemes of the records the root and an operator sign. A change to any of their
// fields is a new scheme beside these (D-058, signature schemes are kept, never
// replaced).
const (
	operatorCertScheme = 1
	hostedCertScheme   = 1
	revocationsScheme  = 1
)

// maxOperatorName bounds what a colleague's view shows of an operator, and maxRevoked
// the keys one list may name.
const (
	maxOperatorName = 64
	maxRevoked      = 10000
	// maxStatement bounds an operator's statement of where it departs from cogmer's
	// commitments, which every colleague of its users is shown.
	maxStatement = 4096
)

// OperatorCert is the root's certificate of an operator: the name a colleague is shown,
// the key that certifies the machines it hosts, the domain that identifies the operator,
// under which its users' passkeys and its machines' public names fall, and when the
// certificate counts (D-356, the root certifies an operator's domain, name and key for a
// period).
type OperatorCert struct {
	Scheme    int    `json:"scheme"`
	Root      string `json:"root"`
	Name      string `json:"name"`
	Key       string `json:"key"`
	Domain    string `json:"domain"`
	NotBefore string `json:"notBefore"`
	NotAfter  string `json:"notAfter"`
	// Statement is where the operator departs from cogmer's commitments, in its own words,
	// and empty when it departs from none. The root signs it with the rest, so an operator
	// changes it only with a new certificate (D-380, an operator's certificate carries its
	// statement of where it departs from cogmer's commitments, which its users' colleagues
	// are shown).
	Statement string     `json:"statement,omitempty"`
	Assertion *Assertion `json:"assertion,omitempty"`
}

// HostedCert is an operator key's certificate that a machine of a user is one it hosts,
// at a public name, naming the operator by its domain (D-357, a hosted machine is marked
// by a certificate from its operator's key).
type HostedCert struct {
	Scheme     int    `json:"scheme"`
	Operator   string `json:"operator"` // the operator's domain
	User       string `json:"user"`
	Machine    string `json:"machine"`
	PublicName string `json:"publicName"`
	Signature  string `json:"signature"`
}

// Hosting is what a hosted machine's chain carries: its operator's certificate and the
// certificate the operator's key gave the machine.
type Hosting struct {
	Operator OperatorCert `json:"operator"`
	Machine  HostedCert   `json:"machine"`
}

// HostedLink is what a verified chain says of the operator that hosts its machine.
type HostedLink struct {
	OperatorName string
	OperatorKey  string
	// Domain is the domain the operator's certificate names, under which its machines'
	// public names fall and at whose wake host they are woken (D-350, a sender wakes a
	// hosted machine before a request that must reach it, and never before a poll).
	Domain     string
	PublicName string
	NotBefore  time.Time
	NotAfter   time.Time
}

// RevocationList is the root's list of operator keys that count for nothing (D-358, the
// root signs a numbered list of revoked operator keys, which every daemon fetches daily
// and takes only when newer). The keys are sorted and distinct, so that one list has
// one encoding.
type RevocationList struct {
	Scheme    int        `json:"scheme"`
	Root      string     `json:"root"`
	Version   uint64     `json:"version"`
	Issued    string     `json:"issued"`
	Revoked   []string   `json:"revoked"`
	Assertion *Assertion `json:"assertion,omitempty"`
}

func (c OperatorCert) signingBytes() ([]byte, error) {
	switch c.Scheme {
	case operatorCertScheme:
		var b idBytes
		b.str(protocolNamespace + "/operator-cert/v1")
		b.num(uint64(c.Scheme))
		b.str(c.Root)
		b.str(c.Name)
		b.str(c.Key)
		b.str(c.Domain)
		b.str(c.NotBefore)
		b.str(c.NotAfter)
		b.str(c.Statement)
		return b, nil
	default:
		return nil, unknownScheme(fmt.Sprintf("operator certificate of %.64q", c.Domain), c.Scheme)
	}
}

// Hash is the record's hash, which is the challenge of the root's assertion.
func (c OperatorCert) Hash() [32]byte { return recordHash(c.signingBytes()) }

// rootKey finds the root key a record names among the program's.
func rootKey(id string) error {
	for _, k := range append(append([]string{}, rootKeys...), testRootKeys...) {
		if k == id {
			_, err := P256FromID(id)
			return err
		}
	}
	return fmt.Errorf("%.24s is not one of cogmer's root keys", id)
}

// verifyByRoot checks that root, one of the program's root keys, signed msg's hash on
// the root's page with its user verified.
func verifyByRoot(root string, a *Assertion, msg []byte) error {
	if err := rootKey(root); err != nil {
		return err
	}
	if a == nil {
		return errors.New("it carries no signature of the root")
	}
	if a.FirstRun != nil {
		return errors.New("the root signs no first-run record")
	}
	pub, _ := P256FromID(root)
	return a.verifyFor(rootParty, pub, sha256.Sum256(msg))
}

// parseCertTime reads a time a certificate names, which is RFC 3339 in UTC to the
// second, so that every receiver reads the same instant from the same bytes.
func parseCertTime(what, s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil || t.UTC().Format(time.RFC3339) != s {
		return time.Time{}, fmt.Errorf("%s %.32q is not RFC 3339 in UTC to the second", what, s)
	}
	return t, nil
}

func checkOperatorName(name string) error {
	if strings.TrimSpace(name) == "" || len(name) > maxOperatorName {
		return fmt.Errorf("operator name is empty or longer than %d bytes", maxOperatorName)
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f || r == '�' {
			return errors.New("operator name holds a control character or is not UTF-8")
		}
	}
	return nil
}

// Verify checks the certificate's fields and the root's signature, and reads no clock,
// so that an event a hosted machine signed verifies after its operator's certificate
// ends; a live act also calls LiveAt.
func (c OperatorCert) Verify() error {
	msg, err := c.signingBytes()
	if err != nil {
		return err
	}
	if err := checkOperatorName(c.Name); err != nil {
		return err
	}
	if _, err := PublicFromPeerID(c.Key); err != nil {
		return fmt.Errorf("operator key: %w", err)
	}
	if err := checkPublicName(c.Domain); err != nil {
		return fmt.Errorf("operator domain: %w", err)
	}
	from, err := parseCertTime("start", c.NotBefore)
	if err != nil {
		return err
	}
	until, err := parseCertTime("end", c.NotAfter)
	if err != nil {
		return err
	}
	if !from.Before(until) {
		return errors.New("operator certificate ends before it starts")
	}
	if err := checkStatement(c.Statement); err != nil {
		return err
	}
	if err := verifyByRoot(c.Root, c.Assertion, msg); err != nil {
		return fmt.Errorf("operator certificate of %.64q: %w", c.Domain, err)
	}
	return nil
}

func (c HostedCert) signingBytes() ([]byte, error) {
	switch c.Scheme {
	case hostedCertScheme:
		var b idBytes
		b.str(protocolNamespace + "/hosted-machine/v1")
		b.str(c.Operator)
		b.str(c.User)
		b.str(c.Machine)
		b.str(c.PublicName)
		return b, nil
	default:
		return nil, unknownScheme(fmt.Sprintf("hosted-machine certificate %.32q", c.PublicName), c.Scheme)
	}
}

func (c HostedCert) Hash() [32]byte { return recordHash(c.signingBytes()) }

// CertifyHosted has an operator's key certify that it hosts machine for user at
// publicName, naming the operator by its domain.
func CertifyHosted(operatorKey ed25519.PrivateKey, operator, user string, machine ed25519.PublicKey, publicName string) HostedCert {
	c := HostedCert{Scheme: hostedCertScheme, Operator: operator, User: user,
		Machine: PeerIDFromPublic(machine), PublicName: publicName}
	msg, _ := c.signingBytes()
	c.Signature = signID(operatorKey, msg)
	return c
}

// checkPublicName accepts a host name as DNS writes it, in lower case, with at least
// two labels.
func checkPublicName(name string) error {
	if len(name) > 253 || !strings.Contains(name, ".") {
		return fmt.Errorf("public name %.64q is not a host name", name)
	}
	for _, label := range strings.Split(name, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return fmt.Errorf("public name %.64q is not a host name", name)
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return fmt.Errorf("public name %.64q is not a host name in lower case", name)
			}
		}
	}
	return nil
}

// Hash names this pair of certificates, for a store that keeps each pair once.
func (h Hosting) Hash() [32]byte {
	op, mc := h.Operator.Hash(), h.Machine.Hash()
	return sha256.Sum256(append(op[:], mc[:]...))
}

// Verify checks that the root certified the operator, that the operator's key
// certified machine as one it hosts for user, that both certificates name the same
// operator's domain, and that user is a passkey user of that domain, since an operator
// hosts machines only for its own domain's users and a recovery-phrase user belongs to no
// domain (D-357, a hosted machine is marked by a certificate from its operator's key). It reads no clock and no revocation list, which
// are a live act's questions.
func (h Hosting) Verify(user, machine string) (HostedLink, error) {
	op, mc := h.Operator, h.Machine
	if err := op.Verify(); err != nil {
		return HostedLink{}, err
	}
	msg, err := mc.signingBytes()
	if err != nil {
		return HostedLink{}, err
	}
	if mc.Operator != op.Domain {
		return HostedLink{}, fmt.Errorf("hosted-machine certificate is from the operator of %.64q and the operator certificate is for %.64q", mc.Operator, op.Domain)
	}
	if mc.User != user {
		return HostedLink{}, errors.New("hosted-machine certificate is for another user")
	}
	if !IsP256ID(user) {
		return HostedLink{}, errors.New("no operator hosts a machine for a user whose master key comes from a recovery phrase, which belongs to no domain")
	}
	if _, domain, err := splitUserID(user); err != nil || domain != op.Domain {
		return HostedLink{}, fmt.Errorf("the operator of %s hosts machines only for its own users, and %.48s is not one", op.Domain, user)
	}
	if mc.Machine != machine {
		return HostedLink{}, errors.New("hosted-machine certificate is for another machine")
	}
	if err := checkPublicName(mc.PublicName); err != nil {
		return HostedLink{}, err
	}
	if !strings.HasSuffix(mc.PublicName, "."+op.Domain) {
		return HostedLink{}, fmt.Errorf("public name %.64q is not under %s, its operator's domain", mc.PublicName, op.Domain)
	}
	key, _ := PublicFromPeerID(op.Key)
	if err := checkID(key, msg, mc.Signature, fmt.Sprintf("the key of the operator of %.64q", op.Domain)); err != nil {
		return HostedLink{}, fmt.Errorf("hosted-machine certificate: %w", err)
	}
	from, _ := parseCertTime("start", op.NotBefore)
	until, _ := parseCertTime("end", op.NotAfter)
	return HostedLink{OperatorName: op.Name, OperatorKey: op.Key,
		Domain: op.Domain, PublicName: mc.PublicName, NotBefore: from, NotAfter: until}, nil
}

// LiveAt refuses a hosted machine whose operator's certificate has not started or has
// ended, for a connection, a sync request or a verification step.
func (l HostedLink) LiveAt(now time.Time) error {
	if now.Before(l.NotBefore) {
		return fmt.Errorf("the certificate of its operator %s starts at %s", l.OperatorName, l.NotBefore.Format(time.RFC3339))
	}
	if !now.Before(l.NotAfter) {
		return fmt.Errorf("the certificate of its operator %s ended at %s", l.OperatorName, l.NotAfter.Format(time.RFC3339))
	}
	return nil
}

// maxRevocationsVersion bounds a list's version, so that a version always follows it.
const maxRevocationsVersion = uint64(1) << 62

func (l RevocationList) signingBytes() ([]byte, error) {
	switch l.Scheme {
	case revocationsScheme:
		var b idBytes
		b.str(protocolNamespace + "/operator-revocations/v1")
		b.num(uint64(l.Scheme))
		b.str(l.Root)
		b.num(l.Version)
		b.str(l.Issued)
		b.num(uint64(len(l.Revoked)))
		for _, k := range l.Revoked {
			b.str(k)
		}
		return b, nil
	default:
		return nil, unknownScheme("operator revocation list", l.Scheme)
	}
}

func (l RevocationList) Hash() [32]byte { return recordHash(l.signingBytes()) }

// Verify checks the list's fields and the root's signature.
func (l RevocationList) Verify() error {
	msg, err := l.signingBytes()
	if err != nil {
		return err
	}
	if l.Version == 0 || l.Version >= maxRevocationsVersion {
		return fmt.Errorf("revocation list version %d is outside 1 to %d", l.Version, maxRevocationsVersion-1)
	}
	if _, err := parseCertTime("issue date", l.Issued); err != nil {
		return err
	}
	if len(l.Revoked) > maxRevoked {
		return fmt.Errorf("revocation list names %d keys, more than %d", len(l.Revoked), maxRevoked)
	}
	for i, k := range l.Revoked {
		if _, err := PublicFromPeerID(k); err != nil {
			return fmt.Errorf("revoked key: %w", err)
		}
		if i > 0 && l.Revoked[i-1] >= k {
			return errors.New("revocation list keys are not sorted and distinct")
		}
	}
	if err := verifyByRoot(l.Root, l.Assertion, msg); err != nil {
		return fmt.Errorf("revocation list version %d: %w", l.Version, err)
	}
	return nil
}

// Revokes reports whether the list names an operator key.
func (l RevocationList) Revokes(key string) bool {
	for _, k := range l.Revoked {
		if k == key {
			return true
		}
	}
	return false
}

// checkStatement refuses an operator's statement longer than maxStatement bytes, not UTF-8,
// or holding a control character other than a line break, since every colleague of the
// operator's users is shown it as text.
func checkStatement(s string) error {
	if len(s) > maxStatement {
		return fmt.Errorf("operator statement is longer than %d bytes", maxStatement)
	}
	if !utf8.ValidString(s) {
		return errors.New("operator statement is not UTF-8")
	}
	for _, r := range s {
		if r != '\n' && unicode.IsControl(r) {
			return errors.New("operator statement holds a control character")
		}
	}
	return nil
}
