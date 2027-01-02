package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// summaryOf is the rooms pane's line for the room named name on m, or nil.
func summaryOf(t *testing.T, m *machine, name string) *roomSummary {
	t.Helper()
	m.use(t)
	list, err := m.d.roomSummaries()
	if err != nil {
		t.Fatal(err)
	}
	for i := range list {
		if list[i].Name == name {
			return &list[i]
		}
	}
	return nil
}

// A colleague who accepts an invitation by link has the room on their pages at once, as joining and
// waiting for the inviting user; once the inviting user confirms the reply, the colleague's default
// machine joins the room and fetches its turns with no session joined, and the room is listed as held
// there (D-464, accepting an invitation by link is a pending join).
func TestAcceptingAnInvitationIsAPendingJoinThatTheDefaultCompletesWithNoSession(t *testing.T) {
	a, b, _, _, room := linkPair(t)
	if def := b.d.members.defaultMachine(b.d.id.User); def != b.d.id.PeerID {
		t.Fatalf("the colleague's first machine is not their default: %q", def)
	}
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
	if err != nil {
		t.Fatal(err)
	}
	if s := summaryOf(t, b, room.RoomName); s != nil {
		t.Fatalf("the colleague's pane lists %+v before they accept", s)
	}
	res, err := b.d.actOnLink(mustParseLink(t, invitation), now)
	if err != nil {
		t.Fatal(err)
	}
	s := summaryOf(t, b, room.RoomName)
	if s == nil || !s.Joining || s.Offered || s.From == "" || s.Reply != res.Reply {
		t.Fatalf("after accepting, the colleague's pane lists the room as %+v, want it joining and waiting for the inviter", s)
	}
	if _, held := b.d.members.RoomByID(room.RoomID); held {
		t.Fatal("the colleague's machine holds the room before the inviting user lets them in")
	}

	if _, err := a.d.actOnLink(mustParseLink(t, res.Reply), now); err != nil {
		t.Fatal(err)
	}
	a.d.background.Wait()
	r, held := b.d.members.RoomByID(room.RoomID)
	if !held || !r.kept() {
		t.Fatalf("once the inviting user confirmed the reply, the colleague's default holds the room as %+v (held %v), want it kept with no session", r, held)
	}
	if ids := b.d.members.SessionIDsInRoom(room.RoomID); len(ids) != 0 {
		t.Errorf("sessions %v were put in the room by the acceptance", ids)
	}
	// Before the room's guest list arrives, the default asks the inviting machine for the room, and
	// admits the user's own machines and cloud sessions that ask it.
	if !slices.Contains(b.d.syncTargets(), a.addr) {
		t.Errorf("the default does not ask the inviting machine for the room: %v", b.d.syncTargets())
	}
	if !b.d.members.IsGuest(room.RoomID, b.d.id.User) {
		t.Error("the default does not admit the user's own machines to the room it keeps")
	}
	if _, err := b.d.pullFrom(a.addr); err != nil {
		t.Fatal(err)
	}
	if !holds(t, b, room, "FROM THE INVITER") {
		t.Fatal("the colleague's default did not fetch the inviting user's turn")
	}
	s = summaryOf(t, b, room.RoomName)
	if s == nil || s.Joining || s.Offered || s.Elsewhere || s.Sessions != 0 || s.LastAt == "" {
		t.Errorf("the colleague's pane lists the kept room as %+v, want a held room with the inviter's turn and no session", s)
	}
	// The room's offer stays, so that a session joins the room by name.
	if _, ok := b.d.members.FindOffer(room.RoomName); !ok {
		t.Error("the offer was dropped, so no session could join the room by name")
	}
}

// Only an admission the user accepted is kept: an offer of a room the user did not accept by link
// on this machine, or from another sender, stays an offer, and a machine that is not the user's
// default keeps none, though it lists the room as let in (D-464, accepting an invitation by link is
// a pending join), and the turns of a room are held where a session joined it and on the default
// machine (D-442).
func TestAnOfferTheUserDidNotAcceptOnTheirDefaultIsNotKept(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	room := foundAndSay(t, a, "FROM THE INVITER")
	b1, b2 := twoCloudMachines(t)
	if b1.d.members.defaultMachine(b1.d.id.User) != b1.d.id.PeerID {
		t.Fatal("the colleague's first machine is not their default")
	}
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
	if err != nil {
		t.Fatal(err)
	}
	res, err := b2.d.actOnLink(mustParseLink(t, invitation), now)
	if err != nil {
		t.Fatal(err)
	}
	other, err := a.d.FoundRoom(false, false)
	if err != nil {
		t.Fatal(err)
	}
	for what, o := range map[string]Offer{
		"a room the user never accepted":             {RoomID: other.RoomID, RoomName: other.RoomName, Host: a.d.id.User, Endpoint: a.addr},
		"a room offered by another than the inviter": {RoomID: room.RoomID, RoomName: room.RoomName, Host: b1.d.id.User, Endpoint: a.addr},
	} {
		if b1.d.keepAcceptedOffer(o, now) || b2.d.keepAcceptedOffer(o, now) {
			t.Errorf("%s was kept", what)
		}
	}
	if _, err := a.d.actOnLink(mustParseLink(t, res.Reply), now); err != nil {
		t.Fatal(err)
	}
	a.d.background.Wait()
	if _, ok := b2.d.members.FindOffer(room.RoomName); !ok {
		t.Fatal("the offer did not reach the machine that accepted")
	}
	if _, held := b2.d.members.RoomByID(room.RoomID); held {
		t.Error("a machine that is not the user's default kept the room")
	}
	if s := summaryOf(t, b2, room.RoomName); s == nil || !s.Offered || s.Joining {
		t.Errorf("the accepting machine's pane lists the room as %+v, want it let in", s)
	}
}

