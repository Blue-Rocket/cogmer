package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
	"time"
)

// The records that let a machine speak for a user (D-219, a user is a master key
// that certifies machines through a shared key). The master key certifies a
// shared key, the shared key certifies each machine or cloud key, and a cloud key
// certifies each session's key (D-216, a cloud session signs with a key of its
// own that the user's shared key vouches for).
//
// Each record is signed over length-prefixed fields behind a purpose tag, as an
// event is (D-152, events are signed at origin over length-prefixed fields), so
// no boundary can move and no record's signature can pass as another kind's.
// Each carries its scheme outside the signature and is verified under that
// scheme, never under the current one (D-058, signature schemes are kept, never
// replaced): these records travel with events that colleagues hold and relay, and
// none of them can be re-signed once the key that made it is gone.

// Level is the rank of the key that signed a claim. A conflict between claims is
// settled by it before anything else, so it is signed into a removal rather than
// inferred from the key.
type Level int

const (
	LevelMachine Level = 1 // a machine, cloud or session key
	LevelShared  Level = 2
	LevelMaster  Level = 3
)

const (
	KindMachine = "machine"
	KindCloud   = "cloud"
)

// idRecordScheme is the scheme every record below is signed under now. A change
// to the fields of any of them is a new scheme beside this one.
const idRecordScheme = 1

// cloudRemovalScheme is the removal of a cloud key, whose cutoffs name a session key
// as well as a room, since a cloud key signs no event and each of its sessions
// numbers its own (D-250, a removal of a cloud key names a cutoff for each of its
// session keys in each room). It stands beside scheme 1, the removal of a machine,
// which is never edited (D-058, signature schemes are kept, never replaced).
const cloudRemovalScheme = 2

// The records the user's passkey signs (D-309, a user's master key is a passkey for their
// domain's site), each with its scheme among the bytes signed and a WebAuthn assertion
// over its hash in place of an Ed25519 signature (D-330, a record the passkey signs is a
// WebAuthn assertion over the hash of its fields, its scheme among them). A shared-key
// certificate under passkeySharedScheme names the certificate before it, so that its
// version is the length of its chain (D-310, a shared key's version is the length of the
// chain of certificates that leads to it). The two removals are the master's removal of
// a machine and of a cloud key, beside schemes 1 and 2, which a shared key, a machine
// and an Ed25519 master go on signing.
const (
	passkeySharedScheme       = 2
	passkeyRemovalScheme      = 3
	passkeyCloudRemovalScheme = 4
)

// retirementScheme is the removal of a machine key that a restored machine no longer
// holds, which names no cutoff: every event the key signed goes on counting, and the key
// may no longer connect, sync or be admitted (D-367, a machine restored from a copy taken
// while it ran is given a new key, and its old key is retired with every event it signed
// still counting). It stands beside schemes 1 to 4, and only a shared key signs it.
const retirementScheme = 5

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

type SessionCert struct {
	Scheme    int    `json:"scheme"`
	User      string `json:"user"`
	CloudKey  string `json:"cloudKey"`
	Session   string `json:"session"`
	Expires   string `json:"expires"`
	Signature string `json:"signature"`
}

type RoomCutoff struct {
	Room     string `json:"room"`
	Sequence int64  `json:"sequence"`
}

// SessionCutoff is the last sequence of one session key in one room that counts,
// in a removal of the cloud key that certified the session.
type SessionCutoff struct {
	Room     string `json:"room"`
	Session  string `json:"session"`
	Sequence int64  `json:"sequence"`
}

// Removal is a removal of a machine, under scheme 1, whose cutoffs name rooms, or of
// a cloud key, under scheme 2, whose cutoffs name a room and a session key. Each
// scheme signs only its own kind of cutoff, so the other kind must be empty.
type Removal struct {
	Scheme         int             `json:"scheme"`
	User           string          `json:"user"`
	Machine        string          `json:"machine"`
	SignerLevel    Level           `json:"signerLevel"`
	Signer         string          `json:"signer"`
	SignerVersion  uint64          `json:"signerVersion"` // the shared version, when a shared key signed
	Cutoffs        []RoomCutoff    `json:"cutoffs"`
	SessionCutoffs []SessionCutoff `json:"sessionCutoffs,omitempty"`
	Signature      string          `json:"signature"`
	Assertion      *Assertion      `json:"assertion,omitempty"`
}

