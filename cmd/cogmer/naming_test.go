package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// chooseName gives peer a turn in a room on this machine carrying the display name
// they chose, which is where a colleague's chosen name is read from.
func chooseName(t *testing.T, peer, name string, seq int) {
	t.Helper()
	s, err := OpenStore("room-names")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	insertNamedEvent(t, s, peer, seq, "2026-11-01T10:00:0"+string(rune('0'+seq))+"Z", name)
}

// A colleague recorded with nobody present is recorded under the name they chose, and
// one recorded with a person present is recorded under the name the person gives, so
// every colleague has a name from the moment they are recorded (D-313).
func TestEveryColleagueHasANameFromTheMomentTheyAreRecorded(t *testing.T) {
	m := testMembership(t)
	sam := testIdentity(t).PeerID
	chooseName(t, sam, "Sam", 1)
	if name, err := m.RecordUnattended(sam, "", "the offer of misty-canyon"); err != nil || name != "Sam" {
		t.Fatalf("recorded as %q (%v), want the name they chose", name, err)
	}
	if m.IsVerified(sam) {
		t.Error("recording a colleague verified them")
	}
	if m.Origin(sam) != "the offer of misty-canyon" {
		t.Errorf("origin is %q", m.Origin(sam))
	}
	alice := testIdentity(t).PeerID
	if err := m.Record(alice, "alice", "your pairing with them"); err != nil || m.Label(alice) != "alice" {
		t.Fatalf("recorded as %q (%v)", m.Label(alice), err)
	}
}

// A recording with nobody present that meets a name another key holds takes the first
// free numbered name, and a later one the next; a number given to a key that is then
// forgotten is never given to another key (D-315).
func TestABackgroundRecordingThatClashesIsNumberedAndANumberIsNeverReused(t *testing.T) {
	m := testMembership(t)
	first, second, third, fourth := testIdentity(t).PeerID, testIdentity(t).PeerID, testIdentity(t).PeerID, testIdentity(t).PeerID
	if err := m.Allow(first, "Sam"); err != nil {
		t.Fatal(err)
	}
	for i, p := range []string{second, third, fourth} {
		chooseName(t, p, "Sam", i+1)
	}
	if name, _ := m.RecordUnattended(second, "", "x"); name != "Sam 2" {
		t.Fatalf("the second Sam is %q, want Sam 2", name)
	}
	if name, _ := m.RecordUnattended(third, "", "x"); name != "Sam 3" {
		t.Fatalf("the third Sam is %q, want Sam 3", name)
	}
	// Sam 2 is forgotten, and the number stays with the key it was given to.
	if err := m.Forget(second); err != nil {
		t.Fatal(err)
	}
	if name, _ := m.RecordUnattended(fourth, "", "x"); name != "Sam 4" {
		t.Fatalf("after Sam 2 was forgotten another key got %q, want Sam 4", name)
	}
	// The forgotten key, recorded again, gets its own number back.
	chooseName(t, second, "Sam", 5)
	if name, _ := m.RecordUnattended(second, "", "x"); name != "Sam 2" {
		t.Errorf("the key that had Sam 2, recorded again, got %q", name)
	}
	// A name a person types is checked only against the names other keys hold.
	fifth := testIdentity(t).PeerID
	var taken *NameTakenError
	if err := m.Allow(fifth, "Sam 3"); !errors.As(err, &taken) || taken.Existing != third {
		t.Errorf("a typed name another key holds was not refused: %v", err)
	}
}

