package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"time"
)

// The records that let a machine speak for a user (D-219, a user is a master key
// that certifies machines through a shared key). The master key certifies a
// shared key, and the shared key certifies each machine's key.
//
// Each record is signed over length-prefixed fields behind a purpose tag, as an
// event is (D-152, events are signed at origin over length-prefixed fields), so
// no boundary can move and no record's signature can pass as another kind's.
// Each carries its scheme outside the signature and is verified under that
// scheme, never under the current one (D-058, signature schemes are kept, never
// replaced): these records travel with events that colleagues hold and relay, and
// none of them can be re-signed once the key that made it is gone.

const KindMachine = "machine"

// idRecordScheme is the scheme every record below is signed under now. A change
// to the fields of any of them is a new scheme beside this one.
const idRecordScheme = 1

// The records the user's passkey signs (D-309, a user's master key is a passkey for their
// domain's site), each with its scheme among the bytes signed and a WebAuthn assertion
// over its hash in place of an Ed25519 signature (D-330, a record the passkey signs is a
// WebAuthn assertion over the hash of its fields, its scheme among them). A shared-key
// certificate under passkeySharedScheme names the certificate before it, so that its
// version is the length of its chain (D-310, a shared key's version is the length of the
// chain of certificates that leads to it). A removal notice is under removalScheme.
const (
	passkeySharedScheme = 2
	removalScheme       = 13
)

type SharedKeyCert struct {
	Scheme    int    `json:"scheme"`
	User      string `json:"user"`
	Version   uint64 `json:"version"`
	SharedKey string `json:"sharedKey"`
	Signature string `json:"signature"`
	// Previous is the hash of the certificate before this one in base64url, and
	// Disowns the hash of the first of the certificates before it that the user did not
	// make, which disowns that one and every one after it before this one (D-314, a user
	// can disown a shared key they did not make), each empty when there is none.
	// Only a certificate the passkey signs has them, or the assertion.
	Previous  string     `json:"previous,omitempty"`
	Disowns   string     `json:"disowns,omitempty"`
	Assertion *Assertion `json:"assertion,omitempty"`
}

type MachineCert struct {
	Scheme        int    `json:"scheme"`
	User          string `json:"user"`
	SharedVersion uint64 `json:"sharedVersion"`
	Machine       string `json:"machine"`
	Kind          string `json:"kind"`
	Name          string `json:"name"`
	Serial        uint64 `json:"serial"`
	Signature     string `json:"signature"`
}

// Removal is a removal notice, which the user's passkey signs under scheme 13 (D-220, a
// removal is a notice, and each room's cutoff is an event the user's machines post). It names
// the removed machine, whether someone other than the user could still use it, whether the
// user chose cutoffs on the removal page and, if so, the machine that served the page, and
// whether it retires a restored machine's old key, which leaves every event the key signed
// counting (D-367, a machine restored from a copy taken while it ran is given a new key, and
// its old key is retired with every event it signed still counting). It names no room and no
// cutoff.
type Removal struct {
	Scheme       int        `json:"scheme"`
	User         string     `json:"user"`
	Machine      string     `json:"machine"`
	OthersCanUse bool       `json:"othersCanUse"`
	ChoseCutoffs bool       `json:"choseCutoffs"`
	ServedBy     string     `json:"servedBy,omitempty"`
	Retirement   bool       `json:"retirement"`
	Assertion    *Assertion `json:"assertion,omitempty"`
}

