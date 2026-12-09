package main

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// testJoin is the passkey key's word that session takes part in room for user (D-381, a passkey
// user's cloud session takes part in a room only with a record their passkey signs for that session
// and room).
func testJoin(t testing.TB, key *softPasskey, user, session, room string) CloudJoin {
	t.Helper()
	j := NewCloudJoin(user, session, room)
	h := j.Hash()
	a := key.assert(t, h[:])
	j.Assertion = &a
	return j
}

// joinFixture is a passkey user's cloud session's chain, live in every way but the join records
// it carries, and a colleague's membership that judges it.
type joinFixture struct {
	u       *hostedUser
	session stateKey
	chain   Chain
	m       *Membership
}

func newJoinFixture(t *testing.T) *joinFixture {
	t.Helper()
	u := &hostedUser{p: newPasskeyUser(t, "cloud-user"), t: t}
	cloud, session := stateKeyFrom("cloud-user/cloud"), stateKeyFrom("cloud-user/session")
	cert := CertifySession(cloud.priv, u.id(), session.pub, time.Now().Add(time.Hour))
	cust := NewCustody(u.id(), cloud.id, CustodyCloud)
	h := cust.Hash()
	a := u.p.key.assert(t, h[:])
	cust.Assertion = &a
	chain := Chain{Shared: u.share(1), Machine: u.certify(1, cloud, KindCloud, "web", 1), Session: &cert,
		Stamp: testStamp(t, u.id()), Custody: &cust}
	return &joinFixture{u: u, session: session, chain: chain, m: testMembership(t)}
}

// check is the colleague's judgment of an act of the session in room with chain c.
func (f *joinFixture) check(c Chain, room string) error {
	link, err := f.m.checkLiveChain(f.u.id(), f.session.id, c, time.Now())
	if err != nil {
		return err
	}
	return f.m.checkJoined(f.u.id(), link, &c, room)
}

// A passkey user's cloud session takes part in a room only with a record the user's passkey signed
// for that session's key and that room: a chain with none, with one for another room, or with one a
// colleague's machine keeps for another room is refused in the room, and every such refusal leaves
// the session's events on offer (D-381).
func TestAPasskeyUsersCloudSessionTakesPartInARoomOnlyWithItsJoinRecord(t *testing.T) {
	f := newJoinFixture(t)
	if err := f.check(f.chain, "room-a"); !errors.Is(err, errNotJoined) || !errors.Is(err, errNotCounting) {
		t.Fatalf("a session with no join record was not refused as one whose events stay on offer: %v", err)
	}
	if err := f.check(f.chain, ""); err != nil {
		t.Errorf("an act that names no room was refused: %v", err)
	}
	joined := f.chain
	joined.Joins = []CloudJoin{testJoin(t, f.u.p.key, f.u.id(), f.session.id, "room-a")}
	if err := f.check(joined, "room-a"); err != nil {
		t.Fatalf("a session with its join record was refused: %v", err)
	}
	if err := f.check(joined, "room-b"); !errors.Is(err, errNotJoined) {
		t.Errorf("a session joined to one room was let into another: %v", err)
	}

	// The colleague keeps the record from the chain, so that the session's earlier events, whose
	// chains carry none, count once it has seen the record (D-239, the certificates travel with
	// events, and a store keeps each once).
	if err := f.m.StoreChain(joined); err != nil {
		t.Fatal(err)
	}
	if err := f.check(f.chain, "room-a"); err != nil {
		t.Errorf("a chain with no record was refused although the colleague keeps the record: %v", err)
	}
	if err := f.check(f.chain, "room-b"); !errors.Is(err, errNotJoined) {
		t.Errorf("a kept record for one room let the session into another: %v", err)
	}
}