// The notice about a second key calling itself by a name the user gives a colleague is
// shown until the user dismisses it, and never again on that machine, while both
// colleagues' verified state and origin stay shown until one is renamed (D-315).
func TestTheClashNoticeAppearsOnce(t *testing.T) {
	d, _ := testDaemon(t)
	m := d.members
	sam, other := testIdentity(t).PeerID, testIdentity(t).PeerID
	if err := m.Record(sam, "Sam", "your pairing with them"); err != nil {
		t.Fatal(err)
	}
	if err := m.MarkVerified(sam); err != nil {
		t.Fatal(err)
	}
	chooseName(t, other, "Sam", 1)
	if name, _ := m.RecordUnattended(other, "", "your machine laptop"); name != "Sam 2" {
		t.Fatalf("recorded as %q", name)
	}
	v := d.namesView()
	if v == nil || len(v.Clashes) != 1 || v.Clashes[0].Notice == "" {
		t.Fatalf("no notice for the clash: %+v", v)
	}
	notice := v.Clashes[0].Notice
	for _, want := range []string{"A second key calls itself Sam", "Sam 2", "You verified the first, Sam", "do not verify Sam 2 until you have checked"} {
		if !strings.Contains(notice, want) {
			t.Errorf("the notice lacks %q: %s", want, notice)
		}
	}
	holders := v.Clashes[0].Holders
	if len(holders) != 2 || !holders[0].Verified || holders[1].Verified ||
		!strings.Contains(holders[0].Origin, "your pairing") || !strings.Contains(holders[1].Origin, "your machine laptop") {
		t.Errorf("the two colleagues are shown as %+v", holders)
	}
	if holders[0].Fingerprint != "" || holders[1].Fingerprint != PeerName(other) {
		t.Errorf("the fingerprint is beside the wrong colleague: %+v", holders)
	}

	if err := m.MarkClashNoticed(other); err != nil {
		t.Fatal(err)
	}
	v = d.namesView()
	if v == nil || len(v.Clashes) != 1 || v.Clashes[0].Notice != "" || len(v.Clashes[0].Holders) != 2 {
		t.Fatalf("after dismissal: %+v", v)
	}
	// Recording another key under the name does not bring back a dismissed notice.
	if err := m.MarkClashNoticed(other); err != nil {
		t.Fatal(err)
	}
	if v := d.namesView(); v.Clashes[0].Notice != "" {
		t.Error("the notice came back")
	}

	if err := m.Allow(other, "Sam Ortiz"); err != nil {
		t.Fatal(err)
	}
	if v := d.namesView(); v != nil {
		t.Errorf("a renamed colleague is still shown as a clash: %+v", v)
	}
}

// A colleague copied from another of the user's machines under a name another key holds
// here is numbered, and one copied under a numbered name whose base another key holds
// here is noticed here too, so every machine of the user's shows the notice (D-315).
func TestAClashArrivingWithTheUsersListsIsNoticedOnThisMachine(t *testing.T) {
	m := testMembership(t)
	sam, b, c := testIdentity(t).PeerID, testIdentity(t).PeerID, testIdentity(t).PeerID
	if err := m.Allow(sam, "Sam"); err != nil {
		t.Fatal(err)
	}
	if err := m.applyColleague(b, colleagueEntry{Label: "Sam"}); err != nil {
		t.Fatal(err)
	}
	if m.Label(b) != "Sam 2" {
		t.Errorf("a copied colleague under a held name is %q, want Sam 2", m.Label(b))
	}
	if err := m.applyColleague(c, colleagueEntry{Label: "Sam 3"}); err != nil {
		t.Fatal(err)
	}
	if m.Label(c) != "Sam 3" {
		t.Errorf("a copied numbered name became %q", m.Label(c))
	}
	clashes := m.NameClashes()
	if len(clashes) != 2 {
		t.Fatalf("want two clashes noticed here, got %+v", clashes)
	}
	// Applying the lists again changes nothing.
	if err := m.applyColleague(b, colleagueEntry{Label: "Sam"}); err != nil {
		t.Fatal(err)
	}
	if m.Label(b) != "Sam 2" {
		t.Errorf("applying the lists again renamed the copy to %q", m.Label(b))
	}
}

// A name another key holds is refused when a person is present, and when that key was
// never verified the refusal says so and offers to forget it (D-074).
func TestAClashWithAnUnverifiedHolderSaysSoAndOffersToForgetIt(t *testing.T) {
	m := testMembership(t)
	holder, offered := testIdentity(t).PeerID, testIdentity(t).PeerID
	if err := m.Allow(holder, "Sam"); err != nil {
		t.Fatal(err)
	}
	var taken *NameTakenError
	err := m.Allow(offered, "Sam")
	if !errors.As(err, &taken) || taken.ExistingVerified {
		t.Fatalf("got %v", err)
	}
	if !strings.Contains(err.Error(), "never verified") || !strings.Contains(err.Error(), "/cogmer:peer-forget "+holder) {
		t.Errorf("the refusal does not say the holder is unverified and offer to forget it: %v", err)
	}
	if err := m.MarkVerified(holder); err != nil {
		t.Fatal(err)
	}
	if err := m.Allow(offered, "Sam"); !errors.As(err, &taken) || !taken.ExistingVerified || strings.Contains(err.Error(), "never verified") {
		t.Errorf("a verified holder is refused as %v", err)
	}
}

