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

// chooseName gives peer a turn in a room on this machine carrying the display name
// they claim, which is where a colleague's claim is read from.
func chooseName(t *testing.T, peer, name string, seq int) {
	t.Helper()
	s, err := OpenStore("room-names")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	insertNamedEvent(t, s, peer, seq, "2026-11-01T10:00:0"+string(rune('0'+seq))+"Z", name)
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

// Joining from an invitation sent by somebody not yet recorded asks for a name before
// writing anything, offering the name they claim when this machine has seen one, since
// a colleague has a name only when the user gives one (D-313).
func TestJoiningFromAnUnrecordedInvitersInvitationNamesThem(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	dir := t.TempDir()
	bin := buildVersion(t, dir, testBuildVersion)
	home := filepath.Join(dir, "home")
	run := func(session string, args ...string) (string, int) {
		cmd := exec.Command(bin, args...)
		cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + dir, "COGMER_HOME=" + home,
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
	stranger, iris := newTestUser(t).id, newTestUser(t).id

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

	// Iris's turn is in a room here, so her claim is known, and offered as the name to
	// give; nothing is written until the user gives it.
	t.Setenv("COGMER_HOME", home)
	s, err := OpenStore("room-iris")
	if err != nil {
		t.Fatal(err)
	}
	insertNamedEvent(t, s, iris, 1, "2026-11-01T10:00:00Z", "Iris")
	s.Close()
	out, code = run("s2", "join", invitation("brisk-harbor", iris))
	if code == 0 || !strings.Contains(out, "They call themselves Iris") || !strings.Contains(out, "brisk-harbor") {
		t.Errorf("joining from an inviter whose claim is known: exit %d\n%s", code, out)
	}
	if out, code := run("s2", "join", invitation("brisk-harbor", iris), "Iris"); code != 0 || !strings.Contains(out, "admitted Iris") {
		t.Errorf("joining with the name given: exit %d\n%s", code, out)
	}

	// An inviter recorded with no name takes the name given with the invitation, and a
	// name another key has is refused before anything is written (D-313).
	quiet := newTestUser(t).id
	if out, code := run("s3", "allow", quiet); code != 0 {
		t.Fatalf("allow with no name: exit %d\n%s", code, out)
	}
	if out, code := run("s3", "join", invitation("still-pond", quiet), "Hal"); code == 0 || !strings.Contains(out, "Hal") {
		t.Errorf("a name another key has was given to a known inviter: exit %d\n%s", code, out)
	}
	if out, code := run("s3", "join", invitation("still-pond", quiet), "Quinn"); code != 0 || !strings.Contains(out, "admitted Quinn") {
		t.Errorf("a known inviter with no name was not named: exit %d\n%s", code, out)
	}

	// A machine's own key is no passkey user, so it is neither recorded nor taken a room from
	// (D-370, a passkey user counts only with a stamp from cogmer's stamp service).
	bare := testIdentity(t).PeerID
	if out, code := run("s4", "allow", bare, "Bo"); code == 0 || !strings.Contains(out, "not a passkey user") {
		t.Errorf("a machine's key was allowed: exit %d\n%s", code, out)
	}
	if out, code := run("s4", "join", invitation("misty-canyon", bare), "Bo"); code == 0 || !strings.Contains(out, "not a passkey user") {
		t.Errorf("a room was taken from a machine's key: exit %d\n%s", code, out)
	}
	// The listing prints each peer's random key, which can hold the letters "Bo", so the
	// name is looked for as a word and the key in full.
	if out, _ := run("s4", "peers"); strings.Contains(out, " Bo ") || strings.Contains(out, bare) {
		t.Errorf("a refused machine's key was recorded:\n%s", out)
	}
}

// A guest the user has not named is shown by the name they claim with the end of their
// key, and the fingerprint beside it (D-316, D-317).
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
		if g.PeerID == ben.id && (g.Name != "Ben\u00b7"+keyEnd(ben.id, 4) || g.PeerName != PeerName(ben.id)) {
			t.Errorf("the unnamed guest is shown as %+v", g)
		}
	}
}