// A join record verifies only as the user's passkey's word on this session's key: one signed by
// another passkey, one naming another session, one under a scheme this build does not know, and one
// in a machine's chain make the whole chain fail (D-381).
func TestAJoinRecordVerifiesOnlyForItsUsersPasskeyAndItsSession(t *testing.T) {
	f := newJoinFixture(t)
	other := newPasskeyUser(t, "someone-else")
	for name, j := range map[string]CloudJoin{
		"signed by another passkey": testJoin(t, other.key, f.u.id(), f.session.id, "room-a"),
		"for another session":       testJoin(t, f.u.p.key, f.u.id(), stateKeyFrom("cloud-user/other").id, "room-a"),
		"with no signature":         NewCloudJoin(f.u.id(), f.session.id, "room-a"),
		"for an empty room":         testJoin(t, f.u.p.key, f.u.id(), f.session.id, ""),
	} {
		bad := f.chain
		bad.Joins = []CloudJoin{j}
		if err := f.check(bad, "room-a"); err == nil || errors.Is(err, errNotJoined) {
			t.Errorf("a chain carrying a join record %s was not refused as a bad chain: %v", name, err)
		}
	}
	later := testJoin(t, f.u.p.key, f.u.id(), f.session.id, "room-a")
	later.Scheme = cloudJoinScheme + 1
	if _, err := later.signingBytes(); err == nil || !strings.Contains(err.Error(), "upgrade") {
		t.Errorf("a record under a later scheme was read: %v", err)
	}
	body, _ := json.Marshal(later)
	if _, _, err := identityRecordHash(RecordCloudJoin, body); err == nil {
		t.Error("a record under a later scheme was given a hash to be stored under")
	}

	// A machine's chain carries no join record, and a machine needs none.
	laptop := stateKeyFrom("cloud-user/laptop")
	machine := Chain{Shared: f.u.share(1), Machine: f.u.certify(1, laptop, KindMachine, "laptop", 2),
		Stamp: testStamp(t, f.u.id()), Custody: testCustody(t, f.u.p.key, f.u.id(), laptop.id)}
	link, err := f.m.checkLiveChain(f.u.id(), laptop.id, machine, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := f.m.checkJoined(f.u.id(), link, &machine, "room-a"); err != nil {
		t.Errorf("a machine was asked for a join record: %v", err)
	}
	machine.Joins = []CloudJoin{testJoin(t, f.u.p.key, f.u.id(), laptop.id, "room-a")}
	if _, err := f.m.checkLiveChain(f.u.id(), laptop.id, machine, time.Now()); err == nil {
		t.Error("a machine's chain carrying a join record verified")
	}
}

// A machine refuses a passkey user's cloud session's request for a room until the chain carries the
// session's join record for it, and then serves it, the user's own machine as a colleague's does
// (D-381).
func TestAMachineRefusesACloudSessionsRequestForARoomUntilItIsJoined(t *testing.T) {
	f := newCloudTurns(t, 1)
	setup := f.setup
	pub, priv, _ := ed25519.GenerateKey(nil)
	session := PeerIDFromPublic(pub)
	cert := CertifySession(setup.key, f.user, pub, time.Now().Add(time.Hour))
	chain := Chain{Shared: setup.shared, Machine: setup.cloud, Session: &cert, Stamp: setup.stamp, Custody: setup.custody}
	ask := func(c Chain) error {
		creds, err := signRequestAs(&Identity{PeerID: session, private: priv, User: f.user, Chain: &c}, f.room.RoomID, "")
		if err != nil {
			t.Fatal(err)
		}
		return f.a.d.verifyRequest(syncRequest{Protocol: wireVersion, RoomID: f.room.RoomID, PeerID: creds.PeerID,
			Timestamp: creds.Timestamp, Nonce: creds.Nonce, Signature: creds.Signature, Signer: creds.Signer, Chain: creds.Chain}, f.room.RoomID)
	}
	if err := ask(chain); err == nil || !strings.Contains(err.Error(), "has not signed") {
		t.Fatalf("a session with no join record was served the room, or refused for another reason: %v", err)
	}
	chain.Joins = []CloudJoin{testJoin(t, passkeyOf(f.a), f.user, session, f.room.RoomID)}
	if err := ask(chain); err != nil {
		t.Fatalf("a session with its join record was refused: %v", err)
	}
}

// cloudPage is a passkey user's cloud session serving its page through a test relay, and a session of
// that page opened with the token and signed in with the user's passkey, as the page on the user's
// domain opens one (D-382; D-422, a cloud session's page reads nothing until the user's passkey signs
// in that browser).
func cloudPage(t *testing.T) (c *machine, p *softPasskey, room Room, page *pageSession) {
	t.Helper()
	c, p, room, base := cloudPageServing(t)
	page = openCloudPage(t, c, base)
	signInCloudPage(t, c, p, newPageKey(t), page)
	return c, p, room, page
}

// cloudPageServing is cloudServing with the relay's address, for tests that open the page's sessions.
func cloudPageServing(t *testing.T) (c *machine, p *softPasskey, room Room, base string) {
	t.Helper()
	_, c, p, room, base = cloudServing(t)
	return c, p, room, base
}

// openCloudPage opens a session of the cloud session's page through the relay at base, with the token
// alone, as a page or anyone else who holds the link opens one.
func openCloudPage(t *testing.T, c *machine, base string) *pageSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	pub := c.d.id.private.Public().(ed25519.PublicKey)
	ws, _, err := websocket.Dial(ctx, base+"/dial?"+url.Values{"key": {relayKey(pub)}, "proto": {relayProtoNoise}}.Encode(), nil)
	if err != nil {
		t.Fatal(err)
	}
	page := openPageSession(t, ctx, ws, pub)
	page.line(c.d.viewToken())
	return page
}