// Chain is what a key sends to show that it speaks for a user. A session
// certificate is present only under a cloud key, since a cloud key never signs
// an event itself, and each session numbers its own events (D-216, a cloud
// session signs with a key of its own).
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
	Session *SessionCert  `json:"session,omitempty"`
	Hosting *Hosting      `json:"hosting,omitempty"`
	Stamp   *UserStamp    `json:"stamp,omitempty"`
	// Custody is the passkey user's word on where the machine runs (D-373, the user's
	// passkey attests where each of their machines runs), which a receiver needs before a
	// live act from a passkey user's machine. A cloud key's says it is a cloud key (D-379, a
	// passkey user's cloud key counts only with a record their passkey signs).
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
	// Handovers lead, each signed by the key it gives up, from earlier keys of the same cloud
	// session to the session's key, earliest first, and EarlierJoins are the join records of
	// those earlier keys, which the session's key takes part under (D-383, a renewed cloud
	// session key takes part in the rooms its predecessor was approved for, by a handover the
	// predecessor signs).
	Handovers    []SessionHandover `json:"handovers,omitempty"`
	EarlierJoins []CloudJoin       `json:"earlierJoins,omitempty"`
	// Task is the passkey's certificate of a cloud task's key, which carries no machine
	// certificate, and Renewal a later expiry a shared key gave it, with Shared the certificate of
	// that shared key. TaskUser is the user a task's chain speaks for, which the task's record
	// does not name and whose key its assertion verifies under (D-386, a cloud task with no cloud value is certified by one passkey
	// assertion that also approves it for its first room; D-387, the user's machines renew a cloud
	// task's certificate for three days at a time, and a task none renews pauses its sharing).
	Task     *CloudTask   `json:"task,omitempty"`
	Renewal  *TaskRenewal `json:"renewal,omitempty"`
	TaskUser string       `json:"taskUser,omitempty"`
	// Grant and Vouch are, for a task a token started in place of Task, the passkey's grant of
	// the token and the token's vouch for the task's key (D-399, a task with nobody there to
	// approve it is certified by one of the user's machines on a token the passkey granted).
	Grant *UnattendedGrant `json:"grant,omitempty"`
	Vouch *TokenVouch      `json:"vouch,omitempty"`
}

// IsTask reports whether the chain is a cloud task's, approved by the passkey or started with a
// token.
func (c *Chain) IsTask() bool { return c != nil && (c.Task != nil || c.Grant != nil) }

// UserID is the user the chain speaks for: its shared key's, or a task's that carries none.
func (c Chain) UserID() string {
	if c.IsTask() {
		return c.TaskUser
	}
	return c.Shared.User
}

// IsSession reports whether the chain is a cloud session's: a cloud key's session or a task.
func (c *Chain) IsSession() bool { return c != nil && (c.Session != nil || c.IsTask()) }

// ChainLink is what a verified chain says about the key at its end.
type ChainLink struct {
	User          string
	SharedVersion uint64
	Machine       string // the machine or cloud key certified by the shared key
	Kind          string
	Name          string
	Serial        uint64
	Signer        string // the key that signs: the machine key, or the session key
	Expires       string // a session certificate's expiry, empty otherwise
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

// CertifyMachine has a shared key vouch for a machine or cloud key. The version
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
	if c.Kind != KindMachine && c.Kind != KindCloud {
		return fmt.Errorf("kind %.16q is neither %q nor %q", c.Kind, KindMachine, KindCloud)
	}
	if _, err := PublicFromPeerID(c.Machine); err != nil {
		return fmt.Errorf("machine key: %w", err)
	}
	return checkID(shared, msg, c.Signature, fmt.Sprintf("the shared key of version %d", c.SharedVersion))
}

