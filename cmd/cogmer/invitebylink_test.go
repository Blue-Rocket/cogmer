package main

import (
	"errors"
	"testing"
)

// A typed name goes down the link path when it names nobody the user calls a colleague: a name that
// matches nobody, and one that matches a key that is not the user's colleague, such as a guest reached
// only through a chain, are invited by link as a stranger is (D-105, an invitation is delivered to a
// paired guest as an offer over the paired channel). A verified colleague is offered the room
// directly, and a colleague recorded and not verified is not given a link, since one is made only
// for a name no colleague of the user's has (D-451, a colleague is verified only by an invitation
// link and its reply).
func TestOnlySomeoneWhoIsNotAColleagueIsInvitedByLink(t *testing.T) {
	m := testMembership(t)
	verified, recorded, chainGuest := newTestUser(t).id, newTestUser(t).id, newTestUser(t).id
	if _, err := m.db.Exec(`INSERT INTO known_peers (peer_id, name, added_at, verified_at) VALUES (?, 'vera', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z'), (?, 'rex', '2026-01-01T00:00:00Z', NULL)`, verified, recorded); err != nil {
		t.Fatal(err)
	}
	if invitedByLink(m, verified, nil) {
		t.Error("a verified colleague was sent down the link path rather than offered the room")
	}
	if invitedByLink(m, recorded, nil) {
		t.Error("a colleague recorded and not verified was given a link, which a name a colleague has never gets")
	}
	if !invitedByLink(m, chainGuest, nil) {
		t.Error("a guest who is not the user's colleague was not invited by link")
	}
	if !invitedByLink(m, "", &noPeerCalledError{name: "sam"}) {
		t.Error("a name that matches nobody was not invited by link")
	}
	if invitedByLink(m, "", errors.New("two colleagues answer to that name")) {
		t.Error("a name that failed to resolve for another reason was invited by link")
	}
}
