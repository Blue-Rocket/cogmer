package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// One line says what a user does next on the way to a first shared room, from the state this
// machine can read, and says nothing once they are there.
func TestTheNextStepFollowsHowFarAUserHasGot(t *testing.T) {
	for name, c := range map[string]struct {
		j    journey
		want string // a phrase the line holds, or "" for no line
	}{
		"no identity yet, which the command that needs one handles": {journey{}, ""},
		"a peer not verified":              {journey{HasUser: true, Peers: 1, Unverified: "Bob"}, "/cogmer:peer-forget Bob and inviting them again with /cogmer:room-invite Bob"},
		"a peer, no room":                  {journey{HasUser: true, Peers: 1, Verified: 1}, "/cogmer:room-create"},
		"a room of one":                    {journey{HasUser: true, Peers: 1, Verified: 1, InRoom: true}, "/cogmer:room-invite <what you call them>, which gives you a link"},
		"a room with a colleague":          {journey{HasUser: true, Peers: 1, Verified: 1, InRoom: true, Others: true}, ""},
		"a passkey user with no colleague": {journey{HasUser: true}, "make a room with /cogmer:room-create."},
		"a passkey user alone in a room":   {journey{HasUser: true, InRoom: true}, "/cogmer:room-invite <what you call them>, which gives you a link"},
		"a passkey user's room, asked from another session": {journey{HasUser: true, MachineRoom: true},
			"/cogmer:room-invite <what you call them> in the session that is in your room"},
		"a passkey user awaiting a reply":  {journey{HasUser: true, InRoom: true, Awaiting: "Bob"}, "when Bob accepts, open the reply link they send back"},
		"a reply awaited from no room":     {journey{HasUser: true, Awaiting: "Bob"}, "when Bob accepts"},
		"a reply awaited in a shared room": {journey{HasUser: true, InRoom: true, Others: true, Awaiting: "Bob"}, ""},
		"a passkey user with a colleague":  {journey{HasUser: true, Peers: 1, Verified: 1}, "/cogmer:room-create"},
	} {
		got := nextStep(c.j)
		if c.want == "" && got != "" {
			t.Errorf("%s: a line was given: %q", name, got)
		}
		if c.want != "" && !strings.Contains(got, c.want) {
			t.Errorf("%s: %q does not hold %q", name, got, c.want)
		}
		if strings.Contains(got, "pair") || strings.Contains(got, "words") {
			t.Errorf("%s: a user is told to pair: %q", name, got)
		}
		// The identity page never puts opening a colleague's invitation link beside making a room
		// (D-429), and neither does the line.
		if strings.Contains(got, "invitation link") {
			t.Errorf("%s: the line names opening an invitation link: %q", name, got)
		}
	}
}