// CertifySession has a cloud key vouch for one session's key until expires. The
// expiry is written in UTC to the second, so that every receiver reads the same
// instant from the same bytes.
func CertifySession(cloud ed25519.PrivateKey, user string, session ed25519.PublicKey, expires time.Time) SessionCert {
	c := SessionCert{
		Scheme:   idRecordScheme,
		User:     user,
		CloudKey: PeerIDFromPublic(cloud.Public().(ed25519.PublicKey)),
		Session:  PeerIDFromPublic(session),
		Expires:  expires.UTC().Format(time.RFC3339),
	}
	msg, _ := c.signingBytes()
	c.Signature = signID(cloud, msg)
	return c
}

func (c SessionCert) signingBytes() ([]byte, error) {
	switch c.Scheme {
	case 1:
		var b idBytes
		b.str(protocolNamespace + "/session-cert/v1")
		b.str(c.User)
		b.str(c.CloudKey)
		b.str(c.Session)
		b.str(c.Expires)
		return b, nil
	default:
		return nil, unknownScheme("session certificate", c.Scheme)
	}
}

func (c SessionCert) Hash() [32]byte { return recordHash(c.signingBytes()) }

// VerifyBy checks the signature and not the expiry. An event a session signed
// before its certificate expired is still that session's event when a peer
// relays it afterwards, so the clock is consulted only for a live act (LiveAt).
func (c SessionCert) VerifyBy(cloud ed25519.PublicKey) error {
	msg, err := c.signingBytes()
	if err != nil {
		return err
	}
	if c.CloudKey != PeerIDFromPublic(cloud) {
		return errors.New("certificate names a cloud key other than the one checking it")
	}
	if _, err := PublicFromPeerID(c.Session); err != nil {
		return fmt.Errorf("session key: %w", err)
	}
	return checkID(cloud, msg, c.Signature, "the cloud key the certificate names")
}

// SignRemoval signs a removal of machine at the signer's level. The cutoffs are
// sorted by room so that one set of cutoffs has one encoding and so one hash,
// whoever signs it and in whatever order they were given.
func SignRemoval(signer ed25519.PrivateKey, level Level, signerVersion uint64,
	user, machine string, cutoffs []RoomCutoff) (Removal, error) {
	sorted := append([]RoomCutoff{}, cutoffs...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Room < sorted[j].Room })
	r := Removal{
		Scheme:        idRecordScheme,
		User:          user,
		Machine:       machine,
		SignerLevel:   level,
		Signer:        PeerIDFromPublic(signer.Public().(ed25519.PublicKey)),
		SignerVersion: signerVersion,
		Cutoffs:       sorted,
	}
	if err := r.checkShape(); err != nil {
		return Removal{}, err
	}
	msg, _ := r.signingBytes()
	r.Signature = signID(signer, msg)
	return r, nil
}

// SignCloudRemoval signs a removal of the cloud key cloud at the signer's level,
// under the scheme whose cutoffs name a session key in a room (D-250, a removal of a
// cloud key names a cutoff for each of its session keys in each room). The cutoffs
// are sorted by room and then by session key, so that one set of cutoffs has one
// encoding and so one hash.
func SignCloudRemoval(signer ed25519.PrivateKey, level Level, signerVersion uint64,
	user, cloud string, cutoffs []SessionCutoff) (Removal, error) {
	sorted := append([]SessionCutoff{}, cutoffs...)
	sort.Slice(sorted, func(i, j int) bool { return sessionCutoffLess(sorted[i], sorted[j]) })
	r := Removal{
		Scheme:         cloudRemovalScheme,
		User:           user,
		Machine:        cloud,
		SignerLevel:    level,
		Signer:         PeerIDFromPublic(signer.Public().(ed25519.PublicKey)),
		SignerVersion:  signerVersion,
		Cutoffs:        []RoomCutoff{},
		SessionCutoffs: sorted,
	}
	if err := r.checkShape(); err != nil {
		return Removal{}, err
	}
	msg, _ := r.signingBytes()
	r.Signature = signID(signer, msg)
	return r, nil
}

func sessionCutoffLess(a, b SessionCutoff) bool {
	if a.Room != b.Room {
		return a.Room < b.Room
	}
	return a.Session < b.Session
}

