package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

// nextFrom is the step the identity page's route says is open, read through the guarded route the
// page posts to.
func nextFrom(t *testing.T, m *machine) nextStepView {
	t.Helper()
	var raw map[string]json.RawMessage
	m.local(t, "/identity/state", struct{}{}, &raw)
	var fields map[string]any
	if err := json.Unmarshal(raw["next"], &fields); err != nil {
		t.Fatalf("the identity state holds no step: %v", err)
	}
	for k := range fields {
		if k != "step" && k != "name" && k != "room" && k != "roomId" && k != "invited" && k != "kept" && k != "runs" {
			t.Errorf("the identity state's step carries %q, which the page neither shows nor acts on", k)
		}
	}
	var n nextStepView
	_ = json.Unmarshal(raw["next"], &n)
	return n
}

// The identity page's open step follows the daemon's state: making a room until this machine has
// one, inviting a colleague until an invitation by link awaits its reply, letting them in while it
// does, and then the colleague's name once they are on the room's guest list, once a machine of
// theirs has joined, and once a session of theirs is in the room (D-429, with no command waiting, the identity page shows the next step of
// making a room, inviting a colleague and letting them in).
func TestTheIdentityStateSaysWhichStepIsOpen(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	if n := nextFrom(t, a); n != (nextStepView{Step: "room"}) {
		t.Errorf("with no room the step is %+v", n)
	}
	room := foundAndSay(t, a, "FROM THE INVITER")
	// The step names the room it invites to, whose identifier the page sends to make the link.
	if n := nextFrom(t, a); n != (nextStepView{Step: "invite", Room: room.RoomName, RoomID: room.RoomID}) {
		t.Errorf("with a room and nobody invited the step is %+v", n)
	}

	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
	if err != nil {
		t.Fatal(err)
	}
	if n := nextFrom(t, a); n != (nextStepView{Step: "reply", Name: "Ben"}) {
		t.Errorf("with an invitation awaiting its reply the step is %+v", n)
	}

	b := newMachine(t)
	newCloudUser(t, b)
	res, err := b.d.actOnLink(mustParseLink(t, invitation), now)
	if err != nil {
		t.Fatal(err)
	}
	if n := nextFrom(t, a); n.Step != "reply" {
		t.Errorf("before the reply is confirmed the step is %+v", n)
	}
	if _, err := a.d.actOnLink(mustParseLink(t, res.Reply), now); err != nil {
		t.Fatal(err)
	}
	a.d.background.Wait()
	// Ben's reply came from a computer, since it named no host (D-465, a reply link says when the
	// replier's machine is hosted, and the inviting user is told before admitting them).
	if n := nextFrom(t, a); n != (nextStepView{Step: "joining", Name: "Ben", Room: room.RoomName, Runs: "computer"}) {
		t.Errorf("with the colleague on the guest list the step is %+v", n)
	}

	// What a machine records when a colleague's machine asks for the room and passes admission.
	if err := a.d.members.RecordRoomMachine(room.RoomID, b.d.id.PeerID, b.d.id.User); err != nil {
		t.Fatal(err)
	}
	if n := nextFrom(t, a); n != (nextStepView{Step: "joining", Name: "Ben", Room: room.RoomName, Kept: true, Runs: "computer"}) {
		t.Errorf("with the colleague's machine in the room and no session of theirs the step is %+v", n)
	}
	// What a machine records when a colleague's machine answers that a session of theirs is in the room.
	a.d.noteSessions(room.RoomID, b.d.id.PeerID, &sessionsReport{InRoom: 1})
	if n := nextFrom(t, a); n != (nextStepView{Step: "together", Name: "Ben"}) {
		t.Errorf("with a session of the colleague's in the room the step is %+v", n)
	}
}

