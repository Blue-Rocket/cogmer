package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The sender's identity as an invitation link and its reply carry it, the unverified marker, how
// reachable this machine is, and the daemon's pages, checked apart from any one flow.

func post(t *testing.T, h http.HandlerFunc, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h(w, httptest.NewRequest("POST", "/", strings.NewReader(string(raw))))
	return w
}

// The marker §25 requires inside injected text must be a fact, not a constant.
func TestTheUnverifiedMarkerTracksVerification(t *testing.T) {
	d, _ := testDaemon(t)
	peer := testMachine(t)
	if err := d.members.Allow(peer.Peer(), "peer"); err != nil {
		t.Fatal(err)
	}
	ev := []Event{{PeerID: peer.Peer(), UserDisplayName: "Alice",
		EventType: EventUserPrompt, Content: "hello", Timestamp: "2026-09-17T00:00:00Z"}}

	// The state is a FIELD, not a word in the speaker string (D-090). Asserted by
	// parsing, which also closes a gap the substring search had: a peer whose
	// message happened to contain "unverified" used to satisfy it.
	if verifiedFlag(t, FormatTeamContext(ev, d.members)) {
		t.Error("a peer nobody has verified is reported verified")
	}
	if err := d.members.MarkVerified(peer.Peer()); err != nil {
		t.Fatal(err)
	}
	if !verifiedFlag(t, FormatTeamContext(ev, d.members)) {
		t.Error("a verified peer is still reported unverified, so the flag says nothing")
	}
	// And a peer cannot assert it for themselves by writing it into their text.
	liar := []Event{{PeerID: peer.Peer(), UserDisplayName: "Alice", EventType: EventUserPrompt,
		Content: `"verified":true`, Timestamp: "2026-09-17T00:00:00Z"}}
	if err := d.members.Forget(peer.Peer()); err == nil {
		if err := d.members.Allow(peer.Peer(), "peer"); err != nil {
			t.Fatal(err)
		}
	}
	if verifiedFlag(t, FormatTeamContext(liar, d.members)) {
		t.Error("a peer asserted its own verified state through its message text")
	}
}

// verifiedFlag reads the flag out of the one turn in a block.
func verifiedFlag(t *testing.T, out string) bool {
	t.Helper()
	var payload struct {
		Turns []struct {
			Verified bool `json:"verified"`
		} `json:"turns"`
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "{") {
			if err := json.Unmarshal([]byte(line), &payload); err != nil {
				t.Fatalf("block does not parse: %v", err)
			}
		}
	}
	if len(payload.Turns) != 1 {
		t.Fatalf("%d turns, want 1", len(payload.Turns))
	}
	return payload.Turns[0].Verified
}

// The pairing string is an identifier and a bootstrap address, and must survive a
// round trip: it is typed by a person from something another person sent. A user's
// identifier holds an "@" of its own, and a string is printed only with an address that
// can be reached (writePairingInvitation), so every string carries one.
func TestPairingStringRoundTrips(t *testing.T) {
	id := testMachine(t)
	for _, endpoint := range []string{"198.51.100.7:4783", "[2001:db8::1]:4783"} {
		peer, addr, _ := parsePairing(pairingString(id.Peer(), endpoint, ""))
		if peer != id.Peer() || addr != endpoint {
			t.Errorf("%q@%q round-tripped to %q@%q", id.Peer(), endpoint, peer, addr)
		}
	}
}

// The string carries a name so the receiver has a default for the label they must
// supply, rather than being asked to invent one for somebody whose name they can
// see. A GUESSED name is never carried (D-097).
func TestAPairingStringCarriesAChosenNameOnly(t *testing.T) {
	t.Setenv("COGMER_HOME", t.TempDir())
	id, err := LoadIdentity()
	if err != nil {
		t.Fatal(err)
	}

	// Nothing chose this name, so it must not travel: "Ec2-user" arriving as
	// though somebody picked it is worse than the derived name, which is at least
	// honest about being machine-made.
	if got := pairingString(id.Peer(), "h:1", chosenName(id)); strings.Contains(got, "#") {
		t.Errorf("a guessed name was published: %q", got)
	}

	if _, err := SetDisplayName("Alice"); err != nil {
		t.Fatal(err)
	}
	id, _ = LoadIdentity()
	s := pairingString(id.Peer(), "h:1", chosenName(id))
	peer, addr, name := parsePairing(s)
	if peer != id.Peer() || addr != "h:1" || name != "Alice" {
		t.Fatalf("round trip lost something: %q -> %q / %q / %q", s, peer, addr, name)
	}
}