// Chain is what a key sends to show that it speaks for a user.
//
// Hosting is present only for a machine an operator hosts, and carries the operator's
// certificate and the one the operator's key gave the machine (D-357, a hosted machine
// is marked by a certificate from its operator's key). It is not signed with the event, so a relay can drop it and a
// receiver then takes the machine for one its user runs.
//
// Stamp is a passkey user's stamp from cogmer's stamp service (D-370, a passkey user counts only
// with a stamp from cogmer's stamp service, which stamps only for a domain the root certifies),
// which a receiver that holds none for the user needs before a live act. It is not signed with
// the event either, and a receiver keeps it once it verifies.
type Chain struct {
	Shared  SharedKeyCert `json:"shared"`
	Machine MachineCert   `json:"machine"`
	Hosting *Hosting      `json:"hosting,omitempty"`
	Stamp   *UserStamp    `json:"stamp,omitempty"`
	// Custody is the passkey user's word on where the machine runs (D-373, the user's
	// passkey attests where each of their machines runs), which a receiver needs before a
	// live act from a passkey user's machine.
	Custody *MachineCustody `json:"custody,omitempty"`
	// Domain is the root's certificate of a passkey user's domain, carried so that a
	// colleague is shown the operator's statement of where it departs from cogmer's
	// commitments (D-380). It counts for nothing else, and no receiver refuses a chain for
	// lacking it.
	Domain *OperatorCert `json:"domain,omitempty"`
	// Joins are a passkey user's cloud session's records, each signed by the user's passkey,
	// that the session's key takes part in one room (D-381, a passkey user's cloud session takes
	// part in a room only with a record their passkey signs for that session and room), which a
	// receiver needs before an act of the session in that room.
	Joins []CloudJoin `json:"joins,omitempty"`
	// Task is the passkey's certificate of a cloud task's key, which carries no machine
	// certificate, and Renewal a later expiry a shared key gave it, with Shared the certificate of
	// that shared key. TaskUser is the user a task's chain speaks for, which the task's record
	// does not name and whose key its assertion verifies under (D-386, a cloud task is certified by one passkey assertion that also approves it for its first room; D-387, the user's machines renew a cloud
	// task's certificate for three days at a time, and a task none renews pauses its sharing).
	Task     *CloudTask   `json:"task,omitempty"`
	Renewal  *TaskRenewal `json:"renewal,omitempty"`
	TaskUser string       `json:"taskUser,omitempty"`
}

// IsTask reports whether the chain is a cloud task's, which its user's passkey approved.
func (c *Chain) IsTask() bool { return c != nil && c.Task != nil }

// UserID is the user the chain speaks for: its shared key's, or a task's that carries none.
func (c Chain) UserID() string {
	if c.IsTask() {
		return c.TaskUser
	}
	return c.Shared.User
}

// MachineName is the name the chain gives its machine: the one its custody record gives, which
// the passkey and the machine signed (D-445, a machine's certificate is the custody record its user's
// passkey signs), or else the one its certificate gives.
func (c Chain) MachineName() string {
	if c.Custody != nil && c.Custody.Machine == c.Machine.Machine && c.Custody.Name != "" {
		return c.Custody.Name
	}
	return c.Machine.Name
}

// ChainLink is what a verified chain says about the key at its end.
type ChainLink struct {
	User          string
	SharedVersion uint64
	Machine       string // the machine key certified by the shared key, or a task's key
	Kind          string
	Name          string
	Serial        uint64
	Signer        string // the key that signs
	Expires       string // a task's certificate's expiry, renewal included, empty otherwise
	// Hosted is the operator that hosts the machine, for a chain that carries one.
	Hosted *HostedLink
	// Stamped is whether the chain carries a stamp of its user, and StampKey the key that
	// stamped it.
	Stamped  bool
	StampKey string
	// Custody is the passkey's word on where the machine runs, for a chain that carries it.
	Custody *MachineCustody
	// TaskExpires is when a task's passkey certificate runs out, whatever a renewal says.
	TaskExpires string
}

// idBytes builds signing bytes in the encoding events use: a string is its
// 4-byte big-endian length and its bytes, a number 8 bytes big-endian.
type idBytes []byte

func (b *idBytes) str(s string) {
	*b = binary.BigEndian.AppendUint32(*b, uint32(len(s)))
	*b = append(*b, s...)
}

func (b *idBytes) num(n uint64) { *b = binary.BigEndian.AppendUint64(*b, n) }

// unknownScheme words a scheme this build cannot check as a version problem. The
// same refusal worded as a bad signature sends a person hunting an attacker when
// the answer is to install a newer build (D-058, signature schemes are kept,
// never replaced).
func unknownScheme(what string, scheme int) error {
	return fmt.Errorf("%s is signed under scheme v%d, which this build does not know; upgrade rather than discard it",
		what, scheme)
}