// cloudSignInLine is the sign-in the page sends after passkey p signed in key for the challenge the
// session gave it on page.
func cloudSignInLine(t *testing.T, c *machine, p *softPasskey, key pageKey, page *pageSession) pageSignInLine {
	t.Helper()
	status, body := page.get("/signin/challenge")
	var ch pageChallengeReply
	if status != "200" || json.Unmarshal(body, &ch) != nil {
		t.Fatalf("the page asked for a challenge and was answered %s %s", status, body)
	}
	rec := PageSignIn{Scheme: pageSignInScheme, User: ch.User, Machine: ch.Machine, Page: cloudPageAddress(c.d.domain()),
		PageKey: key.public(), Challenge: ch.Challenge}
	h := rec.Hash()
	return pageSignInLine{Record: rec, Assertion: p.assert(t, h[:]), Proof: key.proof(t, page.hash)}
}

// signInCloudPage signs page in with passkey p, which admits key.
func signInCloudPage(t *testing.T, c *machine, p *softPasskey, key pageKey, page *pageSession) {
	t.Helper()
	if status, body := page.postJSON("/signin", cloudSignInLine(t, c, p, key, page)); status != "200" {
		t.Fatalf("the page signed in with the user's passkey and was answered %s %s", status, body)
	}
}

// cloudServing is a passkey user's cloud session that holds a room of its user's laptop a and serves
// its page through the relay at base.
func cloudServing(t *testing.T) (a, c *machine, p *softPasskey, room Room, base string) {
	t.Helper()
	a = newMachine(t)
	p = newCloudUser(t, a)
	room = foundAndSay(t, a, "FROM THE LAPTOP")
	c = newCloudMachine(t, addCloudEnv(t, a, "web"))
	if err := c.d.members.RecordRoom(room.RoomID, room.RoomName, false); err != nil {
		t.Fatal(err)
	}
	_, _, base = useTestRelay(t)
	l := listenRelay(base, c.d.id.private, true)
	t.Cleanup(func() { _ = l.Close() })
	c.d.viewKey = l.key
	go c.d.ServeView(l.View())
	select {
	case <-l.first:
	case <-time.After(5 * time.Second):
		t.Fatal("the session did not register with the relay")
	}
	return a, c, p, room, base
}