// SignRetirement signs, with the shared key of version signerVersion, the retirement of
// machine, a removal that names no cutoff, so that every event machine signed goes on
// counting (D-367, a machine restored from a copy taken while it ran is given a new key,
// and its old key is retired with every event it signed still counting).
func SignRetirement(signer ed25519.PrivateKey, signerVersion uint64, user, machine string) (Removal, error) {
	r := Removal{
		Scheme:        retirementScheme,
		User:          user,
		Machine:       machine,
		SignerLevel:   LevelShared,
		Signer:        PeerIDFromPublic(signer.Public().(ed25519.PublicKey)),
		SignerVersion: signerVersion,
		Cutoffs:       []RoomCutoff{},
	}
	if err := r.checkShape(); err != nil {
		return Removal{}, err
	}
	msg, _ := r.signingBytes()
	r.Signature = signID(signer, msg)
	return r, nil
}

// Retires reports whether r is a retirement, which names no cutoff and leaves every
// event of its machine counting.
func (r Removal) Retires() bool { return r.Scheme == retirementScheme }

// Again signs r's cutoffs anew with signer, under r's own scheme, for a removal
// carried over to a new shared key (D-220, a removal names the last event of a
// machine that counts).
func (r Removal) Again(signer ed25519.PrivateKey, level Level, signerVersion uint64) (Removal, error) {
	if r.isPasskey() {
		return Removal{}, errors.New("a removal the passkey signed is the master's, and no shared key signs it again")
	}
	if r.Retires() {
		if level != LevelShared {
			return Removal{}, errors.New("only a shared key signs a retirement")
		}
		return SignRetirement(signer, signerVersion, r.User, r.Machine)
	}
	if r.Scheme == cloudRemovalScheme {
		return SignCloudRemoval(signer, level, signerVersion, r.User, r.Machine, r.SessionCutoffs)
	}
	return SignRemoval(signer, level, signerVersion, r.User, r.Machine, r.Cutoffs)
}

// checkShape refuses a removal whose meaning is ambiguous before its signature
// is worth checking. Strict order by room is what makes a room given twice, with
// two cutoffs to choose between, impossible to sign or accept. A cutoff of the kind
// the removal's scheme does not sign is refused, since nothing vouches for it.
func (r Removal) checkShape() error {
	if r.isPasskey() {
		if r.SignerLevel != LevelMaster || r.Signer != r.User {
			return errors.New("a removal the passkey signs is the master's, signed by the user the removal names")
		}
		if _, _, err := UserKey(r.User); err != nil {
			return fmt.Errorf("user: %w", err)
		}
	}
	switch r.SignerLevel {
	case LevelShared:
		if r.SignerVersion == 0 {
			return errors.New("removal signed by a shared key names shared version 0; versions start at 1")
		}
	case LevelMaster, LevelMachine:
		if r.SignerVersion != 0 {
			return fmt.Errorf("removal at level %d names shared version %d, which only a shared key's removal has",
				r.SignerLevel, r.SignerVersion)
		}
	default:
		return fmt.Errorf("removal signer level %d is not a level", r.SignerLevel)
	}
	if _, err := PublicFromPeerID(r.Machine); err != nil {
		return fmt.Errorf("removed machine: %w", err)
	}
	if r.Retires() {
		if r.SignerLevel != LevelShared {
			return errors.New("a retirement is signed by a shared key, and by no other")
		}
		if len(r.Cutoffs) > 0 || len(r.SessionCutoffs) > 0 {
			return errors.New("a retirement names a cutoff, which its scheme does not sign")
		}
		return nil
	}
	if r.Scheme == cloudRemovalScheme || r.Scheme == passkeyCloudRemovalScheme {
		if len(r.Cutoffs) > 0 {
			return errors.New("a removal of a cloud key names a room cutoff, which its scheme does not sign")
		}
		for i, c := range r.SessionCutoffs {
			if c.Room == "" {
				return fmt.Errorf("removal cutoff %d names no room", i)
			}
			if _, err := PublicFromPeerID(c.Session); err != nil {
				return fmt.Errorf("removal cutoff %d: session key: %w", i, err)
			}
			if c.Session == r.Machine {
				return fmt.Errorf("removal cutoff %d names the cloud key itself as a session's key", i)
			}
			if c.Sequence < 0 {
				return fmt.Errorf("removal cutoff for room %.12s is negative", c.Room)
			}
			if i > 0 && !sessionCutoffLess(r.SessionCutoffs[i-1], c) {
				if r.SessionCutoffs[i-1].Room == c.Room && r.SessionCutoffs[i-1].Session == c.Session {
					return fmt.Errorf("removal names session %.24s in room %.12s twice", c.Session, c.Room)
				}
				return errors.New("removal cutoffs are not sorted by room and session")
			}
		}
		return nil
	}
	if len(r.SessionCutoffs) > 0 {
		return errors.New("a removal of a machine names a session cutoff, which its scheme does not sign")
	}
	for i, c := range r.Cutoffs {
		if c.Room == "" {
			return fmt.Errorf("removal cutoff %d names no room", i)
		}
		if c.Sequence < 0 {
			return fmt.Errorf("removal cutoff for room %.12s is negative", c.Room)
		}
		if i > 0 && r.Cutoffs[i-1].Room >= c.Room {
			if r.Cutoffs[i-1].Room == c.Room {
				return fmt.Errorf("removal names room %.12s twice", c.Room)
			}
			return errors.New("removal cutoffs are not sorted by room")
		}
	}
	return nil
}