func signID(priv ed25519.PrivateKey, msg []byte) string {
	return base64.RawURLEncoding.EncodeToString(ed25519.Sign(priv, msg))
}

func checkID(pub ed25519.PublicKey, msg []byte, sig, whose string) error {
	raw, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil {
		return fmt.Errorf("signature is not valid base64url: %w", err)
	}
	if !ed25519.Verify(pub, msg, raw) {
		return fmt.Errorf("signature does not match %s", whose)
	}
	return nil
}

// recordHash is the identifier of a record in lists, fetches and acknowledgements.
// A record under a scheme this build does not know has no signing bytes here,
// and so the zero hash. Nothing may use a hash before the record has verified,
// since the zero hash is the lowest and would win every tie.
func recordHash(msg []byte, err error) [32]byte {
	if err != nil {
		return [32]byte{}
	}
	return sha256.Sum256(msg)
}

// CertifySharedKey has the master key vouch for a shared key of one version.
func CertifySharedKey(master ed25519.PrivateKey, version uint64, shared ed25519.PublicKey) SharedKeyCert {
	c := SharedKeyCert{
		Scheme:    idRecordScheme,
		User:      PeerIDFromPublic(master.Public().(ed25519.PublicKey)),
		Version:   version,
		SharedKey: PeerIDFromPublic(shared),
	}
	msg, _ := c.signingBytes()
	c.Signature = signID(master, msg)
	return c
}

func (c SharedKeyCert) signingBytes() ([]byte, error) {
	switch c.Scheme {
	case 1:
		var b idBytes
		b.str(protocolNamespace + "/shared-key-cert/v1")
		b.str(c.User)
		b.num(c.Version)
		b.str(c.SharedKey)
		return b, nil
	case passkeySharedScheme:
		prev, err := hashField("previous", c.Previous)
		if err != nil {
			return nil, err
		}
		disowns, err := hashField("disowns", c.Disowns)
		if err != nil {
			return nil, err
		}
		var b idBytes
		b.str(protocolNamespace + "/shared-key-cert/v2")
		b.num(passkeySharedScheme)
		b.str(c.User)
		b.num(c.Version)
		b.str(string(prev))
		b.str(string(disowns))
		b.str(c.SharedKey)
		return b, nil
	default:
		return nil, unknownScheme(fmt.Sprintf("shared-key certificate v%d", c.Version), c.Scheme)
	}
}

func (c SharedKeyCert) Hash() [32]byte { return recordHash(c.signingBytes()) }

// Verify checks the certificate against the master key its user names, which is
// the only key a shared-key certificate can be signed by.
// maxSharedVersion bounds a shared key's version. A new shared key takes a version
// one above every version its user's records hold, so a version at the top of its
// range would leave none to follow it, and one far above any a user reaches by
// certifying new keys is refused at verification.
const maxSharedVersion = uint64(1) << 62

func (c SharedKeyCert) Verify() error {
	msg, err := c.signingBytes()
	if err != nil {
		return err
	}
	if c.Scheme == passkeySharedScheme {
		return c.verifyPasskey(msg)
	}
	if c.Assertion != nil || c.Previous != "" || c.Disowns != "" {
		return errors.New("an Ed25519 shared-key certificate carries a field only a passkey's certificate has")
	}
	if c.Version == 0 {
		return errors.New("shared key version is 0; versions start at 1")
	}
	if c.Version >= maxSharedVersion {
		return fmt.Errorf("shared key version %d is at or above %d, so no version could follow it", c.Version, maxSharedVersion)
	}
	if _, err := PublicFromPeerID(c.SharedKey); err != nil {
		return fmt.Errorf("shared key: %w", err)
	}
	master, err := PublicFromPeerID(c.User)
	if err != nil {
		return fmt.Errorf("user: %w", err)
	}
	return checkID(master, msg, c.Signature, "the master key the certificate names")
}

