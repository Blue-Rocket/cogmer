package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Peer identity is a key pair. The identifier IS the public key, so knowing one
// grants nothing (§6, D-023): it may be printed, logged, listed and read aloud,
// because only the private key produces a signature.
//
// That property is what makes an identifier safe to put in every event, which the
// system does by design. The previous identifier -- ten random bytes verified by
// nothing -- was a shared secret the system broadcast, where knowing one was
// sufficient to claim it.

const keyPrefix = "ed25519:"

// PeerIDFromPublic renders a public key as the peer identifier.
func PeerIDFromPublic(pub ed25519.PublicKey) string {
	return keyPrefix + base64.RawURLEncoding.EncodeToString(pub)
}

// PublicFromPeerID recovers the key an identifier names. An identifier that does
// not parse cannot be verified against, which is itself the answer: reject it.
func PublicFromPeerID(id string) (ed25519.PublicKey, error) {
	if !strings.HasPrefix(id, keyPrefix) {
		return nil, fmt.Errorf("peer id %.16q is not a key (no %q prefix)", id, keyPrefix)
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(id, keyPrefix))
	if err != nil {
		return nil, fmt.Errorf("peer id is not valid base64url: %w", err)
	}
	if len(raw) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("peer id is %d bytes, want %d", len(raw), ed25519.PublicKeySize)
	}
	return ed25519.PublicKey(raw), nil
}

// b64url decodes the encoding used for signatures and identifiers.
func b64url(s string) ([]byte, error) { return base64.RawURLEncoding.DecodeString(s) }

func keyPath() string { return filepath.Join(homeDir(), "identity.key") }

// loadOrCreateKey reads the private key, generating one on first use.
//
// The private key lives in its own file, never in identity.json. That file is
// printed by `whoami` and is meant to be shared -- an identity a person cannot
// hand to a colleague without checking what else is in it is not much of an
// identity.
func loadOrCreateKey() (ed25519.PrivateKey, error) {
	path := keyPath()
	if raw, err := os.ReadFile(path); err == nil {
		key, derr := base64.RawStdEncoding.DecodeString(strings.TrimSpace(string(raw)))
		if derr != nil || len(key) != ed25519.PrivateKeySize {
			return nil, fmt.Errorf("%s is not a usable key; move it aside to generate a new identity", path)
		}
		return ed25519.PrivateKey(key), nil
	} else if !os.IsNotExist(err) {
		return nil, err
	}

	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		return nil, err
	}
	if err := ensureStateDir(); err != nil {
		return nil, err
	}
	enc := base64.RawStdEncoding.EncodeToString(priv)
	if err := os.WriteFile(path, []byte(enc+"\n"), 0o600); err != nil {
		return nil, err
	}
	return priv, nil
}

// An event is signed under format 5, the only format a machine signs or reads (D-441, an event is
// signed over a digest of its text and metadata, so that its outline verifies without them). Its
// signature covers, after the tag peer-room/event/v5 and each as a length-prefixed field (D-152,
// events are signed at origin over length-prefixed fields), the event's peer, its sequence as 8
// bytes big-endian, its room, time, user, display name, machine, session and type, its
// digest as a string of 32 bytes, the key that signed it, and the count of the removals seen as 8
// bytes big-endian followed by each one's hash (D-239, an event a machine signs for its user names
// the user, the signing key and the removals seen, all as signed fields). The count comes before the
// hashes so that no boundary between them can move.
//
// The digest is the SHA-256 of the event's text and metadata as two length-prefixed fields. An
// outline carries the digest in their place, so the whole event and its outline verify over the
// same bytes, and a machine can check a room's events without holding their text.
//
// Every field is length-prefixed so that no two different events can produce the same bytes by
// moving a boundary: concatenating fields directly would let a content ending in one value and a
// session beginning with another swap places undetected. The leading tag binds a signature to this
// purpose and format, so a signature made here can never be replayed as one made over something
// else.
//
// An event is immutable (§7) and can never be re-signed, and it does not merely sit in a database:
// §13 relays it between peers, and D-029 (losing a room database does not end membership) makes
// refetching a room's history the designed recovery from local loss. So a change to the signed
// fields is a new format beside this one, never an edit of it (D-058, a released signature scheme is
// current while its records are read): the events it must still verify are on somebody else's
// machine, where this code cannot see them and cannot re-sign them.

