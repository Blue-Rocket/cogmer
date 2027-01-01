package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A colleague this machine cannot reach looks the same as a quiet room, and the
// only trace used to be a line in a log nobody reads. These tests hold the words a
// person is told, and the facts they are told them from.

func TestReachLineSaysWhetherAColleagueCanBeReached(t *testing.T) {
	cases := []struct {
		name string
		p    *uiPeer
		up   bool
		want []string
	}{
		{"answering", &uiPeer{Online: true}, true, []string{"reachable"}},
		{"no record of reaching them, still trying", &uiPeer{Since: reachUnknown, Trying: "12m", Error: `Post "https://peer/sync": relay: context deadline exceeded`}, true,
			[]string{"NOT REACHABLE", "tried for 12m", "not got through", "no answer"}},
		{"was reached, now gone", &uiPeer{Since: "9m ago", Trying: "9m", Error: "connection refused"}, true,
			[]string{"NOT REACHABLE for 9m", "last reached 9m ago", "refused"}},
		{"first attempt not finished", &uiPeer{Since: reachUnknown}, true, []string{"checking whether they can be reached"}},
		{"no address", nil, true, []string{"no address is recorded"}},
		{"no daemon", nil, false, []string{"unknown", "daemon is not running"}},
	}
	for _, c := range cases {
		got := reachLine(c.p, c.up)
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: %q lacks %q", c.name, got, w)
			}
		}
	}
	if got := reachLine(&uiPeer{Online: true}, true); strings.Contains(got, "NOT") {
		t.Errorf("a colleague who answers is described as unreachable: %q", got)
	}
}

func TestTheGuestListSaysWhoCannotBeReachedAndWhatThatMeans(t *testing.T) {
	rows := []guestRow{
		{Name: "wonka", ID: "ed25519:" + strings.Repeat("a", 43), Self: true},
		{Name: "vivid-gannet", ID: "ed25519:" + strings.Repeat("b", 43), Founder: true},
		{Name: "dusky-heron", ID: "ed25519:" + strings.Repeat("c", 43)},
	}
	reach := []uiPeer{
		{PeerID: rows[1].ID, Since: reachUnknown, Trying: "12m", Error: "relay: context deadline exceeded"},
		{PeerID: rows[2].ID, Online: true},
	}
	var out bytes.Buffer
	renderGuests(&out, "moonlit-oasis", rows, reach, nil, true)
	text := out.String()
	for _, want := range []string{"moonlit-oasis", "vivid-gannet", "(made the room)", "NOT REACHABLE", "tried for 12m", "the room looks quiet", "/cogmer:self-status", "dusky-heron", "reachable"} {
		if !strings.Contains(text, want) {
			t.Errorf("the guest list lacks %q:\n%s", want, text)
		}
	}
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		if strings.Contains(l, "(you)") && i+1 < len(lines) && strings.HasPrefix(lines[i+1], "    ") && lines[i+1] != "" {
			t.Errorf("the list says whether this machine can reach itself: %q", lines[i+1])
		}
	}

	// Everyone answering: nothing to explain.
	out.Reset()
	renderGuests(&out, "moonlit-oasis", rows[:1], nil, nil, true)
	renderGuests(&out, "r", []guestRow{rows[2]}, []uiPeer{{PeerID: rows[2].ID, Online: true}}, nil, true)
	if strings.Contains(out.String(), "looks quiet") {
		t.Errorf("the explanation appears when nobody is unreachable:\n%s", out.String())
	}
}

// A colleague a broken link cut off is never called reachable alone, beside the words that say new turns
// no longer pass between the user and them.
func TestACutOffColleagueIsNotCalledReachable(t *testing.T) {
	row := guestRow{Name: "Otto", ID: "ed25519:" + strings.Repeat("d", 43),
		Trust: "reached through \"Felix\" before that link broke: their turns from before then reach you, and " + noLongerPass + " until it is put right"}
	var out bytes.Buffer
	renderGuests(&out, "dusty-basin", []guestRow{row}, []uiPeer{{PeerID: row.ID, Online: true}}, nil, true)
	for _, l := range strings.Split(out.String(), "\n") {
		if strings.TrimSpace(l) == "reachable" {
			t.Errorf("a colleague no new turn passes to is called reachable:\n%s", out.String())
		}
	}
	if !strings.Contains(out.String(), "no new turn passes") {
		t.Errorf("the line under a cut-off colleague does not say no new turn passes:\n%s", out.String())
	}
}