// hashField reads a record's hash written in base64url, or an empty string for none.
func hashField(name, s string) ([]byte, error) {
	if s == "" {
		return nil, nil
	}
	raw, err := b64Strict.DecodeString(s)
	if err != nil || len(raw) != 32 {
		return nil, fmt.Errorf("%s is not a record's hash in base64url", name)
	}
	return raw, nil
}

// HashString writes a record's hash as a certificate names it.
func HashString(h [32]byte) string { return b64Strict.EncodeToString(h[:]) }

// NewPasskeySharedCert is the certificate of shared under the passkey user, following
// the certificate whose hash is previous, or first when previous is nil, and disowning
// the one whose hash is disowns when it is not nil. It carries no assertion: its Hash
// is the challenge the passkey signs, and the assertion it gives is set in Assertion.
func NewPasskeySharedCert(user string, previous *SharedKeyCert, disowns *[32]byte, shared ed25519.PublicKey) SharedKeyCert {
	c := SharedKeyCert{Scheme: passkeySharedScheme, User: user, Version: 1, SharedKey: PeerIDFromPublic(shared)}
	if previous != nil {
		c.Version = previous.Version + 1
		c.Previous = HashString(previous.Hash())
	}
	if disowns != nil {
		c.Disowns = HashString(*disowns)
	}
	return c
}

// verifyPasskey checks what a passkey's certificate says of itself: its shape, and
// that the passkey its user names signed it. Whether the certificate it follows exists
// and has the version before its own, and whether the one it disowns is before it in
// its chain, needs the user's other records, and Resolve decides it.
func (c SharedKeyCert) verifyPasskey(msg []byte) error {
	if c.Signature != "" {
		return errors.New("a passkey's shared-key certificate carries an Ed25519 signature")
	}
	if c.Assertion == nil {
		return errors.New("a passkey's shared-key certificate carries no assertion")
	}
	if c.Version == 0 {
		return errors.New("shared key version is 0; versions start at 1")
	}
	if c.Version >= maxSharedVersion {
		return fmt.Errorf("shared key version %d is at or above %d, so no version could follow it", c.Version, maxSharedVersion)
	}
	if (c.Version == 1) != (c.Previous == "") {
		return fmt.Errorf("shared-key certificate of version %d names %s certificate before it; only version 1 names none",
			c.Version, map[bool]string{true: "no", false: "a"}[c.Previous == ""])
	}
	if c.Disowns != "" && c.Previous == "" {
		return errors.New("the first shared-key certificate disowns a certificate, and none is before it")
	}
	if _, err := PublicFromPeerID(c.SharedKey); err != nil {
		return fmt.Errorf("shared key: %w", err)
	}
	if _, _, err := UserKey(c.User); err != nil {
		return fmt.Errorf("user: %w", err)
	}
	// Only the first certificate is signed in a first run.
	slot := slotNone
	if c.Version == 1 && c.Disowns == "" {
		slot = slotShared
	}
	if err := c.Assertion.VerifyIn(c.User, sha256.Sum256(msg), slot); err != nil {
		return fmt.Errorf("the user's passkey: %w", err)
	}
	return nil
}

// CertifyMachine has a shared key vouch for a machine's key. The version
// is the shared key's own, which the certificate names because it does not name
// the shared key: a receiver finds the key by its version.
func CertifyMachine(shared ed25519.PrivateKey, user string, version uint64,
	machine ed25519.PublicKey, kind, name string, serial uint64) MachineCert {
	c := MachineCert{
		Scheme:        idRecordScheme,
		User:          user,
		SharedVersion: version,
		Machine:       PeerIDFromPublic(machine),
		Kind:          kind,
		Name:          name,
		Serial:        serial,
	}
	msg, _ := c.signingBytes()
	c.Signature = signID(shared, msg)
	return c
}

func (c MachineCert) signingBytes() ([]byte, error) {
	switch c.Scheme {
	case 1:
		var b idBytes
		b.str(protocolNamespace + "/machine-cert/v1")
		b.str(c.User)
		b.num(c.SharedVersion)
		b.str(c.Machine)
		b.str(c.Kind)
		b.str(c.Name)
		b.num(c.Serial)
		return b, nil
	default:
		return nil, unknownScheme(fmt.Sprintf("machine certificate %q", c.Name), c.Scheme)
	}
}

