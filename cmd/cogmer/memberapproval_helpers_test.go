package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"
)

// Every change to a room's guest list and every verification needs its author's passkey (D-496), so
// a test that changes a list or verifies a colleague has the user's soft passkey approve it, as the
// user's tap does. Each soft passkey a test makes is kept here by the user identifier it is, so that a
// daemon's user finds theirs.

var testPasskeys struct {
	mu sync.Mutex
	m  map[string]*softPasskey
}

// registerTestPasskey keeps p under the user identifier its key is on its domain.
func registerTestPasskey(p *softPasskey) {
	if p.domain == "" {
		return
	}
	id, err := UserIDFromPublic(&p.key.PublicKey, p.domain)
	if err != nil {
		return
	}
	testPasskeys.mu.Lock()
	defer testPasskeys.mu.Unlock()
	if testPasskeys.m == nil {
		testPasskeys.m = map[string]*softPasskey{}
	}
	testPasskeys.m[id] = p
}

// testPasskeyOf is the soft passkey of user, or nil for a user no test made one for.
func testPasskeyOf(user string) *softPasskey {
	testPasskeys.mu.Lock()
	defer testPasskeys.mu.Unlock()
	return testPasskeys.m[user]
}

// noTB is a testing.TB whose Fatal panics, for a soft passkey signing outside a test's own goroutine.
type noTB struct{ testing.TB }

func (noTB) Helper()                      {}
func (noTB) Fatal(args ...any)            { panic(args) }
func (noTB) Fatalf(f string, args ...any) { panic(f) }

// assertFor is user's soft passkey's assertion over h.
func assertFor(user string, h [32]byte) (*Assertion, error) {
	p := testPasskeyOf(user)
	if p == nil {
		return nil, errors.New("no test passkey for " + user)
	}
	a := p.assert(noTB{}, h[:])
	return &a, nil
}

// testApprove is the user's passkey's approval of c, as the user's page has it signed.
func testApprove(c memberChange) (memberProof, error) {
	a := changeApproval(c, "", "", true)
	as, err := assertFor(c.User, a.Hash())
	if err != nil {
		return memberProof{}, err
	}
	a.Assertion = as
	return memberProof{Nonce: c.Nonce, Act: &a}, nil
}

// approveAndAppend prepares a change, has the user's soft passkey approve it and writes it.
func (d *Daemon) approveAndAppend(kind, roomID, user string) (*Event, error) {
	c, err := d.prepareChange(kind, roomID, user)
	if err != nil {
		return nil, err
	}
	p, err := testApprove(c)
	if err != nil {
		return nil, err
	}
	return d.appendApproved(c, p)
}

// InviteUser invites user to a room with the user's passkey's approval, as the act on the user's page
// does once the passkey signs.
func (d *Daemon) InviteUser(roomID, user string) error {
	_, err := d.approveAndAppend(GuestInvite, roomID, user)
	return err
}

func (d *Daemon) inviteUserEvent(roomID, user string) (*Event, error) {
	return d.approveAndAppend(GuestInvite, roomID, user)
}

// RevokeUser revokes user from a room with the user's passkey's approval.
func (d *Daemon) RevokeUser(roomID, user string) error {
	_, err := d.approveAndAppend(GuestRevoke, roomID, user)
	return err
}

// AckNewcomer acknowledges a newcomer to an enclave with the user's passkey's approval.
func (d *Daemon) AckNewcomer(roomID, user string) error {
	_, err := d.approveAndAppend(GuestAck, roomID, user)
	return err
}

// testLinkFragment is the fragment of the link p, as linkURL writes it.
func testLinkFragment(p linkPayload) string {
	raw, _ := json.Marshal(p)
	return base64.RawURLEncoding.EncodeToString(raw)
}