// The session's page asks the session for the record of the room its link names, and the session
// takes back only a record the user's passkey signed for its own key and a room it holds, which then
// travels in its chain; the link a command prints opens that page on the user's domain and says the
// session waits for the user's approval (D-381, D-382).
func TestACloudSessionTakesItsJoinRecordFromItsPage(t *testing.T) {
	c, p, room, page := cloudPage(t)
	var link viewLink
	c.local(t, "/view/link", map[string]string{"room": room.RoomName}, &link)
	want := signBase(testDomain) + cloudPagePath + "#"
	if !strings.HasPrefix(link.URL, want) || !link.WaitsForJoin {
		t.Fatalf("the session's link is %+v, not one to %s that waits for the user's approval", link, want)
	}
	frag, _ := url.ParseQuery(strings.TrimPrefix(link.URL, want))
	if frag.Get("m") != c.d.viewKey || frag.Get("k") != c.d.viewToken() || frag.Get("r") != room.RoomName {
		t.Errorf("the link's fragment is %v", frag)
	}

	status, body := page.get("/join?room=" + url.QueryEscape(room.RoomName))
	var ask joinAsk
	if status != "200" || json.Unmarshal(body, &ask) != nil || ask.Joined || ask.Record == nil {
		t.Fatalf("the page was answered %s %s", status, body)
	}
	if r := ask.Record; r.Scheme != cloudJoinScheme || r.User != c.d.id.User || r.Session != c.d.id.PeerID || r.Room != room.RoomID || ask.RoomName != room.RoomName {
		t.Fatalf("the session asks the passkey to sign %+v for %q", r, ask.RoomName)
	}

	// Only a record for this session and a room it holds, signed by the user's passkey, is taken.
	for name, j := range map[string]CloudJoin{
		"unsigned":                 *ask.Record,
		"for another session":      testJoin(t, p, c.d.id.User, stateKeyFrom("other").id, room.RoomID),
		"for a room it holds none": testJoin(t, p, c.d.id.User, c.d.id.PeerID, "no-such-room"),
		"signed by another":        testJoin(t, newSoftPasskey(t), c.d.id.User, c.d.id.PeerID, room.RoomID),
	} {
		if status, body := page.postJSON("/join/signed", j); status != "400" {
			t.Errorf("a record %s was answered %s %s", name, status, body)
		}
	}
	if status, _ := page.get("/join/signed"); status != "405" {
		t.Errorf("a read of the write's path was answered %s", status)
	}
	if status, body := page.postJSON("/snapshot?room="+url.QueryEscape(room.RoomName), map[string]string{}); status != "405" {
		t.Errorf("a write to a read's path was answered %s %s", status, body)
	}

	if status, body := page.postJSON("/join/signed", testJoin(t, p, c.d.id.User, c.d.id.PeerID, room.RoomID)); status != "200" {
		t.Fatalf("the signed record was answered %s %s", status, body)
	}
	if js := c.d.id.Chain.Joins; len(js) != 1 || js[0].Room != room.RoomID {
		t.Fatalf("the session's chain carries %+v", js)
	}
	if _, err := c.d.id.Chain.Verify(c.d.id.User, c.d.id.PeerID); err != nil {
		t.Fatalf("the session's chain does not verify with its join record: %v", err)
	}
	var saved Identity
	if err := json.Unmarshal(mustRead(t, filepath.Join(c.d.homeDirectory(), "identity.json")), &saved); err != nil || saved.Chain == nil || len(saved.Chain.Joins) != 1 {
		t.Errorf("identity.json does not keep the join record: %v", err)
	}
	status, body = page.get("/join?room=" + url.QueryEscape(room.RoomName))
	var joined joinAsk
	if status != "200" || json.Unmarshal(body, &joined) != nil || !joined.Joined || joined.Record != nil {
		t.Errorf("once joined the page was answered %s %s", status, body)
	}
	var after viewLink
	c.local(t, "/view/link", map[string]string{"room": room.RoomName}, &after)
	if after.WaitsForJoin || after.URL != link.URL {
		t.Error("the link says the joined session still waits")
	}

	// A new session key takes the old key's record behind a handover the old key signs, so the user
	// does not approve it again (D-383, a renewed cloud session key takes part in the rooms its
	// predecessor was approved for, by a handover the predecessor signs).
	oldKey := c.d.id.PeerID
	if err := c.d.renewSession(time.Now()); err != nil {
		t.Fatal(err)
	}
	ch := c.d.id.Chain
	if c.d.id.PeerID == oldKey || len(ch.Joins) != 0 || len(ch.EarlierJoins) != 1 || len(ch.Handovers) != 1 ||
		ch.Handovers[0].From.Session != oldKey || c.d.needsJoin(room.RoomID) {
		t.Fatalf("a renewed session key carries joins %+v, earlier joins %+v and handovers %+v", ch.Joins, ch.EarlierJoins, ch.Handovers)
	}
	if _, err := ch.Verify(c.d.id.User, c.d.id.PeerID); err != nil {
		t.Errorf("the renewed session's chain does not verify: %v", err)
	}
	if err := c.d.refreshCloudChain(); err != nil || len(c.d.id.Chain.Handovers) != 1 || len(c.d.id.Chain.EarlierJoins) != 1 {
		t.Errorf("carrying the session over to the cloud key's certificate dropped the handover: %v", err)
	}
}