// The identity page's step follows the colleague from accepting to being let in: waiting for the
// inviting user, and then joining that room from a session, which the page says the default keeps
// already (D-464, accepting an invitation by link is a pending join), as the page's next step (D-429,
// with no command waiting, the identity page shows the next step of making a room, inviting a
// colleague and letting them in).
func TestTheIdentityPageShowsAnAcceptedInvitationWaitingAndThenTheKeptRoom(t *testing.T) {
	a, b, _, _, room := linkPair(t)
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
	if err != nil {
		t.Fatal(err)
	}
	res, err := b.d.actOnLink(mustParseLink(t, invitation), now)
	if err != nil {
		t.Fatal(err)
	}
	if st := b.d.identitySteps(now); st.Step != "accepted" || st.Room != room.RoomName || st.Name == "" {
		t.Errorf("after accepting, the identity page's step is %+v, want waiting to be let in to %s", st, room.RoomName)
	}
	if _, err := a.d.actOnLink(mustParseLink(t, res.Reply), now); err != nil {
		t.Fatal(err)
	}
	a.d.background.Wait()
	if st := b.d.identitySteps(now); st.Step != "offered" || st.Room != room.RoomName || !st.Kept {
		t.Errorf("once let in, the identity page's step is %+v, want the kept room to bring Claude into", st)
	}
}

// An invitation opened again after it was accepted is never asked again: its page is shown the reply
// to send, and once the inviting user lets the colleague in, that the colleague is in, and the machine
// gives no challenge to confirm it with (D-464, accepting an invitation by link is a pending join).
func TestAnAcceptedInvitationOpenedAgainShowsItsReplyOrThatTheColleagueIsIn(t *testing.T) {
	a, b, _, _, room := linkPair(t)
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
	if err != nil {
		t.Fatal(err)
	}
	inv := mustParseLink(t, invitation)
	res, err := b.d.actOnLink(inv, now)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Keeps || res.MachinePage != "http://"+addr()+"/" {
		t.Errorf("the reply's page is told %+v, want that this machine keeps the room and where its page is", res)
	}
	ask := b.d.previewLink(inv, now)
	if ask.Accepted == nil || ask.Accepted.Reply != res.Reply || ask.Accepted.In || ask.Refused != "" {
		t.Fatalf("the invitation opened again asks %+v, want the reply to send", ask)
	}
	// A copy of the invitation that names another machine is no link the user accepted, and is asked.
	copied := inv
	copied.Machine = b.d.id.PeerID
	if ask := b.d.previewLink(copied, now); ask.Accepted != nil {
		t.Errorf("a copy of the invitation naming another machine is answered %+v, want it asked", ask)
	}
	if _, err := a.d.actOnLink(mustParseLink(t, res.Reply), now); err != nil {
		t.Fatal(err)
	}
	a.d.background.Wait()
	ask = b.d.previewLink(inv, now)
	if ask.Accepted == nil || !ask.Accepted.In {
		t.Fatalf("once let in, the invitation opened again asks %+v, want that the colleague is in", ask)
	}

	// Through the page's session, the machine says so and issues no challenge.
	client, server := net.Pipe()
	defer client.Close()
	go func() {
		defer server.Close()
		open, _ := json.Marshal(linkOpenLine{Credential: b.d.id.Passkey, Link: invitation})
		b.d.serveLink(server, bufio.NewReader(server), string(open))
	}()
	ans := readLinkAnswer(t, client)
	if ans.Challenge != "" || ans.Ask.Accepted == nil {
		t.Errorf("the page of an accepted invitation is answered %+v, want no challenge", ans)
	}
}

