package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func nonce(t *testing.T) []byte {
	t.Helper()
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

// Both sides compute the same words from the same exchange, whichever order they
// hold the two identities in. Without this the ceremony fails for everyone.
func TestSASIsSymmetric(t *testing.T) {
	a, b := testMachine(t), testMachine(t)
	na, nb := nonce(t), nonce(t)

	x := SAS(a.Peer(), na, b.Peer(), nb)
	y := SAS(b.Peer(), nb, a.Peer(), na)
	if x != y {
		t.Fatalf("the two sides computed different words: %q and %q", x, y)
	}
	if len(strings.Fields(x)) != sasWords {
		t.Errorf("got %q, want %d words", x, sasWords)
	}
}

// The property the whole scheme exists for. An attacker relaying between two
// people substitutes a key in each direction; each side then derives its words
// from a different pair of identities, and the two strings disagree. That
// disagreement is what the people hear.
func TestAnInterceptorProducesDifferentWords(t *testing.T) {
	alice, david, mallory := testMachine(t), testMachine(t), testMachine(t)

	// David believes he is exchanging with Alice; he is exchanging with Mallory.
	nDavid, nToDavid := nonce(t), nonce(t)
	davidSees := SAS(david.Peer(), nDavid, mallory.Peer(), nToDavid)

	// Alice likewise.
	nAlice, nToAlice := nonce(t), nonce(t)
	aliceSees := SAS(mallory.Peer(), nToAlice, alice.Peer(), nAlice)

	if davidSees == aliceSees {
		t.Fatal("an interceptor produced matching words on both sides")
	}
}

// Freshness: the same two peers verifying twice must not produce the same words,
// or an attacker could replay a string overheard once.
func TestWordsDifferPerExchange(t *testing.T) {
	a, b := testMachine(t), testMachine(t)
	first := SAS(a.Peer(), nonce(t), b.Peer(), nonce(t))
	same := 0
	for i := 0; i < 8; i++ {
		if SAS(a.Peer(), nonce(t), b.Peer(), nonce(t)) == first {
			same++
		}
	}
	if same > 1 {
		t.Errorf("%d of 8 exchanges reproduced the same words", same)
	}
}

// Alternation is what makes a transposition detectable: the two positions draw on
// different vocabularies, so words said in the wrong order are not a valid pair.
func TestTheTwoWordsComeFromDifferentLists(t *testing.T) {
	even := map[string]bool{}
	for _, w := range sasEven {
		even[w] = true
	}
	for _, w := range sasOdd {
		if even[w] {
			t.Fatalf("%q is in both lists, so its position carries no information", w)
		}
	}
	for i := 0; i < 32; i++ {
		f := strings.Fields(SAS(testUserID(t), nonce(t), testUserID(t), nonce(t)))
		if !even[f[0]] {
			t.Errorf("first word %q is not from the even list", f[0])
		}
		if even[f[1]] {
			t.Errorf("second word %q is not from the odd list", f[1])
		}
	}
}

// The wordlists must be exactly a byte each, or the mapping from digest to words
// is not the one the security argument assumes.
func TestWordlistsAreWholeBytes(t *testing.T) {
	for name, list := range map[string][256]string{"even": sasEven, "odd": sasOdd} {
		seen := map[string]bool{}
		for i, w := range list {
			if w == "" {
				t.Fatalf("%s[%d] is empty", name, i)
			}
			if seen[w] {
				t.Errorf("%s contains %q twice, so two byte values render alike", name, w)
			}
			seen[w] = true
		}
	}
}

// --- the exchange ---

// A reveal that arrives before a commitment must be refused. This is the ordering
// the security rests on: accept a reveal from a peer that never committed and it
// may choose its nonce after seeing ours, which is the entire attack.
func TestRevealBeforeCommitIsRefused(t *testing.T) {
	d, _ := testDaemon(t)
	peer := newTestUser(t).machine(t, "peer")
	if err := d.members.Allow(peer.Peer(), "peer"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.startVerify(peer.Peer()); err != nil {
		t.Fatal(err)
	}

	w := postVerify(t, d, peer, "reveal", nonce(t))
	if w.Code != http.StatusBadRequest {
		t.Errorf("a reveal with no commitment was answered %d, want %d", w.Code, http.StatusBadRequest)
	}
}

// And a reveal that does not open the commitment already held.
func TestARevealMustOpenItsCommitment(t *testing.T) {
	d, _ := testDaemon(t)
	peer := newTestUser(t).machine(t, "peer")
	if err := d.members.Allow(peer.Peer(), "peer"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.startVerify(peer.Peer()); err != nil {
		t.Fatal(err)
	}

	committed := nonce(t)
	if w := postVerify(t, d, peer, "commit", sasCommitment(peer.Peer(), committed)); w.Code != http.StatusOK {
		t.Fatalf("commit was refused: %d %s", w.Code, w.Body)
	}
	// Reveal a different nonce than the one committed to.
	if w := postVerify(t, d, peer, "reveal", nonce(t)); w.Code != http.StatusBadRequest {
		t.Errorf("a nonce that does not open the commitment was answered %d, want %d",
			w.Code, http.StatusBadRequest)
	}
	if w := postVerify(t, d, peer, "reveal", committed); w.Code != http.StatusOK {
		t.Errorf("the committed nonce was refused: %d %s", w.Code, w.Body)
	}
}

// No inbound surface: a peer whose user has not asked to verify answers 409 and
// displays nothing, so verification never makes something appear on a machine
// unasked.
func TestVerificationCannotBeStartedByAPeer(t *testing.T) {
	d, _ := testDaemon(t)
	peer := newTestUser(t).machine(t, "peer")
	if err := d.members.Allow(peer.Peer(), "peer"); err != nil {
		t.Fatal(err)
	}
	// Known, correctly signed, and still refused: no session was asked for here.
	w := postVerify(t, d, peer, "commit", sasCommitment(peer.Peer(), nonce(t)))
	if w.Code != http.StatusConflict {
		t.Errorf("an unsolicited verification was answered %d, want %d", w.Code, http.StatusConflict)
	}
}

// A stranger has no key on file, so there is nothing to confirm.
func TestAnUnknownPeerCannotVerify(t *testing.T) {
	d, _ := testDaemon(t)
	stranger := newTestUser(t).machine(t, "stranger")
	if _, err := d.startVerify(stranger.Peer()); err != nil {
		t.Fatal(err)
	}
	// 409, not 401: the two people pair within seconds of each other, so whoever
	// types first arrives before the other has recorded them. A hard failure there
	// means the first to type always loses.
	w := postVerify(t, d, stranger, "commit", sasCommitment(stranger.Peer(), nonce(t)))
	if w.Code != http.StatusConflict {
		t.Errorf("a peer not yet known was answered %d, want %d (retriable)",
			w.Code, http.StatusConflict)
	}
}

// A message signed by some other key, claiming an identity it does not hold.
func TestVerificationMessagesMustBeSigned(t *testing.T) {
	d, _ := testDaemon(t)
	peer, impostor := newTestUser(t).machine(t, "peer"), newTestUser(t).machine(t, "impostor")
	if err := d.members.Allow(peer.Peer(), "peer"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.startVerify(peer.Peer()); err != nil {
		t.Fatal(err)
	}

	payload := sasCommitment(peer.Peer(), nonce(t))
	msg := verifyMessage{
		Step: "commit", PeerID: peer.Peer(), Signer: peer.PeerID, Chain: peer.Chain,
		Payload:   b64(payload),
		Signature: b64(signVerify(impostor.private, "commit", peer.Peer(), payload)),
	}
	if w := post(t, d.handleVerify, msg); w.Code != http.StatusUnauthorized {
		t.Errorf("a message signed by another key was answered %d, want %d",
			w.Code, http.StatusUnauthorized)
	}
}

// A step from a machine that presents no chain is refused, even from a key recorded with a
// verification waiting for it, since such a machine speaks for no passkey user (D-370, a
// passkey user counts only with a stamp from cogmer's stamp service).
func TestAVerificationStepWithNoChainIsRefused(t *testing.T) {
	d, _ := testDaemon(t)
	bare := bareMachine(t)
	if err := d.members.Allow(bare.PeerID, "bare"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.startVerify(bare.PeerID); err != nil {
		t.Fatal(err)
	}
	payload := sasCommitment(bare.PeerID, nonce(t))
	w := post(t, d.handleVerify, verifyMessage{
		Step: "commit", PeerID: bare.PeerID,
		Payload:   b64(payload),
		Signature: b64(signVerify(bare.private, "commit", bare.PeerID, payload)),
	})
	if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "no chain") {
		t.Errorf("a step with no chain was answered %d %q, want %d for having none", w.Code, w.Body.String(), http.StatusUnauthorized)
	}
}

// postVerify sends d a step of the exchange as the machine from signs it for its user.
func postVerify(t *testing.T, d *Daemon, from *Identity, step string, payload []byte) *httptest.ResponseRecorder {
	t.Helper()
	return post(t, d.handleVerify, (&Daemon{id: from}).signedVerifyMessage(step, payload))
}

func post(t *testing.T, h http.HandlerFunc, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h(w, httptest.NewRequest("POST", "/verify", strings.NewReader(string(raw))))
	return w
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// The whole ceremony over real HTTP: two daemons, each told by its own user to
// verify the other, arriving at the same two words.
func TestTwoDaemonsReachTheSameWords(t *testing.T) {
	a, aAddr := verifiableDaemon(t)
	b, bAddr := verifiableDaemon(t)

	// Each knows the other -- verification confirms a key already on file.
	if err := a.members.Allow(b.id.Peer(), "b"); err != nil {
		t.Fatal(err)
	}
	if err := b.members.Allow(a.id.Peer(), "a"); err != nil {
		t.Fatal(err)
	}

	type result struct {
		words string
		err   error
	}
	done := make(chan result, 2)
	// Both sides run at once, which is what the two people do on the call.
	go func() {
		w, err := a.RunVerification(b.id.Peer(), []string{bAddr})
		done <- result{w, err}
	}()
	go func() {
		w, err := b.RunVerification(a.id.Peer(), []string{aAddr})
		done <- result{w, err}
	}()

	first, second := <-done, <-done
	if first.err != nil || second.err != nil {
		t.Fatalf("exchange failed: %v / %v", first.err, second.err)
	}
	if first.words != second.words {
		t.Fatalf("the two sides saw different words: %q and %q", first.words, second.words)
	}
	if len(strings.Fields(first.words)) != sasWords {
		t.Errorf("got %q, want %d words", first.words, sasWords)
	}

	// Verification is not admission and is recorded separately.
	if a.members.IsVerified(b.id.Peer()) {
		t.Error("the exchange recorded a verification on its own; only a person may")
	}
	if err := a.members.MarkVerified(b.id.Peer()); err != nil {
		t.Fatal(err)
	}
	if !a.members.IsVerified(b.id.Peer()) {
		t.Error("a confirmed verification was not recorded")
	}
}

// Only ONE side needs a usable address. RunVerification checks for an inbound
// exchange before it dials, so a peer nobody can reach still reaches the same two
// words -- which is the arrangement a colleague behind a NAT that cannot be
// traversed actually needs. `pair` used to refuse outright when a pairing string
// carried no address, which made a working arrangement look broken (D-092).
func TestOnlyOneSideNeedsAnAddress(t *testing.T) {
	a, _ := verifiableDaemon(t)
	b, bAddr := verifiableDaemon(t)
	if err := a.members.Allow(b.id.Peer(), "b"); err != nil {
		t.Fatal(err)
	}
	if err := b.members.Allow(a.id.Peer(), "a"); err != nil {
		t.Fatal(err)
	}

	type result struct {
		words string
		err   error
	}
	done := make(chan result, 2)
	// A can reach B. B has no address for A at all.
	go func() {
		w, err := a.RunVerification(b.id.Peer(), []string{bAddr})
		done <- result{w, err}
	}()
	go func() {
		w, err := b.RunVerification(a.id.Peer(), nil)
		done <- result{w, err}
	}()

	first, second := <-done, <-done
	if first.err != nil || second.err != nil {
		t.Fatalf("an exchange with one reachable side failed: %v / %v", first.err, second.err)
	}
	if first.words != second.words {
		t.Fatalf("the two sides saw different words: %q and %q", first.words, second.words)
	}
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

func verifiableDaemon(t *testing.T) (*Daemon, string) {
	t.Helper()
	d, _ := testDaemon(t)
	// TLS, because that is what a peer listener presents now (D-101). A plain
	// server here does not fail fast — the client cannot handshake, so the
	// exchange polls to its deadline and the test hangs for ninety seconds.
	return d, servePeerTLS(t, d)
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

// Whoever types first must not lose. The far side answers "not yet" until its own
// user runs the command, and the exchange completes when they do.
func TestTheFirstToTypeWaitsForTheOther(t *testing.T) {
	a, aAddr := verifiableDaemon(t)
	b, bAddr := verifiableDaemon(t)

	// A knows B and starts immediately. B does not know A yet -- its user has not
	// typed anything.
	if err := a.members.Allow(b.id.Peer(), "b"); err != nil {
		t.Fatal(err)
	}

	type result struct {
		words string
		err   error
	}
	done := make(chan result, 2)
	go func() {
		w, err := a.RunVerification(b.id.Peer(), []string{bAddr})
		done <- result{w, err}
	}()

	// B's user types a moment later, which is the ordinary case.
	time.Sleep(1500 * time.Millisecond)
	if err := b.members.Allow(a.id.Peer(), "a"); err != nil {
		t.Fatal(err)
	}
	go func() {
		w, err := b.RunVerification(a.id.Peer(), []string{aAddr})
		done <- result{w, err}
	}()

	first, second := <-done, <-done
	if first.err != nil || second.err != nil {
		t.Fatalf("the earlier caller did not wait: %v / %v", first.err, second.err)
	}
	if first.words != second.words {
		t.Errorf("the two sides saw different words: %q and %q", first.words, second.words)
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

// The words are the PGP biometric word list, which exists because its words are
// hard to confuse over a bad telephone line. A word typed in by hand, or swapped
// for one that looks better, was never vetted for that, and two near-homophones in
// one list is the confusion the list is built to avoid. So both lists are held
// against a copy of the published one (D-164). To change a word, change D-164 and
// the copy first.
func TestTheWordListsAreThePGPList(t *testing.T) {
	raw, err := os.ReadFile("testdata/pgp-word-list.tsv")
	if err != nil {
		t.Fatal(err)
	}
	var even, odd []string
	for _, line := range strings.Split(string(raw), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 3 {
			t.Fatalf("a line of the reference list has %d fields: %q", len(f), line)
		}
		even, odd = append(even, f[1]), append(odd, f[2])
	}
	if len(even) != 256 || len(odd) != 256 {
		t.Fatalf("the reference list holds %d and %d words, want 256 each", len(even), len(odd))
	}
	for i := 0; i < 256; i++ {
		if sasEven[i] != even[i] {
			t.Errorf("sasEven[0x%02X] is %q and the PGP list has %q (D-164)", i, sasEven[i], even[i])
		}
		if sasOdd[i] != odd[i] {
			t.Errorf("sasOdd[0x%02X] is %q and the PGP list has %q (D-164)", i, sasOdd[i], odd[i])
		}
	}
}

// A pairing string, a peer name and the words are all on screen together, and a
// word that is also part of a derived name is one a person can read from the wrong
// place. Each vocabulary can be edited without knowing the others, so only a test
// sees the overlap (D-164).
func TestNoPairingWordIsAlsoAWordOfANameVocabulary(t *testing.T) {
	names := map[string]string{}
	for vocab, words := range map[string][]string{
		"peerAdjectives": peerAdjectives, "peerAnimals": peerAnimals,
		"roomSky": roomSky, "roomLand": roomLand,
	} {
		if len(words) == 0 {
			t.Fatalf("%s is empty, so the check reads nothing", vocab)
		}
		for _, w := range words {
			names[strings.ToLower(w)] = vocab
		}
	}
	for list, words := range map[string][256]string{"sasEven": sasEven, "sasOdd": sasOdd} {
		for i, w := range words {
			if vocab, clash := names[strings.ToLower(w)]; clash {
				t.Errorf("%s[0x%02X] is %q, which is also in %s, so a person could compare a name for the words", list, i, w, vocab)
			}
		}
	}
}