// A session that waits for its user's approval tells the assistant once, at a prompt in the room,
// with the link where the user approves it, and again once its key is renewed while it still waits
// (D-381).
func TestAWaitingCloudSessionIsToldOnceWhereItsUserApprovesIt(t *testing.T) {
	c, _, room, _ := cloudPage(t)
	c.d.mu.Lock()
	first := c.d.cloudJoinNotice("s1", room)
	again := c.d.cloudJoinNotice("s1", room)
	c.d.mu.Unlock()
	if !strings.Contains(first, "has not yet approved") || !strings.Contains(first, signBase(testDomain)+cloudPagePath+"#") {
		t.Fatalf("the session was told %q", first)
	}
	if again != "" {
		t.Errorf("the session was told twice: %q", again)
	}
	if err := c.d.renewSession(time.Now()); err != nil {
		t.Fatal(err)
	}
	c.d.mu.Lock()
	renewed := c.d.cloudJoinNotice("s1", room)
	c.d.mu.Unlock()
	if renewed == "" {
		t.Error("a session whose key was renewed was not told again")
	}
}

// buildSignPage runs scripts/build-sign.sh into a directory of the test's own.
func buildSignPage(t *testing.T) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "sign")
	if b, err := exec.Command("bash", filepath.Join("..", "..", "scripts", "build-sign.sh"), out).CombinedOutput(); err != nil {
		t.Fatalf("build-sign.sh: %v\n%s", err, b)
	}
	return out
}

// Two builds of the signing page and the cloud session's page in different places are the same
// bytes, so the hashes a release publishes of them name files anyone can rebuild (D-349), the fonts
// and their licenses under fonts/ included (D-430, the passkey pages load their typefaces from their
// own origin).
func TestTheSigningPagesBuildToTheSameBytesInAnotherPlace(t *testing.T) {
	a, b := buildSignPage(t), buildSignPage(t)
	files := func(dir string) map[string]string {
		out := map[string]string{}
		err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return err
			}
			rel, _ := filepath.Rel(dir, p)
			out[filepath.ToSlash(rel)] = fmt.Sprintf("%x", sha256.Sum256(mustRead(t, p)))
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	fa, fb := files(a), files(b)
	if len(fa) != 22 || fmt.Sprint(fa) != fmt.Sprint(fb) {
		t.Errorf("two builds differ:\n%v\n%v", fa, fb)
	}
	for _, f := range []string{"quicksand.ttf", "inter-latin.woff2", "OFL-Quicksand.txt", "OFL-Inter.txt"} {
		if want := fmt.Sprintf("%x", sha256.Sum256(mustRead(t, filepath.Join("..", "..", "web", "sign", "fonts", f)))); fa["fonts/"+f] != want {
			t.Errorf("the build's fonts/%s is not web/sign/fonts/%s", f, f)
		}
	}
}