func (c MachineCert) Hash() [32]byte { return recordHash(c.signingBytes()) }

func (c MachineCert) VerifyBy(shared ed25519.PublicKey) error {
	msg, err := c.signingBytes()
	if err != nil {
		return err
	}
	if c.SharedVersion == 0 {
		return errors.New("shared key version is 0; versions start at 1")
	}
	if c.SharedVersion >= maxSharedVersion {
		return fmt.Errorf("shared key version %d is at or above %d, so no version could follow it", c.SharedVersion, maxSharedVersion)
	}
	if c.Kind != KindMachine {
		return fmt.Errorf("kind %.16q is not %q", c.Kind, KindMachine)
	}
	if _, err := PublicFromPeerID(c.Machine); err != nil {
		return fmt.Errorf("machine key: %w", err)
	}
	return checkID(shared, msg, c.Signature, fmt.Sprintf("the shared key of version %d", c.SharedVersion))
}

// NewRemoval is the notice that removes machine from user's machines, with no assertion yet:
// its Hash is the challenge the passkey signs. othersCanUse says whether someone other than
// the user could still use the machine. No cutoff is chosen on a removal page here, so the
// notice says so and names no machine that served one.
func NewRemoval(user, machine string, othersCanUse bool) (Removal, error) {
	r := Removal{Scheme: removalScheme, User: user, Machine: machine, OthersCanUse: othersCanUse}
	return r, r.checkShape()
}

// NewRetirement is the notice that retires machine, a restored machine's old key, for which no
// cutoff is posted and every event it signed counts (D-367). The operator restores a machine in
// its own custody, so the notice says that nobody other than the user could still use it.
func NewRetirement(user, machine string) (Removal, error) {
	r := Removal{Scheme: removalScheme, User: user, Machine: machine, Retirement: true}
	return r, r.checkShape()
}

// Retires reports whether r is a retirement, which leaves every event of its machine counting.
func (r Removal) Retires() bool { return r.Retirement }

// checkShape refuses a notice whose meaning is ambiguous before its assertion is worth checking:
// one that names the machine that served the page without saying the user chose cutoffs there,
// or says so without naming it, and a retirement that says someone else could use the machine or
// that the user chose cutoffs, since no page asks either of a retirement (D-367).
func (r Removal) checkShape() error {
	if _, _, err := UserKey(r.User); err != nil {
		return fmt.Errorf("user: %w", err)
	}
	if _, err := PublicFromPeerID(r.Machine); err != nil {
		return fmt.Errorf("removed machine: %w", err)
	}
	if r.ChoseCutoffs != (r.ServedBy != "") {
		return errors.New("a removal notice names the machine that served its page exactly when the user chose cutoffs there")
	}
	if r.ServedBy != "" {
		if _, err := PublicFromPeerID(r.ServedBy); err != nil {
			return fmt.Errorf("the machine that served the removal page: %w", err)
		}
	}
	if r.Retirement && (r.OthersCanUse || r.ChoseCutoffs) {
		return errors.New("a retirement says that someone other than the user could use the machine, or that the user chose cutoffs, which no page asks of a retirement")
	}
	return nil
}

// flag is a yes or no among the bytes a record signs, as the number 1 or 0.
func (b *idBytes) flag(v bool) {
	if v {
		b.num(1)
		return
	}
	b.num(0)
}

func (r Removal) signingBytes() ([]byte, error) {
	if r.Scheme != removalScheme {
		return nil, unknownScheme("removal notice", r.Scheme)
	}
	var b idBytes
	b.str(protocolNamespace + "/removal-notice/v13")
	b.num(removalScheme)
	b.str(r.User)
	b.str(r.Machine)
	b.flag(r.OthersCanUse)
	b.flag(r.ChoseCutoffs)
	b.str(r.ServedBy)
	b.flag(r.Retirement)
	return b, nil
}

