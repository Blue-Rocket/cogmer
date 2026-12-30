package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// --- a change to who reads a room or whom the user trusts needs its author's passkey (D-496) ---

// forgedChange is a change to the guest list that a machine's key signs, as whoever copied the key
// file can, with what the change carries in place of its author's passkey's approval of it.
type forgedChange struct {
	name    string
	kind    string
	content func(t *testing.T, c *chainRoom, mal *testUser, other Room) string
}

// forgedChanges are the ways a copied machine key could try to let a stranger in, put a guest out or
// vouch for a stranger without its user's passkey: with no approval, with another passkey's, with an
// approval of the same change in another room, with an approval of another change, with an
// assertion over something else, and in the format whose only counting change is a founding.
func forgedChanges() []forgedChange {
	mustJSON := func(v any) string {
		raw, _ := json.Marshal(v)
		return string(raw)
	}
	invite := func(t *testing.T, c *chainRoom, user string) memberChange {
		return memberChange{Kind: GuestInvite, User: c.taraU.id, Room: c.room.RoomID, Subject: user, Nonce: newChangeNonce()}
	}
	approved := func(t *testing.T, ch memberChange) memberProof {
		p, err := testApprove(ch)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	return []forgedChange{
		{"an invitation with no approval", GuestInvite, func(t *testing.T, c *chainRoom, mal *testUser, _ Room) string {
			return mustJSON(guestContent{Format: guestFormatApproved, User: mal.id})
		}},
		{"an invitation in the format that counts only a founding", GuestInvite, func(t *testing.T, c *chainRoom, mal *testUser, _ Room) string {
			return mustJSON(guestContent{Format: guestFormatFounding, User: mal.id})
		}},
		{"an invitation approved by another user's passkey", GuestInvite, func(t *testing.T, c *chainRoom, mal *testUser, _ Room) string {
			ch := invite(t, c, mal.id)
			a := changeApproval(ch, "", "", true)
			as, err := assertFor(mal.id, a.Hash())
			if err != nil {
				t.Fatal(err)
			}
			a.Assertion = as
			return mustJSON(guestContent{Format: guestFormatApproved, User: mal.id, Proof: &memberProof{Nonce: ch.Nonce, Act: &a}})
		}},
		{"an invitation whose assertion signs something else", GuestInvite, func(t *testing.T, c *chainRoom, mal *testUser, _ Room) string {
			ch := invite(t, c, mal.id)
			a := changeApproval(ch, "", "", true)
			as, err := assertFor(c.taraU.id, invite(t, c, mal.id).hash())
			if err != nil {
				t.Fatal(err)
			}
			a.Assertion = as
			return mustJSON(guestContent{Format: guestFormatApproved, User: mal.id, Proof: &memberProof{Nonce: ch.Nonce, Act: &a}})
		}},
		{"an invitation approved for another room", GuestInvite, func(t *testing.T, c *chainRoom, mal *testUser, other Room) string {
			ch := invite(t, c, mal.id)
			ch.Room = other.RoomID
			p := approved(t, ch)
			return mustJSON(guestContent{Format: guestFormatApproved, User: mal.id, Proof: &p})
		}},
		{"an invitation carrying the approval of inviting somebody else", GuestInvite, func(t *testing.T, c *chainRoom, mal *testUser, _ Room) string {
			p := approved(t, invite(t, c, c.benU.id))
			return mustJSON(guestContent{Format: guestFormatApproved, User: mal.id, Proof: &p})
		}},
		{"an invitation whose lifts its approval does not name", GuestInvite, func(t *testing.T, c *chainRoom, mal *testUser, _ Room) string {
			ch := invite(t, c, mal.id)
			p := approved(t, ch)
			return mustJSON(guestContent{Format: guestFormatApproved, User: mal.id, Lifts: []string{"a revocation"}, Proof: &p})
		}},
		{"a revocation with no approval", GuestRevoke, func(t *testing.T, c *chainRoom, _ *testUser, _ Room) string {
			return mustJSON(guestContent{Format: guestFormatApproved, User: c.benU.id})
		}},
		{"a revocation whose cutoffs its approval does not name", GuestRevoke, func(t *testing.T, c *chainRoom, _ *testUser, _ Room) string {
			ch := memberChange{Kind: GuestRevoke, User: c.taraU.id, Room: c.room.RoomID, Subject: c.benU.id, Nonce: newChangeNonce()}
			p := approved(t, ch)
			return mustJSON(guestContent{Format: guestFormatApproved, User: c.benU.id, Cutoffs: map[string]int64{c.ben.d.id.PeerID: 0}, Proof: &p})
		}},
		{"an acknowledgement with no approval", GuestAck, func(t *testing.T, c *chainRoom, mal *testUser, _ Room) string {
			return mustJSON(guestContent{Format: guestFormatApproved, User: c.benU.id})
		}},
		{"an acknowledgement approved as an invitation", GuestAck, func(t *testing.T, c *chainRoom, mal *testUser, _ Room) string {
			p := approved(t, invite(t, c, c.benU.id))
			return mustJSON(guestContent{Format: guestFormatApproved, User: c.benU.id, Proof: &p})
		}},
		{"a vouch with no verification", GuestVouch, func(t *testing.T, c *chainRoom, mal *testUser, _ Room) string {
			return mustJSON(vouchContent{Format: vouchFormat, User: mal.id, Name: "Ben"})
		}},
		{"a vouch whose verification another user's passkey signed", GuestVouch, func(t *testing.T, c *chainRoom, mal *testUser, _ Room) string {
			return mustJSON(vouchContent{Format: vouchFormat, User: mal.id, Name: "Ben", Verified: testVerification(t, mal.id, mal.id)})
		}},
		{"a vouch carrying the verification of somebody else", GuestVouch, func(t *testing.T, c *chainRoom, mal *testUser, _ Room) string {
			return mustJSON(vouchContent{Format: vouchFormat, User: mal.id, Name: "Ben", Verified: testVerification(t, c.taraU.id, c.benU.id)})
		}},
	}
}

// A change to the guest list or a vouch that a user's machine key signed without its user's passkey's
// approval of exactly that change counts on no machine: not on a colleague's, not on the user's own
// other machine, not on the machine that signed it. Each forged change is set beside the same change
// approved, which counts, so that the check is shown able to fail.
func TestAMembershipChangeWithoutItsAuthorsPasskeyCountsOnNoMachine(t *testing.T) {
	for _, f := range forgedChanges() {
		t.Run(f.name, func(t *testing.T) {
			c := newChainRoom(t)
			c.vouchAll(t)
			c.syncLinks(t)
			mal := newTestUser(t)
			other, err := c.tara.d.FoundRoom(false, false)
			if err != nil {
				t.Fatal(err)
			}
			taraDesk := newUserPeer(t, c.room.RoomID, c.room.RoomName, c.taraU.machine(t, "tara-desk"))
			// Tara's laptop key, copied, signs the change as the room's next event from that machine.
			c.tara.d.mu.Lock()
			ev, err := c.tara.d.appendLocal(c.tara.store, c.room, "", f.kind, f.content(t, c, mal, other), nil)
			c.tara.d.mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := guestEventFrom(*ev); ok {
				t.Fatalf("the forged change reads as a change to the guest list: %s", ev.Content)
			}
			c.syncLinks(t)
			pull(t, taraDesk, c.tara)
			for name, p := range map[string]*offlinePeer{"tara's laptop": c.tara, "tara's desk": taraDesk, "ben": c.ben, "cleo": c.cleo, "dev": c.dev} {
				g, _, err := p.d.resolveRoomGuests(p.store, c.room.RoomID)
				if err != nil {
					t.Fatal(err)
				}
				if g.Admitted[mal.id] || !g.Admitted[c.benU.id] {
					t.Errorf("%s's machine has the list %v after the forged change", name, g.Admitted)
				}
				for _, v := range g.Vouches {
					if v.Subject == mal.id {
						t.Errorf("%s's machine counts a vouch for the stranger", name)
					}
				}
				if p != taraDesk && p.d.trustIn(c.room.RoomID).accepts(mal.id) {
					t.Errorf("%s accepts the stranger", name)
				}
			}
		})
	}

	// The control: an invitation of the stranger that Tara's passkey approved counts on every machine.
	c := newChainRoom(t)
	mal := newTestUser(t)
	if err := c.tara.d.InviteUser(c.room.RoomID, mal.id); err != nil {
		t.Fatal(err)
	}
	c.syncLinks(t)
	for _, p := range c.all() {
		if !p.d.guestList(c.room.RoomID).Admitted[mal.id] {
			t.Errorf("%s's machine does not count an invitation Tara's passkey approved", p.d.id.Chain.MachineName())
		}
	}
}

// An approval names the change it approves and nothing else: posted again for the same change it
// is the same change, so a copy of a revocation the user lifted stays lifted, and a copy of an
// invitation the user revoked lets nobody back in (D-235, a room's one guest list, changed by any guest through events in the room, decides whose events count) (D-496, a change to who may read a room or whom the user trusts counts only with its author's passkey on it).
func TestAReplayedApprovalChangesNothingTheUserUndid(t *testing.T) {
	c := newChainRoom(t)
	// Tara revokes Ben, keeping the revocation's event, and lets him back in.
	if err := c.tara.d.RevokeUser(c.room.RoomID, c.benU.id); err != nil {
		t.Fatal(err)
	}
	var revocation, invitation Event
	for _, e := range heldEvents(t, c.tara, c.room.RoomID) {
		if g, ok := guestEventFrom(e); ok && g.Subject == c.benU.id && g.Author == c.taraU.id {
			switch g.Kind {
			case GuestRevoke:
				revocation = e
			case GuestInvite:
				invitation = e
			}
		}
	}
	if err := c.tara.d.InviteUser(c.room.RoomID, c.benU.id); err != nil {
		t.Fatal(err)
	}
	if !c.tara.d.guestList(c.room.RoomID).Admitted[c.benU.id] {
		t.Fatal("setup: Ben is not back in")
	}
	// The copied key posts the revocation's content again as a new event.
	c.tara.d.mu.Lock()
	_, err := c.tara.d.appendLocal(c.tara.store, c.room, "", GuestRevoke, revocation.Content, nil)
	c.tara.d.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	g, _, err := c.tara.d.resolveRoomGuests(c.tara.store, c.room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	if !g.Admitted[c.benU.id] {
		t.Error("a copy of a revocation the user lifted put Ben out again")
	}

	// Tara revokes Cleo for good; a copy of the invitation that first let Cleo in lets nobody back.
	if err := c.tara.d.RevokeUser(c.room.RoomID, c.cleoU.id); err != nil {
		t.Fatal(err)
	}
	for _, e := range heldEvents(t, c.tara, c.room.RoomID) {
		if g, ok := guestEventFrom(e); ok && g.Kind == GuestInvite && g.Subject == c.cleoU.id && g.Author == c.taraU.id {
			invitation = e
		}
	}
	c.tara.d.mu.Lock()
	_, err = c.tara.d.appendLocal(c.tara.store, c.room, "", GuestInvite, invitation.Content, nil)
	c.tara.d.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if g, _, _ := c.tara.d.resolveRoomGuests(c.tara.store, c.room.RoomID); g.Admitted[c.cleoU.id] {
		t.Error("a copy of an invitation the user revoked let Cleo back in")
	}
}

// The trace's exploit, on the user's lists: a copied machine key writes that the user verified a
// stranger, by every means a list change could say so, that the user forgot a colleague, and copies
// of the user's own earlier records. None of it makes the user's other machine trust the stranger or
// stop trusting the colleague, while the same records carrying the user's passkey's confirmation do
// count (D-496).
func TestACopiedMachineKeyCannotMakeTheUsersMachinesTrustAnyone(t *testing.T) {
	u := newTestUser(t)
	desk, stolen := u.machine(t, "desk"), u.machine(t, "stolen")
	m := listsMachine(t, desk, stolen)
	mal, ben := newTestUser(t), newTestUser(t)
	at := time.Now().UTC().Format(time.RFC3339)
	pre := entryColleague + mal.id + ":"
	putChange(t, m, stolen, pre+fieldLabel, "Ben", 1)
	putChange(t, m, stolen, pre+fieldVerified, at, 2)
	putChange(t, m, stolen, pre+fieldVerified, verifiedValue{At: at}, 3)
	putChange(t, m, stolen, pre+fieldVerified, verifiedValue{At: at, Proof: testVerification(t, ben.id, mal.id)}, 4)
	putChange(t, m, stolen, pre+fieldVerified, verifiedValue{At: at, Proof: testVerification(t, u.id, ben.id)}, 5)
	putChange(t, m, stolen, pre+fieldVerifiedBy, verifiedByLink, 6)
	// The control: the user's passkey's confirmation of a link Ben sent verifies Ben, whichever of the
	// user's machines carried it.
	first := verifiedFor(t, u.id, ben.id, at)
	putChange(t, m, stolen, entryColleague+ben.id+":"+fieldVerified, first, 1)
	putChange(t, m, stolen, entryColleague+ben.id+":"+fieldForgotten, forgetValue{Forgotten: true}, 2)
	if err := m.ApplyUserLists(desk); err != nil {
		t.Fatal(err)
	}
	if m.IsVerified(mal.id) || m.lists(u.id).colleagues[mal.id].Verified != "" || m.VerifiedBy(mal.id) == verifiedByLink {
		t.Fatal("a list change with no confirmation of the user's passkey verified a stranger")
	}
	if !m.IsVerified(ben.id) {
		t.Fatal("the user's passkey's confirmation verified nobody, or a forgetting with no approval forgot Ben")
	}

	// The user forgets Ben with their passkey, then verifies him again by a new link.
	forget := m.prepareForget(desk, ben.id)
	p, err := testApprove(forget)
	if err != nil {
		t.Fatal(err)
	}
	old := forgetValue{Forgotten: true, Forgets: forget.Forgets, Proof: &p}
	putChange(t, m, desk, entryColleague+ben.id+":"+fieldForgotten, old, 3)
	if err := m.ApplyUserLists(desk); err != nil {
		t.Fatal(err)
	}
	if m.Knows(ben.id) {
		t.Fatal("the user's passkey's forgetting did not forget Ben")
	}
	// A copy of the verification it undid, written again under a higher counter, verifies nobody.
	putChange(t, m, stolen, entryColleague+ben.id+":"+fieldVerified, first, 50)
	if err := m.ApplyUserLists(desk); err != nil {
		t.Fatal(err)
	}
	if m.IsVerified(ben.id) {
		t.Fatal("a copy of a verification the user's forgetting undid verified Ben again")
	}
	putChange(t, m, desk, entryColleague+ben.id+":"+fieldVerified, verifiedFor(t, u.id, ben.id, time.Now().UTC().Add(time.Minute).Format(time.RFC3339)), 9)
	if err := m.ApplyUserLists(desk); err != nil {
		t.Fatal(err)
	}
	if !m.IsVerified(ben.id) {
		t.Fatal("a new verification after the forgetting did not verify Ben")
	}
	// A copy of the old forgetting, written again under a higher counter, forgets nothing made since.
	putChange(t, m, stolen, entryColleague+ben.id+":"+fieldForgotten, old, 100)
	if err := m.ApplyUserLists(desk); err != nil {
		t.Fatal(err)
	}
	if !m.Knows(ben.id) || !m.IsVerified(ben.id) {
		t.Fatal("a copy of an old forgetting undid the verification made after it")
	}
}

// The acts the user approves on their page with one tap each carry that tap's assertion to every
// machine: an invitation, a revocation, an enclave acknowledgement and a forgetting each count on a
// colleague's machine or the user's other machine, and nothing else is asked of the user (D-478; D-496).
func TestEachActTheUserApprovesCarriesItsTapToEveryMachine(t *testing.T) {
	m := newMachine(t)
	p := newSoftPasskey(t)
	makePasskeyUser(t, m, p)
	room, err := m.d.foundRoom(false, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	sam := newSoftPasskey(t).ID(t)
	if err := m.d.members.Record(sam, "Sam", "a test"); err != nil {
		t.Fatal(err)
	}
	approve := func(req actRequest) actResult {
		t.Helper()
		var asked struct{ ID string }
		m.local(t, "/act/ask", req, &asked)
		var page passkeyPage
		m.local(t, "/act/approve", map[string]string{"id": asked.ID}, &page)
		if page.Status != "sign" {
			t.Fatalf("the act did not go to the passkey: %+v", page)
		}
		var done actResult
		m.local(t, "/identity/passkey/signed", signedBy(t, p, "Y3JlZA", page), &done)
		return done
	}
	counted := func(kind string) bool {
		store, _ := m.d.storeFor(room.RoomID)
		evs, err := store.ListRoom(room.RoomID)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range evs {
			if e.EventType != kind || strings.Contains(e.Content, `"nonce":"`) && !strings.Contains(e.Content, `"proof"`) {
				continue
			}
			var c guestContent
			if json.Unmarshal([]byte(e.Content), &c) != nil || c.Proof == nil || c.Proof.Act == nil || c.Proof.Act.SubjectName != "" {
				t.Errorf("the %s carries no approval, or carries the name the user's page showed: %s", kind, e.Content)
			}
			if _, ok := guestEventFrom(e); ok {
				return true
			}
		}
		return false
	}
	if done := approve(actRequest{Act: actInvite, RoomID: room.RoomID, Peer: sam, Asked: true}); done.Status != "act" || !counted(GuestInvite) {
		t.Fatalf("the approved invitation does not count: %+v", done)
	}
	if done := approve(actRequest{Act: actRevoke, RoomID: room.RoomID, Peer: sam, Asked: true}); done.Status != "act" || !counted(GuestRevoke) {
		t.Fatalf("the approved revocation does not count: %+v", done)
	}
	if m.d.guestList(room.RoomID).Admitted[sam] {
		t.Fatal("Sam is still on the list after the revocation")
	}
	verifyOnLists(t, m.d.members, m.d.id, sam)
	if done := approve(actRequest{Act: actForget, Peer: sam, Asked: true}); done.Status != "act" || m.d.members.Knows(sam) {
		t.Fatalf("the approved forgetting did not forget Sam: %+v", done)
	}
	if v := m.d.members.lists(m.d.id.User).colleagues[sam]; !v.Forgotten || v.Verified != "" {
		t.Fatalf("the user's lists do not hold the forgetting: %+v", v)
	}
}

// Acknowledging a newcomer to an enclave from the room's page goes to the passkey, on a computer as on
// a hosted page, and counts only once the passkey signs (D-377; D-496).
func TestAcknowledgingANewcomerGoesToThePasskey(t *testing.T) {
	m := newMachine(t)
	p := newSoftPasskey(t)
	makePasskeyUser(t, m, p)
	room, err := m.d.foundRoom(false, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var res guestChangeResponse
	m.local(t, "/room/guests", guestChangeRequest{Op: "ack", RoomID: room.RoomID, User: newSoftPasskey(t).ID(t)}, &res)
	if res.Error == "" {
		t.Fatal("the local guest route acknowledged a newcomer with no passkey")
	}
	var page passkeyPage
	m.local(t, "/room/ack", map[string]string{"roomId": room.RoomID, "user": newSoftPasskey(t).ID(t)}, &page)
	// An ordinary room holds nobody's turns from a newcomer, so nobody waits to be acknowledged there
	// and the act is refused before the tap.
	if page.Error == "" || page.Status == "sign" {
		t.Fatalf("acknowledging in an ordinary room was answered %+v", page)
	}
}

// A copied machine key that signs a second event at the sequence of a change the user's passkey
// approved makes that change count for nobody where both arrive, and another machine of the user
// posts the change again under a sequence of its own, where it counts as the same change (D-496).
func TestAChangeVoidedByAConflictAtItsSequenceIsPostedAgainByAnotherMachine(t *testing.T) {
	c := newChainRoom(t)
	taraDesk := newUserPeer(t, c.room.RoomID, c.room.RoomName, c.taraU.machine(t, "tara-desk"))
	if err := c.tara.d.RevokeUser(c.room.RoomID, c.benU.id); err != nil {
		t.Fatal(err)
	}
	var revocation Event
	for _, e := range heldEvents(t, c.tara, c.room.RoomID) {
		if g, ok := guestEventFrom(e); ok && g.Kind == GuestRevoke && g.Subject == c.benU.id {
			revocation = e
		}
	}
	pull(t, c.cleo, c.tara)
	pull(t, taraDesk, c.tara)
	forged := Event{PeerSequence: revocation.PeerSequence, RoomID: c.room.RoomID, Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		UserDisplayName: "tara", EventType: EventUserPrompt, Content: "a turn at the revocation's sequence"}
	signFor(&forged, c.tara.d.id)
	for _, p := range []*offlinePeer{c.cleo, taraDesk} {
		f := forged
		if res, err := p.store.Insert(&f); err != nil || res != InsertConflict {
			t.Fatalf("the forged event was %v (%v), want a conflict", res, err)
		}
		if g, _, _ := p.d.resolveRoomGuests(p.store, c.room.RoomID); !g.Admitted[c.benU.id] {
			t.Fatal("setup: the conflict left the revocation counting, so this test shows nothing")
		}
	}
	room, ok := taraDesk.d.members.RoomByID(c.room.RoomID)
	if !ok {
		t.Fatal("tara's desk holds no room")
	}
	taraDesk.d.postRoomVouches(room)
	// The repost reaches Cleo by any machine that carries it, as an event does.
	carry(t, taraDesk, c.cleo, c.room.RoomID)
	for name, p := range map[string]*offlinePeer{"tara's desk": taraDesk, "cleo": c.cleo} {
		if g, _, _ := p.d.resolveRoomGuests(p.store, c.room.RoomID); g.Admitted[c.benU.id] {
			t.Errorf("%s's machine has Ben back in after the revocation was posted again", name)
		}
	}
}

// A copied machine key that writes, above the user's approved forgetting, that the colleague is not
// forgotten brings them back at most as a colleague nobody verified: the machine that had them
// verified takes the verification away, and removing the machine that carried the forgetting brings
// back nothing it undid (D-498).
func TestACopiedKeyCannotKeepAForgottenColleagueVerified(t *testing.T) {
	u := newTestUser(t)
	desk, laptop, stolen := u.machine(t, "desk"), u.machine(t, "laptop"), u.machine(t, "stolen")
	m := listsMachine(t, desk, laptop, stolen)
	ben := newTestUser(t)
	at := time.Now().UTC().Format(time.RFC3339)
	putChange(t, m, desk, entryColleague+ben.id+":"+fieldVerified, verifiedFor(t, u.id, ben.id, at), 1)
	if err := m.ApplyUserLists(desk); err != nil {
		t.Fatal(err)
	}
	if !m.IsVerified(ben.id) {
		t.Fatal("setup: Ben is not verified")
	}
	forget := m.prepareForget(laptop, ben.id)
	p, err := testApprove(forget)
	if err != nil {
		t.Fatal(err)
	}
	putChange(t, m, laptop, entryColleague+ben.id+":"+fieldForgotten, forgetValue{Forgotten: true, Forgets: forget.Forgets, Proof: &p}, 1)
	putChange(t, m, stolen, entryColleague+ben.id+":"+fieldForgotten, forgetValue{}, 2)
	if err := m.ApplyUserLists(desk); err != nil {
		t.Fatal(err)
	}
	if m.IsVerified(ben.id) {
		t.Fatal("a change saying Ben is not forgotten kept him verified after the user's passkey forgot him")
	}
	putRemoval(t, m, u.remove(t, laptop.PeerID))
	if err := m.ApplyUserLists(desk); err != nil {
		t.Fatal(err)
	}
	if m.IsVerified(ben.id) {
		t.Fatal("removing the machine that carried the forgetting verified Ben again")
	}
}

// A reply's confirmation admits only the invitation whose whole hash its challenge carries, so that
// a machine answering the page, which chooses the invitation's random value, cannot find two
// invitations, to two rooms, that one tap admits (D-497, the user's tap that makes a change to who
// reads a room is the approval the change carries).
func TestAReplysChallengeCommitsToTheWholeHashOfTheInvitation(t *testing.T) {
	m := newMachine(t)
	m.use(t)
	c := memberChange{Kind: GuestInvite, User: "p256:u@example.test", Room: "room-a", Subject: "p256:v@example.test", Nonce: newChangeNonce()}
	h := c.hash()
	whole, err := m.d.makePageChallengeFor(time.Now().Add(time.Minute), h[:])
	if err != nil {
		t.Fatal(err)
	}
	if !admissionChallenge(whole, c) || !m.d.pageChallengeUsable(whole) {
		t.Fatal("a challenge carrying the invitation's whole hash does not commit to it, or is not one the machine made")
	}
	other := append(append([]byte{}, h[:16]...), make([]byte, 16)...)
	half, err := m.d.makePageChallengeFor(time.Now().Add(time.Minute), other)
	if err != nil {
		t.Fatal(err)
	}
	if admissionChallenge(half, c) {
		t.Fatal("a challenge sharing only the start of the invitation's hash commits to it")
	}
	if _, err := m.d.makePageChallengeFor(time.Now().Add(time.Minute), h[:16]); err == nil {
		t.Fatal("a challenge was made from part of a hash")
	}
}

// testVerificationAt is testVerification with the time the link's page put on the confirmation.
func testVerificationAt(t testing.TB, user, subject string, at int64) *LinkConfirm {
	t.Helper()
	p := linkPayload{Kind: linkKindReply, Peer: pairingString(subject, "127.0.0.1:1", ""), Room: "room-" + randomActValue(), RoomName: "test-room", Invitation: "inv-" + randomActValue(), Machine: subject,
		Made: time.Now().Unix(), Shown: "c2hvd24", Approval: []string{"YQ", "Yg", "Yw"}}
	conf := newLinkConfirm(linkKindReply, testLinkFragment(p), "c")
	conf.At = at
	a, err := assertFor(user, conf.Hash())
	if err != nil {
		t.Fatal(err)
	}
	conf.Assertion = a
	return &conf
}

// A confirmation that a copied machine key kept unseen from before a forgetting, such as one it took
// by answering the link's page in the machine's name and refusing the page, verifies nobody once
// posted after the forgetting, which undoes every verification of the colleague confirmed before it
// whether or not it names it; a verification confirmed after the forgetting stands (D-498, a colleague is verified on the user's lists while a verification the passkey confirmed stands that no forgetting undoes).
func TestAConfirmationKeptUnseenBeforeAForgettingVerifiesNobodyAfterIt(t *testing.T) {
	u := newTestUser(t)
	desk, stolen := u.machine(t, "desk"), u.machine(t, "stolen")
	m := listsMachine(t, desk, stolen)
	ben := newTestUser(t)
	now := time.Now()
	at := now.UTC().Format(time.RFC3339)
	kept := testVerificationAt(t, u.id, ben.id, now.Add(-2*time.Minute).Unix())
	putChange(t, m, desk, entryColleague+ben.id+":"+fieldVerified, verifiedValue{At: at, Proof: testVerificationAt(t, u.id, ben.id, now.Add(-time.Minute).Unix())}, 1)
	if err := m.ApplyUserLists(desk); err != nil {
		t.Fatal(err)
	}
	forget := m.prepareForget(desk, ben.id)
	if len(forget.Forgets) != 1 {
		t.Fatalf("setup: the forgetting names %v, not the one verification the lists hold", forget.Forgets)
	}
	p, err := testApprove(forget)
	if err != nil {
		t.Fatal(err)
	}
	putChange(t, m, desk, entryColleague+ben.id+":"+fieldForgotten, forgetValue{Forgotten: true, Forgets: forget.Forgets, Proof: &p}, 2)
	putChange(t, m, stolen, entryColleague+ben.id+":"+fieldVerified, verifiedValue{At: at, Proof: kept}, 3)
	if err := m.ApplyUserLists(desk); err != nil {
		t.Fatal(err)
	}
	if m.IsVerified(ben.id) {
		t.Fatal("a confirmation kept from before the forgetting verified the forgotten colleague again")
	}
	putChange(t, m, desk, entryColleague+ben.id+":"+fieldVerified, verifiedValue{At: at, Proof: testVerificationAt(t, u.id, ben.id, now.Add(time.Minute).Unix())}, 4)
	if err := m.ApplyUserLists(desk); err != nil {
		t.Fatal(err)
	}
	if !m.IsVerified(ben.id) {
		t.Fatal("a verification confirmed after the forgetting does not stand")
	}
}

// A vouch resting on a confirmation confirmed before a forgetting the withdrawal carries counts for
// nobody, though the withdrawal does not name it, and a vouch resting on one confirmed after it counts
// (D-470, a room accepts the people its verified members verified) (D-498).
func TestAWithdrawalTakesAwayEveryVouchConfirmedBeforeItsForgetting(t *testing.T) {
	forget := memberChange{Kind: changeForget, User: "p256:u@example.test", Subject: "p256:v@example.test", Forgets: []string{"bmFtZWQ"}}
	approval := changeApproval(forget, "", "", true)
	vouch := func(id, ref string, at int64) GuestEvent {
		return GuestEvent{EventID: id, Author: forget.User, Subject: forget.Subject, Kind: GuestVouch, Verification: ref, VerifiedAt: at}
	}
	withdrawal := GuestEvent{EventID: "w", Author: forget.User, Subject: forget.Subject, Kind: GuestVouch, Withdraws: forget.Forgets, WithdrawsThrough: approval.At}
	got := countedVouches([]GuestEvent{
		vouch("named", "bmFtZWQ", approval.At+60), vouch("kept", "a2VwdA", approval.At-60), vouch("later", "bGF0ZXI", approval.At+60), withdrawal,
	}, map[string]bool{forget.User: true, forget.Subject: true})
	if len(got) != 1 || got[0].EventID != "later" {
		t.Fatalf("the vouches counted are %+v, not only the one confirmed after the forgetting", got)
	}
}

// A reply's confirmation approves an invitation only to the room of the link it confirms: one whose
// challenge commits to admitting the colleague to another room, as a page a copied machine key answered
// could be made to sign, approves nothing on any machine (D-499, making an invitation link takes the
// user's passkey, which signs the room the link invites to).
func TestAReplysConfirmationApprovesAnInvitationOnlyToItsLinksRoom(t *testing.T) {
	m := newMachine(t)
	m.use(t)
	user, colleague := newSoftPasskey(t).ID(t), newSoftPasskey(t).ID(t)
	p := linkPayload{Kind: linkKindReply, Peer: pairingString(colleague, "127.0.0.1:1", ""), Room: "room-y", RoomName: "test-room",
		Invitation: "inv-" + randomActValue(), Machine: colleague, Made: time.Now().Unix(), Shown: "c2hvd24", Approval: []string{"YQ", "Yg", "Yw"}}
	proof := func(room string) error {
		c := memberChange{Kind: GuestInvite, User: user, Room: room, Subject: colleague}
		nonce := newChangeNonce()
		c.Nonce = nonce
		h := c.hash()
		ch, err := m.d.makePageChallengeFor(time.Now().Add(time.Minute), h[:])
		if err != nil {
			t.Fatal(err)
		}
		conf := newLinkConfirm(linkKindReply, testLinkFragment(p), ch)
		a, err := assertFor(user, conf.Hash())
		if err != nil {
			t.Fatal(err)
		}
		conf.Assertion = a
		return memberProof{Nonce: nonce, Link: conf.withoutLink()}.check(c)
	}
	if err := proof("room-y"); err != nil {
		t.Fatalf("a confirmation committing to its own link's room was refused: %v", err)
	}
	if err := proof("room-x"); err == nil {
		t.Fatal("a confirmation of a link to one room approved an invitation to another")
	}
}
