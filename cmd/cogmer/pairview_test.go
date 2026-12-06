package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Every pairing must get its own address. This is not tidiness: a page left open
// from an earlier attempt must never quietly become a different pairing, because
// the whole security property is that the person knows which key they vouched for.
// It is also what makes a second pairing visible -- a fresh address is a fresh tab,
// which the browser raises, rather than a silent rewrite of a background one.
func TestEachPairingGetsItsOwnURL(t *testing.T) {
	d, _ := testDaemon(t)
	peer := testIdentity(t).PeerID

	seen := map[string]bool{}
	for i := 0; i < 50; i++ {
		id := d.newPairing(peer)
		if id == "" {
			t.Fatal("newPairing returned no id")
		}
		if seen[id] {
			t.Fatalf("pairing id repeated after %d pairings: %q", i, id)
		}
		seen[id] = true
	}
}

func TestPairingResolvesToItsPeer(t *testing.T) {
	d, _ := testDaemon(t)
	peer := testIdentity(t).PeerID

	id := d.newPairing(peer)
	got, ok := d.peerForPairing(id)
	if !ok || got != peer {
		t.Fatalf("peerForPairing(%q) = %q,%v; want %q,true", id, got, ok, peer)
	}

	if _, ok := d.peerForPairing("never-issued"); ok {
		t.Fatal("an id that was never issued resolved to a peer")
	}
}

// A link that outlives its ceremony must stop working. Otherwise a stale tab could
// begin a verification the person is no longer present for.
func TestExpiredPairingIsRefused(t *testing.T) {
	d, _ := testDaemon(t)
	peer := testIdentity(t).PeerID
	id := d.newPairing(peer)

	d.pairs.mu.Lock()
	d.pairs.byID[id].created = time.Now().Add(-pairTTL - time.Minute)
	d.pairs.mu.Unlock()

	if _, ok := d.peerForPairing(id); ok {
		t.Fatal("an expired pairing still resolved")
	}
}