// The cloud session's page is built beside the signing page as the hosted page is, with the hosted
// page's policy before anything it governs and its own script in place of the hosted page's, and no
// file of it names a domain, so that every domain serves the same files (D-382).
func TestTheCloudSessionsPageIsBuiltBesideTheSigningPageWithTheHostedPagesPolicy(t *testing.T) {
	dir := buildSignPage(t)
	page := string(mustRead(t, filepath.Join(dir, "cloud.html")))
	policy := strings.TrimSuffix(strings.TrimSpace(string(mustRead(t, "../../web/hosted/policy.txt"))), "; frame-ancestors 'none'")
	if want := "<!doctype html>\n<meta charset=\"utf-8\">\n<meta http-equiv=\"Content-Security-Policy\" content=\"" + policy + "\">\n"; !strings.HasPrefix(page, want) {
		t.Errorf("the page does not open with the hosted page's policy:\n%.400s", page)
	}
	scripts := regexp.MustCompile(`<script[^>]*>`).FindAllString(page, -1)
	want := []string{`<script src="poll.js">`, `<script type="module" src="cloud.js">`, `<script type="module" src="view.js">`}
	if strings.Join(scripts, " ") != strings.Join(want, " ") {
		t.Errorf("the page's scripts are %q, want %q", scripts, want)
	}
	if m := regexp.MustCompile(`(?i)\son[a-z]+=`).FindString(page); m != "" || strings.Contains(page, "<style") || strings.Contains(page, " style=") {
		t.Errorf("the page holds an inline handler or style %q", m)
	}
	for _, f := range []string{"cloud.html", "cloud.js", "cloud-join.js", "cloud-task.js", "cloud-signin.js", "memory.js", "view.css", "view.js", "poll.js", "relay-client.js", "session.js", "link.html", "link.js", "link-confirm.js"} {
		b := string(mustRead(t, filepath.Join(dir, f)))
		for _, domain := range []string{"cogmer.ai", "cogmer.dev", "github.io"} {
			if strings.Contains(b, domain) {
				t.Errorf("%s names %s", f, domain)
			}
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 19 {
		t.Errorf("the build holds %d entries, want the 18 files above, the signing page's and the link page's, and fonts/", len(entries))
	}
}

// The page's own script, as scripts/build-sign.sh builds it, reads the room through the relay, shows
// the record the session asks for, has a passkey sign it and sends it back, against a passkey user's
// cloud session in Node, so that the page's JavaScript and the daemon's Go are checked against each
// other (D-382). It needs Node and skips without it.
func TestTheCloudSessionsPageSignsItsJoiningInNode(t *testing.T) {
	if testing.Short() {
		t.Skip("runs Node")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node on PATH")
	}
	dir := buildSignPage(t)
	if err := os.WriteFile(filepath.Join(dir, "cloud-join.test.mjs"), mustRead(t, "../../web/sign/cloud-join.test.mjs"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, c, p, room, base := cloudServing(t)
	pkcs8, err := x509.MarshalPKCS8PrivateKey(p.key)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, "--test", "--test-reporter=tap", "cloud-join.test.mjs")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"COGMER_TEST_RELAY="+base,
		"COGMER_TEST_KEY="+c.d.viewKey,
		"COGMER_TEST_TOKEN="+c.d.viewToken(),
		"COGMER_TEST_ROOM="+room.RoomName,
		"COGMER_TEST_SITE="+testDomain,
		"COGMER_TEST_PASSKEY="+b64Strict.EncodeToString(pkcs8))
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "# pass 2") {
		t.Fatalf("node --test: %v\n%s", err, out)
	}
	if js := c.d.id.Chain.Joins; len(js) != 1 || js[0].Room != room.RoomID {
		t.Errorf("the session's chain carries %+v after the page signed", js)
	}
}