// The room's guest list names a colleague the user let in as let in, and as joined once a machine of
// theirs has joined the room, and the room's history calls the admission letting them in (D-464,
// accepting an invitation by link is a pending join), an invitation on the room's guest list being
// the admission (D-235, a room's one guest list, changed by any guest through events in the room).
func TestTheGuestListShowsAColleagueLetInAndWhetherTheyJoined(t *testing.T) {
	a, b, _, _, room := linkPair(t)
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
	if err != nil {
		t.Fatal(err)
	}
	res, err := b.d.actOnLink(mustParseLink(t, invitation), now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.d.actOnLink(mustParseLink(t, res.Reply), now); err != nil {
		t.Fatal(err)
	}
	a.d.background.Wait()
	guest := func() uiGuest {
		t.Helper()
		a.use(t)
		store, err := a.d.storeFor(room.RoomID)
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range a.d.guestView(store, room.RoomID) {
			if g.PeerID == b.d.id.User {
				return g
			}
		}
		t.Fatal("the colleague is not on the guest list")
		return uiGuest{}
	}
	if g := guest(); g.Joined || len(g.InvitedBy) == 0 {
		t.Errorf("before the colleague's machine asks for the room, the guest list shows %+v", g)
	}
	if _, err := b.d.pullFrom(a.addr); err != nil {
		t.Fatal(err)
	}
	if g := guest(); !g.Joined {
		t.Errorf("once the colleague's default asked for the room, the guest list shows %+v, want joined", g)
	}
	a.use(t)
	st, err := a.d.snapshot(room)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range st.Events {
		if strings.Contains(e.Content, "let Ben in") {
			found = true
		}
	}
	if !found {
		t.Error("the room's history does not say the user let Ben in")
	}
}

// readLinkAnswer reads the machine's first answer on a link page's session.
func readLinkAnswer(t *testing.T, c net.Conn) linkOpenAnswer {
	t.Helper()
	r := bufio.NewReader(c)
	head, err := r.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	f := strings.Fields(head)
	var n int
	_, _ = fmt.Sscan(f[2], &n)
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		t.Fatal(err)
	}
	var ans linkOpenAnswer
	if f[0] != "200" || json.Unmarshal(body, &ans) != nil {
		t.Fatalf("the machine answered %s %s", f[0], body)
	}
	return ans
}

// An offer that reaches the default through the user's lists, as when the inviting machine told
// another machine of the user's while the default was away, is kept by the default when it next
// settles the lists, as one it took itself is (D-464, accepting an invitation by link is a pending
// join).
func TestTheDefaultKeepsAnAcceptedRoomWhoseOfferTheListsBrought(t *testing.T) {
	a, b, _, _, room := linkPair(t)
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.d.actOnLink(mustParseLink(t, invitation), now); err != nil {
		t.Fatal(err)
	}
	b.use(t)
	if err := b.d.members.RecordOffer(Offer{RoomID: room.RoomID, RoomName: room.RoomName, Host: a.d.id.User, Endpoint: a.addr}); err != nil {
		t.Fatal(err)
	}
	if _, held := b.d.members.RoomByID(room.RoomID); held {
		t.Fatal("the room was kept before the lists were settled")
	}
	b.d.settleDefault()
	if r, held := b.d.members.RoomByID(room.RoomID); !held || !r.kept() {
		t.Errorf("after settling, the default holds the room as %+v (%v), want it kept", r, held)
	}
}

// A room's identifier names the file of its store, so an invitation or an offer whose identifier
// has any form other than a room's is refused before anything records it, and the default never
// keeps such a room: an invitation hand-made with a path for its room, accepted, and then offered by
// its sender, writes nothing outside the rooms' folder (D-464, accepting an invitation by link is a
// pending join).
func TestARoomIdentifierThatIsNoRoomsIsRefusedOnTheLinkAndTheOffer(t *testing.T) {
	a, b, _, _, room := linkPair(t)
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
	if err != nil {
		t.Fatal(err)
	}
	p := mustParseLink(t, invitation)
	res, err := b.d.actOnLink(p, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"../membership", "../../escaped", "a/b", "a?mode=rwc", `a\b`} {
		forged := p
		forged.Room = bad
		raw, _ := json.Marshal(forged)
		if _, _, err := parseLink(signBase(testDomain) + "/i#" + base64.RawURLEncoding.EncodeToString(raw)); err == nil {
			t.Errorf("an invitation naming the room %q was read", bad)
		}
		if b.d.keepAcceptedOffer(Offer{RoomID: bad, RoomName: room.RoomName, Host: a.d.id.User, Endpoint: a.addr}, now) {
			t.Errorf("the room %q was kept", bad)
		}
	}
	b.use(t)
	if err := b.d.members.keepOffered(b.d.id, Offer{RoomID: "../membership", RoomName: room.RoomName, Host: a.d.id.User, Endpoint: a.addr}); err == nil {
		t.Error("the default recorded a kept room named by a path")
	}
	if _, err := a.d.actOnLink(mustParseLink(t, res.Reply), now); err != nil {
		t.Fatal(err)
	}
	a.d.background.Wait()
	a.use(t)
	if err := a.d.deliverOffer(b.d.id.User, Room{RoomID: "../membership", RoomName: room.RoomName}); err == nil {
		t.Error("an offer naming the room ../membership was taken")
	}
	b.use(t)
	if _, held := b.d.members.RoomByID("../membership"); held {
		t.Error("the colleague's machine holds a room named by a path")
	}
}