// The daemon keeps what it knows per address, and a person is a name.
func TestAColleagueIsNamedAndTimedWhileUnreachable(t *testing.T) {
	d, _ := testDaemon(t)
	peer := testMachine(t)
	if err := d.members.Allow(peer.Peer(), "vivid-gannet"); err != nil {
		t.Fatal(err)
	}
	const addr = "127.0.0.1:59999"
	shareARoom(t, d, peer.Peer())
	if err := d.members.SetPeerEndpoint(peer.Peer(), addr); err != nil {
		t.Fatal(err)
	}

	d.markPeerUnreachable(addr, errors.New("relay: context deadline exceeded"))
	d.peerMu.Lock()
	d.peerSeen[addr].downSince = time.Now().Add(-12 * time.Minute)
	d.peerMu.Unlock()

	var got *uiPeer
	for _, p := range d.peerStatus() {
		if p.PeerID == peer.Peer() {
			p := p
			got = &p
		}
	}
	if got == nil {
		t.Fatalf("the colleague is not among the peers: %+v", d.peerStatus())
	}
	if got.Name != "vivid-gannet" {
		t.Errorf("the colleague is named %q, not for the person", got.Name)
	}
	if got.Online || got.Trying != "12m" || !strings.Contains(got.Error, "deadline exceeded") {
		t.Errorf("unreachable for twelve minutes reads as %+v", got)
	}

	// The command asks the daemon over its own address.
	rec := httptest.NewRecorder()
	d.LocalRoutes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/peers", nil))
	var body struct{ Peers []uiPeer }
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || len(body.Peers) == 0 || body.Peers[0].Trying != "12m" {
		t.Errorf("/peers answered %d %s", rec.Code, rec.Body.String())
	}

	// Answered five seconds ago and failed once since: still online, no outage.
	d.peerMu.Lock()
	d.peerSeen[addr].lastSeen = time.Now().Add(-5 * time.Second)
	d.peerSeen[addr].downSince = time.Now()
	d.peerMu.Unlock()
	for _, p := range d.peerStatus() {
		if p.PeerID == peer.Peer() && (!p.Online || p.Trying != "") {
			t.Errorf("one failed poll after an answer five seconds ago reads as an outage: %+v", p)
		}
	}

	// And it stops being said when they answer.
	d.markPeerSeen(addr)
	for _, p := range d.peerStatus() {
		if p.PeerID == peer.Peer() && (!p.Online || p.Trying != "" || p.Error != "") {
			t.Errorf("a colleague who answered is still described as unreachable: %+v", p)
		}
	}
}

// A user has no use for how long the daemon has been running, and the daemon's record of
// reaching a colleague is empty after a restart even in a room with a long history with
// them, so no line may tell a user a colleague was "never" or "not yet" reached, or
// mention the daemon's start.
func TestNoReachLineTalksOfTheDaemonsLifecycleOrCallsAColleagueNeverReached(t *testing.T) {
	for _, p := range []*uiPeer{
		{Since: reachUnknown},
		{Since: reachUnknown, Trying: "12m", Error: "deadline exceeded"},
		{Since: reachUnknown, Trying: "12m", Error: "deadline exceeded", HeardFrom: "3m"},
		{Since: "9m ago", Trying: "9m", Error: "refused"},
	} {
		line := strings.ToLower(reachLine(p, true))
		for _, bad := range []string{"never", "not yet", "started", "restart", "daemon"} {
			if strings.Contains(line, bad) {
				t.Errorf("%+v reads %q, which says %q", *p, line, bad)
			}
		}
	}
}