func (r Removal) Hash() [32]byte { return recordHash(r.signingBytes()) }

// Verify checks the notice's shape and that the passkey of the user it names signed it: over
// its own hash, or, for a retirement, over a restore record that names it in its retirement's
// field (D-397, a first run's records are signed by one passkey assertion over a record that
// names each of their hashes, as are a restored machine's custody record and retirement).
func (r Removal) Verify() error {
	msg, err := r.signingBytes()
	if err != nil {
		return err
	}
	if err := r.checkShape(); err != nil {
		return err
	}
	if r.Assertion == nil {
		return errors.New("a removal notice carries no assertion of the user's passkey")
	}
	slot := slotNone
	if r.Retirement {
		if r.Assertion.Restore == nil {
			return errors.New("a retirement counts only through a restore record, which its assertion does not carry")
		}
		slot = slotRetires
	}
	if err := r.Assertion.VerifyIn(r.User, sha256.Sum256(msg), slot); err != nil {
		return fmt.Errorf("the user's passkey: %w", err)
	}
	return nil
}

// Verify checks that the chain ends at user's master key and that its last key
// is signer, the key that signed whatever the chain came with. It does not read
// the clock, so that a relayed event verifies after its task's certificate expired; a
// live act also calls LiveAt.
func (c Chain) Verify(user, signer string) (ChainLink, error) {
	if c.Task != nil {
		return c.verifyTask(user, signer)
	}
	if c.Renewal != nil || c.TaskUser != "" {
		return ChainLink{}, errors.New("a task's renewal or user in a chain that is not a task's")
	}
	s := c.Shared
	if s.User != user {
		return ChainLink{}, errors.New("shared-key certificate is for another user")
	}
	if err := s.Verify(); err != nil {
		return ChainLink{}, fmt.Errorf("shared-key certificate: %w", err)
	}
	sharedPub, _ := PublicFromPeerID(s.SharedKey)

	m := c.Machine
	if m.User != user {
		return ChainLink{}, errors.New("machine certificate is for another user")
	}
	if m.SharedVersion != s.Version {
		return ChainLink{}, fmt.Errorf("machine certificate is under shared version %d and the chain carries version %d",
			m.SharedVersion, s.Version)
	}
	if err := m.VerifyBy(sharedPub); err != nil {
		return ChainLink{}, fmt.Errorf("machine certificate: %w", err)
	}

	link := ChainLink{
		User:          user,
		SharedVersion: s.Version,
		Machine:       m.Machine,
		Kind:          m.Kind,
		Name:          m.Name,
		Serial:        m.Serial,
		Signer:        m.Machine,
	}
	if c.Stamp != nil {
		if err := c.Stamp.VerifyFor(user); err != nil {
			return ChainLink{}, fmt.Errorf("stamp: %w", err)
		}
		link.Stamped, link.StampKey = true, c.Stamp.KeyCert.Key
	}
	if c.Custody != nil {
		if err := c.Custody.VerifyFor(user, m.Machine); err != nil {
			return ChainLink{}, fmt.Errorf("custody: %w", err)
		}
		cust := *c.Custody
		link.Custody = &cust
		link.Name = cust.Name
	}
	if c.Hosting != nil {
		h, err := c.Hosting.Verify(user, m.Machine)
		if err != nil {
			return ChainLink{}, fmt.Errorf("hosting: %w", err)
		}
		link.Hosted = &h
	}
	if link.Signer != signer {
		return ChainLink{}, fmt.Errorf("chain ends at %.24s, not at the key that signed", link.Signer)
	}
	if len(c.Joins) > 0 {
		return ChainLink{}, errors.New("join records under a machine key, which only a cloud task carries")
	}
	return link, nil
}