// The default asks the inviting machine for a room it keeps from an offer even once the room's guest
// list has arrived and the inviting machine has written no turn, since it records that machine as
// the first to ask, as a join from an invitation does (D-464, accepting an invitation by link is a
// pending join).
func TestTheDefaultAsksTheInvitingMachineForAKeptRoomWithNoTurns(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	a.use(t)
	room, err := a.d.FoundRoom(false, false)
	if err != nil {
		t.Fatal(err)
	}
	b := newMachine(t)
	newCloudUser(t, b)
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
	if err != nil {
		t.Fatal(err)
	}
	res, err := b.d.actOnLink(mustParseLink(t, invitation), now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.d.actOnLink(mustParseLink(t, res.Reply), now); err != nil {
		t.Fatal(err)
	}
	a.d.background.Wait()
	if _, err := b.d.pullFrom(a.addr); err != nil {
		t.Fatal(err)
	}
	if !b.d.members.EventListed(room.RoomID) {
		t.Fatal("the room's guest list did not arrive")
	}
	if !slices.Contains(b.d.syncTargets(), a.addr) {
		t.Errorf("once the guest list arrived, the default does not ask the inviting machine: %v", b.d.syncTargets())
	}
}

// The inviting user's identity page says the two work together only once a session of the
// colleague's is in the room: while only the colleague's default machine has joined it, keeping it
// with no session, the page says their machine has the room and the colleague brings Claude in
// (D-464, accepting an invitation by link is a pending join).
func TestTheInvitingUsersPageWaitsForTheColleaguesSessionNotTheirMachine(t *testing.T) {
	a, b, _, _, room := linkPair(t)
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
	if err != nil {
		t.Fatal(err)
	}
	res, err := b.d.actOnLink(mustParseLink(t, invitation), now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.d.actOnLink(mustParseLink(t, res.Reply), now); err != nil {
		t.Fatal(err)
	}
	a.d.background.Wait()
	if _, err := b.d.pullFrom(a.addr); err != nil {
		t.Fatal(err)
	}
	a.use(t)
	if st := a.d.identitySteps(now); st.Step != "joining" || !st.Kept || st.Name != "Ben" {
		t.Errorf("with only the colleague's default in the room, the inviting user's step is %+v, want Ben's machine having the room", st)
	}
	r := joinByName(t, b, room.RoomName, "ben-session")
	say1(t, b, r, "FROM BEN")
	if _, err := a.d.pullFrom(b.addr); err != nil {
		t.Fatal(err)
	}
	a.use(t)
	if st := a.d.identitySteps(now); st.Step != "together" {
		t.Errorf("once a session of the colleague's wrote in the room, the inviting user's step is %+v, want together", st)
	}
}

// A room the user's default keeps for an invitation the user accepted there is one of the user's
// ordinary rooms like any other: it goes on the user's room list with the default as a machine that
// joined it, the user's other machines hold its structure (D-442, every non-cloud machine of a user
// holds the structure of the user's ordinary rooms), and when the user designates another default,
// the new default keeps it and fetches its turns and the old one then holds it only for its
// structure (D-443, the user's first machine is their default machine until the user designates
// another), since the acceptance made the room one the user is in (D-464, accepting an invitation by
// link is a pending join).
func TestARoomAcceptedOnTheDefaultReachesTheUsersOtherMachinesAndMovesToANewDefault(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	room := foundAndSay(t, a, "FROM THE INVITER")
	b1, b2 := twoCloudMachines(t)
	keepAddresses(t, b1, b2)
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
	if err != nil {
		t.Fatal(err)
	}
	res, err := b1.d.actOnLink(mustParseLink(t, invitation), now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.d.actOnLink(mustParseLink(t, res.Reply), now); err != nil {
		t.Fatal(err)
	}
	a.d.background.Wait()
	if !keptOn(t, b1, room.RoomID) {
		t.Fatal("the default did not keep the accepted room, so this test shows nothing")
	}
	pullOn(t, b1, a.addr)
	pullOn(t, b1, a.addr)
	if !holds(t, b1, room, "FROM THE INVITER") {
		t.Fatal("the default did not fetch the inviter's turn, so this test shows nothing")
	}
	b1.use(t)
	if v, _ := b1.d.members.roomEntryOf(b1.d.id.User, room.RoomID); !slices.Contains(v.Machines, b1.d.id.PeerID) {
		t.Errorf("the user's room list holds the accepted room as %+v, without the default that keeps it", v)
	}

	exchangeOn(t, b2)
	if _, ok := b2.d.members.StructureRoomByID(room.RoomID); !ok {
		t.Fatal("the user's other machine does not hold the accepted room's structure")
	}

	b1.use(t)
	if err := b1.d.members.designateDefault(b1.d.id, b2.d.id.PeerID); err != nil {
		t.Fatal(err)
	}
	exchangeOn(t, b1)
	exchangeOn(t, b2)
	b2.d.settleDefault()
	b1.d.settleDefault()
	if !keptOn(t, b2, room.RoomID) {
		t.Fatal("the new default does not keep the accepted room")
	}
	for i := 0; i < 2; i++ {
		pullOn(t, b2, b1.addr)
	}
	if !holds(t, b2, room, "FROM THE INVITER") {
		t.Error("the new default did not fetch the accepted room's turns")
	}
	if keptOn(t, b1, room.RoomID) || holds(t, b1, room, "FROM THE INVITER") {
		t.Error("the old default still keeps the accepted room's turns once the new default holds them")
	}
}

// While a colleague's invitation the user accepted waits to be let in and another colleague's offer
// of a different room waits too, the identity page and the next-step line name the same room: the
// offered one, which the user can join from a session, before the one the user waits for, whatever
// their names (D-429, with no command waiting, the identity page shows the next step of making a
// room, inviting a colleague and letting them in), as for any invitation accepted by link (D-464,
// accepting an invitation by link is a pending join).
func TestTheIdentityPageAndTheNextStepLineNameTheOfferBeforeTheAcceptedRoom(t *testing.T) {
	a, b, _, _, room := linkPair(t)
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.d.actOnLink(mustParseLink(t, invitation), now); err != nil {
		t.Fatal(err)
	}
	other, err := a.d.FoundRoom(false, false)
	if err != nil {
		t.Fatal(err)
	}
	// The offered room's name sorts after the accepted room's, so that an order by name alone would
	// pick the accepted room.
	offered := "zzzz-" + room.RoomName
	b.use(t)
	if err := b.d.members.RecordOffer(Offer{RoomID: other.RoomID, RoomName: offered, Host: a.d.id.User, Endpoint: a.addr}); err != nil {
		t.Fatal(err)
	}
	if st := b.d.identitySteps(now); st.Step != "offered" || st.Room != offered {
		t.Errorf("the identity page's step is %+v, want the offer of %s", st, offered)
	}
	t.Setenv("COGMER_HOST", "claude")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s")
	got := nextStepLine(b.d.members, b.d.id)
	if !strings.Contains(got, "let you in to "+offered+". Bring Claude in by sending /cogmer:room-join "+offered) {
		t.Errorf("the next-step line is %q, want it to name joining %s, as the identity page does", got, offered)
	}
}

// Once the inviting user lets the colleague in, the colleague's room's page and the rooms pane name the
// inviting user as having let them in, until a session of the colleague's is in the room; the room's
// history calls the colleague "you" in the change that let them in, and never by the name derived from
// their key; and the header gives the inviting user no last turn for changes to the guest list alone,
// as the pane counts none (D-464, accepting an invitation by link is a pending join).
func TestBeingLetInIsAnnouncedUntilASessionOfTheColleaguesIsInTheRoom(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	a.use(t)
	room, err := a.d.FoundRoom(false, false)
	if err != nil {
		t.Fatal(err)
	}
	b := newMachine(t)
	newCloudUser(t, b)
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
	if err != nil {
		t.Fatal(err)
	}
	b.use(t)
	res, err := b.d.actOnLink(mustParseLink(t, invitation), now)
	if err != nil {
		t.Fatal(err)
	}
	a.use(t)
	if _, err := a.d.actOnLink(mustParseLink(t, res.Reply), now); err != nil {
		t.Fatal(err)
	}
	a.d.background.Wait()
	b.use(t)
	if _, err := b.d.pullFrom(a.addr); err != nil {
		t.Fatal(err)
	}
	r, held := b.d.members.RoomByID(room.RoomID)
	if !held {
		t.Fatal("the colleague's default does not hold the room, so this test shows nothing")
	}
	inviter := b.d.members.calledOrKey(a.d.id.User)
	st, err := b.d.snapshot(r)
	if err != nil {
		t.Fatal(err)
	}
	if st.LetIn != inviter {
		t.Errorf("the room's page names %q as having let the colleague in, want %q", st.LetIn, inviter)
	}
	if s := summaryOf(t, b, room.RoomName); s == nil || s.LetIn != inviter {
		t.Errorf("the rooms pane lists the room as %+v, want it let in by %q", s, inviter)
	}
	letYouIn := false
	for _, e := range st.Events {
		if strings.Contains(e.Content, PeerName(b.d.id.User)) {
			t.Errorf("the room's history names the colleague by their key's name: %q", e.Content)
		}
		letYouIn = letYouIn || e.Content == "let you in"
	}
	if !letYouIn {
		t.Errorf("the room's history does not say the inviting user let the colleague in as \"you\": %+v", st.Events)
	}
	for _, p := range st.Peers {
		if p.PeerID == a.d.id.User && p.LastTurn != "" {
			t.Errorf("the header gives the inviting user a last turn at %s for changes to the guest list alone", p.LastTurn)
		}
	}

	if err := b.d.members.BindSession("ben-session", room.RoomID); err != nil {
		t.Fatal(err)
	}
	if st, _ = b.d.snapshot(r); st.LetIn != "" {
		t.Errorf("the room's page still names %q as having let the colleague in once a session of theirs is in it", st.LetIn)
	}
}

// A hosted machine that accepts an invitation before its operator's certificates reach it, as a new
// hosted machine does when the tap that signed for its identity accepted the invitation, is said to be
// hosted from that first answer, by the custody record its user's passkey signed, so that the reply's
// page says from the start how to bring Claude in on a hosted machine, and names no page on a
// computer (D-464, accepting an invitation by link is a pending join).
func TestAHostedMachineIsSaidToBeHostedBeforeItsOperatorsCertificatesArrive(t *testing.T) {
	a, b, _, pb, room := linkPair(t)
	now := time.Now()
	c := signedTestCustody(t, pb, NewCustody(b.d.id.User, b.d.id.PeerID, hostedMachineName(testDomain), 1, CustodyHosted), b.d.id.private)
	b.d.id.Chain.Custody = &c
	b.d.id.Chain.Hosting = nil
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
	if err != nil {
		t.Fatal(err)
	}
	res, err := b.d.actOnLink(mustParseLink(t, invitation), now)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Hosted || res.MachinePage != "" {
		t.Errorf("the reply's page is told %+v, want a hosted machine with no page named yet", res)
	}
}

// A reply carries its machine's custody record, and the inviting user is shown before confirming
// "Host unknown" for a machine the replier's passkey says is hosted with no operator's certificate,
// which every colleague's daemon refuses (D-412), and "Self-hosted" for one on a computer they control
// (D-506, a colleague is shown where a newcomer's machine runs before admitting them), and is told once the colleague is admitted the one way they bring Claude in (D-465,
// a reply link says when the replier's machine is hosted, and the inviting user is told before
// admitting them).
func TestAHostedMachinesReplySaysSoAndTheInvitingUserIsToldBeforeAdmitting(t *testing.T) {
	for _, hosted := range []bool{false, true} {
		t.Run(fmt.Sprint("hosted=", hosted), func(t *testing.T) {
			a, b, _, pb, room := linkPair(t)
			if hosted {
				c := signedTestCustody(t, pb, NewCustody(b.d.id.User, b.d.id.PeerID, hostedMachineName(testDomain), 1, CustodyHosted), b.d.id.private)
				b.d.id.Chain.Custody = &c
			}
			now := time.Now()
			invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
			if err != nil {
				t.Fatal(err)
			}
			res, err := b.d.actOnLink(mustParseLink(t, invitation), now)
			if err != nil {
				t.Fatal(err)
			}
			reply := mustParseLink(t, res.Reply)
			if reply.Runs == nil || reply.Runs.Custody == nil || reply.Runs.Custody.Machine != b.d.id.PeerID {
				t.Fatalf("the reply carries %+v, want its machine's custody record", reply.Runs)
			}
			a.use(t)
			want := map[bool]string{true: hostUnknown, false: hostSelf}[hosted]
			if ask := a.d.previewLink(reply, now); ask.Host != want {
				t.Errorf("confirming the reply shows the line %q, want %q", ask.Host, want)
			}
			added, err := a.d.actOnLink(reply, now)
			if err != nil {
				t.Fatal(err)
			}
			if added.Hosted != hosted {
				t.Errorf("the page after confirming is told hosted=%v", added.Hosted)
			}
			wantRuns := map[bool]string{true: "hosted", false: "computer"}[hosted]
			if st := a.d.identitySteps(now); st.Step != "joining" || st.Runs != wantRuns {
				t.Errorf("the inviting user's step is %+v, want Ben's machine running on a %s", st, wantRuns)
			}
		})
	}
}

// Once a colleague's machine has joined the room, the room's guest list says their passkey's word in
// their reply that their machine is hosted is not confirmed when no certificate from that domain's
// operator for a machine of theirs counts here, and says nothing for a colleague whose reply showed a
// machine on a computer they control, however long after the invitation (D-465).
func TestTheGuestListSaysWhenAReplysHostIsNotConfirmed(t *testing.T) {
	for _, claims := range []bool{false, true} {
		t.Run(fmt.Sprint("claims=", claims), func(t *testing.T) {
			a, b, _, pb, room := linkPair(t)
			_, domain, _ := splitUserID(b.d.id.User)
			now := time.Now()
			invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
			if err != nil {
				t.Fatal(err)
			}
			res, err := b.d.actOnLink(mustParseLink(t, invitation), now)
			if err != nil {
				t.Fatal(err)
			}
			// A reply from a computer that carries the custody record of another machine of Ben's, which
			// his passkey says is hosted and for which no operator's certificate ever arrives.
			reply := mustParseLink(t, res.Reply)
			if claims {
				box := stateKeyFrom("ben/hosted")
				held := signedTestCustody(t, pb, NewCustody(b.d.id.User, box.id, hostedMachineName(testDomain), 1, CustodyHosted), box.priv)
				reply.Runs = &linkRuns{Custody: &held}
			}
			a.use(t)
			if _, err := a.d.actOnLink(reply, now); err != nil {
				t.Fatal(err)
			}
			a.d.background.Wait()
			if _, err := b.d.pullFrom(a.addr); err != nil {
				t.Fatal(err)
			}
			a.use(t)
			// The claim outlives the invitation it answered, which expires and leaves the file of
			// invitations.
			if err := os.Remove(filepath.Join(a.d.homeDirectory(), linkInvitationsFile)); err != nil {
				t.Fatal(err)
			}
			store, err := a.d.storeFor(room.RoomID)
			if err != nil {
				t.Fatal(err)
			}
			want := map[bool]string{true: domain}[claims]
			found := false
			for _, g := range a.d.guestView(store, room.RoomID) {
				if g.PeerID != b.d.id.User {
					continue
				}
				found = true
				if !g.Joined {
					t.Fatalf("Ben's machine has not joined the room: %+v", g)
				}
				if g.Unconfirmed != want {
					t.Errorf("the guest list says Ben's unconfirmed host is %q, want %q", g.Unconfirmed, want)
				}
			}
			if !found {
				t.Fatal("Ben is not on the guest list")
			}
		})
	}
}

// An invitation carries its machine's custody record, and the colleague is shown before accepting
// "Self-hosted" for a machine the inviting user's passkey says runs on a computer they control, and
// "Host unknown" for one it says is hosted with no operator's certificate (D-412, a hosted machine with
// no operator's certificate is refused) and for an invitation whose record was altered (D-469,
// an invitation link says when the inviting user's machine is hosted, and the colleague is told before
// accepting; D-506, a colleague is shown where a newcomer's machine runs before admitting them).
func TestAnInvitationCarriesWhereItsMachineRunsAndTheColleagueIsShownTheLine(t *testing.T) {
	for _, hosted := range []bool{false, true} {
		t.Run(fmt.Sprint("hosted=", hosted), func(t *testing.T) {
			a, b, pa, _, room := linkPair(t)
			if hosted {
				c := signedTestCustody(t, pa, NewCustody(a.d.id.User, a.d.id.PeerID, hostedMachineName(testDomain), 1, CustodyHosted), a.d.id.private)
				a.d.id.Chain.Custody = &c
			}
			now := time.Now()
			invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
			if err != nil {
				t.Fatal(err)
			}
			p := mustParseLink(t, invitation)
			if p.Runs == nil || p.Runs.Custody == nil || p.Runs.Custody.Machine != a.d.id.PeerID {
				t.Fatalf("the invitation carries %+v, want its machine's custody record", p.Runs)
			}
			b.use(t)
			want := map[bool]string{true: hostUnknown, false: hostSelf}[hosted]
			if got := b.d.previewLink(p, now).Host; got != want {
				t.Errorf("opening the invitation shows %q, want %q", got, want)
			}
			altered := p
			c := *p.Runs.Custody
			c.Where = map[bool]string{true: CustodyControlled, false: CustodyHosted}[hosted]
			altered.Runs = &linkRuns{Custody: &c}
			if got := b.d.previewLink(altered, now).Host; got != hostUnknown {
				t.Errorf("opening an invitation whose record was altered shows %q, want %q", got, hostUnknown)
			}
		})
	}
}

// A link that names a host of its own is no link cogmer reads, so that a link says where its sender's
// machine runs only by records its receiver verifies (D-506, a colleague is shown where a newcomer's
// machine runs before admitting them).
func TestALinkNamingAHostOfItsOwnIsRefused(t *testing.T) {
	a, b, _, _, room := linkPair(t)
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
	if err != nil {
		t.Fatal(err)
	}
	res, err := b.d.actOnLink(mustParseLink(t, invitation), now)
	if err != nil {
		t.Fatal(err)
	}
	_, domain, _ := splitUserID(b.d.id.User)
	_, inviterDomain, _ := splitUserID(a.d.id.User)
	for _, c := range []struct{ link, host string }{{res.Reply, domain}, {res.Reply, "evil.example"}, {invitation, inviterDomain}, {invitation, "evil.example"}} {
		raw, _ := json.Marshal(mustParseLink(t, c.link))
		named := strings.Replace(string(raw), "{", `{"h":`+strconv.Quote(c.host)+`,`, 1)
		kind := map[bool]string{true: "r", false: "i"}[c.link == res.Reply]
		if _, _, err := parseLink(signBase(domain) + "/" + kind + "#" + base64.RawURLEncoding.EncodeToString([]byte(named))); err == nil {
			t.Errorf("a %s link naming the host %q was read", kind, c.host)
		}
	}
	// A key spelled in another case, which Go's decoder would match and the link's page would not, is
	// no link either, so that the page and the machine never read two hosts from one link.
	raw, _ := json.Marshal(mustParseLink(t, invitation))
	sneaky := strings.Replace(string(raw), "{", `{"H":"`+inviterDomain+`",`, 1)
	if _, _, err := parseLink(signBase(domain) + "/i#" + base64.RawURLEncoding.EncodeToString([]byte(sneaky))); err == nil {
		t.Error("an invitation naming its host under a key in another case was read")
	}
}

// A reply made on a computer of a user whose default machine is hosted carries the default's custody
// record, since the default joins the room and keeps its turns, so the room's turns reach the
// operator's server whichever machine replied (D-443, the user's first machine is their default
// machine, which joins every ordinary room and keeps its turns until the user designates another), and
// the inviting user is shown that machine's line, "Host unknown" for a default that no operator's
// certificate marks (D-506, a colleague is shown where a newcomer's machine runs before admitting them;
// D-412, a hosted machine with no operator's certificate is refused).
func TestAReplyFromAComputerNamesTheHostOfTheUsersHostedDefault(t *testing.T) {
	a, b, _, pb, room := linkPair(t)
	box := stateKeyFrom("ben/hosted")
	held := signedTestCustody(t, pb, NewCustody(b.d.id.User, box.id, hostedMachineName(testDomain), 1, CustodyHosted), box.priv)
	if err := b.d.members.StoreChain(Chain{Stamp: b.d.id.Chain.Stamp, Custody: &held}); err != nil {
		t.Fatal(err)
	}
	if err := b.d.members.designateDefault(b.d.id, box.id); err != nil {
		t.Fatal(err)
	}
	if def := b.d.members.defaultMachine(b.d.id.User); def != box.id {
		t.Fatalf("the user's default is %q, want the hosted machine", def)
	}
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
	if err != nil {
		t.Fatal(err)
	}
	res, err := b.d.actOnLink(mustParseLink(t, invitation), now)
	if err != nil {
		t.Fatal(err)
	}
	reply := mustParseLink(t, res.Reply)
	if reply.Runs == nil || reply.Runs.Custody == nil || reply.Runs.Custody.Machine != box.id {
		t.Fatalf("the reply from a computer of a user whose default is hosted carries %+v, want the default's custody record", reply.Runs)
	}
	a.use(t)
	if got, want := a.d.previewLink(reply, now).Host, hostUnknown; got != want {
		t.Errorf("confirming the reply shows %q, want %q", got, want)
	}
}

// A user a colleague let in to a room, with no tap of their own before a session of theirs takes part,
// is shown where that colleague's machine runs in the room's entry on their room list, in the rooms
// pane, and on the room's own page, which answers rather than finding nothing (D-506, a colleague is
// shown where a newcomer's machine runs before admitting them).
func TestAUserLetInIsShownWhereTheColleaguesMachineRunsBeforeJoining(t *testing.T) {
	a, b, _, _, room := linkPair(t)
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.d.actOnLink(mustParseLink(t, invitation), now); err != nil {
		t.Fatal(err)
	}
	other, err := a.d.FoundRoom(false, false)
	if err != nil {
		t.Fatal(err)
	}
	b.use(t)
	if err := b.d.members.RecordOffer(Offer{RoomID: other.RoomID, RoomName: other.RoomName, Host: a.d.id.User, Endpoint: a.addr}); err != nil {
		t.Fatal(err)
	}
	want := b.d.members.colleagueHostLine(a.d.id.User, now)
	if want == "" {
		t.Fatal("no host line for the colleague")
	}
	found := false
	for _, r := range b.d.pendingRooms(map[string]bool{}, now) {
		if r.Name == other.RoomName {
			found = r.Offered && r.Host == want
		}
	}
	if !found {
		t.Errorf("the rooms pane does not give the offered room the host line %q", want)
	}
	text, err := roomListText(b.d.members, b.d.id, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "let you in. Their machine: "+want+".") {
		t.Errorf("the room list reads:\n%s", text)
	}
	req := httptest.NewRequest(http.MethodGet, "/room/"+other.RoomName, nil)
	w := httptest.NewRecorder()
	b.d.LocalRoutes().ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "window.cogmerPending=true") {
		t.Errorf("the offered room's page answered %d", w.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/room/no-such-room", nil)
	w = httptest.NewRecorder()
	b.d.LocalRoutes().ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Errorf("a room nobody offered answered %d", w.Code)
	}
}