// protocolNamespace separates these signatures from any other use of the same
// keys. It is a NAMESPACE, not a name: it says which protocol a signature was
// made for, and nothing about what the software is called.
//
// It carried the product name once, which made every signature ever produced
// hostage to a naming decision — and by the rule above, a rename would then mean
// carrying the superseded namespace forever. Domain separation needs stability
// and uniqueness; it does not need meaning.
//
// **Never change this.** It is arbitrary on purpose, so there is never a reason to.
const protocolNamespace = "peer-room"

// eventFormat is the format every event is signed under.
const eventFormat = 5

// eventDigest is the SHA-256 of an event's text and metadata as two length-prefixed fields.
func eventDigest(content string, meta []byte) [32]byte {
	var b idBytes
	b.str(content)
	b.str(string(meta))
	return sha256.Sum256(b)
}

// digest is the digest the event's signature covers: the one an outline carries, or the one its
// text and metadata give. An outline that carries text, or a digest that is no SHA-256, is refused,
// since either says two things about what was signed.
func (e *Event) digest() ([32]byte, error) {
	if !e.Outline {
		return eventDigest(e.Content, e.Metadata), nil
	}
	var d [32]byte
	if e.Content != "" || len(e.Metadata) != 0 {
		return d, errors.New("an outline carries the text or metadata it stands in for")
	}
	raw, err := hex.DecodeString(e.Digest)
	if err != nil || len(raw) != len(d) {
		return d, errors.New("an outline's digest is not a SHA-256 in hex")
	}
	copy(d[:], raw)
	return d, nil
}

// signingBytes produces the bytes format 5 signs, or an error if the event names another format,
// which this build does not know. Refusing is correct: a signature this code cannot check is not a
// signature it may accept.
func (e *Event) signingBytes() ([]byte, error) {
	if e.SigVersion != eventFormat {
		return nil, fmt.Errorf("event %.12s is signed under scheme v%d, which this build does not know; upgrade rather than discard it",
			e.ID(), e.SigVersion)
	}
	return e.signedFields()
}

// signedFields is the bytes format 5 signs, whatever format the event names.
func (e *Event) signedFields() ([]byte, error) {
	d, err := e.digest()
	if err != nil {
		return nil, err
	}
	var b idBytes
	b.str(protocolNamespace + "/event/v5")
	b.str(e.PeerID)
	b.num(uint64(e.PeerSequence))
	for _, s := range []string{e.RoomID, e.Timestamp, e.UserID, e.UserDisplayName, e.MachineID,
		e.OriginSessionID, e.EventType, string(d[:]), e.Signer} {
		b.str(s)
	}
	b.num(uint64(len(e.RemovalsSeen)))
	for _, h := range e.RemovalsSeen {
		b.str(h)
	}
	return b, nil
}