// LiveAt refuses a task whose certificate has expired, for a connection, a
// sync request or an admission proof. An expiry that does not parse is refused
// rather than read as never expiring.
func (l ChainLink) LiveAt(now time.Time) error {
	if l.Hosted != nil {
		return l.Hosted.LiveAt(now)
	}
	if l.Kind != KindTask {
		return nil
	}
	exp, err := time.Parse(time.RFC3339, l.Expires)
	if err != nil {
		return fmt.Errorf("the task's certificate expiry %.32q is not RFC 3339", l.Expires)
	}
	if !now.Before(exp) {
		return fmt.Errorf("the task's certificate expired at %s", l.Expires)
	}
	// A task's certificate and each renewal certify it for taskCertTTL from when they are made, so
	// one that ends further ahead than that is not one a user's passkey or machine gave (D-386, a cloud task is certified by one passkey assertion; D-387, the user's
	// machines renew a cloud task's certificate for three days at a time).
	if l.Kind == KindTask && exp.After(now.Add(taskCertTTL+time.Hour)) {
		return fmt.Errorf("the task's certificate ends at %s, more than %s ahead", l.Expires, taskCertTTL)
	}
	return nil
}

// ListChange is one change to an entry of a user's copied lists: a colleague's
// label or verification, or a room on the user's room list (D-228, a user's
// colleagues, verifications, labels and rooms belong to the user and are copied
// between the user's machines). Value is opaque here, since what an entry holds
// is the caller's to define and only its bytes need to be signed. The machine
// that made the change signs it, and the caller checks that machine's chain:
// this record says which key signed it, not whether that key speaks for the user.
type ListChange struct {
	Scheme    int    `json:"scheme"`
	User      string `json:"user"`
	Entry     string `json:"entry"`
	Value     string `json:"value"`
	Counter   uint64 `json:"counter"`
	Signer    string `json:"signer"`
	Signature string `json:"signature"`
}

// SignListChange signs a change to entry. The counter is one more than the
// highest the machine has seen for the entry, which the caller knows and this
// does not.
func SignListChange(machine ed25519.PrivateKey, user, entry, value string, counter uint64) ListChange {
	c := ListChange{
		Scheme:  idRecordScheme,
		User:    user,
		Entry:   entry,
		Value:   value,
		Counter: counter,
		Signer:  PeerIDFromPublic(machine.Public().(ed25519.PublicKey)),
	}
	msg, _ := c.signingBytes()
	c.Signature = signID(machine, msg)
	return c
}

func (c ListChange) signingBytes() ([]byte, error) {
	switch c.Scheme {
	case 1:
		var b idBytes
		b.str(protocolNamespace + "/list-change/v1")
		b.str(c.User)
		b.str(c.Entry)
		b.str(c.Value)
		b.num(c.Counter)
		b.str(c.Signer)
		return b, nil
	default:
		return nil, unknownScheme("list change", c.Scheme)
	}
}

func (c ListChange) Hash() [32]byte { return recordHash(c.signingBytes()) }

// VerifyBy checks that pub, the key the change names as its signer, made it. A
// counter of 0 is refused because every counter is one more than one already
// seen, so 0 comes only from a change that skipped that rule.
func (c ListChange) VerifyBy(pub ed25519.PublicKey) error {
	msg, err := c.signingBytes()
	if err != nil {
		return err
	}
	if c.Entry == "" {
		return errors.New("list change names no entry")
	}
	if c.Counter == 0 {
		return errors.New("list change has counter 0; counters start at 1")
	}
	if c.Signer != PeerIDFromPublic(pub) {
		return errors.New("list change names a signer other than the key checking it")
	}
	return checkID(pub, msg, c.Signature, "the signer the list change names")
}

// ListsHeader is what one of a user's machines signs over its answer when a cloud
// session fetches the user's lists from it (D-245, a cloud session takes its user's
// lists only from one of the user's machines). Version is a counter the machine keeps
// and raises whenever the user's records it holds change, so that a session refuses
// an answer from that machine older than one it already took, and Time is when the
// machine answered, which the session shows as the age of its lists. The records the
// answer carries sign themselves; the header says which machine answered, and when.
type ListsHeader struct {
	Scheme    int    `json:"scheme"`
	User      string `json:"user"`
	Machine   string `json:"machine"`
	Version   uint64 `json:"version"`
	Time      string `json:"time"`
	Signature string `json:"signature"`
}