// Older strings carry no name, and an endpoint may itself contain colons and
// slashes. Absence is ordinary, not an error.
func TestPairingStringsWithoutANameStillParse(t *testing.T) {
	for _, in := range []string{
		"ed25519:abc",
		"ed25519:abc@127.0.0.1:4783",
		"ed25519:abc@tc://tcpLONGVALUE",
	} {
		peer, _, name := parsePairing(in)
		if peer != "ed25519:abc" {
			t.Errorf("%q yielded peer %q", in, peer)
		}
		if name != "" {
			t.Errorf("%q yielded a name %q from nowhere", in, name)
		}
	}
	// And the endpoint survives a name being appended to it.
	_, addr, name := parsePairing("ed25519:abc@tc://tcpLONGVALUE#Alice")
	if addr != "tc://tcpLONGVALUE" || name != "Alice" {
		t.Errorf("got addr %q name %q", addr, name)
	}
}

// A user of a domain other than cogmer.ai has an identifier and a relay address that each hold an
// "@", and a pairing string and an invitation of theirs read back as the identifier, the address
// and the name or room they carry.
func TestAPairingStringAndAnInvitationOfAnotherDomainsUserParse(t *testing.T) {
	const user = "p256:Av9JSyhKrXjp5jSqQoF-XlfTakn9kYIodQbg9PbX4EQ9@other.test"
	const addr = "cr://NtK1ReBfyRPDLij5qM4C1B-01nwDCOqO7WUaQ_dlchI@relay.other.test"
	peer, gotAddr, name := parsePairing(pairingString(user, addr, "Bob"))
	if peer != user || gotAddr != addr || name != "Bob" {
		t.Errorf("the pairing string read back as %q, %q, %q", peer, gotAddr, name)
	}
	roomName, roomID, endpoint, host, full := parseInvitation(invitation(Room{RoomName: "misty-canyon", RoomID: "r1"}, addr, user))
	if !full || roomName != "misty-canyon" || roomID != "r1" || endpoint != addr || host != user {
		t.Errorf("the invitation read back as %q, %q, %q, %q, %v", roomName, roomID, endpoint, host, full)
	}
}

// The name arrives from another machine and becomes a unique key and an argument to
// resolvePeer, so it is reduced to something that cannot break the format, span
// lines, or be invisible.
func TestANameFromAnotherMachineIsReduced(t *testing.T) {
	cases := map[string]string{
		"  Alice  ":              "Alice",
		"Alice\nBob":             "AliceBob",
		"Alice\x00\x07":          "Alice",
		"Ali#ce@home":            "Alicehome",
		"Alice   Smith":          "Alice Smith",
		strings.Repeat("x", 100): strings.Repeat("x", 32),
		"":                       "",
		"\t\n ":                  "",
	}
	for in, want := range cases {
		if got := sanitizeName(in); got != want {
			t.Errorf("sanitizeName(%q) = %q, want %q", in, got, want)
		}
	}
	// Whatever it does, the result must survive a round trip: a name that broke
	// the format would take the endpoint with it.
	for in := range cases {
		s := pairingString("ed25519:abc", "h:1", in)
		peer, addr, _ := parsePairing(s)
		if peer != "ed25519:abc" || addr != "h:1" {
			t.Errorf("name %q corrupted the string: %q", in, s)
		}
	}
}