// ID is the event's identifier, the SHA-256, in hex, of the tag peer-room/event-id, its room and the
// key that signed it, each as a length-prefixed field, and that key's sequence as 8 bytes
// big-endian. Every machine works it out from those signed fields and none is carried, so no event
// can bear another's identifier (D-463, an event's identifier is worked out from its room, its
// signer and its sequence), and two events share one only where one key signed both at one sequence
// in one room, which is a conflict (D-027, a sequence conflict is quarantined). An event that names
// no signer takes its peer's key, as signerKey does.
func (e *Event) ID() string {
	var b idBytes
	b.str(protocolNamespace + "/event-id")
	b.str(e.RoomID)
	b.str(e.signerKey())
	b.num(uint64(e.PeerSequence))
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// SignForUser signs the event with a machine's key on behalf of the user its chain ends at. PeerID
// must already name that user. The removals seen are sorted, so that two machines that have seen the
// same removals sign the same field.
func (e *Event) SignForUser(priv ed25519.PrivateKey, chain Chain, removalsSeen []string) {
	c := chain
	e.sign(priv, &c, removalsSeen)
}

func (e *Event) sign(priv ed25519.PrivateKey, chain *Chain, removalsSeen []string) {
	e.SigVersion = eventFormat
	e.Signer = PeerIDFromPublic(priv.Public().(ed25519.PublicKey))
	e.RemovalsSeen = nil
	if len(removalsSeen) > 0 {
		e.RemovalsSeen = append([]string(nil), removalsSeen...)
		sort.Strings(e.RemovalsSeen)
	}
	e.Chain = chain
	msg, err := e.signingBytes()
	if err != nil {
		// Only an outline can fail here, and an event is signed whole by the machine that writes it.
		e.Signature = ""
		return
	}
	e.Signature = base64.RawURLEncoding.EncodeToString(ed25519.Sign(priv, msg))
}

var errUnsigned = errors.New("event carries no signature")

// forUser reports whether a machine signed the event for its user, which names the user as its
// peer and the machine's key as its signer. Every event a machine signs is, and Verify refuses
// one that is not, so an event that is not names no signer or is unsigned.
func (e *Event) forUser() bool { return e.Signer != "" && e.Signer != e.PeerID }

// Verify checks an event's signature against the key it names as its signer, and, for an event
// signed for a user, that the event's chain ties that key to the user its peer names (D-152, events
// are signed at origin over length-prefixed fields; D-219, a user is a master key that certifies
// each of their machines). An outline verifies as its whole event does.
//
// This is what makes transitive relay safe rather than merely well-behaved (§13): an event arriving
// from Alice claiming to originate with David is distinguishable from one Alice composed, because
// Alice cannot produce David's signature.
//
// A chain that carries no custody record, as a machine given a new key signs with while it waits
// for its user's passkey (D-419, a machine given a new key after a restore waits for its user's
// passkey to sign where it runs), is left to the receiver, which takes the event once it holds a
// custody record of the signer (UserState.CheckEvent). Whether the user's other records remove the
// machine is the receiver's question too, since it needs those records.
func (e *Event) Verify() error {
	if e.Signature == "" {
		return errUnsigned
	}
	// A format this build does not know is a version problem whatever the signer, so it is named
	// before the signer's key is read.
	msg, err := e.signingBytes()
	if err != nil {
		return err
	}
	pub, err := PublicFromPeerID(e.Signer)
	if err != nil {
		return fmt.Errorf("signer: %w", err)
	}
	sig, err := base64.RawURLEncoding.DecodeString(e.Signature)
	if err != nil {
		return fmt.Errorf("signature is not valid base64url: %w", err)
	}
	if !ed25519.Verify(pub, msg, sig) {
		return errors.New("signature does not match the signer that claims to have made it")
	}
	// Every event names its user as its peer and the machine key that signed it as its signer
	// (D-239, an event a machine signs for its user names the user, the signing key and the removals
	// seen), so one whose signer is its peer names no user and is refused.
	if !e.forUser() {
		return errors.New("an event whose signer is its peer is signed for no user")
	}
	if e.Chain == nil {
		return errors.New("an event signed for a user carries no chain to that user")
	}
	if e.Chain.Custody == nil && !e.Chain.IsTask() {
		return nil
	}
	if _, err := e.Chain.Verify(e.PeerID, e.Signer); err != nil {
		return fmt.Errorf("chain: %w", err)
	}
	return nil
}

// Fingerprint groups an identifier so a person can read it. It is a DISPLAY, not
// a ceremony, and nothing about looking at one marks a peer verified.
//
// A peer is verified only by an invitation link and its reply, each confirmed with a
// passkey (§25, D-451). Comparing a rendered key would be a weaker way to satisfy the
// same gate, and a gate is only as strong as the weakest ceremony that satisfies it.
// This exists for the one place a person genuinely reads an identifier -- when a key
// has changed and there are two of them side by side.
func Fingerprint(peerID string) string {
	body := keyBody(peerID)
	var out []string
	for i := 0; i < len(body); i += 4 {
		end := i + 4
		if end > len(body) {
			end = len(body)
		}
		out = append(out, body[i:end])
	}
	return strings.Join(out, " ")
}