// A failure only just begun is no outage. A daemon that has just started has not yet
// connected to its relay, so its first polls fail whatever state the colleague is in, and
// "unreachable for 4s" says nothing true. The colleague is being checked until the
// failures have lasted a while.
func TestAFailureOnlyJustBegunIsNotAnOutage(t *testing.T) {
	d, _ := testDaemon(t)
	peer := testMachine(t)
	if err := d.members.Allow(peer.Peer(), "gareth"); err != nil {
		t.Fatal(err)
	}
	const addr = "127.0.0.1:59998"
	shareARoom(t, d, peer.Peer())
	if err := d.members.SetPeerEndpoint(peer.Peer(), addr); err != nil {
		t.Fatal(err)
	}
	status := func() uiPeer {
		for _, p := range d.peerStatus() {
			if p.PeerID == peer.Peer() {
				return p
			}
		}
		t.Fatal("the colleague is not among the peers")
		return uiPeer{}
	}

	d.markPeerUnreachable(addr, errors.New("relay: context deadline exceeded"))
	d.peerMu.Lock()
	d.peerSeen[addr].downSince = time.Now().Add(-4 * time.Second)
	d.peerMu.Unlock()
	if p := status(); p.Trying != "" || p.Error != "" || p.Since != reachUnknown {
		t.Errorf("four seconds of failure reads as %+v, want a colleague being checked", p)
	}

	d.peerMu.Lock()
	d.peerSeen[addr].downSince = time.Now().Add(-(unreachableAfter + 5*time.Second))
	d.peerMu.Unlock()
	if p := status(); p.Trying == "" || p.Online {
		t.Errorf("a failure that has lasted %s still reads as %+v", unreachableAfter+5*time.Second, p)
	}
}

// To a user removed from the room, the room status says of each colleague only that no turn passes
// between them, and never that their turns reach the user or that their machine is reachable, which the
// removal makes untrue (D-241, an expelled user is told, through the refusal that carries the revocation).
func TestARemovedUsersRoomStatusClaimsNoTurnReachesThem(t *testing.T) {
	row := guestRow{Name: "Cyrus", ID: "ed25519:" + strings.Repeat("c", 43), Removed: true,
		Trust: "let in by you: verified by you, not by you, and their turns reach you"}
	var out bytes.Buffer
	renderGuests(&out, "tranquil-ledge", []guestRow{row}, []uiPeer{{PeerID: row.ID, Online: true}}, nil, true)
	if strings.Contains(out.String(), "reach you") || strings.Contains(out.String(), "reachable") || !strings.Contains(out.String(), removedRowLine) {
		t.Errorf("a removed user's room status says of a colleague:\n%s", out.String())
	}
}

// A colleague let in whose machine has not joined the room is counted as let in with no session yet,
// and never as a colleague who cannot be reached, while one whose machine has joined counts as before.
func TestAColleagueLetInWhoseMachineHasNotJoinedIsNotCountedUnreachable(t *testing.T) {
	st := uiState{Guests: []uiGuest{
		{PeerID: "me", Self: true, State: "guest", Verified: true},
		{PeerID: "hana", State: "guest", Verified: true},
		{PeerID: "ivo", State: "guest", Verified: true, Joined: true},
	}, Peers: []uiPeer{{PeerID: "ivo", Online: true}}}
	s := summarize(Room{RoomName: "sunset-tundra"}, st)
	if s.NotJoined != 1 || s.Colleagues != 1 || s.Reachable != 1 {
		t.Errorf("the room counts %d let in with no session, and %d of %d colleagues reachable; want 1, and 1 of 1", s.NotJoined, s.Reachable, s.Colleagues)
	}
}

// The room status gives each colleague's host line, labelled, so that an assistant asked where a
// colleague's machine runs says what the room's page says (D-506, a colleague is shown where a
// newcomer's machine runs before admitting them).
func TestTheRoomStatusGivesEachColleaguesHostLine(t *testing.T) {
	rows := []guestRow{
		{Name: "you", ID: "ed25519:" + strings.Repeat("a", 43), Self: true},
		{Name: "Kira", ID: "ed25519:" + strings.Repeat("b", 43), Host: hostedByLine("cogmer.dev")},
		{Name: "Jun", ID: "ed25519:" + strings.Repeat("c", 43), Host: hostSelf},
	}
	var out bytes.Buffer
	renderGuests(&out, "squall-overlook", rows, nil, nil, true)
	for _, want := range []string{"Host: Hosted by cogmer.dev", "Host: " + hostSelf} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the room status lacks %q:\n%s", want, out.String())
		}
	}
}
