package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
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
	if name, err := m.RecordUnattended(nil, sam, "", "the offer of misty-canyon"); err != nil || name != "Sam" {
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
	recordedLongAgo(t, m, first)
	for i, p := range []string{second, third, fourth} {
		chooseName(t, p, "Sam", i+1)
	}
	if name, _ := m.RecordUnattended(nil, second, "", "x"); name != "Sam 2" {
		t.Fatalf("the second Sam is %q, want Sam 2", name)
	}
	if name, _ := m.RecordUnattended(nil, third, "", "x"); name != "Sam 3" {
		t.Fatalf("the third Sam is %q, want Sam 3", name)
	}
	// Sam 2 is forgotten, and the number stays with the key it was given to.
	if err := m.Forget(second); err != nil {
		t.Fatal(err)
	}
	if name, _ := m.RecordUnattended(nil, fourth, "", "x"); name != "Sam 4" {
		t.Fatalf("after Sam 2 was forgotten another key got %q, want Sam 4", name)
	}
	// The forgotten key, recorded again, gets its own number back.
	chooseName(t, second, "Sam", 5)
	if name, _ := m.RecordUnattended(nil, second, "", "x"); name != "Sam 2" {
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
	if name, _ := m.RecordUnattended(nil, other, "", "your machine laptop"); name != "Sam 2" {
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
	recordedLongAgo(t, m, sam)
	if err := m.applyColleague(nil, userLists{}, b, colleagueEntry{Label: "Sam"}); err != nil {
		t.Fatal(err)
	}
	if m.Label(b) != "Sam 2" {
		t.Errorf("a copied colleague under a held name is %q, want Sam 2", m.Label(b))
	}
	if err := m.applyColleague(nil, userLists{}, c, colleagueEntry{Label: "Sam 3"}); err != nil {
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
	if err := m.applyColleague(nil, userLists{}, b, colleagueEntry{Label: "Sam"}); err != nil {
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
	recordedLongAgo(t, m, held)
	for _, p := range []string{sam, unknown, bea} {
		if _, err := m.db.Exec(`INSERT INTO known_peers (peer_id, name, added_at) VALUES (?, '', '2026-01-01T00:00:00Z')`, p); err != nil {
			t.Fatal(err)
		}
	}
	chooseName(t, sam, "Sam", 1)
	chooseName(t, bea, "Bea", 2)
	m.NameUnnamed(nil)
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
	m.NameUnnamed(nil)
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

// A colleague with no label is shown with the fingerprint beside the name they claim,
// verified or not, and a verified colleague with a label is not (D-094, D-198).
func TestAColleagueWithNoLabelIsShownWithTheFingerprint(t *testing.T) {
	d, room := testDaemon(t)
	store, err := d.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	named, unnamed := testIdentity(t).PeerID, testIdentity(t).PeerID
	if err := d.members.Allow(named, "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.members.db.Exec(`INSERT INTO known_peers (peer_id, name, added_at) VALUES (?, '', '2026-01-01T00:00:00Z')`, unnamed); err != nil {
		t.Fatal(err)
	}
	for i, p := range []string{named, unnamed} {
		if err := d.members.MarkVerified(p); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Append(int64(i+1), &Identity{PeerID: p, UserDisplayName: "Alice"},
			room.RoomID, "s", EventUserPrompt, "hello", nil); err != nil {
			t.Fatal(err)
		}
	}
	st, err := d.snapshot(room)
	if err != nil {
		t.Fatal(err)
	}
	if got := eventFrom(t, st, unnamed).PeerName; got != PeerName(unnamed) {
		t.Errorf("a verified colleague with no label is shown with %q, not the fingerprint", got)
	}
	if got := eventFrom(t, st, named).PeerName; got != "" {
		t.Errorf("a verified colleague with a label carries the fingerprint %q", got)
	}
}

// A name adopted for a colleague with nobody present is shown in the view once, with
// where it came from and how to rename them (D-313).
func TestANameAdoptedWithNobodyPresentIsShownOnce(t *testing.T) {
	d, _ := testDaemon(t)
	m := d.members
	sam, old := testIdentity(t).PeerID, testIdentity(t).PeerID
	chooseName(t, sam, "Sam", 1)
	chooseName(t, old, "Olga", 2)
	if _, err := m.RecordUnattended(nil, sam, "", "the offer of misty-canyon"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.db.Exec(`INSERT INTO known_peers (peer_id, name, added_at) VALUES (?, '', '2026-01-01T00:00:00Z')`, old); err != nil {
		t.Fatal(err)
	}
	m.NameUnnamed(nil)
	v := d.namesView()
	if v == nil || len(v.Adopted) != 2 {
		t.Fatalf("the adopted names are not shown: %+v", v)
	}
	if v.Adopted[0].Name != "Sam" || !strings.Contains(v.Adopted[0].Origin, "the offer of misty-canyon") || v.Adopted[1].Name != "Olga" {
		t.Errorf("adopted names shown as %+v", v.Adopted)
	}
	var res map[string]string
	postJSON(t, d.handleNamesAdopted, struct{}{}, &res)
	if v := d.namesView(); v != nil && len(v.Adopted) != 0 {
		t.Errorf("the adopted names are shown again: %+v", v.Adopted)
	}
	// A name typed by a person is not adopted, and is not shown.
	p := testIdentity(t).PeerID
	if err := m.Allow(p, "Pat"); err != nil {
		t.Fatal(err)
	}
	if v := d.namesView(); v != nil && len(v.Adopted) != 0 {
		t.Errorf("a name the user typed is shown as adopted: %+v", v.Adopted)
	}
}

// A numbered name given to one key is never given to another, whoever types it, even
// once the first key is forgotten (D-315).
func TestAGivenNumberIsRefusedWhenTyped(t *testing.T) {
	d, _ := testDaemon(t)
	m := d.members
	first, second, third := testIdentity(t).PeerID, testIdentity(t).PeerID, testIdentity(t).PeerID
	if err := m.Allow(first, "Sam"); err != nil {
		t.Fatal(err)
	}
	recordedLongAgo(t, m, first)
	chooseName(t, second, "Sam", 1)
	if name, _ := m.RecordUnattended(nil, second, "", "x"); name != "Sam 2" {
		t.Fatalf("recorded as %q", name)
	}
	if err := m.Forget(second); err != nil {
		t.Fatal(err)
	}
	// /cogmer:peer-pair <string> Sam 2, as the page's request.
	body, _ := json.Marshal(pairNewRequest{Peer: third, Name: "Sam 2"})
	rec := httptest.NewRecorder()
	d.handlePairNew(rec, httptest.NewRequest(http.MethodPost, "/pair/new", bytes.NewReader(body)))
	var res pairNewResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Error == "" || !strings.Contains(res.Error, "never given to a second key") || m.Knows(third) {
		t.Fatalf("pairing a new key as a forgotten Sam 2: %+v, recorded %v", res, m.Knows(third))
	}
	var given *NumberGivenError
	if err := m.Allow(third, "Sam 2"); !errors.As(err, &given) || given.Owner != second {
		t.Errorf("allow gave a forgotten number to another key: %v", err)
	}
	// The key it was given to may have it again.
	if err := m.Allow(second, "Sam 2"); err != nil {
		t.Errorf("the key the number was given to was refused it: %v", err)
	}
}

// A label the user's lists bring for a colleague already known here, which another key
// holds here, takes the first free numbered name with the clash, as D-315 says.
func TestAListLabelHeldHereForAKnownColleagueIsNumbered(t *testing.T) {
	m := testMembership(t)
	sam, other := testIdentity(t).PeerID, testIdentity(t).PeerID
	if err := m.Allow(sam, "Sam"); err != nil {
		t.Fatal(err)
	}
	if err := m.Allow(other, "Oz"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.db.Exec(`UPDATE known_peers SET added_at = '2026-01-01T00:00:00Z' WHERE peer_id = ?`, sam); err != nil {
		t.Fatal(err)
	}
	if err := m.applyColleague(nil, userLists{}, other, colleagueEntry{Label: "Sam"}); err != nil {
		t.Fatal(err)
	}
	if m.Label(other) != "Sam 2" || m.Label(sam) != "Sam" || len(m.NameClashes()) != 1 {
		t.Errorf("after the lists: sam %q, other %q, clashes %+v", m.Label(sam), m.Label(other), m.NameClashes())
	}
}

// Two of the user's machines that each gave one name to a different key settle on the
// same names: the key recorded first keeps it, and the other's numbered name is written
// to the lists like any label (D-315, D-228).
func TestTwoMachinesSettleOnTheSameNamesForAContestedName(t *testing.T) {
	a, b := twoMachines(t)
	first, second := testIdentity(t).PeerID, testIdentity(t).PeerID
	for _, c := range []struct {
		m    *machine
		peer string
		at   string
	}{{a, first, "2026-01-01T00:00:00Z"}, {b, second, "2026-02-01T00:00:00Z"}} {
		if err := c.m.d.members.Allow(c.peer, "Sam"); err != nil {
			t.Fatal(err)
		}
		if _, err := c.m.d.members.db.Exec(`UPDATE known_peers SET added_at = ? WHERE peer_id = ?`, c.at, c.peer); err != nil {
			t.Fatal(err)
		}
		if err := c.m.d.members.RecordColleague(c.m.d.id, c.peer); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 3; i++ {
		a.d.exchangeSelfLists()
		b.d.exchangeSelfLists()
	}
	for name, mc := range map[string]*machine{"first machine": a, "second machine": b} {
		m := mc.d.members
		if m.Label(first) != "Sam" || m.Label(second) != "Sam 2" {
			t.Errorf("%s: first %q, second %q", name, m.Label(first), m.Label(second))
		}
		l := m.lists(mc.d.id.User)
		if l.colleagues[first].Label != "Sam" || l.colleagues[second].Label != "Sam 2" {
			t.Errorf("%s: the lists hold first %q, second %q", name, l.colleagues[first].Label, l.colleagues[second].Label)
		}
		if len(m.NameClashes()) != 1 {
			t.Errorf("%s: clashes %+v", name, m.NameClashes())
		}
	}
}

// Joining from an invitation sent by somebody not yet recorded records them under the
// name they chose when this machine has seen one, said in one line, and otherwise asks
// for a name before writing anything (D-313).
func TestJoiningFromAnUnrecordedInvitersInvitationNamesThem(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	dir := t.TempDir()
	bin := buildVersion(t, dir, testBuildVersion)
	home := filepath.Join(dir, "home")
	run := func(session string, args ...string) (string, int) {
		cmd := exec.Command(bin, args...)
		cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + dir, "COGMER_HOME=" + home, "COGMER_TAILCAT=off",
			"COGMER_PREFLIGHT=off", "COGMER_IDENTITY_PAGE=off", "COGMER_ADDR=127.0.0.1:1", "CLAUDE_CODE_SESSION_ID=" + session}
		out, err := cmd.CombinedOutput()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		}
		return string(out), code
	}
	invitation := func(room, host string) string {
		return room + "/" + uuidV4() + "@127.0.0.1:9#" + host
	}
	stranger, iris := testIdentity(t).PeerID, testIdentity(t).PeerID

	out, code := run("s1", "join", invitation("misty-canyon", stranger))
	if code == 0 || !strings.Contains(out, "needs a name") {
		t.Fatalf("joining from an unknown inviter with no name: exit %d\n%s", code, out)
	}
	if out, _ := run("s1", "peers"); !strings.Contains(out, "No peers yet") {
		t.Errorf("a refused join recorded a peer:\n%s", out)
	}
	if out, code := run("s1", "join", invitation("misty-canyon", stranger), "Hal"); code != 0 || !strings.Contains(out, "admitted Hal") {
		t.Errorf("joining with a name: exit %d\n%s", code, out)
	}

	// Iris's turn is in a room here, so her chosen name is known.
	t.Setenv("COGMER_HOME", home)
	s, err := OpenStore("room-iris")
	if err != nil {
		t.Fatal(err)
	}
	insertNamedEvent(t, s, iris, 1, "2026-11-01T10:00:00Z", "Iris")
	s.Close()
	out, code = run("s2", "join", invitation("brisk-harbor", iris))
	if code != 0 || !strings.Contains(out, "Calling whoever invited you Iris, the name they chose") || !strings.Contains(out, "admitted Iris") {
		t.Errorf("joining from an inviter whose chosen name is known: exit %d\n%s", code, out)
	}
}

// recordedLongAgo marks a colleague as recorded long before any other in a test, so
// that of two keys given one name it is the one recorded first (D-315).
func recordedLongAgo(t *testing.T, m *Membership, peer string) {
	t.Helper()
	if _, err := m.db.Exec(`UPDATE known_peers SET added_at = '2020-01-01T00:00:00Z' WHERE peer_id = ?`, peer); err != nil {
		t.Fatal(err)
	}
}

// Of two keys given one name, a verified key keeps it over one not verified, whichever
// was recorded first, and the one not verified takes a numbered name with the notice
// (D-315, D-074).
func TestAVerifiedKeyKeepsANameOverOneNotVerified(t *testing.T) {
	m := testMembership(t)
	old, verified := testIdentity(t).PeerID, testIdentity(t).PeerID
	if err := m.Allow(old, "Sam"); err != nil {
		t.Fatal(err)
	}
	recordedLongAgo(t, m, old)
	at := "2026-11-01T00:00:00Z"
	in := colleagueEntry{Label: "Sam", Verified: at, Recorded: "2026-11-01T00:00:00Z"}
	if err := m.applyColleague(nil, userLists{colleagues: map[string]colleagueEntry{verified: in}}, verified, in); err != nil {
		t.Fatal(err)
	}
	if m.Label(verified) != "Sam" || m.Label(old) != "Sam 2" {
		t.Fatalf("verified %q, earlier but not verified %q", m.Label(verified), m.Label(old))
	}
	c := m.NameClashes()
	if len(c) != 1 || c[0].Peer != old || c[0].Other != verified {
		t.Errorf("the clash is %+v", c)
	}
	// One not verified never takes the name from a verified key, though recorded first.
	m2 := testMembership(t)
	held, early := testIdentity(t).PeerID, testIdentity(t).PeerID
	if err := m2.Allow(held, "Sam"); err != nil {
		t.Fatal(err)
	}
	if err := m2.MarkVerified(held); err != nil {
		t.Fatal(err)
	}
	if err := m2.applyColleague(nil, userLists{}, early, colleagueEntry{Label: "Sam", Recorded: "2019-01-01T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	if m2.Label(held) != "Sam" || m2.Label(early) != "Sam 2" {
		t.Errorf("verified %q, earlier but not verified %q", m2.Label(held), m2.Label(early))
	}
}

// A key verified after it took a numbered name takes the name from the key not
// verified that holds it, which takes a new number (D-315).
func TestVerifyingANumberedKeySettlesTheNameAgain(t *testing.T) {
	d, _ := testDaemon(t)
	m := d.members
	sam, other := testIdentity(t).PeerID, testIdentity(t).PeerID
	if err := m.Allow(sam, "Sam"); err != nil {
		t.Fatal(err)
	}
	recordedLongAgo(t, m, sam)
	chooseName(t, other, "Sam", 1)
	if name, _ := m.RecordUnattended(nil, other, "", "x"); name != "Sam 2" {
		t.Fatalf("recorded as %q", name)
	}
	id := d.newPairing(other, false, false)
	confirm(t, d, id, true)
	if m.Label(other) != "Sam" || m.Label(sam) != "Sam 3" {
		t.Fatalf("after verifying: verified %q, other %q", m.Label(other), m.Label(sam))
	}
	c := m.NameClashes()
	if len(c) != 1 || c[0].Peer != sam || c[0].Other != other {
		t.Errorf("the clash is %+v", c)
	}
	if err := m.Allow(testIdentity(t).PeerID, "Sam 2"); err == nil {
		t.Error("the number the verified key held was given to another key")
	}
}

// A known colleague the lists rename to a numbered name keeps the number and the clash,
// and applying the same lists in any order settles the same names (D-315).
func TestSettlingFromTheListsKeepsEveryNumberAndClashInAnyOrder(t *testing.T) {
	m := testMembership(t)
	sam, other := testIdentity(t).PeerID, testIdentity(t).PeerID
	if err := m.Allow(sam, "Sam"); err != nil {
		t.Fatal(err)
	}
	recordedLongAgo(t, m, sam)
	if err := m.Allow(other, "Oz"); err != nil {
		t.Fatal(err)
	}
	if err := m.applyColleague(nil, userLists{}, other, colleagueEntry{Label: "Sam 2"}); err != nil {
		t.Fatal(err)
	}
	if m.Label(other) != "Sam 2" || !m.numberTakenByAnother("Sam 2", testIdentity(t).PeerID) || len(m.NameClashes()) != 1 {
		t.Errorf("other %q, clashes %+v", m.Label(other), m.NameClashes())
	}

	a, b, c := testIdentity(t).PeerID, testIdentity(t).PeerID, testIdentity(t).PeerID
	l := userLists{colleagues: map[string]colleagueEntry{
		a: {Label: "Kim", Recorded: "2026-01-01T00:00:00Z"},
		b: {Label: "Kim", Recorded: "2026-02-01T00:00:00Z"},
		c: {Label: "Kim", Recorded: "2026-03-01T00:00:00Z", Verified: "2026-03-02T00:00:00Z"},
	}}
	results := map[string]bool{}
	for i := 0; i < 5; i++ {
		mm := testMembership(t)
		for _, p := range mm.byRank(l) {
			if err := mm.applyColleague(nil, l, p, l.colleagues[p]); err != nil {
				t.Fatal(err)
			}
		}
		results[mm.Label(a)+"|"+mm.Label(b)+"|"+mm.Label(c)] = true
		if mm.Label(c) != "Kim" || mm.Label(a) != "Kim 2" || mm.Label(b) != "Kim 3" {
			t.Errorf("a %q, b %q, verified c %q", mm.Label(a), mm.Label(b), mm.Label(c))
		}
	}
	if len(results) != 1 {
		t.Errorf("the order the lists were applied in changed the names: %v", results)
	}
}

// A colleague who offered a room on the user's list is written to the user's lists
// with the name this machine gave them, so the user's machines name them alike.
func TestTheColleagueWhoOfferedARoomIsWrittenToTheLists(t *testing.T) {
	u := newTestUser(t)
	here := u.machine(t, "laptop")
	m := listsMachine(t, here)
	offerer := testIdentity(t).PeerID
	chooseName(t, offerer, "Olu", 1)
	if err := m.JoinFromList(here, "room-1", roomEntry{Name: "misty-canyon", OfferedBy: offerer, Endpoint: "127.0.0.1:9"}, false); err != nil {
		t.Fatal(err)
	}
	if got := m.lists(u.id).colleagues[offerer].Label; got != "Olu" || m.Label(offerer) != "Olu" {
		t.Errorf("the lists hold %q and this machine %q for the offerer", got, m.Label(offerer))
	}
}

// A guest with no label is shown by the name they claim, with the fingerprint beside
// it (D-094, D-317).
func TestAnUnnamedGuestIsShownByTheirClaimWithTheFingerprint(t *testing.T) {
	ana, ben := newTestUser(t), newTestUser(t)
	a, rooms := newFounder(t, ana.machine(t, "laptop"), ana, 1)
	room := rooms[0]
	if _, err := a.d.members.db.Exec(`INSERT INTO known_peers (peer_id, name, added_at, verified_at) VALUES (?, '', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`, ben.id); err != nil {
		t.Fatal(err)
	}
	if err := a.d.InviteUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	chooseName(t, ben.id, "Ben", 1)
	store, err := a.d.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range a.d.guestView(store, room.RoomID) {
		if g.PeerID == ben.id && (g.Name != "Ben" || g.PeerName != PeerName(ben.id)) {
			t.Errorf("the unnamed guest is shown as %+v", g)
		}
	}
}
