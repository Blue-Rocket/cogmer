package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// chooseName gives peer a turn signed for their user identity in a room on this
// machine, carrying the display name they chose, which is where a colleague's chosen
// name is read from.
func chooseName(t *testing.T, peer, name string, seq int) {
	t.Helper()
	s, err := OpenStore("room-names")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	insertChosenNameEvent(t, s, peer, seq, "2026-11-01T10:00:0"+string(rune('0'+seq))+"Z", name)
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

// A recording with nobody present that meets a name another key holds leaves the key
// that holds it with the name, and the newcomer with none, shown by the name with the
// end of their key; a name a person types is refused when another key holds it (D-315).
func TestABackgroundRecordingThatClashesIsShownWithTheEndOfItsKey(t *testing.T) {
	m := testMembership(t)
	first, second := testIdentity(t).PeerID, testIdentity(t).PeerID
	if err := m.Allow(first, "Sam"); err != nil {
		t.Fatal(err)
	}
	chooseName(t, second, "Sam", 1)
	if name, err := m.RecordUnattended(nil, second, "", "x"); err != nil || name != "" {
		t.Fatalf("the second Sam was given %q (%v), want no name", name, err)
	}
	want := "Sam\u00b7" + keyEnd(second, 4)
	if m.Label(first) != "Sam" || m.Label(second) != "" || m.Called(first) != "Sam" || m.Called(second) != want {
		t.Errorf("first %q shown %q, second %q shown %q, want Sam and %s", m.Label(first), m.Called(first), m.Label(second), m.Called(second), want)
	}
	if v := m.ShownNames(); v[first] != "Sam" || v[second] != want {
		t.Errorf("shown as %v", v)
	}
	// Nothing about it is stored but the name they would have had.
	var stored string
	if err := m.db.QueryRow(`SELECT name || '|' || COALESCE(clashing_name, '') FROM known_peers WHERE peer_id = ?`, second).Scan(&stored); err != nil || stored != "|Sam" {
		t.Errorf("stored %q (%v)", stored, err)
	}
	third := testIdentity(t).PeerID
	var taken *NameTakenError
	if err := m.Allow(third, "Sam"); !errors.As(err, &taken) || taken.Existing != first {
		t.Errorf("a typed name another key holds was not refused: %v", err)
	}
	// Naming the second Sam ends the stand-in.
	if err := m.Allow(second, "Sam Ortiz"); err != nil {
		t.Fatal(err)
	}
	if m.Called(second) != "Sam Ortiz" || m.clashingName(second) != "" {
		t.Errorf("after naming: %q, %q", m.Called(second), m.clashingName(second))
	}
}

// Two of the user's machines that meet the same keys calling themselves by one name in
// different orders show the same stand-ins, since the end of a key is the same on every
// machine (D-315).
func TestTwoMachinesShowTheSameStandInWhateverTheOrderOfArrival(t *testing.T) {
	sam, b, c := testIdentity(t).PeerID, testIdentity(t).PeerID, testIdentity(t).PeerID
	shown := []map[string]string{}
	for _, order := range [][]string{{b, c}, {c, b}} {
		m := testMembership(t)
		if err := m.Allow(sam, "Sam"); err != nil {
			t.Fatal(err)
		}
		for _, p := range order {
			if _, err := m.RecordUnattended(nil, p, "Sam", "x"); err != nil {
				t.Fatal(err)
			}
		}
		shown = append(shown, m.ShownNames())
	}
	for _, p := range []string{sam, b, c} {
		if shown[0][p] != shown[1][p] {
			t.Errorf("%s is shown as %q on one machine and %q on the other", p, shown[0][p], shown[1][p])
		}
	}
	if shown[0][sam] != "Sam" || shown[0][b] != "Sam\u00b7"+keyEnd(b, 4) || shown[0][c] != "Sam\u00b7"+keyEnd(c, 4) {
		t.Errorf("shown as %v", shown[0])
	}
}

// keySharingEnd is a key whose written form ends in the same characters as peer's for
// at least the last four and differs within the last six, made by copying the key's
// last three bytes, which are its last four characters, into otherwise random bytes.
// The keys are never used to sign, so any 32 bytes serve.
func keySharingEnd(t *testing.T, peer string) string {
	t.Helper()
	raw, err := PublicFromPeerID(peer)
	if err != nil {
		t.Fatal(err)
	}
	for {
		other := make([]byte, len(raw))
		if _, err := rand.Read(other); err != nil {
			t.Fatal(err)
		}
		copy(other[len(other)-3:], raw[len(raw)-3:])
		k := PeerIDFromPublic(other)
		if keyEnd(k, 4) == keyEnd(peer, 4) && keyEnd(k, 6) != keyEnd(peer, 6) {
			return k
		}
	}
}

// Two stand-ins that would be identical show more of their keys, on that screen only,
// until they differ, and a stand-in identical to a name the user gave somebody shows
// more of its key while the name stays as given (D-315).
func TestStandInsThatWouldBeIdenticalShowMoreOfTheKey(t *testing.T) {
	m := testMembership(t)
	sam, b := testIdentity(t).PeerID, testIdentity(t).PeerID
	c := keySharingEnd(t, b)
	if err := m.Allow(sam, "Sam"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{b, c} {
		if _, err := m.RecordUnattended(nil, p, "Sam", "x"); err != nil {
			t.Fatal(err)
		}
	}
	shown := m.ShownNames()
	if shown[b] == shown[c] || len(shown[b]) <= len("Sam\u00b7")+4 {
		t.Fatalf("two keys ending alike are shown as %q and %q", shown[b], shown[c])
	}
	for _, p := range []string{b, c} {
		if !strings.HasPrefix(shown[p], "Sam\u00b7") || !strings.HasSuffix(p, strings.TrimPrefix(shown[p], "Sam\u00b7")) {
			t.Errorf("%s is shown as %q", p, shown[p])
		}
	}
	d, e := testIdentity(t).PeerID, testIdentity(t).PeerID
	if _, err := m.RecordUnattended(nil, e, "Sam", "x"); err != nil {
		t.Fatal(err)
	}
	if err := m.Allow(d, "Sam\u00b7"+keyEnd(e, 4)); err != nil {
		t.Fatal(err)
	}
	again := m.ShownNames()
	if again[d] != "Sam\u00b7"+keyEnd(e, 4) || again[e] != "Sam\u00b7"+keyEnd(e, 5) {
		t.Errorf("a stand-in equal to a name given: the name %q, the stand-in %q", again[d], again[e])
	}
}

// A command finds a colleague by the name they are shown by with the end of their key,
// with the mark typed as shown or as a full stop, and with more of the key than shown;
// a form that ends two keys is refused as naming nobody (D-315, D-174).
func TestAStandInResolvesToItsKeyAndAnAmbiguousOneIsRefused(t *testing.T) {
	m := testMembership(t)
	sam, b := testIdentity(t).PeerID, testIdentity(t).PeerID
	if err := m.Allow(sam, "Sam"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.RecordUnattended(nil, b, "Sam", "x"); err != nil {
		t.Fatal(err)
	}
	for _, arg := range []string{m.Called(b), "Sam." + keyEnd(b, 4), "Sam\u00b7" + keyEnd(b, 6)} {
		if got, err := resolvePeer(m, arg); err != nil || got != b {
			t.Errorf("%q resolved to %q (%v)", arg, got, err)
		}
	}
	if got, err := resolvePeer(m, "Sam"); err != nil || got != sam {
		t.Errorf("the bare name resolved to %q (%v)", got, err)
	}
	if _, err := resolvePeer(m, "Sam\u00b7"+keyEnd(b, 3)); err == nil {
		t.Error("three characters of a key resolved a colleague")
	}
	if _, err := resolvePeer(m, "Pat\u00b7"+keyEnd(b, 4)); err == nil {
		t.Error("a stand-in under another name resolved a colleague")
	}
	// A second Sam whose key ends in the same four characters makes the four ambiguous.
	c := keySharingEnd(t, b)
	if _, err := m.RecordUnattended(nil, c, "Sam", "x"); err != nil {
		t.Fatal(err)
	}
	_, err := resolvePeer(m, "Sam\u00b7"+keyEnd(b, 4))
	if err == nil || !strings.Contains(err.Error(), b) || !strings.Contains(err.Error(), c) || !strings.Contains(err.Error(), "end in the same characters") {
		t.Errorf("an ambiguous stand-in was not refused naming both keys: %v", err)
	}
	if got, err := resolvePeer(m, m.Called(c)); err != nil || got != c {
		t.Errorf("the lengthened stand-in %q resolved to %q (%v)", m.Called(c), got, err)
	}
}

// A name guessed from the operating system's username, carried by turns of a key from
// before user identities, is never adopted: the colleague is recorded with no name and
// the view asks about them (D-313, D-316).
func TestAGuessedUsernameIsNotAdopted(t *testing.T) {
	d, _ := testDaemon(t)
	m := d.members
	old := testIdentity(t).PeerID
	s, err := OpenStore("room-old")
	if err != nil {
		t.Fatal(err)
	}
	insertNamedEvent(t, s, old, 1, "2026-11-01T10:00:00Z", "Ec2-user")
	s.Close()
	if name, err := m.RecordUnattended(nil, old, "", "x"); err != nil || name != "" || m.Label(old) != "" {
		t.Fatalf("a guessed name was adopted: %q, %q (%v)", name, m.Label(old), err)
	}
	m.NameUnnamed(nil)
	if m.Label(old) != "" {
		t.Errorf("the migration adopted the guessed name %q", m.Label(old))
	}
	v := d.namesView()
	if v == nil || len(v.Unnamed) != 1 || v.Unnamed[0].Fingerprint != PeerName(old) || len(v.Adopted) != 0 {
		t.Errorf("the view shows %+v", v)
	}
}

// The notice about a second key going by a name the user gives a colleague is shown
// until the user dismisses it, and never again on that machine, while both colleagues'
// verified state and origin stay shown until the second is named (D-315).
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
	if _, err := m.RecordUnattended(nil, other, "", "your machine laptop"); err != nil {
		t.Fatal(err)
	}
	second := m.Called(other)
	v := d.namesView()
	if v == nil || len(v.Clashes) != 1 || v.Clashes[0].Notice == "" {
		t.Fatalf("no notice for the clash: %+v", v)
	}
	notice := v.Clashes[0].Notice
	for _, want := range []string{"A second key goes by Sam", "shown as " + second, "You verified the first, Sam", "proves nothing", "do not verify " + second + " until you have checked"} {
		if !strings.Contains(notice, want) {
			t.Errorf("the notice lacks %q: %s", want, notice)
		}
	}
	holders := v.Clashes[0].Holders
	if len(holders) != 2 || !holders[0].Verified || holders[1].Verified || holders[0].Name != "Sam" || holders[1].Name != second ||
		!strings.Contains(holders[0].Origin, "your pairing") || !strings.Contains(holders[1].Origin, "your machine laptop") {
		t.Errorf("the two colleagues are shown as %+v", holders)
	}
	if holders[0].Fingerprint != "" || holders[1].Fingerprint != PeerName(other) {
		t.Errorf("the fingerprint is beside the wrong colleague: %+v", holders)
	}
	if list := clashNotice(m, m.NameClashes()[0]); !strings.Contains(list, "/cogmer:peer-rename "+second) {
		t.Errorf("the colleague list does not say how to name them: %s", list)
	}

	postJSON(t, d.handleNamesNoticed, namesRequest{Peer: other}, &map[string]string{})
	v = d.namesView()
	if v == nil || len(v.Clashes) != 1 || v.Clashes[0].Notice != "" || len(v.Clashes[0].Holders) != 2 {
		t.Fatalf("after dismissal: %+v", v)
	}
	if v.Unnamed != nil {
		t.Errorf("a colleague shown by a stand-in is asked about as unnamed: %+v", v.Unnamed)
	}

	if err := m.Allow(other, "Sam Ortiz"); err != nil {
		t.Fatal(err)
	}
	if v := d.namesView(); v != nil {
		t.Errorf("a renamed colleague is still shown as a clash: %+v", v)
	}
}

// A colleague copied from another of the user's machines under a name another key holds
// here is shown with the end of their key, and applying the lists again changes
// nothing, nor writes the colleague's label back to the lists (D-315).
func TestAClashArrivingWithTheUsersListsIsNoticedOnThisMachine(t *testing.T) {
	m := testMembership(t)
	sam, b := testIdentity(t).PeerID, testIdentity(t).PeerID
	if err := m.Allow(sam, "Sam"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := m.applyColleague(nil, userLists{}, b, colleagueEntry{Label: "Sam"}); err != nil {
			t.Fatal(err)
		}
		if m.Label(b) != "" || m.Called(b) != "Sam\u00b7"+keyEnd(b, 4) || m.Label(sam) != "Sam" {
			t.Errorf("run %d: a copied colleague under a held name is %q, shown %q", i, m.Label(b), m.Called(b))
		}
	}
	if c := m.NameClashes(); len(c) != 1 || c[0].Peer != b || c[0].Other != sam {
		t.Errorf("want one clash noticed here, got %+v", c)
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
// starts, from the name they chose, shown with the end of their key on a clash; one
// whose chosen name cannot be found keeps none, is reached by key, and the view asks
// about them once (D-316).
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
	m.NameUnnamed(nil)
	if m.Label(bea) != "Bea" || m.Label(sam) != "" || m.Called(sam) != "Sam\u00b7"+keyEnd(sam, 4) || m.Label(unknown) != "" || m.Called(unknown) != "" {
		t.Fatalf("after the migration: bea %q, sam %q, unknown %q", m.Label(bea), m.Called(sam), m.Called(unknown))
	}
	if len(m.NameClashes()) != 1 {
		t.Errorf("the clash is not shown: %+v", m.NameClashes())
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
	if m.Label(sam) != "" || m.Called(sam) != "Sam\u00b7"+keyEnd(sam, 4) {
		t.Errorf("a second run renamed the colleague to %q", m.Called(sam))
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
// where it came from and how to rename them, and with the fingerprint beside a
// colleague not verified only (D-313, D-317).
func TestANameAdoptedWithNobodyPresentIsShownOnce(t *testing.T) {
	d, _ := testDaemon(t)
	m := d.members
	sam, old := testIdentity(t).PeerID, testIdentity(t).PeerID
	chooseName(t, sam, "Sam", 1)
	chooseName(t, old, "Olga", 2)
	if _, err := m.RecordUnattended(nil, sam, "", "the offer of misty-canyon"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.db.Exec(`INSERT INTO known_peers (peer_id, name, added_at, verified_at) VALUES (?, '', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`, old); err != nil {
		t.Fatal(err)
	}
	m.NameUnnamed(nil)
	v := d.namesView()
	if v == nil || len(v.Adopted) != 2 {
		t.Fatalf("the adopted names are not shown: %+v", v)
	}
	// Two names adopted within one second are listed by key, so each is found by key.
	byPeer := map[string]adoptedView{}
	for _, a := range v.Adopted {
		byPeer[a.Peer] = a
	}
	if byPeer[sam].Name != "Sam" || !strings.Contains(byPeer[sam].Origin, "the offer of misty-canyon") || byPeer[old].Name != "Olga" {
		t.Errorf("adopted names shown as %+v", v.Adopted)
	}
	if byPeer[sam].Fingerprint != PeerName(sam) || byPeer[old].Fingerprint != "" {
		t.Errorf("the fingerprint is shown beside a verified colleague, or missing beside one not verified: %+v", v.Adopted)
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
	insertChosenNameEvent(t, s, iris, 1, "2026-11-01T10:00:00Z", "Iris")
	s.Close()
	out, code = run("s2", "join", invitation("brisk-harbor", iris))
	if code != 0 || !strings.Contains(out, "Calling whoever invited you Iris, the name they chose") || !strings.Contains(out, "admitted Iris") {
		t.Errorf("joining from an inviter whose chosen name is known: exit %d\n%s", code, out)
	}
}

// Of two keys given one name with nobody present, a verified key keeps it over one not
// verified, and the one not verified is shown by it with the end of its key (D-315,
// D-074).
func TestAVerifiedKeyKeepsANameOverOneNotVerified(t *testing.T) {
	m := testMembership(t)
	old, verified := testIdentity(t).PeerID, testIdentity(t).PeerID
	if err := m.Allow(old, "Sam"); err != nil {
		t.Fatal(err)
	}
	in := colleagueEntry{Label: "Sam", Verified: "2026-11-01T00:00:00Z"}
	if err := m.applyColleague(nil, userLists{colleagues: map[string]colleagueEntry{verified: in}}, verified, in); err != nil {
		t.Fatal(err)
	}
	if m.Label(verified) != "Sam" || m.Label(old) != "" || m.Called(old) != "Sam\u00b7"+keyEnd(old, 4) {
		t.Fatalf("verified %q, earlier but not verified %q", m.Label(verified), m.Called(old))
	}
	c := m.NameClashes()
	if len(c) != 1 || c[0].Peer != old || c[0].Other != verified {
		t.Errorf("the clash is %+v", c)
	}
	// One not verified never takes the name from a verified key.
	m2 := testMembership(t)
	held, early := testIdentity(t).PeerID, testIdentity(t).PeerID
	if err := m2.Allow(held, "Sam"); err != nil {
		t.Fatal(err)
	}
	if err := m2.MarkVerified(held); err != nil {
		t.Fatal(err)
	}
	if err := m2.applyColleague(nil, userLists{}, early, colleagueEntry{Label: "Sam"}); err != nil {
		t.Fatal(err)
	}
	if m2.Label(held) != "Sam" || m2.Label(early) != "" {
		t.Errorf("verified %q, not verified %q", m2.Label(held), m2.Label(early))
	}
}

// Verifying a colleague shown with the end of their key renames nobody: the key that
// holds the name keeps it, and the colleague keeps the stand-in until the user names
// them (D-315, D-184).
func TestVerifyingAColleagueShownWithTheEndOfTheirKeyRenamesNobody(t *testing.T) {
	d, _ := testDaemon(t)
	m := d.members
	sam, other := testIdentity(t).PeerID, testIdentity(t).PeerID
	if err := m.Allow(sam, "Sam"); err != nil {
		t.Fatal(err)
	}
	chooseName(t, other, "Sam", 1)
	if _, err := m.RecordUnattended(nil, other, "", "x"); err != nil {
		t.Fatal(err)
	}
	before := m.Called(other)
	id := d.newPairing(other, false)
	confirm(t, d, id, true)
	if !m.IsVerified(other) || m.Called(other) != before || m.Label(sam) != "Sam" {
		t.Fatalf("after verifying: verified %v, shown %q (was %q), holder %q", m.IsVerified(other), m.Called(other), before, m.Label(sam))
	}
}

// The name a machine adopts for a colleague who offered a room is never written to the
// user's lists, which carry only names the user gave, since each machine adopts the name
// from the same claim; a name the user gives them is written (D-228, D-316).
func TestTheNameAdoptedForAnOffererIsNotWrittenToTheLists(t *testing.T) {
	u := newTestUser(t)
	here := u.machine(t, "laptop")
	m := listsMachine(t, here)
	offerer := testIdentity(t).PeerID
	chooseName(t, offerer, "Olu", 1)
	if err := m.JoinFromList(here, "room-1", roomEntry{Name: "misty-canyon", OfferedBy: offerer, Endpoint: "127.0.0.1:9"}, false); err != nil {
		t.Fatal(err)
	}
	if got := m.lists(u.id).colleagues[offerer].Label; got != "" || m.Label(offerer) != "Olu" || !m.adoptedName(offerer) {
		t.Errorf("the lists hold %q and this machine %q for the offerer", got, m.Label(offerer))
	}
	// A name the user gives them is written, and replaces the adopted one.
	if _, err := renamePeer(m, here, offerer, "Olu B"); err != nil {
		t.Fatal(err)
	}
	if got := m.lists(u.id).colleagues[offerer].Label; got != "Olu B" || m.adoptedName(offerer) {
		t.Errorf("after a rename the lists hold %q, adopted %v", got, m.adoptedName(offerer))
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

// A key whose pairing ended in words that did not match is never asked about and never
// given a name it claims, until a later pairing verifies it (D-184, D-316).
func TestAKeyThatFailedItsPairingIsNeitherAskedAboutNorNamed(t *testing.T) {
	d, _ := testDaemon(t)
	m := d.members
	peer := testIdentity(t).PeerID
	startPairing(t, d, peer, "alice")
	confirm(t, d, startPairing(t, d, peer, ""), false)
	if m.Label(peer) != "" || !m.mismatched(peer) {
		t.Fatalf("after the mismatch: name %q, recorded %v", m.Label(peer), m.mismatched(peer))
	}
	chooseName(t, peer, "Alice", 1)
	m.NameUnnamed(nil)
	if m.Label(peer) != "" {
		t.Errorf("the name the intercepted key claims was adopted: %q", m.Label(peer))
	}
	if v := d.namesView(); v != nil && len(v.Unnamed) != 0 {
		t.Errorf("the view asks the user to name the intercepted key: %+v", v.Unnamed)
	}
	// A later pairing that matches ends it.
	confirm(t, d, startPairing(t, d, peer, "alice"), true)
	if !m.IsVerified(peer) || m.mismatched(peer) || m.Label(peer) != "alice" {
		t.Errorf("after a matching pairing: verified %v, mismatch %v, name %q", m.IsVerified(peer), m.mismatched(peer), m.Label(peer))
	}
}

// The injected block gives a colleague shown by a name another key holds no label: it
// says the name they go by is another colleague's, and gives the stand-in only to tell
// the two apart (D-099, D-315).
func TestTheInjectedBlockNeverGivesAStandInAsALabel(t *testing.T) {
	m := testMembership(t)
	sam, other := testIdentity(t).PeerID, testIdentity(t).PeerID
	if err := m.Allow(sam, "Sam"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.RecordUnattended(nil, other, "Sam", "x"); err != nil {
		t.Fatal(err)
	}
	ev := []Event{{PeerID: other, UserDisplayName: "Sam", EventType: EventUserPrompt, Content: "hi", Timestamp: "2026-09-20T00:00:00Z"},
		{PeerID: sam, UserDisplayName: "Sam", EventType: EventUserPrompt, Content: "hi", Timestamp: "2026-09-20T00:00:01Z"}}
	out := FormatTeamContext(ev, receivingFacts{m: m, self: testIdentity(t).PeerID})
	var payload struct {
		Turns []struct {
			Label    string `json:"label"`
			NameHeld *struct {
				Name        string `json:"name"`
				TellApartAs string `json:"tellApartAs"`
			} `json:"nameHeldByAnother"`
		} `json:"turns"`
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "{") {
			if err := json.Unmarshal([]byte(line), &payload); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(payload.Turns) != 2 {
		t.Fatalf("turns: %+v", payload.Turns)
	}
	byLabel := map[string]int{}
	for i, turn := range payload.Turns {
		byLabel[turn.Label] = i
	}
	held, ok := byLabel[""]
	if !ok {
		t.Fatalf("the stand-in was given as a label: %+v", payload.Turns)
	}
	if h := payload.Turns[held].NameHeld; h == nil || h.Name != "Sam" || h.TellApartAs != m.Called(other) {
		t.Errorf("the colleague shown by a stand-in carries %+v", h)
	}
	if i, ok := byLabel["Sam"]; !ok || payload.Turns[i].NameHeld != nil {
		t.Errorf("the colleague who holds the name: %+v", payload.Turns)
	}
	if !strings.Contains(out, "only for telling the two apart") {
		t.Error("the block does not say what the stand-in is for")
	}
}

// A mismatch on one of the user's machines takes the name back on every one of them:
// the other machine clears the name, and neither asks about the key nor adopts the
// name it claims, until a pairing verifies it (D-184, D-228).
func TestAMismatchTakesTheNameBackOnEveryMachine(t *testing.T) {
	a, b := twoMachines(t)
	peer := testIdentity(t).PeerID
	a.use(t)
	startPairing(t, a.d, peer, "alice")
	if err := a.d.members.RecordColleague(a.d.id, peer); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		a.d.exchangeSelfLists()
		b.d.exchangeSelfLists()
	}
	if b.d.members.Label(peer) != "alice" {
		t.Fatalf("setup: the other machine calls the key %q", b.d.members.Label(peer))
	}
	confirm(t, a.d, startPairing(t, a.d, peer, ""), false)
	for i := 0; i < 2; i++ {
		a.d.exchangeSelfLists()
		b.d.exchangeSelfLists()
	}
	m := b.d.members
	if m.Label(peer) != "" || !m.mismatched(peer) {
		t.Fatalf("on the other machine: name %q, mismatch recorded %v", m.Label(peer), m.mismatched(peer))
	}
	b.use(t)
	chooseName(t, peer, "Alice", 1)
	m.NameUnnamed(b.d.id)
	if m.Label(peer) != "" {
		t.Errorf("the other machine adopted the name the key claims: %q", m.Label(peer))
	}
	if v := b.d.namesView(); v != nil && len(v.Unnamed) != 0 {
		t.Errorf("the other machine asks the user to name the key: %+v", v.Unnamed)
	}
	// A later name the user gives the key on another machine is applied, by the lists'
	// order, as any label is.
	if _, err := renamePeer(a.d.members, a.d.id, peer, "maybe alice"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		a.d.exchangeSelfLists()
		b.d.exchangeSelfLists()
	}
	if m.Label(peer) != "maybe alice" || !m.mismatched(peer) {
		t.Errorf("a later name: %q, mismatch recorded %v", m.Label(peer), m.mismatched(peer))
	}
}

// A colleague shown by a name another key holds takes the name once no key holds it,
// and the block given to the model says nothing of another colleague's name (D-315,
// D-099).
func TestANameNoKeyHoldsIsNoLongerHeldAgainstAnyone(t *testing.T) {
	m := testMembership(t)
	sam, other, third := testIdentity(t).PeerID, testIdentity(t).PeerID, testIdentity(t).PeerID
	if err := m.Allow(sam, "Sam"); err != nil {
		t.Fatal(err)
	}
	if err := m.Allow(third, "Kim"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{other} {
		if _, err := m.RecordUnattended(nil, p, "Sam", "x"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.RecordUnattended(nil, testIdentity(t).PeerID, "Kim", "x"); err != nil {
		t.Fatal(err)
	}
	facts := receivingFacts{m: m, self: testIdentity(t).PeerID}
	if name, _ := facts.NameHeldByAnother(other); name != "Sam" {
		t.Fatalf("while Sam is held: %q", name)
	}
	if err := m.Forget(sam); err != nil {
		t.Fatal(err)
	}
	// "Sam" was given to the colleague as a name, not adopted from their claim, so it is
	// the user's once they take it.
	if m.clashingName(other) != "" || m.Label(other) != "Sam" || m.adoptedName(other) {
		t.Errorf("after the holder was forgotten: held %q, name %q, adopted %v", m.clashingName(other), m.Label(other), m.adoptedName(other))
	}
	if name, _ := facts.NameHeldByAnother(other); name != "" {
		t.Errorf("the block still says %q is another colleague's name", name)
	}
	if c := m.NameClashes(); len(c) != 1 || c[0].Base != "Kim" {
		t.Errorf("the other clash changed: %+v", c)
	}
	// Renaming a holder frees the name in the same way.
	if _, err := renamePeer(m, testIdentity(t), "Kim", "Kim Lee"); err != nil {
		t.Fatal(err)
	}
	if c := m.NameClashes(); len(c) != 0 {
		t.Errorf("after the holder was renamed: %+v", c)
	}
}

// A name from the user's lists that another key held here is the colleague's once the
// holder is forgotten, and the daemon's start never replaces it with their claim
// (D-315, D-316).
func TestAReleasedListsNameIsKeptOverTheClaim(t *testing.T) {
	m := testMembership(t)
	sam, b := testIdentity(t).PeerID, testIdentity(t).PeerID
	if err := m.Allow(sam, "Sam"); err != nil {
		t.Fatal(err)
	}
	if err := m.applyColleague(nil, userLists{}, b, colleagueEntry{Label: "Sam"}); err != nil {
		t.Fatal(err)
	}
	chooseName(t, b, "Mallory", 1)
	if err := m.Forget(sam); err != nil {
		t.Fatal(err)
	}
	m.NameUnnamed(nil)
	if m.Label(b) != "Sam" {
		t.Errorf("after the holder was forgotten and the daemon started: %q, want Sam", m.Label(b))
	}
	if q := m.UnnamedToAsk(); len(q) != 0 {
		t.Errorf("the view asks about %+v", q)
	}
}

// A name the user gives a mismatched key on another machine, which another key holds
// here, leaves the key shown by it with the end of its key, not under the name it had
// (D-184, D-315).
func TestALaterNameHeldHereShowsAMismatchedKeyWithTheEndOfItsKey(t *testing.T) {
	m := testMembership(t)
	peer, bob := testIdentity(t).PeerID, testIdentity(t).PeerID
	if err := m.Allow(peer, "alice"); err != nil {
		t.Fatal(err)
	}
	if err := m.Allow(bob, "bob"); err != nil {
		t.Fatal(err)
	}
	if err := m.applyColleague(nil, userLists{}, peer, colleagueEntry{Label: "bob", Mismatched: "2026-11-01T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	if m.Label(peer) != "" || m.Called(peer) != "bob\u00b7"+keyEnd(peer, 4) || !m.mismatched(peer) || m.Label(bob) != "bob" {
		t.Errorf("the mismatched key: name %q, shown %q, mismatch %v; bob %q", m.Label(peer), m.Called(peer), m.mismatched(peer), m.Label(bob))
	}
}

// A name adopted from a claim never displaces a key that holds it, verified claimant or
// not: the claimant is shown with the end of their key, on the daemon's start and on the
// upgrade from a store that held derived names (D-315).
func TestAnAdoptedClaimNeverDisplacesAHolder(t *testing.T) {
	m := testMembership(t)
	held, v, old := testIdentity(t).PeerID, testIdentity(t).PeerID, testIdentity(t).PeerID
	if err := m.Allow(held, "Sam"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.db.Exec(`INSERT INTO known_peers (peer_id, name, added_at, verified_at) VALUES (?, '', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`, v); err != nil {
		t.Fatal(err)
	}
	// A store from before every colleague had a name held the derived name, which the
	// migration clears.
	if _, err := m.db.Exec(`INSERT INTO known_peers (peer_id, name, added_at, verified_at) VALUES (?, ?, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`, old, PeerName(old)); err != nil {
		t.Fatal(err)
	}
	if err := clearDerivedLabels(m.db); err != nil {
		t.Fatal(err)
	}
	chooseName(t, v, "Sam", 1)
	chooseName(t, old, "Sam", 2)
	m.NameUnnamed(nil)
	if m.Label(held) != "Sam" {
		t.Errorf("the holder lost the name the user gave: %q", m.Label(held))
	}
	for _, p := range []string{v, old} {
		if m.Label(p) != "" || m.Called(p) != "Sam·"+keyEnd(p, 4) {
			t.Errorf("a verified claimant is %q, shown %q", m.Label(p), m.Called(p))
		}
	}
}

// A key whose pairing ended in a mismatch, shown with the end of its key by a name the
// user's lists gave it, takes that name once no key holds it (D-315, D-184).
func TestAMismatchedStandInTakesAReleasedName(t *testing.T) {
	m := testMembership(t)
	peer, bob := testIdentity(t).PeerID, testIdentity(t).PeerID
	if err := m.Allow(bob, "bob"); err != nil {
		t.Fatal(err)
	}
	if err := m.applyColleague(nil, userLists{}, peer, colleagueEntry{Label: "bob", Mismatched: "2026-11-01T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	if err := m.Forget(bob); err != nil {
		t.Fatal(err)
	}
	if m.Label(peer) != "bob" || !m.mismatched(peer) {
		t.Errorf("after bob was forgotten the key holds %q, mismatch %v", m.Label(peer), m.mismatched(peer))
	}
}

// A machine key's adopted name, carried to its user, is still adopted, so it never
// reaches the user's lists as a name the user gave (D-316, D-242).
func TestALinkedKeysAdoptedNameStaysAdopted(t *testing.T) {
	m := testMembership(t)
	key, user := testIdentity(t).PeerID, testIdentity(t).PeerID
	if _, err := m.db.Exec(`INSERT INTO known_peers (peer_id, name, added_at, name_adopted) VALUES (?, 'Pat', '2026-01-01T00:00:00Z', 1)`, key); err != nil {
		t.Fatal(err)
	}
	if _, err := m.db.Exec(`INSERT INTO known_peers (peer_id, name, added_at) VALUES (?, '', '2026-01-01T00:00:00Z')`, user); err != nil {
		t.Fatal(err)
	}
	if linked, err := m.LinkMachineKey(key, user); !linked || err != nil {
		t.Fatalf("link: %v, %v", linked, err)
	}
	if m.Label(user) != "Pat" || !m.adoptedName(user) {
		t.Errorf("the user is called %q, adopted %v", m.Label(user), m.adoptedName(user))
	}
}

// A pairing that ends verified makes a name this machine adopted the user's own, since
// the user saw it through the pairing (D-313).
func TestAVerifiedPairingMakesAnAdoptedNameTheUsers(t *testing.T) {
	d, _ := testDaemon(t)
	m := d.members
	peer := testIdentity(t).PeerID
	chooseName(t, peer, "Pat", 1)
	if _, err := m.RecordUnattended(nil, peer, "", "x"); err != nil || !m.adoptedName(peer) {
		t.Fatalf("setup: adopted %v (%v)", m.adoptedName(peer), err)
	}
	confirm(t, d, startPairing(t, d, peer, ""), true)
	if m.Label(peer) != "Pat" || m.adoptedName(peer) {
		t.Errorf("after the pairing: %q, adopted %v", m.Label(peer), m.adoptedName(peer))
	}
}

// A name the user gave on one machine reaches a colleague shown here by it with the end
// of their key, and once the key that held it here is forgotten that colleague takes it
// ahead of a verified colleague who only claimed it, so both machines agree (D-315).
func TestAReleasedNameGoesToTheColleagueTheUserGaveIt(t *testing.T) {
	a, b := twoMachines(t)
	holder, n, c := testIdentity(t).PeerID, testIdentity(t).PeerID, testIdentity(t).PeerID
	mb := b.d.members
	if err := mb.Allow(holder, "Sam"); err != nil {
		t.Fatal(err)
	}
	if _, err := mb.db.Exec(`INSERT INTO known_peers (peer_id, name, added_at, verified_at) VALUES (?, '', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`, c); err != nil {
		t.Fatal(err)
	}
	b.use(t)
	chooseName(t, c, "Sam", 1)
	mb.NameUnnamed(b.d.id)
	a.use(t)
	if err := a.d.members.Allow(n, "Sam"); err != nil {
		t.Fatal(err)
	}
	if err := a.d.members.RecordColleague(a.d.id, n); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		a.d.exchangeSelfLists()
		b.d.exchangeSelfLists()
	}
	if mb.Label(n) != "" || mb.clashingName(n) != "Sam" || mb.clashingName(c) != "Sam" {
		t.Fatalf("setup on B: n %q/%q, c %q/%q", mb.Label(n), mb.clashingName(n), mb.Label(c), mb.clashingName(c))
	}
	if err := mb.Forget(holder); err != nil {
		t.Fatal(err)
	}
	if mb.Label(n) != "Sam" || mb.adoptedName(n) || mb.Label(c) != "" {
		t.Errorf("on B after the holder went: n %q (adopted %v), c %q", mb.Label(n), mb.adoptedName(n), mb.Label(c))
	}
	// Verifying the claimant never makes its claim the user's name while the user gave
	// the name to another key.
	if err := mb.confirmName(b.d.id, c); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		a.d.exchangeSelfLists()
		b.d.exchangeSelfLists()
	}
	if a.d.members.Label(n) != "Sam" || mb.Label(n) != "Sam" || mb.lists(b.d.id.User).colleagues[c].Label != "" {
		t.Errorf("the machines disagree: A %q, B %q, lists for c %q", a.d.members.Label(n), mb.Label(n), mb.lists(b.d.id.User).colleagues[c].Label)
	}
}

// A name the user gives takes the name from a key that only adopted it, which is then
// shown with the end of its key (D-315).
func TestTheUsersNameTakesItFromAnAdoptedHolder(t *testing.T) {
	m := testMembership(t)
	adoptedSam, n := testIdentity(t).PeerID, testIdentity(t).PeerID
	chooseName(t, adoptedSam, "Sam", 1)
	if _, err := m.RecordUnattended(nil, adoptedSam, "", "x"); err != nil || !m.adoptedName(adoptedSam) {
		t.Fatalf("setup: %v", err)
	}
	if err := m.Allow(n, "Sam"); err != nil {
		t.Fatalf("a name the user gave was refused over an adopted one: %v", err)
	}
	if m.Label(n) != "Sam" || m.Label(adoptedSam) != "" || m.clashingName(adoptedSam) != "Sam" {
		t.Errorf("n %q, adopted holder %q/%q", m.Label(n), m.Label(adoptedSam), m.clashingName(adoptedSam))
	}
}

// Linking a machine key to its user never gives an adopted name to a user whose pairing
// ended in a mismatch, nor in place of a stand-in (D-242, D-184, D-315).
func TestALinkedKeysAdoptedNameNeverReplacesAMismatchOrAStandIn(t *testing.T) {
	for name, user := range map[string]string{
		"mismatch": `INSERT INTO known_peers (peer_id, name, added_at, mismatched_at) VALUES (?, '', '2026-01-01T00:00:00Z', '2026-01-02T00:00:00Z')`,
		"stand-in": `INSERT INTO known_peers (peer_id, name, added_at, clashing_name) VALUES (?, '', '2026-01-01T00:00:00Z', 'Sam')`,
	} {
		m := testMembership(t)
		key, u := testIdentity(t).PeerID, testIdentity(t).PeerID
		if _, err := m.db.Exec(`INSERT INTO known_peers (peer_id, name, added_at, name_adopted) VALUES (?, 'Pat', '2026-01-01T00:00:00Z', 1)`, key); err != nil {
			t.Fatal(err)
		}
		if _, err := m.db.Exec(user, u); err != nil {
			t.Fatal(err)
		}
		if linked, err := m.LinkMachineKey(key, u); !linked || err != nil {
			t.Fatalf("%s: link %v, %v", name, linked, err)
		}
		if m.Label(u) != "" {
			t.Errorf("%s: the user took the adopted name %q", name, m.Label(u))
		}
	}
}

// verifiedAdoptedSam records a verified colleague whose name, Sam, this machine adopted
// from their claim.
func verifiedAdoptedSam(t *testing.T, m *Membership) string {
	t.Helper()
	v := testIdentity(t).PeerID
	if _, err := m.db.Exec(`INSERT INTO known_peers (peer_id, name, added_at, verified_at) VALUES (?, '', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`, v); err != nil {
		t.Fatal(err)
	}
	chooseName(t, v, "Sam", 7)
	m.NameUnnamed(nil)
	if m.Label(v) != "Sam" || !m.adoptedName(v) || !m.IsVerified(v) {
		t.Fatalf("setup: %q adopted %v verified %v", m.Label(v), m.adoptedName(v), m.IsVerified(v))
	}
	return v
}

// A name the user gives an unverified key never takes it from a verified colleague who
// holds it adopted: with a person present it is refused, at a pairing, a rename, the
// view's question, allow and room-join (D-315, D-074, D-093, D-257).
func TestAUsersNameNeverTakesAVerifiedHoldersAdoptedName(t *testing.T) {
	d, _ := testDaemon(t)
	m := d.members
	v := verifiedAdoptedSam(t, m)
	check := func(path string, err error) {
		t.Helper()
		var taken *NameTakenError
		if !errors.As(err, &taken) || taken.Existing != v {
			t.Errorf("%s: a name a verified colleague holds was not refused: %v", path, err)
		}
		if m.Label(v) != "Sam" {
			t.Errorf("%s: the verified colleague lost Sam, now %q", path, m.Label(v))
		}
	}
	// The pairing page's request.
	p := testIdentity(t).PeerID
	body, _ := json.Marshal(pairNewRequest{Peer: p, Name: "Sam"})
	rec := httptest.NewRecorder()
	d.handlePairNew(rec, httptest.NewRequest(http.MethodPost, "/pair/new", bytes.NewReader(body)))
	var res pairNewResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || res.Error == "" || m.Knows(p) || m.Label(v) != "Sam" {
		t.Errorf("pairing: %+v, recorded %v, holder %q", res, m.Knows(p), m.Label(v))
	}
	// A rename.
	q := testIdentity(t).PeerID
	if err := m.Allow(q, "Pat"); err != nil {
		t.Fatal(err)
	}
	_, err := renamePeer(m, testIdentity(t), "Pat", "Sam")
	if err == nil || m.Label(q) != "Pat" || m.Label(v) != "Sam" {
		t.Errorf("rename: %v, renamed %q, holder %q", err, m.Label(q), m.Label(v))
	}
	// The view's question.
	u := testIdentity(t).PeerID
	if _, err := m.db.Exec(`INSERT INTO known_peers (peer_id, name, added_at) VALUES (?, '', '2026-01-01T00:00:00Z')`, u); err != nil {
		t.Fatal(err)
	}
	var out map[string]string
	postJSON(t, d.handleNamesName, namesRequest{Peer: u, Name: "Sam"}, &out)
	if out["error"] == "" || m.Label(u) != "" || m.Label(v) != "Sam" {
		t.Errorf("the view: %v, named %q, holder %q", out, m.Label(u), m.Label(v))
	}
	// allow, as runAllow records a colleague under the name they chose.
	check("allow", m.Record(testIdentity(t).PeerID, "Sam", "the allow command"))
	// room-join checks the inviter's name the same way before writing anything.
	check("room-join", m.NameFreeForUser("Sam", testIdentity(t).PeerID))
	// A verified key receiving the name does take it.
	w := testIdentity(t).PeerID
	if err := m.Allow(w, "Wes"); err != nil {
		t.Fatal(err)
	}
	if err := m.MarkVerified(w); err != nil {
		t.Fatal(err)
	}
	if _, err := renamePeer(m, testIdentity(t), "Wes", "Sam"); err != nil || m.Label(w) != "Sam" || m.clashingName(v) != "Sam" {
		t.Errorf("a verified key given Sam: %v, %q, adopted holder shown by %q", err, m.Label(w), m.clashingName(v))
	}
}

// With nobody present, a name the user gives an unverified key on another machine, or a
// mismatched key, leaves the verified colleague who holds it adopted with the name, and
// the key shown with the end of its key; the notice warns against that key (D-315).
func TestAUsersNameFromTheListsLeavesAVerifiedAdoptedHolderTheName(t *testing.T) {
	a, b := twoMachines(t)
	mb := b.d.members
	b.use(t)
	v := verifiedAdoptedSam(t, mb)
	n := testIdentity(t).PeerID
	a.use(t)
	if err := a.d.members.Allow(n, "Sam"); err != nil {
		t.Fatal(err)
	}
	if err := a.d.members.RecordColleague(a.d.id, n); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		a.d.exchangeSelfLists()
		b.d.exchangeSelfLists()
	}
	if mb.Label(v) != "Sam" || mb.Label(n) != "" || mb.clashingName(n) != "Sam" {
		t.Fatalf("on B: verified %q, n %q shown by %q", mb.Label(v), mb.Label(n), mb.clashingName(n))
	}
	c := mb.NameClashes()
	if len(c) != 1 || c[0].Peer != n || c[0].Other != v {
		t.Fatalf("clashes %+v", c)
	}
	if notice := clashNoticeText(mb, c[0]); !strings.Contains(notice, "You verified the first, Sam, and not "+mb.Called(n)) || !strings.Contains(notice, "do not verify "+mb.Called(n)) {
		t.Errorf("the notice warns against the wrong key: %s", notice)
	}

	// A mismatched key the lists name Sam.
	k := testIdentity(t).PeerID
	if err := mb.applyColleague(nil, userLists{}, k, colleagueEntry{Label: "Sam", Mismatched: "2026-11-01T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	if mb.Label(v) != "Sam" || mb.Label(k) != "" || mb.clashingName(k) != "Sam" {
		t.Errorf("a mismatched key: verified %q, key %q shown by %q", mb.Label(v), mb.Label(k), mb.clashingName(k))
	}
}

// Putting off the view's question about naming a colleague never silences the notice
// about a clash that colleague later meets, and each new clash is shown once until it is
// dismissed (D-315, D-316).
func TestAPutOffNamingQuestionNeverSilencesTheClashNotice(t *testing.T) {
	d, _ := testDaemon(t)
	m := d.members
	sam, n := testIdentity(t).PeerID, testIdentity(t).PeerID
	if err := m.Allow(sam, "Sam"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.db.Exec(`INSERT INTO known_peers (peer_id, name, added_at) VALUES (?, '', '2026-01-01T00:00:00Z')`, n); err != nil {
		t.Fatal(err)
	}
	var res map[string]string
	postJSON(t, d.handleNamesLater, namesRequest{Peer: n}, &res)
	// The user names n Sam on another machine.
	if err := m.applyColleague(nil, userLists{}, n, colleagueEntry{Label: "Sam"}); err != nil {
		t.Fatal(err)
	}
	v := d.namesView()
	if v == nil || len(v.Clashes) != 1 || !strings.Contains(v.Clashes[0].Notice, "do not verify "+m.Called(n)) {
		t.Fatalf("the clash notice is not shown: %+v", v)
	}
	postJSON(t, d.handleNamesNoticed, namesRequest{Peer: n}, &res)
	if v := d.namesView(); v == nil || v.Clashes[0].Notice != "" {
		t.Fatalf("the dismissed notice is shown again: %+v", v)
	}
	// A new clash for the same key is shown again.
	if err := m.Allow(testIdentity(t).PeerID, "Kim"); err != nil {
		t.Fatal(err)
	}
	if err := m.applyColleague(nil, userLists{}, n, colleagueEntry{Label: "Kim"}); err != nil {
		t.Fatal(err)
	}
	if v := d.namesView(); v == nil || len(v.Clashes) != 1 || v.Clashes[0].Notice == "" {
		t.Errorf("a new clash is not shown: %+v", v)
	}
}