func (r Removal) signingBytes() ([]byte, error) {
	switch r.Scheme {
	case 1:
		var b idBytes
		b.str(protocolNamespace + "/removal/v1")
		b.str(r.User)
		b.str(r.Machine)
		b.num(uint64(r.SignerLevel))
		b.str(r.Signer)
		b.num(r.SignerVersion)
		b.num(uint64(len(r.Cutoffs)))
		for _, c := range r.Cutoffs {
			b.str(c.Room)
			b.num(uint64(c.Sequence))
		}
		return b, nil
	case passkeyRemovalScheme:
		var b idBytes
		b.str(protocolNamespace + "/removal/v3")
		b.num(passkeyRemovalScheme)
		b.str(r.User)
		b.str(r.Machine)
		b.num(uint64(r.SignerLevel))
		b.str(r.Signer)
		b.num(r.SignerVersion)
		b.num(uint64(len(r.Cutoffs)))
		for _, c := range r.Cutoffs {
			b.str(c.Room)
			b.num(uint64(c.Sequence))
		}
		return b, nil
	case passkeyCloudRemovalScheme:
		var b idBytes
		b.str(protocolNamespace + "/cloud-removal/v4")
		b.num(passkeyCloudRemovalScheme)
		b.str(r.User)
		b.str(r.Machine)
		b.num(uint64(r.SignerLevel))
		b.str(r.Signer)
		b.num(r.SignerVersion)
		b.num(uint64(len(r.SessionCutoffs)))
		for _, c := range r.SessionCutoffs {
			b.str(c.Room)
			b.str(c.Session)
			b.num(uint64(c.Sequence))
		}
		return b, nil
	case retirementScheme:
		var b idBytes
		b.str(protocolNamespace + "/retirement/v5")
		b.num(retirementScheme)
		b.str(r.User)
		b.str(r.Machine)
		b.num(uint64(r.SignerLevel))
		b.str(r.Signer)
		b.num(r.SignerVersion)
		return b, nil
	case cloudRemovalScheme:
		var b idBytes
		b.str(protocolNamespace + "/cloud-removal/v2")
		b.str(r.User)
		b.str(r.Machine)
		b.num(uint64(r.SignerLevel))
		b.str(r.Signer)
		b.num(r.SignerVersion)
		b.num(uint64(len(r.SessionCutoffs)))
		for _, c := range r.SessionCutoffs {
			b.str(c.Room)
			b.str(c.Session)
			b.num(uint64(c.Sequence))
		}
		return b, nil
	default:
		return nil, unknownScheme("removal", r.Scheme)
	}
}

func (r Removal) Hash() [32]byte { return recordHash(r.signingBytes()) }

