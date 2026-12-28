package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
)

// Frozen records, produced once from a fixed key and checked in as
// testdata/vectors.json. Every other signing test signs a fresh record and then
// verifies it, so an edit to a signing function changes signer and verifier
// together and those tests keep passing. A record made before the edit, held on a
// colleague's machine, would then fail to verify with an error that reads as a
// forgery (D-058). These tests read records no edit of this code can have changed.
//
// Never regenerate the file to make a test pass. A failure here means the bytes a
// scheme signs changed, and the fix is a new scheme beside the old one. The events were
// made under format 5 as D-441 (an event is signed over a digest of its text and metadata,
// so that its outline verifies without them) and D-463 (an event's identifier is worked out
// from its room, its signer and its sequence) define it.

type frozenVectors struct {
	SeedHex string      `json:"seedHex"`
	PeerID  string      `json:"peerId"`
	Events  []wireEvent `json:"events"`
	Offer   struct {
		RoomID, RoomName, Endpoint, Timestamp, Nonce, Signature string
	} `json:"offer"`
	// SyncResponses holds a whole sync response for each wire version this build
	// reads, as text, because decoding it is the thing under test.
	SyncResponses map[string]string `json:"syncResponses"`
}

func loadVectors(t *testing.T) frozenVectors {
	t.Helper()
	raw, err := os.ReadFile("testdata/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v frozenVectors
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestTheFrozenKeyIsTheKeyTheVectorsNameSo(t *testing.T) {
	v := loadVectors(t)
	seed, _ := hex.DecodeString(v.SeedHex)
	pub := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
	if PeerIDFromPublic(pub) != v.PeerID {
		t.Fatalf("the identifier for the frozen seed changed to %s; the encoding of an identifier is part of every record", PeerIDFromPublic(pub))
	}
}

// The frozen events are a whole event a machine signed for its user with two removals seen, and
// that event's outline, which carries the same signature.
func TestAnEventSignedUnderFormat5BeforeAnyEditStillVerifies(t *testing.T) {
	v := loadVectors(t)
	if len(v.Events) != 2 {
		t.Fatal("the frozen events are missing")
	}
	for _, w := range v.Events {
		e := fromWire(w)
		if err := e.Verify(); err != nil {
			t.Errorf("frozen event %.8s (sequence %d, outline %v) no longer verifies: %v. The bytes format 5 signs have changed; add a format and leave 5 as it was (D-058)",
				e.ID(), e.PeerSequence, e.Outline, err)
		}
	}
	whole, outline := fromWire(v.Events[0]), fromWire(v.Events[1])
	if whole.Outline || !outline.Outline || whole.Signature != outline.Signature || outline.Content != "" || outline.Metadata != nil {
		t.Error("the frozen outline is not the first event's outline under its signature")
	}
}

// The hashes of the digest and of the bytes format 5 signs for each frozen event, computed from the
// layout in the comment above protocolNamespace in keys.go by a program apart from this code, which also checked
// each signature, so that an edit to the signed bytes fails here even when signer and verifier
// change together.
var frozenEventHashes = []struct{ digest, signed string }{
	{"2a83c0fd535e920f4d447e832d666ef2fbed39af042838cb3cfefc2ca0fd3cde", "fc0381fd925e21a8fe64909e9f5e26dbeedd49242e5a23b50afdd2bc801c1e0e"},
	{"2a83c0fd535e920f4d447e832d666ef2fbed39af042838cb3cfefc2ca0fd3cde", "fc0381fd925e21a8fe64909e9f5e26dbeedd49242e5a23b50afdd2bc801c1e0e"},
}

func TestTheBytesFormat5SignsAreFrozen(t *testing.T) {
	v := loadVectors(t)
	if len(v.Events) != len(frozenEventHashes) {
		t.Fatalf("%d frozen events, %d frozen hashes", len(v.Events), len(frozenEventHashes))
	}
	for i, w := range v.Events {
		e := fromWire(w)
		d, err := e.digest()
		if err != nil {
			t.Fatal(err)
		}
		msg, err := e.signingBytes()
		if err != nil {
			t.Fatal(err)
		}
		if got := sha256.Sum256(msg); hex.EncodeToString(d[:]) != frozenEventHashes[i].digest || hex.EncodeToString(got[:]) != frozenEventHashes[i].signed {
			t.Errorf("frozen event %d has digest %x and signs bytes hashing to %x, want %s and %s", i, d, got, frozenEventHashes[i].digest, frozenEventHashes[i].signed)
		}
	}
}

// The identifier of the frozen event and its outline, computed from the layout in the comment on
// Event.ID by a program apart from this code. A machine acknowledges a pushed cutoff by its
// identifier, and keeps what it delivered and owes by identifier, so an edit to how one is worked
// out would leave two builds' acknowledgements unmatched and a machine's records naming nothing
// (D-463, an event's identifier is worked out from its room, its signer and its sequence).
const frozenEventID = "deae5f454a13ff6128c9d9eded9b8495d821be639ff33499ad354a42d3f35339"

func TestTheIdentifierOfAFrozenEventIsFrozen(t *testing.T) {
	v := loadVectors(t)
	for i, w := range v.Events {
		e := fromWire(w)
		if got := e.ID(); got != frozenEventID {
			t.Errorf("frozen event %d has the identifier %s, want %s", i, got, frozenEventID)
		}
	}
}

func TestAChangeToAFrozenEventFailsVerification(t *testing.T) {
	// The checks above cannot fail if Verify accepts anything, so show it refusing.
	v := loadVectors(t)
	e := fromWire(v.Events[0])
	e.Content += "x"
	if e.Verify() == nil {
		t.Error("an altered frozen event verified")
	}
	o := fromWire(v.Events[1])
	o.Digest = strings.Repeat("0", 64)
	if o.Verify() == nil {
		t.Error("a frozen outline with another digest verified")
	}
}

// Every field an event signed for a user adds is signed, and the chain proves itself, so altering
// any of them, or carrying the event under another user, refuses it.
func TestAChangeToAFrozenEventSignedForAUserFailsVerification(t *testing.T) {
	v := loadVectors(t)
	k := testIDKeys(t)
	for name, alter := range map[string]func(*Event){
		"signer":        func(e *Event) { e.Signer = k.other.id },
		"removals seen": func(e *Event) { e.RemovalsSeen = e.RemovalsSeen[1:] },
		"no chain":      func(e *Event) { e.Chain = nil },
		"another user":  func(e *Event) { e.PeerID = k.other.id },
		"chain of another machine": func(e *Event) {
			u := newPasskeyUser(t, "frozen-v5")
			c := signedTestCustody(t, u.key, NewCustody(u.id(t), k.other.id, "m", 1, CustodyControlled), k.other.priv)
			e.Chain = &Chain{Custody: &c}
		},
	} {
		for _, w := range v.Events {
			e := fromWire(w)
			alter(&e)
			if e.Verify() == nil {
				t.Errorf("a frozen event signed for a user (outline %v) with its %s altered verified", e.Outline, name)
			}
		}
	}
	e := fromWire(v.Events[0])
	e.SigVersion = 4
	if err := e.Verify(); err == nil || !strings.Contains(err.Error(), "upgrade") {
		t.Errorf("an event under format 4 is not refused as a version problem: %v", err)
	}
}

func verifyFrozen(t *testing.T, what, peerID, sig string, msg []byte) {
	t.Helper()
	pub, err := PublicFromPeerID(peerID)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil {
		t.Fatal(err)
	}
	if !ed25519.Verify(pub, msg, raw) {
		t.Errorf("the frozen %s signature no longer verifies, so the bytes it covers changed and an older peer's messages are refused", what)
	}
	msg = append([]byte{}, msg...)
	msg[len(msg)-1] ^= 1
	if ed25519.Verify(pub, msg, raw) {
		t.Errorf("the frozen %s signature verifies over altered bytes", what)
	}
}

func TestFrozenOfferSignatureStillVerifies(t *testing.T) {
	v := loadVectors(t)
	o := v.Offer
	verifyFrozen(t, "offer", v.PeerID, o.Signature, offerBytes(v.PeerID, o.RoomID, o.RoomName, o.Endpoint, o.Timestamp, o.Nonce))
}

// A sync response at each wire version this build reads must decode, be accepted by
// speaks, and carry events that verify. Raising wireVersion without adding its
// frozen response here fails, so a new version cannot ship unrecorded.
func TestASyncResponseAtEveryReadableWireVersionStillDecodes(t *testing.T) {
	v := loadVectors(t)
	for ver := minWireVersion; ver <= wireVersion; ver++ {
		text, ok := v.SyncResponses[strconv.Itoa(ver)]
		if !ok {
			t.Errorf("no frozen sync response for wire version %d, which this build reads", ver)
			continue
		}
		var out syncResponse
		if err := json.Unmarshal([]byte(text), &out); err != nil {
			t.Errorf("v%d response does not decode: %v", ver, err)
			continue
		}
		if out.Protocol != ver || !speaks(out.Protocol) {
			t.Errorf("v%d response reads as protocol %d, speaks=%v", ver, out.Protocol, speaks(out.Protocol))
		}
		if len(out.Events) != 1 {
			t.Errorf("v%d response decodes to %d events, want 1", ver, len(out.Events))
		}
		for _, w := range out.Events {
			e := fromWire(w)
			if err := e.Verify(); err != nil {
				t.Errorf("v%d response event %.8s: %v", ver, e.ID(), err)
			}
		}
	}
}