// Colleagues recorded before every colleague had a name are named, when the daemon
// starts, from the name they chose, numbered on a clash; one whose chosen name cannot
// be found keeps none, is reached by key, and the view asks about them once (D-316).
func TestTheMigrationNamesColleaguesWithNoName(t *testing.T) {
	d, _ := testDaemon(t)
	m := d.members
	held, sam, unknown := testIdentity(t).PeerID, testIdentity(t).PeerID, testIdentity(t).PeerID
	bea := testIdentity(t).PeerID
	if err := m.Allow(held, "Sam"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{sam, unknown, bea} {
		if _, err := m.db.Exec(`INSERT INTO known_peers (peer_id, name, added_at) VALUES (?, '', '2026-01-01T00:00:00Z')`, p); err != nil {
			t.Fatal(err)
		}
	}
	chooseName(t, sam, "Sam", 1)
	chooseName(t, bea, "Bea", 2)
	m.NameUnnamed()
	if m.Label(bea) != "Bea" || m.Label(sam) != "Sam 2" || m.Label(unknown) != "" {
		t.Fatalf("after the migration: bea %q, sam %q, unknown %q", m.Label(bea), m.Label(sam), m.Label(unknown))
	}
	if len(m.NameClashes()) != 1 {
		t.Errorf("the numbered colleague's clash was not kept: %+v", m.NameClashes())
	}
	if got, err := resolvePeer(m, unknown); err != nil || got != unknown {
		t.Errorf("a colleague with no name is not reached by key: %q, %v", got, err)
	}
	v := d.namesView()
	if v == nil || len(v.Unnamed) != 1 || v.Unnamed[0].PeerID != unknown {
		t.Fatalf("the view does not ask about the colleague with no name: %+v", v)
	}
	if err := m.MarkNamingAsked(unknown); err != nil {
		t.Fatal(err)
	}
	if v := d.namesView(); v != nil && len(v.Unnamed) != 0 {
		t.Errorf("the view asks again: %+v", v)
	}
	// Running again names nobody twice.
	m.NameUnnamed()
	if m.Label(sam) != "Sam 2" {
		t.Errorf("a second run renamed the colleague to %q", m.Label(sam))
	}
}

// The view's question names a colleague with no name, and a name another key holds is
// refused there as anywhere a person is present.
func TestTheViewNamesAColleagueWithNoName(t *testing.T) {
	d, _ := testDaemon(t)
	m := d.members
	peer, held := testIdentity(t).PeerID, testIdentity(t).PeerID
	if err := m.Allow(held, "Sam"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.db.Exec(`INSERT INTO known_peers (peer_id, name, added_at) VALUES (?, '', '2026-01-01T00:00:00Z')`, peer); err != nil {
		t.Fatal(err)
	}
	var res map[string]string
	postJSON(t, d.handleNamesName, namesRequest{Peer: peer, Name: "Sam"}, &res)
	if res["error"] == "" || m.Label(peer) != "" {
		t.Fatalf("a held name was accepted: %v, %q", res, m.Label(peer))
	}
	postJSON(t, d.handleNamesName, namesRequest{Peer: peer, Name: "Pat"}, &res)
	if m.Label(peer) != "Pat" {
		t.Fatalf("naming from the view: %v, %q", res, m.Label(peer))
	}
	if v := d.namesView(); v != nil {
		t.Errorf("a named colleague is still asked about: %+v", v)
	}
}

// postJSON calls a handler with body as JSON and decodes its answer into out.
func postJSON(t *testing.T, h http.HandlerFunc, body, out any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(raw)))
	if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
		t.Fatalf("%v: %s", err, rec.Body.String())
	}
}
