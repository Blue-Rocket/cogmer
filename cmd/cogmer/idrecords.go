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

// The records that let a machine speak for a user (D-445, a machine's certificate is the custody
// record its user's passkey signs, and a user has no shared key). The user's passkey signs each
// machine's custody record, and the machine key it names signs it as well, so a receiver checks two
// links: from the machine's key to its custody record, and from the record to the passkey the
// user's identifier names (D-219, a user is a master key that certifies each of their machines).
//
// Each record is signed over length-prefixed fields behind a purpose tag, as an
// event is (D-152, events are signed at origin over length-prefixed fields), so
// no boundary can move and no record's signature can pass as another kind's.
// Each carries its scheme outside the signature and is verified under that
// scheme, never under the current one (D-058, signature schemes are kept, never
// replaced).

const KindMachine = "machine"

// idRecordScheme is the scheme the records a machine signs with its own key are under, each
// behind a tag of its own kind. A change to the fields of any of them is a new scheme beside this
// one.
const idRecordScheme = 1

// removalScheme is the scheme of a removal notice, among the records the user's passkey signs
// (D-309, a user's master key is a passkey for their domain's site), each with its scheme among the
// bytes signed and a WebAuthn assertion over its hash in place of an Ed25519 signature (D-330, a
// record the passkey signs is a WebAuthn assertion over the hash of its fields, its scheme among
// them).
const removalScheme = 21

// Removal is a removal notice, which the user's passkey signs under scheme 21 (D-220, a
// removal is a notice, and each room's cutoff is an event the user's machines post). It names
// the removed machine, whether someone other than the user could still use it, the cutoffs the
// page that made it set in each room whose structure that page's machine holds, sealed so that
// only someone who knows a room's identifier finds that room's cutoff (sealCutoffs), the machine
// the user chose as their next default when the removed machine is their default (D-443, the
// user's first machine is their default machine until the user designates another) with the
// counter it settles at, and whether it retires a restored machine's old key, whose events count
// up to the cutoffs the user's machines post for it (D-367, a machine restored from a copy taken
// while it ran is given a new key, and its old key is retired). It names no room in the clear.
type Removal struct {
	Scheme       int    `json:"scheme"`
	User         string `json:"user"`
	Machine      string `json:"machine"`
	OthersCanUse bool   `json:"othersCanUse"`
	// Cutoffs is the cutoff the page set in each room it named, sealed, sorted by room and padded
	// with entries that name no room, so that a colleague learns neither which rooms the removed
	// machine wrote in nor how many (sealCutoffs).
	Cutoffs     []SealedCutoff `json:"cutoffs,omitempty"`
	NextDefault string         `json:"nextDefault,omitempty"`
	// NextDefaultCounter is the counter at which NextDefault settles as a designation: one more
	// than the highest the machine serving the page had seen for the default, signed with the
	// notice so that every machine settles it alike whatever designations it holds.
	NextDefaultCounter uint64     `json:"nextDefaultCounter,omitempty"`
	Retirement         bool       `json:"retirement"`
	Assertion          *Assertion `json:"assertion,omitempty"`
}

// Chain is what a key sends to show that it speaks for a user: a machine's custody record, which
// the user's passkey and the machine both signed (D-445, a machine's certificate is the custody
// record its user's passkey signs, and a user has no shared key), or a cloud task's certificate.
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
	// Custody is the user's passkey's word on the machine, its name and where it runs, which the
	// machine signed too (D-373, the user's passkey attests where each of their machines runs).
	// Every machine's chain carries one, and a task's carries none.
	Custody *MachineCustody `json:"custody,omitempty"`
	Hosting *Hosting        `json:"hosting,omitempty"`
	Stamp   *UserStamp      `json:"stamp,omitempty"`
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
	// Task is the passkey's certificate of a cloud task's key, and Renewal a later expiry one of the
	// user's machines gave it, which carries that machine's custody record (D-387, the user's
	// machines renew a cloud task's certificate for three days at a time, and a task none renews
	// pauses its sharing; D-386, a cloud task is
	// certified by one passkey assertion that also approves it for its first room).
	Task    *CloudTask   `json:"task,omitempty"`
	Renewal *TaskRenewal `json:"renewal,omitempty"`
	// User is the user the chain speaks for when its record names none: a task's, whose record never
	// names its user, and a machine's whose custody record was signed with its user left empty, as a
	// machine added with the passkey alone is. Its record's assertion verifies under that user's key
	// (D-373, the user's passkey attests where each of their machines runs; D-386).
	User string `json:"user,omitempty"`
}

// IsTask reports whether the chain is a cloud task's, which its user's passkey approved.
func (c *Chain) IsTask() bool { return c != nil && c.Task != nil }

// UserID is the user the chain speaks for: the one its custody record names, or else the one the
// chain names beside its record.
func (c Chain) UserID() string {
	if c.Custody != nil && c.Custody.User != "" {
		return c.Custody.User
	}
	return c.User
}