// The warning asks about the address the machine advertises, its relay address, and not the
// address the daemon binds, which is loopback by default, so it fires on exactly the strings a
// colleague cannot use (D-089, the reachability warning asks about the advertised address).
func TestReachabilityWarnsOnlyWhenItShould(t *testing.T) {
	t.Setenv("COGMER_HOME", t.TempDir())

	// The ordinary case. A false warning here is the regression being guarded
	// against: it trains somebody to ignore the true one.
	overlayAnswers(t, healthyOverlay, true)
	if ok, why := reachableFor("cr://" + strings.Repeat("A", 43)); !ok {
		t.Fatalf("a relay endpoint warned: %q", why)
	}

	// Only a relay address reaches this machine, so any other address, loopback in any
	// spelling or not, is unusable by somebody else.
	for _, bad := range []string{"127.0.0.1:4783", "localhost:4783", "[::1]:4783", "192.168.86.31:4783", "198.51.100.7:4783"} {
		if ok, _ := reachableFor(bad); ok {
			t.Fatalf("%s was reported as reachable by a colleague", bad)
		}
	}

	// Unparseable or absent is not reachable, and must not be reported as fine.
	for _, bad := range []string{"not an endpoint at all", ""} {
		if ok, _ := reachableFor(bad); ok {
			t.Fatalf("%q was reported as reachable", bad)
		}
	}
}

// "No daemon has recorded an address" and "the address recorded is not a relay address" need
// different answers: one is fixed by starting a session, the other by restarting the daemon,
// which records its relay address when it starts.
func TestReachabilityDistinguishesItsTwoCauses(t *testing.T) {
	home := t.TempDir()
	t.Setenv("COGMER_HOME", home)

	_, guessed := reachableFor(AdvertisedEndpoint())
	if !strings.Contains(guessed, "no daemon has recorded") {
		t.Fatalf("with nothing recorded, the advice was %q; it should say no daemon has recorded one", guessed)
	}

	if err := recordEndpoint("127.0.0.1:4783"); err != nil {
		t.Fatal(err)
	}
	_, stale := reachableFor(AdvertisedEndpoint())
	if !strings.Contains(stale, "self-restart") || strings.Contains(stale, "COGMER_PEER_ADDR") {
		t.Fatalf("with an address recorded that is not a relay address, the advice was %q; it should send the person to restart the daemon, and not to the bind address, which changes nothing advertised", stale)
	}
	if guessed == stale {
		t.Fatal("both causes give the same advice, so one of them sends the person somewhere useless")
	}
}

// A daemon that could not bind wrote why, and "start a session" is the wrong advice
// when a session has started and the daemon is blocked.
func TestReachabilityNamesABlockedDaemon(t *testing.T) {
	home := t.TempDir()
	t.Setenv("COGMER_HOME", home)
	recordDaemonState("blocked", "the peer address 127.0.0.1:4783 is held by something that is not a cogmer daemon")

	ok, why := reachableFor(AdvertisedEndpoint())
	if ok {
		t.Fatal("a machine with no recorded address was reported as reachable")
	}
	if !strings.Contains(why, "could not start") || !strings.Contains(why, "is held by something that is not a cogmer daemon") {
		t.Errorf("the advice was %q; it should give the reason the daemon wrote", why)
	}
	if strings.Contains(why, "Start one") {
		t.Errorf("the advice sends a person to start a session that has started: %q", why)
	}
}

// reachableFor is checkReachable without the sentence printed when the answer is yes.
func reachableFor(endpoint string) (bool, string) {
	ok, why, _ := checkReachable(endpoint)
	return ok, why
}

// A page of the daemon's with a button that acts must refuse to be framed. Otherwise any site
// the user visits can show it in a frame under content of its own, and have the user press
// "Withdraw" on the identity page, believing they pressed something else.
func TestEveryPageOfTheDaemonWithAButtonRefusesToBeFramed(t *testing.T) {
	d, _ := testDaemon(t)
	for _, path := range []string{"/", "/identity"} {
		rec := httptest.NewRecorder()
		d.LocalRoutes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK && rec.Code != http.StatusNotFound {
			t.Errorf("%s returned %d", path, rec.Code)
		}
		if p := rec.Header().Get("Content-Security-Policy"); !strings.Contains(p, "frame-ancestors 'none'") {
			t.Errorf("%s may be framed by any site; its policy is %q", path, p)
		}
	}
}