// VerifyBy checks the removal's shape and that pub, the key it names as its
// signer, made it. Whether that key may remove this machine at the level it
// claims depends on the user's other records, and is decided where they are.
func (r Removal) VerifyBy(pub ed25519.PublicKey) error {
	msg, err := r.signingBytes()
	if err != nil {
		return err
	}
	if err := r.checkShape(); err != nil {
		return err
	}
	if r.isPasskey() {
		return errors.New("a removal the passkey signs is checked against the passkey, not an Ed25519 key")
	}
	if r.Assertion != nil {
		return errors.New("an Ed25519 removal carries an assertion, which only a passkey's removal has")
	}
	if r.Signer != PeerIDFromPublic(pub) {
		return errors.New("removal names a signer other than the key checking it")
	}
	return checkID(pub, msg, r.Signature, "the signer the removal names")
}

func (r Removal) isPasskey() bool {
	return r.Scheme == passkeyRemovalScheme || r.Scheme == passkeyCloudRemovalScheme
}

// Verify checks the removal's shape and that the key it names as its signer made it:
// the user's passkey for a removal under a passkey's scheme, and an Ed25519 key for
// any other.
func (r Removal) Verify() error {
	msg, err := r.signingBytes()
	if err != nil {
		return err
	}
	if !r.isPasskey() {
		pub, err := PublicFromPeerID(r.Signer)
		if err != nil {
			return fmt.Errorf("signer: %w", err)
		}
		return r.VerifyBy(pub)
	}
	if err := r.checkShape(); err != nil {
		return err
	}
	if r.Signature != "" {
		return errors.New("a passkey's removal carries an Ed25519 signature")
	}
	if r.Assertion == nil {
		return errors.New("a passkey's removal carries no assertion")
	}
	if err := r.Assertion.VerifyBy(r.User, sha256.Sum256(msg)); err != nil {
		return fmt.Errorf("the user's passkey: %w", err)
	}
	return nil
}

// NewPasskeyRemoval is the master's removal of machine, under the scheme whose cutoffs
// name rooms, with no assertion yet: its Hash is the challenge the passkey signs. The
// cutoffs are sorted by room, as SignRemoval sorts them.
func NewPasskeyRemoval(user, machine string, cutoffs []RoomCutoff) (Removal, error) {
	sorted := append([]RoomCutoff{}, cutoffs...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Room < sorted[j].Room })
	r := Removal{Scheme: passkeyRemovalScheme, User: user, Machine: machine, SignerLevel: LevelMaster,
		Signer: user, Cutoffs: sorted}
	return r, r.checkShape()
}

// NewPasskeyCloudRemoval is the master's removal of the cloud key cloud, whose cutoffs
// name a room and a session key, with no assertion yet.
func NewPasskeyCloudRemoval(user, cloud string, cutoffs []SessionCutoff) (Removal, error) {
	sorted := append([]SessionCutoff{}, cutoffs...)
	sort.Slice(sorted, func(i, j int) bool { return sessionCutoffLess(sorted[i], sorted[j]) })
	r := Removal{Scheme: passkeyCloudRemovalScheme, User: user, Machine: cloud, SignerLevel: LevelMaster,
		Signer: user, Cutoffs: []RoomCutoff{}, SessionCutoffs: sorted}
	return r, r.checkShape()
}

