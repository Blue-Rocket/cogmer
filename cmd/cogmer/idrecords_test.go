package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// Fixed seeds, so the frozen identity vectors can be checked against the keys
// that made them.
const (
	seedMasterHex  = "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"
	seedSharedHex  = "b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2"
	seedMachineHex = "c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3"
	seedOtherHex   = "f6f6f6f6f6f6f6f6f6f6f6f6f6f6f6f6f6f6f6f6f6f6f6f6f6f6f6f6f6f6f6f6"
)

var frozenExpiry = time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

type idKey struct {
	priv ed25519.PrivateKey
	pub  ed25519.PublicKey
	id   string
}

func keyFromSeed(t *testing.T, seedHex string) idKey {
	t.Helper()
	seed, err := hex.DecodeString(seedHex)
	if err != nil {
		t.Fatal(err)
	}
	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)
	return idKey{priv, pub, PeerIDFromPublic(pub)}
}

type idKeys struct{ master, shared, machine, other idKey }

func testIDKeys(t *testing.T) idKeys {
	return idKeys{
		master:  keyFromSeed(t, seedMasterHex),
		shared:  keyFromSeed(t, seedSharedHex),
		machine: keyFromSeed(t, seedMachineHex),
		other:   keyFromSeed(t, seedOtherHex),
	}
}

func (k idKeys) listChange() ListChange {
	return SignListChange(k.machine.priv, k.master.id, "colleague:"+k.other.id, `{"label":"Ana Ünïcode","verified":true}`, 4)
}

func (k idKeys) entry() MachineEntry {
	return SignMachineEntry(k.machine.priv, k.master.id, k.other.id)
}

// machineChain is the machine key's chain for the passkey user u: its custody record, which u's
// passkey and the machine signed.
func (k idKeys) machineChain(t testing.TB, u *passkeyUser) Chain {
	t.Helper()
	c := signedTestCustody(t, u.key, NewCustody(u.id(t), k.machine.id, "laptop Ünïcode", 7, CustodyControlled), k.machine.priv)
	return Chain{Custody: &c}
}