// A passkey user who knows no colleague is told the step the identity page shows open: making a room,
// inviting a colleague, and letting them in while an invitation by link awaits its reply, and never to
// pair first, since an invitation link verifies a colleague with no pairing (D-429, with no command
// waiting, the identity page shows the next step of making a room, inviting a colleague and letting
// them in).
func TestAPasskeyUserWithNoColleagueIsToldTheStepTheIdentityPageShows(t *testing.T) {
	m := testMembership(t)
	id := testMachine(t)
	t.Setenv("COGMER_HOST", "claude")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s")

	if got := nextStepLine(m, id); got != "Next step: make a room with /cogmer:room-create." {
		t.Errorf("a passkey user with no colleague and no room: %q", got)
	}
	room, err := createTestRoom(m, id.Peer(), false)
	if err != nil {
		t.Fatal(err)
	}
	// Asked from a session that is not in the room, the line names inviting, as the page does once
	// this machine holds a room, and not making another.
	if got := nextStepLine(m, id); !strings.Contains(got, "in the session that is in your room") || strings.Contains(got, "room-create") {
		t.Errorf("a passkey user whose room this session is not in: %q", got)
	}
	if err := m.BindSession("s", room.RoomID); err != nil {
		t.Fatal(err)
	}
	if got := nextStepLine(m, id); !strings.Contains(got, "/cogmer:room-invite <what you call them>") || strings.Contains(got, "pair") {
		t.Errorf("a passkey user alone in a room: %q", got)
	}
	now := time.Now()
	invitations := map[string]linkInvitation{
		"b": {ID: "b", Room: room.RoomID, Label: "Bob", Made: now},
		"a": {ID: "a", Room: room.RoomID, Label: "Ann", Made: now, Replies: []linkReply{{Peer: "p", At: now}}},
		"c": {ID: "c", Room: room.RoomID, Label: "Cid", Made: now, Cancelled: true},
		"0": {ID: "0", Room: room.RoomID, Label: "Old", Made: now.Add(-linkInvitationTTL - time.Hour)},
	}
	raw, _ := json.Marshal(invitations)
	if err := os.WriteFile(filepath.Join(homeDir(), linkInvitationsFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := nextStepLine(m, id); !strings.Contains(got, "when Bob accepts, open the reply link they send back, and confirm it with your passkey") {
		t.Errorf("an invitation by link awaiting its reply: %q", got)
	}
}

func TestTheNextStepIsReadFromThisMachinesState(t *testing.T) {
	m := testMembership(t)
	id := testMachine(t)
	bob := testUserID(t)
	t.Setenv("COGMER_HOST", "claude")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s")

	if got := nextStepLine(m, id); !strings.Contains(got, "make a room") {
		t.Errorf("a machine with no peer: %q", got)
	}
	if err := m.Allow(bob, "Bob"); err != nil {
		t.Fatal(err)
	}
	if got := nextStepLine(m, id); !strings.Contains(got, `verify "Bob"`) {
		t.Errorf("a peer not verified: %q", got)
	}
	if err := m.MarkVerified(bob); err != nil {
		t.Fatal(err)
	}
	if got := nextStepLine(m, id); !strings.Contains(got, "/cogmer:room-create") {
		t.Errorf("a verified peer and no room: %q", got)
	}
	room, err := createTestRoom(m, id.Peer(), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.BindSession("s", room.RoomID); err != nil {
		t.Fatal(err)
	}
	if got := nextStepLine(m, id); !strings.Contains(got, "/cogmer:room-invite") {
		t.Errorf("a room of the user alone: %q", got)
	}
	if err := m.Invite(room.RoomID, bob); err != nil {
		t.Fatal(err)
	}
	if got := nextStepLine(m, id); got != "" {
		t.Errorf("a room with a colleague in it was told a next step: %q", got)
	}
}

// A machine with no user identity is told by the command that needs one, so no step is named.
func TestNoNextStepIsNamedBeforeTheUserIdentityExists(t *testing.T) {
	m := testMembership(t)
	if got := nextStepLine(m, bareMachine(t)); got != "" {
		t.Errorf("a machine with no user identity was told %q", got)
	}
}

// A cloud container's own state holds no peers and no guest list of the user's, so it names no step.
func TestNoNextStepIsNamedInACloudContainer(t *testing.T) {
	m := testMembership(t)
	t.Setenv("CLAUDE_CODE_REMOTE", "true")
	if got := nextStepLine(m, testMachine(t)); got != "" {
		t.Errorf("a cloud container was told %q", got)
	}
}

// A user who accepted a colleague's invitation by link, and whom the colleague has not let in yet, is
// told they are joining the room and waiting for the colleague, as the identity page and the pane show
// them, and not to make or join a room, since the next act is the colleague's (D-464, accepting an
// invitation by link is a pending join). Once the colleague's machine offers the room, the line no
// longer says the user waits.
func TestAUserWhoAcceptedAnInvitationIsToldTheyAreWaitingToBeLetIn(t *testing.T) {
	m := testMembership(t)
	id := testMachine(t)
	bob := testUserID(t)
	t.Setenv("COGMER_HOST", "claude")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s")
	if err := m.Allow(bob, "Bob"); err != nil {
		t.Fatal(err)
	}
	if err := m.MarkVerified(bob); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	accepted := map[string]linkAwaiting{
		"i": {ID: "i", Room: "room-misty", RoomName: "misty-canyon", Inviter: bob, Reply: "r", Made: now},
		"0": {ID: "0", Room: "room-old", RoomName: "aaa-old", Inviter: bob, Reply: "r", Made: now.Add(-linkInvitationTTL - time.Hour)},
	}
	raw, _ := json.Marshal(accepted)
	if err := os.WriteFile(filepath.Join(homeDir(), linkAwaitingFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	want := `Next step: you are joining misty-canyon, waiting for "Bob" to let you in.`
	if got := nextStepLine(m, id); got != want {
		t.Errorf("a user whose acceptance is pending: %q, want %q", got, want)
	}
	if err := m.RecordOffer(Offer{RoomID: "room-misty", RoomName: "misty-canyon", Host: bob}); err != nil {
		t.Fatal(err)
	}
	if got := nextStepLine(m, id); strings.Contains(got, "waiting for") {
		t.Errorf("a user whose colleague offered the room is still told to wait: %q", got)
	}
}