// Verify checks that the chain ends at user's master key and that its last key
// is signer, the key that signed whatever the chain came with. It does not read
// the clock, so that a relayed event verifies after its session expired; a live
// act also calls LiveAt.
func (c Chain) Verify(user, signer string) (ChainLink, error) {
	if c.Task != nil && c.Grant == nil && c.Vouch == nil {
		return c.verifyTask(user, signer)
	}
	if c.Task == nil && c.Grant != nil {
		return c.verifyTokenTask(user, signer)
	}
	if c.Renewal != nil || c.TaskUser != "" || c.Vouch != nil {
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
		// A cloud key's record is of the cloud kind, and a machine's never is (D-379, a passkey
		// user's cloud key counts only with a record their passkey signs).
		if (m.Kind == KindCloud) != (c.Custody.Where == CustodyCloud) {
			return ChainLink{}, errors.New("a custody record of another kind than the key it names")
		}
		if err := c.Custody.VerifyFor(user, m.Machine); err != nil {
			return ChainLink{}, fmt.Errorf("custody: %w", err)
		}
		cust := *c.Custody
		link.Custody = &cust
	}
	switch m.Kind {
	case KindMachine:
		if c.Session != nil {
			return ChainLink{}, errors.New("session certificate under a machine key, which only a cloud key may issue")
		}
		if c.Hosting != nil {
			h, err := c.Hosting.Verify(user, m.Machine)
			if err != nil {
				return ChainLink{}, fmt.Errorf("hosting: %w", err)
			}
			link.Hosted = &h
		}
	case KindCloud:
		if c.Hosting != nil {
			return ChainLink{}, errors.New("hosting certificates under a cloud key, which no operator hosts")
		}
		ss := c.Session
		if ss == nil {
			return ChainLink{}, errors.New("session certificate missing: a cloud key never signs for itself")
		}
		if ss.User != user {
			return ChainLink{}, errors.New("session certificate is for another user")
		}
		if ss.CloudKey != m.Machine {
			return ChainLink{}, errors.New("session certificate is from a cloud key other than the one the machine certificate names")
		}
		// A session key that is the cloud key itself would have the cloud key sign
		// as a session, which it never does (D-216, a cloud session signs with a key of
		// its own that the user's shared key vouches for).
		if ss.Session == m.Machine {
			return ChainLink{}, errors.New("session certificate names the cloud key itself as the session's key")
		}
		cloudPub, _ := PublicFromPeerID(m.Machine)
		if err := ss.VerifyBy(cloudPub); err != nil {
			return ChainLink{}, fmt.Errorf("session certificate: %w", err)
		}
		link.Signer = ss.Session
		link.Expires = ss.Expires
	}
	if link.Signer != signer {
		return ChainLink{}, fmt.Errorf("chain ends at %.24s, not at the key that signed", link.Signer)
	}
	if len(c.Joins) > 0 && m.Kind != KindCloud {
		return ChainLink{}, errors.New("join records under a machine key, which only a cloud session carries")
	}
	for _, j := range c.Joins {
		if err := j.VerifyFor(user, link.Signer); err != nil {
			return ChainLink{}, fmt.Errorf("join record: %w", err)
		}
	}
	if len(c.Handovers)+len(c.EarlierJoins) > 0 {
		if m.Kind != KindCloud {
			return ChainLink{}, errors.New("key handovers under a machine key, which only a cloud session carries")
		}
		cloudPub, _ := PublicFromPeerID(m.Machine)
		earlier, err := verifyHandovers(c.Handovers, user, cloudPub, *c.Session)
		if err != nil {
			return ChainLink{}, err
		}
		for _, j := range c.EarlierJoins {
			if !earlier[j.Session] {
				return ChainLink{}, errors.New("an earlier join record names a key no handover leads from")
			}
			if err := j.VerifyFor(user, j.Session); err != nil {
				return ChainLink{}, fmt.Errorf("earlier join record: %w", err)
			}
		}
	}
	return link, nil
}

// LiveAt refuses a session whose certificate has expired, for a connection, a
// sync request or an admission proof. An expiry that does not parse is refused
// rather than read as never expiring.
func (l ChainLink) LiveAt(now time.Time) error {
	if l.Hosted != nil {
		return l.Hosted.LiveAt(now)
	}
	if l.Kind != KindCloud && l.Kind != KindTask {
		return nil
	}
	exp, err := time.Parse(time.RFC3339, l.Expires)
	if err != nil {
		return fmt.Errorf("session certificate expiry %.32q is not RFC 3339", l.Expires)
	}
	if !now.Before(exp) {
		return fmt.Errorf("session certificate expired at %s", l.Expires)
	}
	// A task's certificate and each renewal certify it for taskCertTTL from when they are made, so
	// one that ends further ahead than that is not one a user's passkey or machine gave (D-386, a
	// cloud task with no cloud value is certified by one passkey assertion; D-387, the user's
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