func roundTrip[T any](t *testing.T, v T) T {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestEveryIdentityRecordVerifiesAfterAJSONRoundTrip(t *testing.T) {
	k := testIDKeys(t)
	u := newPasskeyUser(t, "round-trip")
	if _, err := roundTrip(t, k.machineChain(t, u)).Verify(u.id(t), k.machine.id); err != nil {
		t.Errorf("machine chain after JSON: %v", err)
	}
	e := k.entry()
	if got := roundTrip(t, e); got.Verify() != nil || got.Hash() != e.Hash() {
		t.Errorf("machine list entry after JSON: verify %v", got.Verify())
	}
}

// Each case changes one signed field and keeps the record well formed, so the
// signature is what must refuse it. A field left out of the signing bytes passes.
func wantSignatureRefusal(t *testing.T, what string, err error) {
	t.Helper()
	if err == nil {
		t.Errorf("%s: a tampered record verified, so that field is not signed", what)
	} else if !strings.Contains(err.Error(), "does not match") {
		t.Errorf("%s: refused for %q, not by its signature", what, err)
	}
}

func TestATamperedFieldOfAMachineEntryFailsVerification(t *testing.T) {
	k := testIDKeys(t)
	for name, change := range map[string]func(*MachineEntry){
		"user":    func(e *MachineEntry) { e.User = k.other.id },
		"machine": func(e *MachineEntry) { e.Machine = k.master.id },
	} {
		e := k.entry()
		change(&e)
		wantSignatureRefusal(t, name, e.Verify())
	}
	e := k.entry()
	e.Signer = k.other.id
	if e.Verify() == nil {
		t.Error("an entry naming a signer that did not sign it verified")
	}
}

func TestAnIdentityRecordUnderAnUnknownSchemeIsRefusedAsAVersionProblem(t *testing.T) {
	k := testIDKeys(t)
	u := newPasskeyUser(t, "unknown-scheme")
	for _, scheme := range []int{0, 6} {
		lc, e := k.listChange(), k.entry()
		cust := *k.machineChain(t, u).Custody
		r := Removal{User: "p256:A-NpJn6EH9se07nRCN202sqq4BT3nev4kBS6QHXPkVmj@cogmer.ai", Machine: k.machine.id}
		lc.Scheme, e.Scheme, cust.Scheme, r.Scheme = scheme, scheme, scheme, scheme
		for name, err := range map[string]error{
			"custody record":     cust.VerifyFor(u.id(t), k.machine.id),
			"machine list entry": e.Verify(),
			"removal notice":     r.Verify(),
			"list change":        lc.VerifyBy(k.machine.pub),
		} {
			if err == nil || !strings.Contains(err.Error(), "upgrade") || strings.Contains(err.Error(), "does not match") {
				t.Errorf("a %s under scheme %d: got %v, want a refusal that says to upgrade", name, scheme, err)
			}
		}
		if e.Hash() != ([32]byte{}) || cust.Hash() != ([32]byte{}) {
			t.Errorf("a record under scheme %d has a hash, which this build cannot compute", scheme)
		}
	}
}

func TestAWellFormedChainYieldsWhatItSaysAboutItsKey(t *testing.T) {
	k := testIDKeys(t)
	u := newPasskeyUser(t, "well-formed")
	chain := k.machineChain(t, u)
	link, err := chain.Verify(u.id(t), k.machine.id)
	if err != nil {
		t.Fatal(err)
	}
	want := ChainLink{User: u.id(t), Machine: k.machine.id, Kind: KindMachine,
		Name: "laptop Ünïcode", Serial: 7, Signer: k.machine.id, Custody: link.Custody}
	if link != want || link.Custody == nil || link.Custody.Hash() != chain.Custody.Hash() {
		t.Errorf("machine chain link is %+v, want %+v", link, want)
	}
}

func TestEveryBrokenLinkOfAChainIsRefusedAndNamed(t *testing.T) {
	k := testIDKeys(t)
	u, other := newPasskeyUser(t, "broken"), newPasskeyUser(t, "broken-other")
	for name, tc := range map[string]struct {
		chain  func() Chain
		user   string
		signer string
		want   string
	}{
		"another user's chain": {func() Chain { return k.machineChain(t, u) }, other.id(t), k.machine.id, "custody"},
		"no custody record":    {func() Chain { return Chain{} }, u.id(t), k.machine.id, "no custody record"},
		"custody record signed by another passkey": {func() Chain {
			c := signedTestCustody(t, other.key, NewCustody(u.id(t), k.machine.id, "m", 1, CustodyControlled), k.machine.priv)
			return Chain{Custody: &c}
		}, u.id(t), k.machine.id, "custody"},
		"custody record the machine did not sign": {func() Chain {
			c := *k.machineChain(t, u).Custody
			c.Signature = ""
			return Chain{Custody: &c}
		}, u.id(t), k.machine.id, "custody"},
		"machine key that is not the signer": {func() Chain { return k.machineChain(t, u) }, u.id(t), k.other.id, "another machine"},
		"machine key with a join record": {func() Chain {
			c := k.machineChain(t, u)
			c.Joins = []CloudJoin{{Scheme: cloudJoinScheme, User: u.id(t), Session: k.machine.id, Room: "room-a"}}
			return c
		}, u.id(t), k.machine.id, "join records under a machine key"},
	} {
		_, err := tc.chain().Verify(tc.user, tc.signer)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want an error naming %q", name, err, tc.want)
		}
	}
}

func TestNoPrivateKeyAppearsInARecordOrAnError(t *testing.T) {
	k := testIDKeys(t)
	u := newPasskeyUser(t, "no-private-key")
	var text strings.Builder
	for _, v := range []any{k.entry(), k.listChange(), k.machineChain(t, u)} {
		raw, _ := json.Marshal(v)
		text.Write(raw)
	}
	_, err := k.machineChain(t, u).Verify(u.id(t), k.other.id)
	text.WriteString(err.Error())
	for _, key := range []idKey{k.master, k.machine} {
		for _, enc := range []*base64.Encoding{base64.RawURLEncoding, base64.RawStdEncoding} {
			if strings.Contains(text.String(), enc.EncodeToString(key.priv.Seed())) {
				t.Error("a private key's seed appears in a record or an error")
			}
		}
	}
}