// SignListsHeader signs a header for an answer the machine gives at the time at,
// written in UTC to the second so that every reader takes the same instant from the
// same bytes.
func SignListsHeader(machine ed25519.PrivateKey, user string, version uint64, at time.Time) ListsHeader {
	h := ListsHeader{
		Scheme:  idRecordScheme,
		User:    user,
		Machine: PeerIDFromPublic(machine.Public().(ed25519.PublicKey)),
		Version: version,
		Time:    at.UTC().Format(time.RFC3339),
	}
	msg, _ := h.signingBytes()
	h.Signature = signID(machine, msg)
	return h
}

func (h ListsHeader) signingBytes() ([]byte, error) {
	switch h.Scheme {
	case 1:
		var b idBytes
		b.str(protocolNamespace + "/lists-header/v1")
		b.str(h.User)
		b.str(h.Machine)
		b.num(h.Version)
		b.str(h.Time)
		return b, nil
	default:
		return nil, unknownScheme("lists header", h.Scheme)
	}
}

func (h ListsHeader) Hash() [32]byte { return recordHash(h.signingBytes()) }

// VerifyBy checks that pub, the machine the header names, signed it, and that its
// version and time read. Whether that machine speaks for the user is its chain's
// question, which the caller answers.
func (h ListsHeader) VerifyBy(pub ed25519.PublicKey) error {
	msg, err := h.signingBytes()
	if err != nil {
		return err
	}
	if h.Version == 0 {
		return errors.New("lists header has version 0; versions start at 1")
	}
	if _, err := time.Parse(time.RFC3339, h.Time); err != nil {
		return fmt.Errorf("lists header time %.32q is not RFC 3339", h.Time)
	}
	if h.Machine != PeerIDFromPublic(pub) {
		return errors.New("lists header names a machine other than the key checking it")
	}
	return checkID(pub, msg, h.Signature, "the machine the lists header names")
}

// RoomIDFor is the identifier of the room creator founds with nonce. It is a
// hash of the two, so only the creator's self-invitation carrying that nonce
// hashes to it, and nobody who learns the identifier can admit themselves by
// inviting themselves (D-240, a room's identifier is the hash of its creator
// and a random value). The fields are length-prefixed behind a tag, as a
// record's are, so no other creator and nonce run together into the same bytes.
// The tag is peer-room/room-id/v1, written in two pieces only because the check
// for slash commands named without the plugin's namespace would read it whole as
// one.
// RoomIDForEnclave is the identifier of an enclave its creator founds with nonce, under a tag of its
// own, so that a room's type is fixed by its identifier and no guest can change it (D-374, an
// enclave is a room type fixed at creation, which admits only machines on computers their users
// control).
func RoomIDForEnclave(creator string, nonce []byte, custodians []string) string {
	var b idBytes
	b.str(protocolNamespace + "/" + "room-id/enclave/v1")
	b.str(creator)
	b.str(string(nonce))
	// The domains whose operators may hold the enclave's machines are hashed with it, so that the
	// list is fixed with the type (D-374).
	b.num(uint64(len(custodians)))
	for _, c := range custodians {
		b.str(c)
	}
	h := sha256.Sum256(b)
	return base64.RawURLEncoding.EncodeToString(h[:])
}

// founds reports whether a self-invitation by author carrying nonce founds room: its identifier is
// the hash of the author and the nonce, under the enclave's tag when the invitation founds an
// enclave and the ordinary tag when it does not.
func founds(author string, nonce []byte, enclave bool, custodians []string, room string) bool {
	if len(nonce) == 0 {
		return false
	}
	if !enclave && len(custodians) > 0 {
		return false
	}
	if enclave {
		return RoomIDForEnclave(author, nonce, custodians) == room
	}
	return RoomIDFor(author, nonce) == room
}

func RoomIDFor(creator string, nonce []byte) string {
	var b idBytes
	b.str(protocolNamespace + "/" + "room-id/v1")
	b.str(creator)
	b.str(string(nonce))
	h := sha256.Sum256(b)
	return base64.RawURLEncoding.EncodeToString(h[:])
}