// withCustody is c carrying cust as its machine's custody record, with user, the user c speaks for,
// named beside the record when the record names none.
func (c Chain) withCustody(user string, cust MachineCustody) Chain {
	c.Custody, c.User = &cust, ""
	if cust.User == "" {
		c.User = user
	}
	return c
}

// MachineKey is the key the chain certifies: its custody record's machine, or a task's key.
func (c Chain) MachineKey() string {
	switch {
	case c.IsTask():
		return c.Task.Session
	case c.Custody != nil:
		return c.Custody.Machine
	}
	return ""
}

// MachineName is the name the chain gives its machine, which its custody record carries.
func (c Chain) MachineName() string {
	if c.Custody != nil {
		return c.Custody.Name
	}
	return ""
}

// ChainLink is what a verified chain says about the key at its end.
type ChainLink struct {
	User    string
	Machine string // the machine key its custody record certifies, or a task's key
	Kind    string
	Name    string
	Serial  uint64
	Signer  string // the key that signs
	Expires string // a task's certificate's expiry, renewal included, empty otherwise
	// RenewedBy is the machine whose renewal gave a task's certificate its expiry, empty when the
	// passkey's certificate gives it.
	RenewedBy string
	// Hosted is the operator that hosts the machine, for a chain that carries one.
	Hosted *HostedLink
	// Stamped is whether the chain carries a stamp of its user, and StampKey the key that
	// stamped it.
	Stamped  bool
	StampKey string
	// Custody is the passkey's word on the machine, its name and where it runs.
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

// HashString writes a record's hash as another record names it.
func HashString(h [32]byte) string { return b64Strict.EncodeToString(h[:]) }

// NewRemoval is the notice that removes machine from user's machines, with no assertion yet:
// its Hash is the challenge the passkey signs. othersCanUse says whether someone other than
// the user could still use the machine. The notice names no cutoff.
func NewRemoval(user, machine string, othersCanUse bool) (Removal, error) {
	r := Removal{Scheme: removalScheme, User: user, Machine: machine, OthersCanUse: othersCanUse}
	return r, r.checkShape()
}

// NewNamedRemoval is NewRemoval as a removal page makes it: cutoffs is the last of the machine's
// sequences that counts in each room the page set one for, which the notice names sealed, so that a
// receiver takes in such a room only the cutoff the user's passkey signed (D-220, a removal is a
// notice, and each room's cutoff is an event the user's machines post), and nextDefault, when it is
// not empty, is the machine the user chose to become their default in place of the removed one,
// settling at counter (D-443, the user's first machine is their default machine until the user
// designates another).
func NewNamedRemoval(user, machine string, othersCanUse bool, cutoffs map[string]int64, nextDefault string, counter uint64) (Removal, error) {
	r := Removal{Scheme: removalScheme, User: user, Machine: machine, OthersCanUse: othersCanUse,
		NextDefault: nextDefault, NextDefaultCounter: counter}
	sealed, err := sealCutoffs(user, machine, cutoffs)
	if err != nil {
		return Removal{}, err
	}
	r.Cutoffs = sealed
	return r, r.checkShape()
}

// NewRetirement is the notice that retires machine, a restored machine's old key, whose events
// count up to the highest of the cutoffs the user's machines post for it (D-367). The operator restores a machine in
// its own custody, so the notice says that nobody other than the user could still use it.
func NewRetirement(user, machine string) (Removal, error) {
	r := Removal{Scheme: removalScheme, User: user, Machine: machine, Retirement: true}
	return r, r.checkShape()
}

// Retires reports whether r is a retirement, which holds none of its machine's events back and
// bounds them at the highest of its cutoffs (D-367).
func (r Removal) Retires() bool { return r.Retirement }

// checkShape refuses a notice whose meaning is ambiguous before its assertion is worth checking:
// one whose sealed cutoffs do not read, repeat a room or are out of order, one whose next default is no machine key or is the machine it
// removes, or that gives a counter without a next default or none with one, and a retirement that says someone else could use the machine, that the user chose
// cutoffs or that names a next default, since no page asks any of them of a retirement (D-367).
func (r Removal) checkShape() error {
	if _, _, err := UserKey(r.User); err != nil {
		return fmt.Errorf("user: %w", err)
	}
	if _, err := PublicFromPeerID(r.Machine); err != nil {
		return fmt.Errorf("removed machine: %w", err)
	}
	if err := checkSealedCutoffs(r.Cutoffs); err != nil {
		return err
	}
	if r.NextDefault != "" {
		if _, err := PublicFromPeerID(r.NextDefault); err != nil {
			return fmt.Errorf("the next default machine: %w", err)
		}
		if r.NextDefault == r.Machine {
			return errors.New("a removal notice names the machine it removes as the next default")
		}
	}
	if (r.NextDefault != "") != (r.NextDefaultCounter > 0) || r.NextDefaultCounter >= maxListCounter {
		return errors.New("a removal notice gives a counter below the bound exactly when it names a next default")
	}
	if r.Retirement && (r.OthersCanUse || len(r.Cutoffs) > 0 || r.NextDefault != "") {
		return errors.New("a retirement says that someone other than the user could use the machine, names cutoffs, or names a next default, which no page asks of a retirement")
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
	b.str(protocolNamespace + "/removal-notice/v21")
	b.num(removalScheme)
	b.str(r.User)
	b.str(r.Machine)
	b.flag(r.OthersCanUse)
	b.num(uint64(len(r.Cutoffs)))
	for _, c := range r.Cutoffs {
		room, _ := b64Strict.DecodeString(c.Room)
		last, _ := b64Strict.DecodeString(c.Last)
		b.str(string(room))
		b.str(string(last))
	}
	b.str(r.NextDefault)
	b.num(r.NextDefaultCounter)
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

// Verify checks that the chain ends at user's passkey and that its last key is signer, the key
// that signed whatever the chain came with: a machine's custody record, which the passkey and the
// machine both signed, certifies signer (D-445, a machine's certificate is the custody record its
// user's passkey signs). It does not read the clock, so that a relayed event verifies after its
// task's certificate expired; a live act also calls LiveAt.
func (c Chain) Verify(user, signer string) (ChainLink, error) {
	if c.Task != nil {
		return c.verifyTask(user, signer)
	}
	if c.Renewal != nil {
		return ChainLink{}, errors.New("a session's renewal in a chain that is not a session's")
	}
	if c.Custody == nil {
		return ChainLink{}, errors.New("the chain carries no custody record, signed by its user's passkey, of the machine")
	}
	// The user is named once: in the custody record, or beside a record that names none.
	if c.User != "" && (c.Custody.User != "" || c.User != user) {
		return ChainLink{}, errors.New("the chain names a user beside a custody record that names one, or another user")
	}
	cust := *c.Custody
	if err := cust.VerifyFor(user, signer); err != nil {
		return ChainLink{}, fmt.Errorf("custody: %w", err)
	}
	link := ChainLink{
		User:    user,
		Machine: cust.Machine,
		Kind:    KindMachine,
		Name:    cust.Name,
		Serial:  cust.Serial,
		Signer:  cust.Machine,
		Custody: &cust,
	}
	if c.Stamp != nil {
		if err := c.Stamp.VerifyFor(user); err != nil {
			return ChainLink{}, fmt.Errorf("stamp: %w", err)
		}
		link.Stamped, link.StampKey = true, c.Stamp.KeyCert.Key
	}
	if c.Hosting != nil {
		h, err := c.Hosting.Verify(user, cust.Machine)
		if err != nil {
			return ChainLink{}, fmt.Errorf("hosting: %w", err)
		}
		link.Hosted = &h
	}
	if len(c.Joins) > 0 {
		return ChainLink{}, errors.New("join records under a machine key, which only a cloud session carries")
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
		return fmt.Errorf("the session's certificate expiry %.32q is not RFC 3339", l.Expires)
	}
	if !now.Before(exp) {
		return fmt.Errorf("the session's certificate expired at %s", l.Expires)
	}
	// A task's certificate and each renewal certify it for taskCertTTL from when they are made, so
	// one that ends further ahead than that is not one a user's passkey or machine gave (D-387, the user's
	// machines renew a cloud task's certificate for three days at a time; D-386, a cloud task is certified by one passkey assertion).
	if l.Kind == KindTask && exp.After(now.Add(taskCertTTL+time.Hour)) {
		return fmt.Errorf("the session's certificate ends at %s, more than %s ahead", l.Expires, taskCertTTL)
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
// seen, so 0 comes only from a change that skipped that rule, except in a machine's
// designation of itself as the user's default, which a machine that holds no
// designation writes at 0 so that any designation the user recorded outranks it (D-443,
// the user's first machine is their default machine until the user designates another).
func (c ListChange) VerifyBy(pub ed25519.PublicKey) error {
	msg, err := c.signingBytes()
	if err != nil {
		return err
	}
	if c.Entry == "" {
		return errors.New("list change names no entry")
	}
	if c.Counter == 0 && !c.designatesItsSigner() {
		return errors.New("list change has counter 0, which only a machine's designation of itself as the default carries")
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

// isRoomID reports whether s can be a room's identifier: letters, digits, '-' and '_' alone, as
// in the base64url of the hash RoomIDFor and RoomIDForEnclave compute, and no longer than a room
// named by a join can be. A room's identifier names the file of its store, so one from another
// machine holding anything else, such as a path's separators or a dot, is refused before anything
// records it.
func isRoomID(s string) bool {
	if s == "" || len(s) > maxJoinRoom {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

func RoomIDFor(creator string, nonce []byte) string {
	var b idBytes
	b.str(protocolNamespace + "/" + "room-id/v1")
	b.str(creator)
	b.str(string(nonce))
	h := sha256.Sum256(b)
	return base64.RawURLEncoding.EncodeToString(h[:])
}