func TestPairPageRendersAndExpires(t *testing.T) {
	d, _ := testDaemon(t)
	peer := testIdentity(t).PeerID
	id := d.newPairing(peer)

	rec := httptest.NewRecorder()
	d.handlePairPage(rec, httptest.NewRequest(http.MethodGet, "/pair/"+id, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("page returned %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, id) {
		t.Fatal("page does not carry its own pairing id, so it cannot start the exchange")
	}
	if !strings.Contains(body, PeerName(peer)) {
		t.Fatal("page does not name the peer being vouched for")
	}
	// The page talks to our own daemon and must present the guard header, or the
	// ceremony silently stops working the moment D-087 is enforced.
	if !strings.Contains(body, localGuardHeader) {
		t.Fatalf("page does not send %s; its requests would be refused", localGuardHeader)
	}

	// An unknown link explains itself rather than showing a browser error for a
	// URL this program handed out minutes earlier.
	rec = httptest.NewRecorder()
	d.handlePairPage(rec, httptest.NewRequest(http.MethodGet, "/pair/not-a-real-id", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown pairing returned %d, want 404", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "expired") {
		t.Fatal("unknown pairing did not explain itself")
	}
}

// The page names a pairing, never a peer, so a page cannot start an exchange for
// an arbitrary identifier even if it reached the endpoint.
func TestVerifyStartRefusesAnExpiredPairing(t *testing.T) {
	d, _ := testDaemon(t)
	if _, ok := d.peerFromRequest("", "no-such-pairing"); ok {
		t.Fatal("an unknown pairing id resolved; the page could name any peer")
	}
	// The CLI's shape still works: it names the peer directly.
	peer := testIdentity(t).PeerID
	if got, ok := d.peerFromRequest(peer, ""); !ok || got != peer {
		t.Fatal("naming a peer directly stopped working; the terminal path is broken")
	}
}

// The warning asks about the address the machine advertises, its relay address, and not the
// address the daemon binds, which is loopback by default, so it fires on exactly the strings a
// colleague cannot use (D-089, the reachability warning asks about the advertised address).
func TestPairingReachabilityWarnsOnlyWhenItShould(t *testing.T) {
	t.Setenv("COGMER_HOME", t.TempDir())

	// The ordinary case. A false warning here is the regression being guarded
	// against: it trains somebody to ignore the true one.
	overlayAnswers(t, healthyOverlay, true)
	if ok, why := pairingReachable("cr://" + strings.Repeat("A", 43)); !ok {
		t.Fatalf("a relay endpoint warned: %q", why)
	}

	// Only a relay address reaches this machine, so any other address, loopback in any
	// spelling or not, is unusable by somebody else.
	for _, bad := range []string{"127.0.0.1:4783", "localhost:4783", "[::1]:4783", "192.168.86.31:4783", "198.51.100.7:4783"} {
		if ok, _ := pairingReachable(bad); ok {
			t.Fatalf("%s was reported as reachable by a colleague", bad)
		}
	}

	// Unparseable or absent is not reachable, and must not be reported as fine.
	for _, bad := range []string{"not an endpoint at all", ""} {
		if ok, _ := pairingReachable(bad); ok {
			t.Fatalf("%q was reported as reachable", bad)
		}
	}
}

// "No daemon has recorded an address" and "the address recorded is not a relay address" need
// different answers: one is fixed by starting a session, the other by restarting the daemon,
// which records its relay address when it starts.
func TestPairingReachabilityDistinguishesItsTwoCauses(t *testing.T) {
	home := t.TempDir()
	t.Setenv("COGMER_HOME", home)

	_, guessed := pairingReachable(AdvertisedEndpoint())
	if !strings.Contains(guessed, "no daemon has recorded") {
		t.Fatalf("with nothing recorded, the advice was %q; it should say no daemon has recorded one", guessed)
	}

	if err := recordEndpoint("127.0.0.1:4783"); err != nil {
		t.Fatal(err)
	}
	_, stale := pairingReachable(AdvertisedEndpoint())
	if !strings.Contains(stale, "self-restart") || strings.Contains(stale, "COGMER_PEER_ADDR") {
		t.Fatalf("with an address recorded that is not a relay address, the advice was %q; it should send the person to restart the daemon, and not to the bind address, which changes nothing advertised", stale)
	}
	if guessed == stale {
		t.Fatal("both causes give the same advice, so one of them sends the person somewhere useless")
	}
}

// A daemon that could not bind wrote why, and "start a session" is the wrong advice
// when a session has started and the daemon is blocked.
func TestPairingReachabilityNamesABlockedDaemon(t *testing.T) {
	home := t.TempDir()
	t.Setenv("COGMER_HOME", home)
	recordDaemonState("blocked", "the peer address 127.0.0.1:4783 is held by something that is not a cogmer daemon")

	ok, why := pairingReachable(AdvertisedEndpoint())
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

// A string whose address nobody can reach is not printed, because a note after it
// still leaves a string to copy and send.
func TestNoPairingStringIsPrintedWhenNobodyCanReachIt(t *testing.T) {
	t.Setenv("COGMER_HOME", t.TempDir())
	id := testIdentity(t)

	var unreachable strings.Builder
	writePairingInvitation(&unreachable, id, "127.0.0.1:4783")
	if strings.Contains(unreachable.String(), id.PeerID) {
		t.Errorf("a string with an address nobody can reach was printed: %q", unreachable.String())
	}
	if !strings.Contains(unreachable.String(), "no string to send yet") {
		t.Errorf("nothing says why there is no string: %q", unreachable.String())
	}

	var reachable strings.Builder
	overlayAnswers(t, healthyOverlay, true)
	writePairingInvitation(&reachable, id, "cr://SOMENEGOTIATEDVALUE000000000000000000000000")
	if !strings.Contains(reachable.String(), id.PeerID+"@cr://SOMENEGOTIATEDVALUE000000000000000000000000") {
		t.Errorf("a reachable string was not printed: %q", reachable.String())
	}
}

// The notice about a guessed name is said once, where the identity first travels,
// and not again by whoami.
func TestTheGuessedNameNoticeIsSaidOnce(t *testing.T) {
	t.Setenv("COGMER_HOME", t.TempDir())
	id := testIdentity(t)
	id.NameChosen = false
	overlayAnswers(t, healthyOverlay, true)
	var out strings.Builder
	writePairingInvitation(&out, id, "cr://SOMENEGOTIATEDVALUE000000000000000000000000")
	if n := strings.Count(out.String(), "not a name anybody picked"); n != 1 {
		t.Errorf("the notice appears %d times in one invitation, want 1: %q", n, out.String())
	}

	id.NameChosen = true
	out.Reset()
	writePairingInvitation(&out, id, "cr://SOMENEGOTIATEDVALUE000000000000000000000000")
	if strings.Contains(out.String(), "Other people see you as") {
		t.Errorf("a chosen name is announced by the invitation, which whoami already does: %q", out.String())
	}
}

// confirm drives the confirm step the way the page does.
func confirm(t *testing.T, d *Daemon, pairID string, matched bool) {
	t.Helper()
	body, _ := json.Marshal(verifyConfirmRequest{PairID: pairID, Matched: matched})
	rec := httptest.NewRecorder()
	d.handleVerifyConfirm(rec, httptest.NewRequest(http.MethodPost, "/verify/confirm", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("confirm returned %d: %s", rec.Code, rec.Body.String())
	}
}

func startPairing(t *testing.T, d *Daemon, peer, name string) string {
	t.Helper()
	body, _ := json.Marshal(pairNewRequest{Peer: peer, Name: name})
	rec := httptest.NewRecorder()
	d.handlePairNew(rec, httptest.NewRequest(http.MethodPost, "/pair/new", bytes.NewReader(body)))
	var res pairNewResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("pair/new: %v", err)
	}
	if res.Error != "" {
		t.Fatalf("pair/new refused: %s", res.Error)
	}
	return pairIDFromURL(res.URL)
}

func peerLabel(t *testing.T, d *Daemon, peerID string) (string, bool) {
	t.Helper()
	known, err := d.members.KnownPeers()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range known {
		if p.PeerID == peerID {
			return p.Name, true
		}
	}
	return "", false
}

// A flow with two interactions has to choose what an unfinished second one means,
// and these three endings are genuinely different. Abandoning is not mismatching,
// and neither used to be distinguishable from the other (D-184).
func TestTheThreeEndingsOfAPairing(t *testing.T) {
	t.Run("abandoned leaves the named, unverified row", func(t *testing.T) {
		d, _ := testDaemon(t)
		peer := newTestUser(t).id
		startPairing(t, d, peer, "alice")

		label, present := peerLabel(t, d, peer)
		if !present {
			t.Fatal("the key was not recorded, so an inbound exchange has nothing to reach")
		}
		// The name is written when the colleague is recorded, and names an inert row
		// until the words match (D-313, D-054).
		if label != "alice" {
			t.Errorf("label is %q, want alice, written when the colleague was recorded", label)
		}
		if d.members.IsVerified(peer) {
			t.Error("an abandoned pairing recorded a verification")
		}
	})

	t.Run("differed takes back a name it gave a colleague recorded with none", func(t *testing.T) {
		d, _ := testDaemon(t)
		peer := newTestUser(t).id
		if _, err := d.members.db.Exec(`INSERT INTO known_peers (peer_id, name, added_at) VALUES (?, '', '2026-01-01T00:00:00Z')`, peer); err != nil {
			t.Fatal(err)
		}
		id := startPairing(t, d, peer, "alice")
		if label, _ := peerLabel(t, d, peer); label != "alice" {
			t.Fatalf("a colleague with no name was not named by the pairing: %q", label)
		}
		confirm(t, d, id, false)
		label, present := peerLabel(t, d, peer)
		if !present || label != "" {
			t.Errorf("after a mismatch the colleague is present=%v with name %q, want present with none", present, label)
		}
	})

	t.Run("differed after an abandoned pairing takes back the name", func(t *testing.T) {
		d, _ := testDaemon(t)
		peer := newTestUser(t).id
		startPairing(t, d, peer, "alice")
		// Abandoned, and resumed: the resumed pairing created nothing and named nobody.
		id := startPairing(t, d, peer, "")
		confirm(t, d, id, false)
		label, present := peerLabel(t, d, peer)
		if label != "" {
			t.Errorf("an intercepted key never verified kept the colleague's name %q after a mismatch (present=%v)", label, present)
		}
		if err := d.members.Allow(newTestUser(t).id, "alice"); err != nil {
			t.Errorf("the name is not free for the real colleague: %v", err)
		}
	})

	t.Run("differed on a verified colleague takes nothing back", func(t *testing.T) {
		d, _ := testDaemon(t)
		peer := newTestUser(t).id
		confirm(t, d, startPairing(t, d, peer, "alice"), true)
		confirm(t, d, startPairing(t, d, peer, ""), false)
		if label, present := peerLabel(t, d, peer); !present || label != "alice" || !d.members.IsVerified(peer) {
			t.Errorf("a mismatch re-verifying a colleague left present=%v, name %q, verified %v", present, label, d.members.IsVerified(peer))
		}
	})

	t.Run("matched writes the name and the verification", func(t *testing.T) {
		d, _ := testDaemon(t)
		peer := newTestUser(t).id
		id := startPairing(t, d, peer, "alice")
		confirm(t, d, id, true)

		if !d.members.IsVerified(peer) {
			t.Error("a matched comparison did not record the verification")
		}
		if label, _ := peerLabel(t, d, peer); label != "alice" {
			t.Errorf("label is %q, want alice", label)
		}
	})

	t.Run("differed keeps the key with no name, marked as mismatched", func(t *testing.T) {
		d, _ := testDaemon(t)
		peer := newTestUser(t).id
		id := startPairing(t, d, peer, "alice")
		confirm(t, d, id, false)

		if label, present := peerLabel(t, d, peer); !present || label != "" || !d.members.mismatched(peer) {
			t.Errorf("an intercepted key: present=%v, name %q, mismatched %v; want it kept, unnamed and mismatched", present, label, d.members.mismatched(peer))
		}
		// And the name is free again, so pairing with the real person is not
		// blocked by the attempt that detected the attack.
		if err := d.members.NameFree("alice", "ed25519:someone-else"); err != nil {
			t.Errorf("the name is still taken after a mismatch: %v", err)
		}
	})

	t.Run("differed does NOT discard a peer it did not create", func(t *testing.T) {
		d, _ := testDaemon(t)
		peer := newTestUser(t).id
		// A colleague of long standing, known, named and verified. A key never verified
		// has its name taken back, as the subtest above shows.
		if err := d.members.Allow(peer, "bob"); err != nil {
			t.Fatal(err)
		}
		if err := d.members.MarkVerified(peer); err != nil {
			t.Fatal(err)
		}
		id := startPairing(t, d, peer, "")
		confirm(t, d, id, false)

		label, present := peerLabel(t, d, peer)
		if !present {
			t.Fatal("re-verifying an existing peer and seeing different words discarded them; " +
				"that is an alarm about a relationship, not a reason to end it")
		}
		if label != "bob" {
			t.Errorf("label became %q, want bob", label)
		}
	})
}

// A label already meaning another key must be refused BEFORE the ceremony, or the
// clash surfaces once the words have matched -- leaving a verified peer and an
// unusable name, which is one more thing for somebody to finish.
func TestATakenNameIsRefusedBeforeTheCeremony(t *testing.T) {
	d, _ := testDaemon(t)
	first := testIdentity(t).PeerID
	second := testIdentity(t).PeerID
	if err := d.members.Allow(first, "alice"); err != nil {
		t.Fatal(err)
	}

	body, _ := json.Marshal(pairNewRequest{Peer: second, Name: "alice"})
	rec := httptest.NewRecorder()
	d.handlePairNew(rec, httptest.NewRequest(http.MethodPost, "/pair/new", bytes.NewReader(body)))
	var res pairNewResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Error == "" {
		t.Fatal("a name already meaning another key was accepted")
	}
	if _, present := peerLabel(t, d, second); present {
		t.Error("the refused pairing recorded the peer anyway")
	}
}

// The pairing page's address is answered as a path, so that it names the page wherever a
// browser reaches the daemon, on loopback or through a proxy, and a command joins it to the
// address the command reached the daemon at.
func TestAPairingPageIsAnsweredAsAPathAndJoinedToTheDaemonsAddress(t *testing.T) {
	d, _ := testDaemon(t)
	peer := newTestUser(t).id
	body, _ := json.Marshal(pairNewRequest{Peer: peer, Name: "bob"})
	req := httptest.NewRequest(http.MethodPost, "http://u1.example.net/pair/new", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	d.handlePairNew(rec, req)
	var res pairNewResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || res.Error != "" {
		t.Fatalf("pair/new: %v %s", err, res.Error)
	}
	if !strings.HasPrefix(res.URL, "/pair/") {
		t.Fatalf("the pairing page is %q, which is not a path on the daemon's own origin", res.URL)
	}
	if _, ok := d.peerForPairing(pairIDFromURL(res.URL)); !ok {
		t.Fatalf("the path %q names no pairing", res.URL)
	}

	t.Setenv("COGMER_ADDR", "127.0.0.1:47999")
	if got, want := localPageURL(res.URL), "http://127.0.0.1:47999"+res.URL; got != want {
		t.Errorf("a command opens %q, want %q", got, want)
	}
	// A daemon of an earlier release answers the whole address.
	whole := "http://127.0.0.1:4782/pair/abc"
	if got := localPageURL(whole); got != whole {
		t.Errorf("a whole address became %q", got)
	}
}

// A pairing with an identifier that is not a passkey user's, a machine's own key or an
// identity made from a recovery phrase, is refused before anything is recorded, since neither
// carries a stamp (D-370, a passkey user counts only with a stamp from cogmer's stamp service).
func TestAPairingWithSomebodyWhoIsNoPasskeyUserIsRefused(t *testing.T) {
	d, _ := testUserDaemon(t)
	for name, peer := range map[string]string{
		"a machine's key":                testIdentity(t).PeerID,
		"an identity made from a phrase": newPhraseTestUser(t).id,
	} {
		id, problem := d.pairNew(pairNewRequest{Peer: peer, Name: "bob"})
		if id != "" || problem == "" {
			t.Errorf("%s: a pairing was held open", name)
		}
		if d.members.Knows(peer) {
			t.Errorf("%s: the refused colleague was recorded", name)
		}
	}
}

// A page of the daemon's with a button that acts must refuse to be framed. Otherwise any site
// the user visits can show it in a frame under content of its own, and have the user press
// "Withdraw" on the identity page, or "They said the same two words" on a pairing, believing they
// pressed something else.
func TestEveryPageOfTheDaemonWithAButtonRefusesToBeFramed(t *testing.T) {
	d, _ := testDaemon(t)
	id := d.newPairing(testIdentity(t).PeerID)
	for _, path := range []string{"/", "/identity", "/pair/" + id, "/pair/not-a-real-id"} {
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