// confirmLink is d's user's passkey's confirmation of the link p, with the challenge d's machine
// gives the page, and for a reply the invitation that challenge commits to.
func (d *Daemon) confirmLink(p linkPayload, now time.Time) (*LinkConfirm, *memberChange, error) {
	var admission *memberChange
	var commit []byte
	if p.Kind == linkKindReply {
		if c, ok := d.admissionFor(p, now); ok {
			admission = c
			h := c.hash()
			commit = h[:]
		}
	}
	ch, err := d.makePageChallengeFor(now.Add(linkConfirmChallengeTTL), commit)
	if err != nil {
		return nil, nil, err
	}
	conf := newLinkConfirm(p.Kind, testLinkFragment(p), ch)
	if conf.Assertion, err = assertFor(d.id.User, conf.Hash()); err != nil {
		return nil, nil, err
	}
	return &conf, admission, nil
}

// actOnLink is the user confirming the link p with their passkey on the link's page, which then acts
// on it.
func (d *Daemon) actOnLink(p linkPayload, now time.Time) (linkResult, error) {
	if !d.id.HasUser() || !IsP256ID(d.id.User) {
		return d.actOnConfirmed(p, now, nil, nil)
	}
	conf, admission, err := d.confirmLink(p, now)
	if err != nil {
		return linkResult{}, err
	}
	return d.actOnConfirmed(p, now, conf, admission)
}

// testVerification is user's passkey's confirmation of a reply link subject sent, which is the record
// that user verified subject.
func testVerification(t testing.TB, user, subject string) *LinkConfirm {
	t.Helper()
	p := linkPayload{Kind: linkKindReply, Peer: pairingString(subject, "127.0.0.1:1", ""), Room: "room-" + randomActValue(), RoomName: "test-room", Invitation: "inv-" + randomActValue(), Machine: subject,
		Made: time.Now().Unix(), Shown: "c2hvd24", Approval: []string{"YQ", "Yg", "Yw"}}
	conf := newLinkConfirm(linkKindReply, testLinkFragment(p), "c")
	a, err := assertFor(user, conf.Hash())
	if err != nil {
		t.Fatal(err)
	}
	conf.Assertion = a
	return &conf
}

// verifyOnLists records that m's user verified peer, with the passkey's confirmation, as a link
// exchange does, and marks the colleague known first when they are not.
func verifyOnLists(t testing.TB, m *Membership, id *Identity, peer string) {
	t.Helper()
	// The machine's own chain is among the user's records, as a running machine's is, so that its
	// change to the lists counts here.
	if id.Chain != nil && !m.UserState(id.User, nil).Current(id.PeerID) {
		if err := m.StoreChain(*id.Chain); err != nil {
			t.Fatal(err)
		}
	}
	if !m.Knows(peer) {
		if err := m.RecordGiven(id, peer, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.RecordVerification(id, peer, testVerification(t, id.User, peer)); err != nil {
		t.Fatal(err)
	}
}

// approvedContent is a change to a room's guest list that author's passkey approved, as an event's
// content holds it, for a test that writes an event of its own.
func approvedContent(t testing.TB, author, room, kind, subject string, lifts []string, cutoffs map[string]int64) guestContent {
	t.Helper()
	c := memberChange{Kind: kind, User: author, Room: room, Subject: subject, Lifts: lifts, Cutoffs: cutoffs, Nonce: newChangeNonce()}
	p, err := testApprove(c)
	if err != nil {
		t.Fatal(err)
	}
	return guestContent{Format: guestFormatApproved, User: subject, Lifts: lifts, Cutoffs: cutoffs, Proof: &p}
}

// forgetOnLists forgets peer on m's machine and records the forgetting, with the passkey's approval,
// on the user's lists, as the forget act does once the passkey signs.
func forgetOnLists(t testing.TB, m *Membership, id *Identity, peer string) {
	t.Helper()
	c := m.prepareForget(id, peer)
	p, err := testApprove(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Forget(peer); err != nil {
		t.Fatal(err)
	}
	if err := m.RecordForgetting(id, peer, c.Forgets, p); err != nil {
		t.Fatal(err)
	}
}

// verifiedFor is the value of a verified field that records user verifying subject at at.
func verifiedFor(t testing.TB, user, subject, at string) verifiedValue {
	t.Helper()
	return verifiedValue{At: at, Proof: testVerification(t, user, subject)}
}