// A machine of the user's own in the room is no colleague, so the user's second machine leaves the
// step at inviting one.
func TestTheUsersOwnMachineInTheRoomIsNoColleague(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	room := foundAndSay(t, a, "FROM THE FIRST MACHINE")
	if err := a.d.members.RecordRoomMachine(room.RoomID, "another-machine-of-mine", a.d.id.User); err != nil {
		t.Fatal(err)
	}
	if n := nextFrom(t, a); n.Step != "invite" || n.RoomID != room.RoomID {
		t.Errorf("with only the user's own machines in the room the step is %+v", n)
	}
}

// The route that says which step is open answers only the daemon's own page: a request without the
// header a page from another site cannot send, one from another origin and a navigation are each
// refused, and none is told the step.
func TestTheStepIsToldOnlyToTheDaemonsOwnPage(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	foundAndSay(t, a, "FROM THE INVITER")
	for _, c := range []struct {
		what   string
		method string
		header map[string]string
		code   int
	}{
		{"without the guard header", http.MethodPost, nil, http.StatusForbidden},
		{"from another origin", http.MethodPost, map[string]string{localGuardHeader: localGuardValue, "Origin": "https://example.com"}, http.StatusForbidden},
		{"as a navigation", http.MethodGet, map[string]string{localGuardHeader: localGuardValue}, http.StatusMethodNotAllowed},
	} {
		r := httptest.NewRequest(c.method, "/identity/state", strings.NewReader("{}"))
		for k, v := range c.header {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		a.d.LocalRoutes().ServeHTTP(w, r)
		if w.Code != c.code || strings.Contains(w.Body.String(), "step") {
			t.Errorf("a request %s answered %d: %s", c.what, w.Code, w.Body.String())
		}
	}
}

// The identity page asks only its own daemon, at a path of the daemon's, so its steps tell no other
// host that the page is open. Besides its own routes and the machines', it posts only to the route
// that makes an invitation link, as the room's page does, and the routes of acts waiting on the user,
// each of which takes the same header no other site's page can send (D-087).
func TestTheIdentityPageAsksOnlyItsOwnDaemon(t *testing.T) {
	calls := regexp.MustCompile(`\b(fetch|EventSource|WebSocket|XMLHttpRequest|sendBeacon)\b\(?\s*([^,)]*)`).FindAllStringSubmatch(identityPageSrc, -1)
	if len(calls) != 1 || calls[0][1] != "fetch" || calls[0][2] != "path" {
		t.Errorf("the identity page calls %q, want only fetch(path) in post", calls)
	}
	for _, path := range regexp.MustCompile(`\bpost\('([^']*)'`).FindAllStringSubmatch(identityPageSrc, -1) {
		if !strings.HasPrefix(path[1], "/identity/") && !strings.HasPrefix(path[1], "/machines/") && !strings.HasPrefix(path[1], "/act/") && path[1] != "/link/invite" {
			t.Errorf("the identity page posts to %s", path[1])
		}
	}
}

// The identity page, opened or reloaded once the identity is made, shows the steps while the user is not
// yet working with a colleague, and the machines once they are, when it was opened for the machines,
// and when only the machines view shows what the page has to say. The steps link to the machines, and
// leaving for them stops the steps from coming back (D-429, with no command waiting, the identity page
// shows the next step of making a room, inviting a colleague and letting them in).
func TestTheIdentityPageShowsTheStepsWhenReloadedWhileTheyAreUnfinished(t *testing.T) {
	page := strings.Join(strings.Fields(identityPageSrc), " ")
	for _, said := range []string{
		"if(!state.hasUser){ passkeyForm(); return; } stepsOnLoad() ? showSteps('') : machines();",
		"return location.hash !== '#machines' && !state.cloud && state.passkey && !!state.next && state.next.step !== 'together' && !state.pending && !state.needsCustody;",
		`id="toMachines"`,
		"el('toMachines').onclick = () => { history.replaceState(null, '', location.pathname + '#machines'); machines(); };",
		"function machines(msg){ shownStep = '';",
	} {
		if !strings.Contains(page, said) {
			t.Errorf("the identity page does not hold %q", said)
		}
	}
	// /cogmer:self-machines opens the page for the machines, which stepsOnLoad leaves to them.
	if got := identityPageURL("machines"); !strings.HasSuffix(got, "/identity#machines") {
		t.Errorf("the machines command opens %s", got)
	}
}

// A user whom a colleague has invited and admitted, and who has no room of their own yet, is shown
// the room waiting for them, by the name they know the colleague by, instead of the step of making
// a room of their own.
func TestTheIdentityStateShowsARoomOfferedToAUserWithNoRoom(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	room := foundAndSay(t, a, "FROM THE INVITER")
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
	if err != nil {
		t.Fatal(err)
	}
	b := newMachine(t)
	newCloudUser(t, b)
	if _, err := b.d.actOnLink(mustParseLink(t, invitation), now); err != nil {
		t.Fatal(err)
	}
	if err := b.d.members.RecordOffer(Offer{RoomID: room.RoomID, RoomName: room.RoomName, Host: a.d.id.User}); err != nil {
		t.Fatal(err)
	}
	want := nextStepView{Step: "offered", Name: b.d.members.ShownAs(a.d.id.User), Room: room.RoomName}
	if want.Name == PeerName(a.d.id.User) {
		t.Fatalf("the invited user knows the inviter only as the word pair %q", want.Name)
	}
	if n := nextFrom(t, b); n != want {
		t.Errorf("with a room offered and none of their own the step is %+v; want %+v", n, want)
	}
}

// A user who joined the room a colleague invited them to is told, at the last step, that the
// colleague invited them, and the colleague, who made the room, is not: each page lists the steps
// its own user took (D-429, with no command waiting, the identity page shows the next step of making
// a room, inviting a colleague and letting them in).
func TestTheLastStepSaysWhoInvitedWhom(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	room := foundAndSay(t, a, "FROM THE INVITER")
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
	if err != nil {
		t.Fatal(err)
	}
	b := newMachine(t)
	newCloudUser(t, b)
	res, err := b.d.actOnLink(mustParseLink(t, invitation), now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.d.actOnLink(mustParseLink(t, res.Reply), now); err != nil {
		t.Fatal(err)
	}
	a.d.background.Wait()
	// What each machine records once a session of the colleague's joins the room, which the
	// colleague's default, having kept the room since it was offered, already holds.
	if err := a.d.members.RecordRoomMachine(room.RoomID, b.d.id.PeerID, b.d.id.User); err != nil {
		t.Fatal(err)
	}
	if err := b.d.members.RecordRoom(room.RoomID, room.RoomName, false); err != nil {
		t.Fatal(err)
	}
	if err := b.d.members.RecordRoomMachine(room.RoomID, a.d.id.User, a.d.id.User); err != nil {
		t.Fatal(err)
	}
	// Each side knows a session of the other's is in the room: the colleague's machine answers that
	// one is, and the inviting user's turn reaches the colleague's machine.
	a.d.noteSessions(room.RoomID, b.d.id.PeerID, &sessionsReport{InRoom: 1})
	if _, err := b.d.pullFrom(a.addr); err != nil {
		t.Fatal(err)
	}
	if n := nextFrom(t, a); n.Step != "together" || n.Invited {
		t.Errorf("the user who made the room is shown %+v", n)
	}
	if n := nextFrom(t, b); n.Step != "together" || !n.Invited || n.Name != b.d.members.ShownAs(a.d.id.User) {
		t.Errorf("the colleague who was invited is shown %+v", n)
	}
	page := strings.Join(strings.Fields(identityPageSrc), " ")
	for _, said := range []string{"if(n.invited) return invitedTogetherView(n);", "doneLine(Name + ' invited you', '')"} {
		if !strings.Contains(page, said) {
			t.Errorf("the identity page does not hold %q", said)
		}
	}
}