// A key whose pairing ended in words that did not match is never asked about, until a
// later pairing verifies it (D-184, D-316).
func TestAKeyThatFailedItsPairingIsNotAskedAbout(t *testing.T) {
	d, _ := testDaemon(t)
	m := d.members
	peer := newTestUser(t).id
	startPairing(t, d, peer, "alice")
	confirm(t, d, startPairing(t, d, peer, ""), false)
	if m.Label(peer) != "" || !m.mismatched(peer) {
		t.Fatalf("after the mismatch: name %q, recorded %v", m.Label(peer), m.mismatched(peer))
	}
	chooseName(t, peer, "Alice", 1)
	if v := d.namesView(); v != nil && len(v.Unnamed) != 0 {
		t.Errorf("the view asks the user to name the intercepted key: %+v", v.Unnamed)
	}
	// A later pairing that matches ends it.
	confirm(t, d, startPairing(t, d, peer, "alice"), true)
	if !m.IsVerified(peer) || m.mismatched(peer) || m.Label(peer) != "alice" {
		t.Errorf("after a matching pairing: verified %v, mismatch %v, name %q", m.IsVerified(peer), m.mismatched(peer), m.Label(peer))
	}
}

// A mismatch on one of the user's machines takes the name back on every one of them:
// the other machine clears the name and never asks about the key, until a pairing
// verifies it (D-184, D-228).
func TestAMismatchTakesTheNameBackOnEveryMachine(t *testing.T) {
	a, b, _ := twoPasskeyMachines(t)
	peer := newTestUser(t).id
	a.use(t)
	startPairing(t, a.d, peer, "alice")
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

// Putting off the view's question about naming a colleague never silences the notice
// about a name the user gave them that another key has too, and a key that joins the
// clash shows the notice again (D-315, D-316).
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
	if v == nil || len(v.Clashes) != 1 || !strings.Contains(v.Clashes[0].Notice, "Do not verify ") {
		t.Fatalf("the clash notice is not shown: %+v", v)
	}
	dismissClash(t, d, "Sam")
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

// Nothing names a colleague from their claim: a colleague recorded with nobody present
// has no name, and is shown by their claim with the end of their key, which nothing
// stores (D-313, D-316).
func TestAColleagueIsNeverNamedFromTheirClaim(t *testing.T) {
	m := testMembership(t)
	sam, quiet := testIdentity(t).PeerID, testIdentity(t).PeerID
	chooseName(t, sam, "Sam", 1)
	if name, err := m.RecordUnattended(nil, sam, "", "the offer of misty-canyon"); err != nil || name != "" || m.Label(sam) != "" {
		t.Fatalf("recorded as %q (%v), label %q", name, err, m.Label(sam))
	}
	if got := m.Called(sam); got != "Sam·"+keyEnd(sam, 4) {
		t.Errorf("shown as %q", got)
	}
	if m.Origin(sam) != "the offer of misty-canyon" {
		t.Errorf("origin is %q", m.Origin(sam))
	}
	// With no claim known, the derived name is shown, and a message names the key.
	if _, err := m.RecordUnattended(nil, quiet, "", "x"); err != nil {
		t.Fatal(err)
	}
	if m.Called(quiet) != PeerName(quiet) || m.calledOrKey(quiet) != quiet {
		t.Errorf("a colleague with no claim: shown %q, in a message %q", m.Called(quiet), m.calledOrKey(quiet))
	}
	var stored string
	if err := m.db.QueryRow(`SELECT name FROM known_peers WHERE peer_id = ?`, sam).Scan(&stored); err != nil || stored != "" {
		t.Errorf("stored %q (%v)", stored, err)
	}
}

// Two of the user's machines that meet the same unnamed colleagues in different orders
// show them alike, since the end of a key is the same on every machine (D-316).
func TestTwoMachinesShowTheSameSuffixWhateverTheOrderOfArrival(t *testing.T) {
	b, c := testIdentity(t).PeerID, testIdentity(t).PeerID
	var shown []map[string]string
	for _, order := range [][]string{{b, c}, {c, b}} {
		m := testMembership(t)
		for i, p := range order {
			chooseName(t, p, "Sam", i+1)
			if _, err := m.RecordUnattended(nil, p, "", "x"); err != nil {
				t.Fatal(err)
			}
		}
		shown = append(shown, m.ShownNames())
	}
	for _, p := range []string{b, c} {
		if shown[0][p] != shown[1][p] || shown[0][p] != "Sam·"+keyEnd(p, 4) {
			t.Errorf("%s is shown as %q on one machine and %q on the other", p, shown[0][p], shown[1][p])
		}
	}
}

// Names shown with the end of a key that would be identical show more of each key, on
// that screen only, and a name the user gave is never lengthened (D-316, D-315).
func TestNamesThatWouldBeIdenticalShowMoreOfTheKey(t *testing.T) {
	m := testMembership(t)
	b := testIdentity(t).PeerID
	c := keySharingEnd(t, b)
	for i, p := range []string{b, c} {
		chooseName(t, p, "Sam", i+1)
		if _, err := m.RecordUnattended(nil, p, "", "x"); err != nil {
			t.Fatal(err)
		}
	}
	shown := m.ShownNames()
	if shown[b] == shown[c] || len(shown[b]) <= len("Sam·")+4 {
		t.Fatalf("two keys ending alike are shown as %q and %q", shown[b], shown[c])
	}
	e := testIdentity(t).PeerID
	chooseName(t, e, "Kim", 3)
	if _, err := m.RecordUnattended(nil, e, "", "x"); err != nil {
		t.Fatal(err)
	}
	// A name holding the mark is refused when typed (D-316), so one reaches this machine
	// only from the user's lists, written by a machine that did not refuse it.
	d := testIdentity(t).PeerID
	if err := m.applyColleague(nil, userLists{}, d, colleagueEntry{Label: "Kim·" + keyEnd(e, 4)}); err != nil {
		t.Fatal(err)
	}
	again := m.ShownNames()
	if again[d] != "Kim·"+keyEnd(e, 4) || again[e] != "Kim·"+keyEnd(e, 5) {
		t.Errorf("a name given equal to a claim with the end of a key: %q and %q", again[d], again[e])
	}
}

// A command finds a colleague by a name with the end of their key, named or not, with
// the mark typed as shown or as a full stop, and refuses a form that fits more than one
// key (D-315, D-316, D-174).
func TestANameWithTheEndOfAKeyResolvesAndAnAmbiguousOneIsRefused(t *testing.T) {
	m := testMembership(t)
	sam, b := testIdentity(t).PeerID, testIdentity(t).PeerID
	if err := m.Allow(sam, "Sam"); err != nil {
		t.Fatal(err)
	}
	chooseName(t, b, "Sam", 1)
	if _, err := m.RecordUnattended(nil, b, "", "x"); err != nil {
		t.Fatal(err)
	}
	for _, arg := range []string{m.Called(b), "Sam." + keyEnd(b, 4), "Sam·" + keyEnd(b, 6)} {
		if got, err := resolvePeer(m, arg); err != nil || got != b {
			t.Errorf("%q resolved to %q (%v)", arg, got, err)
		}
	}
	if got, err := resolvePeer(m, "Sam·"+keyEnd(sam, 4)); err != nil || got != sam {
		t.Errorf("a named colleague's name with the end of their key resolved to %q (%v)", got, err)
	}
	if got, err := resolvePeer(m, "Sam"); err != nil || got != sam {
		t.Errorf("the name the user gave resolved to %q (%v)", got, err)
	}
	if _, err := resolvePeer(m, "Sam·"+keyEnd(b, 3)); err == nil {
		t.Error("three characters of a key resolved a colleague")
	}
	c := keySharingEnd(t, b)
	chooseName(t, c, "Sam", 2)
	if _, err := m.RecordUnattended(nil, c, "", "x"); err != nil {
		t.Fatal(err)
	}
	_, err := resolvePeer(m, "Sam·"+keyEnd(b, 4))
	if err == nil || !strings.Contains(err.Error(), b) || !strings.Contains(err.Error(), c) || !strings.Contains(err.Error(), "end in the same characters") {
		t.Errorf("an ambiguous form was not refused naming both keys: %v", err)
	}
}

// A name the user gave two keys on two machines out of touch reaches both machines
// whole: every key with it is shown with the end of its key on both, a command with the
// plain name is refused naming those forms, and the notice warns against the key not
// verified once, until a key joins the clash (D-315).
func TestANameGivenToTwoKeysIsShownWithTheEndOfEachKeyOnEveryMachine(t *testing.T) {
	a, b := twoMachines(t)
	x, y := testIdentity(t).PeerID, testIdentity(t).PeerID
	for _, c := range []struct {
		mc   *machine
		peer string
	}{{a, x}, {b, y}} {
		if err := c.mc.d.members.Allow(c.peer, "Sam"); err != nil {
			t.Fatal(err)
		}
		if err := c.mc.d.members.RecordColleague(c.mc.d.id, c.peer); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.d.members.MarkVerified(x); err != nil {
		t.Fatal(err)
	}
	if err := a.d.members.RecordColleague(a.d.id, x); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		a.d.exchangeSelfLists()
		b.d.exchangeSelfLists()
	}
	for name, mc := range map[string]*machine{"A": a, "B": b} {
		m := mc.d.members
		if m.Label(x) != "Sam" || m.Label(y) != "Sam" {
			t.Fatalf("%s: x %q, y %q", name, m.Label(x), m.Label(y))
		}
		if m.Called(x) != "Sam·"+keyEnd(x, 4) || m.Called(y) != "Sam·"+keyEnd(y, 4) {
			t.Errorf("%s: shown as %q and %q", name, m.Called(x), m.Called(y))
		}
		_, err := resolvePeer(m, "Sam")
		if err == nil || !strings.Contains(err.Error(), m.Called(x)) || !strings.Contains(err.Error(), m.Called(y)) {
			t.Errorf("%s: the plain name was not refused naming both forms: %v", name, err)
		}
		v := mc.d.namesView()
		if v == nil || len(v.Clashes) != 1 || !strings.Contains(v.Clashes[0].Notice, "You verified "+m.Called(x)) ||
			!strings.Contains(v.Clashes[0].Notice, "Do not verify "+m.Called(y)) {
			t.Errorf("%s: the notice is %+v", name, v)
		}
	}
	m := b.d.members
	dismissClash(t, b.d, "Sam")
	if v := b.d.namesView(); v == nil || v.Clashes[0].Notice != "" {
		t.Fatalf("the dismissed notice is shown again: %+v", v)
	}
	z := testIdentity(t).PeerID
	if err := m.applyColleague(nil, userLists{}, z, colleagueEntry{Label: "Sam"}); err != nil {
		t.Fatal(err)
	}
	if v := b.d.namesView(); v == nil || v.Clashes[0].Notice == "" || len(v.Clashes[0].Holders) != 3 {
		t.Errorf("a key joining the clash does not bring the notice back: %+v", v)
	}
	// With a person present, the name is refused.
	var taken *NameTakenError
	if err := m.Allow(testIdentity(t).PeerID, "Sam"); !errors.As(err, &taken) {
		t.Errorf("a typed name other keys have was not refused: %v", err)
	}
}

// The view's question offers the name a colleague claims, so naming them is one action,
// and is asked once (D-316).
func TestTheViewOffersTheClaimAsTheName(t *testing.T) {
	d, _ := testDaemon(t)
	m := d.members
	p := testIdentity(t).PeerID
	chooseName(t, p, "Pat", 1)
	if _, err := m.RecordUnattended(nil, p, "", "x"); err != nil {
		t.Fatal(err)
	}
	v := d.namesView()
	if v == nil || len(v.Unnamed) != 1 || v.Unnamed[0].Claim != "Pat" || v.Unnamed[0].Shown != "Pat·"+keyEnd(p, 4) {
		t.Fatalf("the view asks %+v", v)
	}
	var res map[string]string
	postJSON(t, d.handleNamesName, namesRequest{Peer: p, Name: v.Unnamed[0].Claim}, &res)
	if m.Label(p) != "Pat" || m.Called(p) != "Pat" {
		t.Errorf("naming from the view: %v, %q", res, m.Label(p))
	}
	if v := d.namesView(); v != nil {
		t.Errorf("a named colleague is still asked about: %+v", v)
	}
}

// The injected block gives a colleague the user has not named no label: their claim is
// the speaker, and the name with the end of their key is given only to tell people
// apart (D-099, D-316).
func TestTheInjectedBlockNeverGivesAClaimAsALabel(t *testing.T) {
	m := testMembership(t)
	sam, other := testIdentity(t).PeerID, testIdentity(t).PeerID
	if err := m.Allow(sam, "Sam"); err != nil {
		t.Fatal(err)
	}
	chooseName(t, other, "Sam", 1)
	if _, err := m.RecordUnattended(nil, other, "", "x"); err != nil {
		t.Fatal(err)
	}
	ev := []Event{{PeerID: other, UserDisplayName: "Sam", EventType: EventUserPrompt, Content: "hi", Timestamp: "2026-09-20T00:00:00Z"},
		{PeerID: sam, UserDisplayName: "Sam", EventType: EventUserPrompt, Content: "hi", Timestamp: "2026-09-20T00:00:01Z"}}
	out := FormatTeamContext(ev, receivingFacts{m: m, self: testIdentity(t).PeerID})
	var payload struct {
		Turns []struct {
			Label       string `json:"label"`
			TellApartAs string `json:"tellApartAs"`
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
	var unnamed, named bool
	for _, turn := range payload.Turns {
		switch turn.Label {
		case "":
			unnamed = turn.TellApartAs == m.Called(other)
		case "Sam":
			named = turn.TellApartAs == ""
		}
	}
	if !unnamed || !named {
		t.Errorf("turns %+v", payload.Turns)
	}
	if !strings.Contains(out, "your user never gave") || !strings.Contains(out, "only for telling people apart") {
		t.Error("the block does not say what the claim and the end of the key are")
	}
	// A label is only ever the name the user gave, and a shared one comes with the end
	// of the key.
	for _, claimed := range []string{"taken from", "the person chose", "no other person's key", "when your user gave none"} {
		if strings.Contains(out, claimed) {
			t.Errorf("the block says a label can be %q", claimed)
		}
	}
	if !strings.Contains(out, "label your user gave more than one person also carries") {
		t.Error("the block does not say a shared label comes with the end of the key")
	}
}

// A name the user gives at a join reaches the user's lists at once, so two machines that
// each name a different key alike, one by joining and one by allow, both show both keys
// with the end of their keys once the lists agree (D-313, D-315).
func TestNamesGivenOnTwoMachinesToTwoKeysShowBothSuffixes(t *testing.T) {
	a, b := twoMachines(t)
	x, y := testIdentity(t).PeerID, testIdentity(t).PeerID
	if err := a.d.members.RecordGiven(a.d.id, x, "Sam", "the invitation to misty-canyon"); err != nil {
		t.Fatal(err)
	}
	if err := b.d.members.RecordGiven(b.d.id, y, "Sam", "the allow command"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		a.d.exchangeSelfLists()
		b.d.exchangeSelfLists()
	}
	for name, mc := range map[string]*machine{"A": a, "B": b} {
		m := mc.d.members
		if m.Called(x) != "Sam\u00b7"+keyEnd(x, 4) || m.Called(y) != "Sam\u00b7"+keyEnd(y, 4) {
			t.Errorf("%s shows %q and %q", name, m.Called(x), m.Called(y))
		}
	}
}

// A mismatch keeps the key recorded with no name and marked, on every machine of the
// user's, even where this machine never knew it and another named it (D-184).
func TestAMismatchOnAKeyNewHereKeepsItMismatchedEverywhere(t *testing.T) {
	a, b, _ := twoPasskeyMachines(t)
	x := newTestUser(t).id
	if err := b.d.members.RecordGiven(b.d.id, x, "Sam", "the allow command"); err != nil {
		t.Fatal(err)
	}
	a.use(t)
	confirm(t, a.d, startPairing(t, a.d, x, "Sam"), false)
	for i := 0; i < 3; i++ {
		a.d.exchangeSelfLists()
		b.d.exchangeSelfLists()
	}
	for name, mc := range map[string]*machine{"A": a, "B": b} {
		m := mc.d.members
		if !m.Knows(x) || m.Label(x) != "" || !m.mismatched(x) {
			t.Errorf("%s: known %v, name %q, mismatched %v", name, m.Knows(x), m.Label(x), m.mismatched(x))
		}
	}
}

// Dismissing a clash notice marks only the keys the notice showed, so a key that joins
// the clash after the notice was drawn brings it back (D-315).
func TestDismissingAClashMarksOnlyTheKeysShown(t *testing.T) {
	d, _ := testDaemon(t)
	m := d.members
	x, y, z := testIdentity(t).PeerID, testIdentity(t).PeerID, testIdentity(t).PeerID
	for _, p := range []string{x, y} {
		if err := m.applyColleague(nil, userLists{}, p, colleagueEntry{Label: "Sam"}); err != nil {
			t.Fatal(err)
		}
	}
	v := d.namesView()
	if v == nil || len(v.Clashes) != 1 || v.Clashes[0].Notice == "" {
		t.Fatalf("the notice: %+v", v)
	}
	var shown []string
	for _, h := range v.Clashes[0].Holders {
		shown = append(shown, h.PeerID)
	}
	// z joins the clash while the notice is on the page.
	if err := m.applyColleague(nil, userLists{}, z, colleagueEntry{Label: "Sam"}); err != nil {
		t.Fatal(err)
	}
	var res map[string]string
	postJSON(t, d.handleNamesNoticed, namesRequest{Name: "Sam", Peers: shown}, &res)
	if v := d.namesView(); v == nil || v.Clashes[0].Notice == "" {
		t.Errorf("a key that joined after the notice was drawn was silenced: %+v", v)
	}
	var all []string
	for _, h := range d.namesView().Clashes[0].Holders {
		all = append(all, h.PeerID)
	}
	postJSON(t, d.handleNamesNoticed, namesRequest{Name: "Sam", Peers: all}, &res)
	if v := d.namesView(); v == nil || v.Clashes[0].Notice != "" {
		t.Errorf("dismissing every key shown left the notice: %+v", v)
	}
}

// A name holding the mark that separates a name from the end of a key is refused, so no
// name copies how another colleague is shown; a name with a full stop that reads also as
// a name with the end of another key names nobody (D-316).
func TestTheMarkIsReservedAndAFullStopNeverReadsTwoWays(t *testing.T) {
	m := testMembership(t)
	other, p := testIdentity(t).PeerID, testIdentity(t).PeerID
	chooseName(t, other, "Sam", 1)
	if _, err := m.RecordUnattended(nil, other, "", "x"); err != nil {
		t.Fatal(err)
	}
	var reserved *ReservedMarkError
	if err := m.Allow(p, m.Called(other)); !errors.As(err, &reserved) || !strings.Contains(err.Error(), "telling colleagues apart") {
		t.Errorf("a name copying another colleague's shown form was not refused: %v", err)
	}
	dotted := "Sam." + keyEnd(other, 4)
	if err := m.Allow(p, dotted); err != nil {
		t.Fatal(err)
	}
	if _, err := resolvePeer(m, dotted); err == nil || !strings.Contains(err.Error(), "reads as a name you gave and as a name with the end of a key") {
		t.Errorf("a form that reads two ways resolved: %v", err)
	}
	if got, err := resolvePeer(m, m.Called(other)); err != nil || got != other {
		t.Errorf("the mark typed as shown resolved to %q (%v)", got, err)
	}
	if got, err := resolvePeer(m, "J.Smith"); err == nil && got != "" {
		t.Errorf("an unknown dotted name resolved to %q", got)
	}
}

// dismissClash dismisses the notice about name as the page does, for the keys it shows.
func dismissClash(t *testing.T, d *Daemon, name string) {
	t.Helper()
	var peers []string
	if v := d.namesView(); v != nil {
		for _, c := range v.Clashes {
			if c.Name == name {
				for _, h := range c.Holders {
					peers = append(peers, h.PeerID)
				}
			}
		}
	}
	var res map[string]string
	postJSON(t, d.handleNamesNoticed, namesRequest{Name: name, Peers: peers}, &res)
}
