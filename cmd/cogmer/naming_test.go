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

// keySharingEnd is a passkey user whose key's written form ends in the same characters as
// peer's for at least the last four and differs within the last six, made by copying the
// key's last three bytes, which are its last four characters, into otherwise random bytes
// that name a point on the curve, under peer's domain. The key is never used to sign.
func keySharingEnd(t *testing.T, peer string) string {
	t.Helper()
	key, domain, err := splitUserID(peer)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := b64Strict.DecodeString(strings.TrimPrefix(key, p256Prefix))
	if err != nil || len(raw) != 33 {
		t.Fatalf("%s is not a passkey user's key: %v", peer, err)
	}
	for {
		other := make([]byte, len(raw))
		if _, err := rand.Read(other); err != nil {
			t.Fatal(err)
		}
		other[0] = 0x02
		copy(other[len(other)-3:], raw[len(raw)-3:])
		k := p256Prefix + b64Strict.EncodeToString(other) + "@" + domain
		if _, _, err := UserKey(k); err != nil {
			continue // not a point on the curve
		}
		if keyEnd(k, 4) == keyEnd(peer, 4) && keyEnd(k, 6) != keyEnd(peer, 6) {
			return k
		}
	}
}

// A name another key holds is refused when a person is present, and when that key was
// never verified the refusal says so and offers to forget it (D-074).
func TestAClashWithAnUnverifiedHolderSaysSoAndOffersToForgetIt(t *testing.T) {
	m := testMembership(t)
	holder, offered := testUserID(t), testUserID(t)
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
	peer, held := testUserID(t), testUserID(t)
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
	named, unnamed := testUserID(t), testUserID(t)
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
		if _, err := store.Append(int64(i+1), &Identity{PeerID: p, UserDisplayName: "Alice", NameChosen: true},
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

// An invitation string, the room's name and identifier with an address and the inviting user, joins
// nothing and records nothing, even when the user typed the command with it: a colleague is recorded
// and let in only through an invitation link and its reply, which the user confirms with their
// passkey (D-105, an invitation is delivered to a paired guest as an offer over the paired channel).
func TestAnInvitationStringJoinsNothingAndRecordsNoOne(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	dir := t.TempDir()
	bin := buildVersion(t, dir, testBuildVersion)
	home := filepath.Join(dir, "home")
	env := userDaemonProcess(t, bin, dir, home)
	run := func(session string, args ...string) (string, int) {
		typedFor(t, env, session, args...)
		cmd := exec.Command(bin, args...)
		cmd.Env = append(append([]string{}, env...), "CLAUDE_CODE_SESSION_ID="+session)
		out, err := cmd.CombinedOutput()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		}
		return string(out), code
	}
	stranger := newTestUser(t).id
	invitation := "misty-canyon/" + uuidV4() + "@127.0.0.1:9#" + stranger
	for _, args := range [][]string{{"join", invitation}, {"join", invitation, "Hal"}} {
		out, code := run("s1", args...)
		if code == 0 || !strings.Contains(out, "neither the name of a room") {
			t.Errorf("%v: exit %d\n%s", args, code, out)
		}
	}
	if out, _ := run("s1", "peers"); !strings.Contains(out, "No colleagues yet") {
		t.Errorf("an invitation string recorded a colleague:\n%s", out)
	}
	if out, _ := run("s1", "rooms"); !strings.Contains(out, "no rooms") {
		t.Errorf("an invitation string recorded a room:\n%s", out)
	}
}

// A guest the user has not named is shown by the name they claim, when no other colleague is
// shown by it, and the fingerprint beside it (D-316, a colleague the user has not named is shown by their claim, with the end of their key only where it tells two colleagues apart; D-317, a derived name is a fingerprint that nobody types).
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

// Putting off the view's question about naming a colleague never silences the notice
// about a name the user gave them that another key has too, and a key that joins the
// clash shows the notice again (D-315, a name the user gave more than one key is shown with the
// end of each key; D-316, a colleague the user has not named is shown by their claim).
func TestAPutOffNamingQuestionNeverSilencesTheClashNotice(t *testing.T) {
	d, _ := testDaemon(t)
	m := d.members
	sam, n := testUserID(t), testUserID(t)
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
	if err := m.Allow(testUserID(t), "Kim"); err != nil {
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
// has no name, and is shown by their claim, which nothing stores (D-313, D-316).
func TestAColleagueIsNeverNamedFromTheirClaim(t *testing.T) {
	m := testMembership(t)
	sam, quiet := testUserID(t), testUserID(t)
	chooseName(t, sam, "Sam", 1)
	if name, err := m.RecordUnattended(nil, sam, "", "the offer of misty-canyon"); err != nil || name != "" || m.Label(sam) != "" {
		t.Fatalf("recorded as %q (%v), label %q", name, err, m.Label(sam))
	}
	if got := m.Called(sam); got != "Sam" {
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
	b, c := testUserID(t), testUserID(t)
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
// that screen only, and a name the user gave is never lengthened (D-316, a colleague the user has not named is shown by their claim, with the end of their key only where it tells two colleagues apart; D-315, a name the user gave more than one key is shown with the end of each key).
func TestNamesThatWouldBeIdenticalShowMoreOfTheKey(t *testing.T) {
	m := testMembership(t)
	b := testUserID(t)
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
	e := testUserID(t)
	chooseName(t, e, "Kim", 3)
	if _, err := m.RecordUnattended(nil, e, "", "x"); err != nil {
		t.Fatal(err)
	}
	// A name holding the mark is refused when typed (D-316), so one reaches this machine
	// only from the user's lists, written by a machine that did not refuse it.
	d := testUserID(t)
	if err := m.applyColleague(nil, userLists{}, d, colleagueEntry{Label: "Kim·" + keyEnd(e, 4)}); err != nil {
		t.Fatal(err)
	}
	again := m.ShownNames()
	if again[d] != "Kim·"+keyEnd(e, 4) || again[e] != "Kim" {
		t.Errorf("a name given equal to a claim with the end of a key: %q and %q", again[d], again[e])
	}
}

// A command finds a colleague by a name with the end of their key, named or not, with
// the mark typed as shown or as a full stop, and refuses a form that fits more than one
// key (D-315, a name the user gave more than one key is shown with the end of each key; D-316, a
// colleague the user has not named is shown by their claim; D-174, a typed name that could mean more
// than one colleague is refused unless a page shows one by it).
func TestANameWithTheEndOfAKeyResolvesAndAnAmbiguousOneIsRefused(t *testing.T) {
	m := testMembership(t)
	sam, b := testUserID(t), testUserID(t)
	// A key whose shown end begins with - or _ is shown as a name that compares equal to its
	// three-character form, which then names it as shown, so b's shown end begins otherwise.
	for strings.ContainsAny(keyEnd(b, 4)[:1], "-_") {
		b = testUserID(t)
	}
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
	x, y := testUserID(t), testUserID(t)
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
	verifyOnLists(t, a.d.members, a.d.id, x)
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
	z := testUserID(t)
	if err := m.applyColleague(nil, userLists{}, z, colleagueEntry{Label: "Sam"}); err != nil {
		t.Fatal(err)
	}
	if v := b.d.namesView(); v == nil || v.Clashes[0].Notice == "" || len(v.Clashes[0].Holders) != 3 {
		t.Errorf("a key joining the clash does not bring the notice back: %+v", v)
	}
	// With a person present, the name is refused.
	var taken *NameTakenError
	if err := m.Allow(testUserID(t), "Sam"); !errors.As(err, &taken) {
		t.Errorf("a typed name other keys have was not refused: %v", err)
	}
}

// The view's question offers the name a colleague claims, so naming them is one action,
// and is asked once (D-316).
func TestTheViewOffersTheClaimAsTheName(t *testing.T) {
	d, _ := testDaemon(t)
	m := d.members
	p := testUserID(t)
	chooseName(t, p, "Pat", 1)
	if _, err := m.RecordUnattended(nil, p, "", "x"); err != nil {
		t.Fatal(err)
	}
	v := d.namesView()
	if v == nil || len(v.Unnamed) != 1 || v.Unnamed[0].Claim != "Pat" || v.Unnamed[0].Shown != "Pat" {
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
	sam, other := testUserID(t), testUserID(t)
	if err := m.Allow(sam, "Sam"); err != nil {
		t.Fatal(err)
	}
	chooseName(t, other, "Sam", 1)
	if _, err := m.RecordUnattended(nil, other, "", "x"); err != nil {
		t.Fatal(err)
	}
	ev := []Event{{PeerID: other, UserDisplayName: "Sam", EventType: EventUserPrompt, Content: "hi", Timestamp: "2026-09-20T00:00:00Z"},
		{PeerID: sam, UserDisplayName: "Sam", EventType: EventUserPrompt, Content: "hi", Timestamp: "2026-09-20T00:00:01Z"}}
	out := FormatTeamContext(ev, receivingFacts{m: m, self: testUserID(t)})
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
	x, y := testUserID(t), testUserID(t)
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

// Dismissing a clash notice marks only the keys the notice showed, so a key that joins
// the clash after the notice was drawn brings it back (D-315).
func TestDismissingAClashMarksOnlyTheKeysShown(t *testing.T) {
	d, _ := testDaemon(t)
	m := d.members
	x, y, z := testUserID(t), testUserID(t), testUserID(t)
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
// a name with the end of another key reaches the colleague the view shows by it (D-316).
func TestTheMarkIsReservedAndANameWithAFullStopReachesTheColleagueShownByIt(t *testing.T) {
	m := testMembership(t)
	other, p := testUserID(t), testUserID(t)
	chooseName(t, other, "Sam", 1)
	if _, err := m.RecordUnattended(nil, other, "", "x"); err != nil {
		t.Fatal(err)
	}
	var reserved *ReservedMarkError
	if err := m.Allow(p, "Sam"+standInMark+keyEnd(other, 4)); !errors.As(err, &reserved) || !strings.Contains(err.Error(), "telling colleagues apart") {
		t.Errorf("a name copying another colleague's shown form was not refused: %v", err)
	}
	dotted := "Sam." + keyEnd(other, 4)
	if err := m.Allow(p, dotted); err != nil {
		t.Fatal(err)
	}
	if got, err := resolvePeer(m, dotted); err != nil || got != p {
		t.Errorf("a name given with a full stop, typed as shown, reached %q (%v)", got, err)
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

// A colleague the user has not named is shown by their claim alone, and reached by it, until another
// colleague is shown by the same name, a name the user gave included; then each claimant is shown with
// the end of their key, and the plain claim reaches nobody (D-316).
func TestAClaimIsShownAloneUntilAnotherColleagueIsShownByTheSameName(t *testing.T) {
	m := testMembership(t)
	felix := testUserID(t)
	chooseName(t, felix, "Felix", 1)
	if _, err := m.RecordUnattended(nil, felix, "", "x"); err != nil {
		t.Fatal(err)
	}
	if got := m.Called(felix); got != "Felix" {
		t.Errorf("an unnamed colleague whose claim nobody else is shown by is shown as %q, want Felix", got)
	}
	if got, err := resolvePeer(m, "Felix"); err != nil || got != felix {
		t.Errorf("the claim shown reaches %q (%v), want the colleague", got, err)
	}
	other := testUserID(t)
	chooseName(t, other, "Felix", 2)
	if _, err := m.RecordUnattended(nil, other, "", "x"); err != nil {
		t.Fatal(err)
	}
	shown := m.ShownNames()
	if shown[felix] != "Felix·"+keyEnd(felix, 4) || shown[other] != "Felix·"+keyEnd(other, 4) {
		t.Errorf("two colleagues claiming one name are shown as %q and %q", shown[felix], shown[other])
	}
	if _, err := resolvePeer(m, "Felix"); err == nil {
		t.Error("a claim two colleagues hold reached one of them")
	}
	// A name the user gave is shown alone, and a claim of it is told apart.
	m2 := testMembership(t)
	maya, claimant := testUserID(t), testUserID(t)
	if err := m2.Allow(maya, "Maya"); err != nil {
		t.Fatal(err)
	}
	chooseName(t, claimant, "Maya", 3)
	if _, err := m2.RecordUnattended(nil, claimant, "", "x"); err != nil {
		t.Fatal(err)
	}
	if s := m2.ShownNames(); s[maya] != "Maya" || s[claimant] != "Maya·"+keyEnd(claimant, 4) {
		t.Errorf("a name given and a claim of it are shown as %q and %q", s[maya], s[claimant])
	}
}

// recordClaiming records peer as a colleague the user has not named, claiming name.
func recordClaiming(t *testing.T, m *Membership, peer, name string, seq int) {
	t.Helper()
	chooseName(t, peer, name, seq)
	if _, err := m.RecordUnattended(nil, peer, "", "x"); err != nil {
		t.Fatal(err)
	}
}

// A claim of the name derived from another colleague's key is shown with the end of the
// claimant's key, and the derived name reaches nobody, so renaming by what the user sees beside
// a colleague with no claim never reaches the claimant (D-316; D-317, a derived name is a
// fingerprint that nobody types).
func TestAClaimOfAnotherColleaguesDerivedNameIsToldApart(t *testing.T) {
	m := testMembership(t)
	quiet, claimant := testUserID(t), testUserID(t)
	if _, err := m.RecordUnattended(nil, quiet, "", "x"); err != nil {
		t.Fatal(err)
	}
	recordClaiming(t, m, claimant, PeerName(quiet), 1)
	shown := m.ShownNames()
	if shown[quiet] != PeerName(quiet) || shown[claimant] != PeerName(quiet)+"·"+keyEnd(claimant, 4) {
		t.Errorf("a colleague with no claim and one claiming their derived name are shown as %q and %q", shown[quiet], shown[claimant])
	}
	if got, err := resolvePeer(m, PeerName(quiet)); err == nil {
		t.Errorf("a derived name reached %q", got)
	}
	// A key this machine does not know, claiming a known colleague's derived name, is told apart too.
	ghost := testUserID(t)
	chooseName(t, ghost, PeerName(quiet), 2)
	if got := m.ShownAs(ghost); got != PeerName(quiet)+"·"+keyEnd(ghost, 4) {
		t.Errorf("an unknown key claiming a colleague's derived name is shown as %q", got)
	}
}

// A claim holding the mark, or a character drawn like it, or reading as a name with the end of a
// key typed with a full stop, is shown with the end of the claimant's key, and a colleague shown
// with the end of their key keeps the form a command reaches them by (D-316).
func TestAClaimCopyingANameWithTheEndOfAKeyIsToldApart(t *testing.T) {
	for _, mark := range []string{"·", "∙", "⋅", "・", ".", "\u2E33", "\u318D", "\u119E", "\u0F0B", "\u2024", "\uFE52", "\u02D1", "\U00010101"} {
		m := testMembership(t)
		sam1, sam2, claimant := testUserID(t), testUserID(t), testUserID(t)
		recordClaiming(t, m, sam1, "Sam", 1)
		recordClaiming(t, m, sam2, "Sam", 2)
		copied := "Sam" + mark + keyEnd(sam1, 4)
		recordClaiming(t, m, claimant, copied, 3)
		shown := m.ShownNames()
		if shown[sam1] != "Sam·"+keyEnd(sam1, 4) {
			t.Errorf("%q: the colleague copied is shown as %q", mark, shown[sam1])
		}
		if shown[claimant] != copied+"·"+keyEnd(claimant, 4) {
			t.Errorf("%q: the claimant is shown as %q", mark, shown[claimant])
		}
		if got, err := resolvePeer(m, "Sam·"+keyEnd(sam1, 4)); err != nil || got != sam1 {
			t.Errorf("%q: the copied form reached %q (%v)", mark, got, err)
		}
		if got, err := resolvePeer(m, shown[claimant]); err != nil || got != claimant {
			t.Errorf("%q: the claimant as shown reached %q (%v)", mark, got, err)
		}
	}
	var reserved *ReservedMarkError
	if err := testMembership(t).NameFree("Sam∙abcd", testUserID(t)); !errors.As(err, &reserved) {
		t.Errorf("a name holding a character drawn like the mark was not refused: %v", err)
	}
}

// A claim that a person cannot tell from a name the user gave, because it differs only in a
// character drawn as nothing, in case, or in a letter of another alphabet drawn alike, is shown
// with the end of the claimant's key, and the name the user gave is shown alone (D-316).
func TestAClaimNobodyCanTellFromAnotherNameIsToldApart(t *testing.T) {
	for claim, given := range map[string]string{"Rosa\u034f": "Rosa", "Rosa\u3164": "Rosa", "Rosa\u2800": "Rosa", "rosa": "Rosa",
		"ROSA": "Rosa", "R\u043esa": "Rosa", "\u0405\u0430\u0455\u04bb\u0430": "Sasha",
		"Jo\u0570n": "John", "\u13ABohn": "John", "\u04AE\u043e\u0455\u04bb\u0456": "Yoshi", "\u039C\u039F": "MO",
		"0lga": "Olga", "AI": "Al", "Kirn": "Kim", "\uFF32osa": "Rosa", "Ro\U0001D42Ca": "Rosa", "R\u1D0F\u0455a": "Rosa"} {
		m := testMembership(t)
		rosa, claimant := testUserID(t), testUserID(t)
		if err := m.Allow(rosa, given); err != nil {
			t.Fatal(err)
		}
		recordClaiming(t, m, claimant, claim, 1)
		shown := m.ShownNames()
		if shown[rosa] != given || !strings.HasSuffix(shown[claimant], "·"+keyEnd(claimant, 4)) {
			t.Errorf("%q: the name given and the claim are shown as %q and %q", claim, shown[rosa], shown[claimant])
		}
		if got, err := resolvePeer(m, claim); err == nil && got == claimant {
			t.Errorf("%q: the claim as typed reached the claimant though it is shown with the end of a key", claim)
		}
	}
	for _, s := range []string{"Rosa\u034f", "Ro\u200dsa", "Rosa\u3164", "Rosa\u2800", "Rosa\ufe0f"} {
		if got := sanitizeName(s); got != "Rosa" {
			t.Errorf("sanitizeName(%q) = %q, want Rosa", s, got)
		}
	}
	// A name written in one alphabet with nobody shown alike is shown alone.
	m := testMembership(t)
	p := testUserID(t)
	recordClaiming(t, m, p, "Софья", 1)
	if got := m.Called(p); got != "Софья" {
		t.Errorf("a Cyrillic claim nobody else is shown by is shown as %q", got)
	}
}

// Names the user gave that look the same, such as two that differ only in case, are one name: a
// typed one is refused, and two that reach this machine from the lists are each shown with the end
// of their key, named in one notice, and reached by neither as typed (D-315).
func TestNamesTheUserGaveThatLookTheSameAreOneName(t *testing.T) {
	m := testMembership(t)
	rosa, other := testUserID(t), testUserID(t)
	if err := m.Allow(rosa, "Rosa"); err != nil {
		t.Fatal(err)
	}
	var taken *NameTakenError
	for _, n := range []string{"rosa", "ROSA", "R\u043esa"} {
		if err := m.Allow(other, n); !errors.As(err, &taken) || taken.Existing != rosa {
			t.Errorf("a typed name %q that looks like one another key has was not refused: %v", n, err)
		}
	}
	if got, err := resolvePeer(m, "rosa"); err != nil || got != rosa {
		t.Errorf("the name given, typed in another case, reached %q (%v)", got, err)
	}
	if err := m.applyColleague(nil, userLists{}, other, colleagueEntry{Label: "rosa"}); err != nil {
		t.Fatal(err)
	}
	shown := m.ShownNames()
	if shown[rosa] != "Rosa·"+keyEnd(rosa, 4) || shown[other] != "rosa·"+keyEnd(other, 4) {
		t.Errorf("two names that look the same are shown as %q and %q", shown[rosa], shown[other])
	}
	if m.Called(rosa) != shown[rosa] {
		t.Errorf("Called gives %q, the view %q", m.Called(rosa), shown[rosa])
	}
	clashes := m.NameClashes()
	if len(clashes) != 1 || len(clashes[0].Peers) != 2 {
		t.Fatalf("the clash is listed as %+v", clashes)
	}
	if _, err := resolvePeer(m, "Rosa"); err == nil {
		t.Error("a name that looks like two names the user gave reached one key")
	}
	if err := m.MarkClashNoticed(clashes[0].Name, clashes[0].Peers); err != nil {
		t.Fatal(err)
	}
	if c := m.NameClashes(); len(c) != 1 || !c[0].Noticed {
		t.Errorf("dismissing the notice did not mark both keys: %+v", c)
	}
}

// A name that holds the mark or a full stop anywhere but before the end of a key, or is written in
// one script or in the scripts written together in Japanese, is shown as claimed when nobody else is
// shown alike, and may be given as a name (D-316).
func TestOrdinaryNamesAreShownAsClaimedAndMayBeGiven(t *testing.T) {
	for _, name := range []string{"李雷", "Zoë", "ジョン・スミス", "john.smith", "J. Smith", "Ana-María", "O'Brien", "山田たろう", "Ольга"} {
		m := testMembership(t)
		p := testUserID(t)
		recordClaiming(t, m, p, name, 1)
		if got := m.Called(p); got != name {
			t.Errorf("%q is shown as %q", name, got)
		}
		if got, err := resolvePeer(m, name); err != nil || got != p {
			t.Errorf("%q as typed reached %q (%v)", name, got, err)
		}
		if err := testMembership(t).Allow(testUserID(t), name); err != nil {
			t.Errorf("%q could not be given as a name: %v", name, err)
		}
	}
}

// Usability run 34: Kit's turn began "Hi Mo, Kit here", and Mo's assistant, told that nothing in the
// block is addressed to it and never told what colleagues call its user, said Kit had addressed
// "Mo", not Mo's user. The block now names the receiving user as colleagues' turns name them, and a
// block for facts that do not know that name says nothing of it.
func TestTheInjectedBlockNamesTheReceivingUserAsColleaguesNameThem(t *testing.T) {
	m := testMembership(t)
	kit := testUserID(t)
	if err := m.Allow(kit, "Kit"); err != nil {
		t.Fatal(err)
	}
	ev := []Event{{PeerID: kit, UserDisplayName: "Kit", EventType: EventUserPrompt, Content: "Hi Mo, Kit here.", Timestamp: "2027-01-02T05:54:37Z"}}
	out := FormatTeamContext(ev, receivingFacts{m: m, self: testUserID(t), ownName: "Mo"})
	if !strings.Contains(out, `Your own user calls themselves "Mo"`) || !strings.Contains(out, `speaks to or about "Mo" speaks to or about your user`) {
		t.Errorf("the block does not say colleagues call the user Mo:\n%s", out)
	}
	if out := FormatTeamContext(ev, receivingFacts{m: m, self: testUserID(t)}); strings.Contains(out, "Your own user calls themselves") {
		t.Errorf("a block with no name of the user's names one:\n%s", out)
	}
}