// Frozen identity records, produced once from the seeds above and checked in as
// testdata/identity_vectors.json, for the reason vectors_test.go gives: a test
// that signs and then verifies cannot see a change to the signing bytes, and a
// record a colleague already holds can.
//
// Never regenerate the file to make a test pass. A failure here means the bytes a
// scheme signs changed, and the fix is a new scheme beside the old one.

type frozenIdentity struct {
	Keys struct {
		Master, Machine string
	} `json:"keys"`
	ListChange struct {
		Record ListChange `json:"record"`
		Hash   string     `json:"hash"`
	} `json:"listChange"`
}

func loadIdentityVectors(t *testing.T) frozenIdentity {
	t.Helper()
	raw, err := os.ReadFile("testdata/identity_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v frozenIdentity
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestAChangeToAFrozenIdentityRecordFailsVerification(t *testing.T) {
	// The check below cannot fail if verification accepts anything.
	k := testIDKeys(t)
	v := loadIdentityVectors(t)
	v.ListChange.Record.Value += "x"
	if v.ListChange.Record.VerifyBy(k.machine.pub) == nil {
		t.Error("an altered frozen list change verified")
	}
}

// The bytes a machine list entry and a task's renewal sign, for fixed fields. The expected hashes
// were computed from the layout in the comments of SignMachineEntry and TaskRenewal.signingBytes by
// a program apart from this code, so an edit to the signing bytes fails here even when signer and
// verifier change together.
func TestTheBytesAMachineSignsForAListEntryAndARenewalAreFrozen(t *testing.T) {
	const user = "p256:A-NpJn6EH9se07nRCN202sqq4BT3nev4kBS6QHXPkVmj@cogmer.ai"
	const machine = "ed25519:ebVWLo_mVPlAeLES6KmLp5AfhTrmlb7X4OORC60ElmQ"
	const other = "ed25519:1AS8RFZa7buJkVDlsLOzK5RBvwy3iEwzEw2o28J90s8"
	e := MachineEntry{Scheme: idRecordScheme, User: user, Machine: other, Signer: machine}
	r := TaskRenewal{Scheme: taskRenewalScheme, User: user, Machine: machine, Session: other, Expires: "2026-12-17T00:00:00Z"}
	for name, got := range map[string][32]byte{"entry": e.Hash(), "renewal": recordHash(r.signingBytes())} {
		if want := frozenMachineHashes[name]; hex.EncodeToString(got[:]) != want {
			t.Errorf("%s hashes to %x, want %s", name, got, want)
		}
	}
}

var frozenMachineHashes = map[string]string{
	"entry":   "e332b283d0a73354aba0d075753acc7448fe833da30353905e39d2d96eb7fc09",
	"renewal": "75c5e7409913257a6f582603a357fc25473c8f087b032bb25c60fe89eb5d03ae",
}

func TestFrozenListChangeStillVerifiesAndHashesAsItDid(t *testing.T) {
	k := testIDKeys(t)
	v := loadIdentityVectors(t)
	lc := v.ListChange.Record
	if err := lc.VerifyBy(k.machine.pub); err != nil {
		t.Errorf("frozen list change no longer verifies: %v; the bytes scheme v1 signs have changed; add a scheme and leave v1 as it was (D-058, signature schemes are kept, never replaced)", err)
	}
	h := lc.Hash()
	if got := hex.EncodeToString(h[:]); got != v.ListChange.Hash {
		t.Errorf("frozen list change hashes to %s, was %s; a hash is how machines name a record to one another", got, v.ListChange.Hash)
	}
	if lc != k.listChange() {
		t.Error("signing the frozen list change's fields again gives another record")
	}

	// The encoding the design states, written out without the code's helpers.
	var b []byte
	str := func(s string) { b = append(binary.BigEndian.AppendUint32(b, uint32(len(s))), s...) }
	str("peer-room/list-change/v1")
	str(v.Keys.Master)
	str("colleague:" + k.other.id)
	str(`{"label":"Ana Ünïcode","verified":true}`)
	b = binary.BigEndian.AppendUint64(b, 4)
	str(v.Keys.Machine)
	if h := sha256.Sum256(b); hex.EncodeToString(h[:]) != v.ListChange.Hash {
		t.Error("the frozen list change is not a hash of user, entry, value, counter and signer under its tag")
	}
}

func TestAListChangeVerifiesAfterAJSONRoundTrip(t *testing.T) {
	k := testIDKeys(t)
	lc := k.listChange()
	if lc.Scheme != 1 {
		t.Errorf("a list change is signed under scheme %d, want 1", lc.Scheme)
	}
	if got := roundTrip(t, lc); got.VerifyBy(k.machine.pub) != nil || got.Hash() != lc.Hash() {
		t.Errorf("list change after JSON: verify %v, hash changed %v", got.VerifyBy(k.machine.pub), got.Hash() != lc.Hash())
	}
}

func TestATamperedFieldOfAListChangeFailsVerification(t *testing.T) {
	k := testIDKeys(t)
	for name, change := range map[string]func(*ListChange){
		"user":    func(c *ListChange) { c.User = k.other.id },
		"entry":   func(c *ListChange) { c.Entry = "room:" + k.other.id },
		"value":   func(c *ListChange) { c.Value = `{"label":"Ana Ünïcodf","verified":true}` },
		"counter": func(c *ListChange) { c.Counter = 5 },
	} {
		c := k.listChange()
		change(&c)
		wantSignatureRefusal(t, name, c.VerifyBy(k.machine.pub))
	}
}

func TestAListChangeIsRefusedForAnotherSignerNoEntryOrACounterOfZero(t *testing.T) {
	k := testIDKeys(t)
	for name, tc := range map[string]struct {
		change func(*ListChange)
		by     ed25519.PublicKey
		want   string
	}{
		"checked by another key": {func(*ListChange) {}, k.other.pub, "signer other than"},
		"signer renamed":         {func(c *ListChange) { c.Signer = k.other.id }, k.other.pub, "does not match"},
		"no entry":               {func(c *ListChange) { c.Entry = "" }, k.machine.pub, "no entry"},
		"counter 0":              {func(c *ListChange) { c.Counter = 0 }, k.machine.pub, "counter 0"},
	} {
		c := k.listChange()
		tc.change(&c)
		if err := c.VerifyBy(tc.by); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want an error saying %q", name, err, tc.want)
		}
	}
	signed := SignListChange(k.machine.priv, k.master.id, "", "v", 1)
	if signed.VerifyBy(k.machine.pub) == nil {
		t.Error("a list change signed with no entry verified")
	}
}

// A room's identifier is computed by every guest's machine from the founding
// self-invitation, so a change to how it is computed founds every existing room
// anew and admits nobody. Never regenerate this value to make the test pass; a
// failure means the computation changed, and the fix is a new version beside it.
func TestARoomIdentifierIsTheFrozenHashOfItsCreatorAndNonce(t *testing.T) {
	k := testIDKeys(t)
	const frozen = "aNpd4CVD4nmqnuipDPasfnGeIEMRLLWm0-2C_Gsi-kg"
	nonce := []byte("founding-nonce-0123456789abcdef")
	if got := RoomIDFor(k.master.id, nonce); got != frozen {
		t.Fatalf("RoomIDFor gives %s, was %s", got, frozen)
	}
	if RoomIDFor(k.other.id, nonce) == frozen {
		t.Error("another creator with the same nonce gives the same room")
	}
	if RoomIDFor(k.master.id, append(nonce, 0)) == frozen {
		t.Error("another nonce gives the same room")
	}
	// Length prefixes keep a creator and a nonce from running together.
	if RoomIDFor("ab", []byte("c")) == RoomIDFor("a", []byte("bc")) {
		t.Error("two splits of one string give one room")
	}
}
