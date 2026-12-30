package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// linkPair is two passkey users' machines: a, whose user invites, and b, whose user is invited, and
// the room a's user founded.
func linkPair(t *testing.T) (a, b *machine, pa, pb *softPasskey, room Room) {
	t.Helper()
	a = newMachine(t)
	pa = newCloudUser(t, a)
	room = foundAndSay(t, a, "FROM THE INVITER")
	b = newMachine(t)
	pb = newCloudUser(t, b)
	return a, b, pa, pb, room
}

func mustParseLink(t *testing.T, s string) linkPayload {
	t.Helper()
	p, _, err := parseLink(s)
	if err != nil {
		t.Fatalf("%s does not read: %v", s, err)
	}
	return p
}

// An invitation link the colleague confirms records the inviting user as verified by link and gives
// a reply link; the inviting user's confirmation of the reply records the colleague as verified by
// link under the name the invitation gave, puts them on the room's guest list and sends the offer,
// with no call and no words (D-404, an invitation link and its reply verify two colleagues over a
// channel they trust, with no call).
func TestAnInvitationLinkAndItsReplyVerifyTwoColleaguesAndAdmitTheColleague(t *testing.T) {
	a, b, _, _, room := linkPair(t)
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(invitation, signBase(testDomain)+"/i#") || !isLinkArg(invitation, linkKindInvitation) {
		t.Fatalf("the invitation is %s", invitation)
	}
	if made, _ := a.d.linksWaiting(now); len(made) != 1 || made[0].For != "Ben" || made[0].RoomName != room.RoomName {
		t.Errorf("the room's page shows %+v while the reply is awaited", made)
	}

	inv := mustParseLink(t, invitation)
	if ask := b.d.previewLink(inv, now); ask.Refused != "" || !strings.Contains(ask.Ask, room.RoomName) {
		t.Fatalf("the colleague is asked %+v", ask)
	}
	res, err := b.d.actOnLink(inv, now)
	if err != nil || res.Reply == "" {
		t.Fatalf("the colleague's confirmation: %+v %v", res, err)
	}
	if b.d.members.VerifiedBy(a.d.id.User) != verifiedByLink {
		t.Errorf("the colleague's machine holds the inviting user as verified by %q", b.d.members.VerifiedBy(a.d.id.User))
	}
	if _, confirmed := b.d.linksWaiting(now); len(confirmed) != 1 || confirmed[0].Reply != res.Reply {
		t.Errorf("the colleague's rooms show %+v while the inviting user has not opened the reply", confirmed)
	}
	if !strings.HasPrefix(res.Reply, signBase(testDomain)+"/r#") {
		t.Fatalf("the reply is %s", res.Reply)
	}

	reply := mustParseLink(t, res.Reply)
	ask := a.d.previewLink(reply, now)
	if ask.Refused != "" || ask.Ask != "Add Ben to "+room.RoomName+"?" {
		t.Fatalf("the inviting user is asked %+v", ask)
	}
	added, err := a.d.actOnLink(reply, now)
	if err != nil || added.Added != "Ben" {
		t.Fatalf("the inviting user's confirmation: %+v %v", added, err)
	}
	colleague := b.d.id.User
	if a.d.members.VerifiedBy(colleague) != verifiedByLink || a.d.members.Label(colleague) != "Ben" {
		t.Errorf("the inviting machine holds the colleague as %q, verified by %q", a.d.members.Label(colleague), a.d.members.VerifiedBy(colleague))
	}
	a.use(t)
	store, err := a.d.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	g, _, err := a.d.resolveRoomGuests(store, room.RoomID)
	if err != nil || !g.Admitted[colleague] {
		t.Fatalf("the colleague is not on the room's guest list: %v", err)
	}
	if made, _ := a.d.linksWaiting(now); len(made) != 0 {
		t.Errorf("the room's page still shows %+v once the reply is confirmed", made)
	}
	a.d.background.Wait()
	if _, ok := b.d.members.FindOffer(room.RoomName); !ok {
		t.Error("the offer did not reach the colleague's machine")
	}
	if _, confirmed := b.d.linksWaiting(now); len(confirmed) != 0 {
		t.Errorf("the colleague's rooms still show %+v as waiting once the room is offered", confirmed)
	}
	if lists := a.d.members.lists(a.d.id.User).colleagues[colleague]; lists.VerifiedBy != verifiedByLink {
		t.Errorf("the user's lists hold the colleague as verified by %q", lists.VerifiedBy)
	}
}

// A reply is refused when it answers no invitation of this machine, when the invitation was
// cancelled or has expired, when a reply from another key was confirmed first, and when its key
// differs from that of a colleague the invitation's name holds; an invitation is refused when it is
// the user's own or has expired (D-404; D-074, a name means one master key).
func TestALinkIsRefusedWhereConfirmingItCouldMisleadTheUser(t *testing.T) {
	a, b, _, _, room := linkPair(t)
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
	if err != nil {
		t.Fatal(err)
	}
	inv := mustParseLink(t, invitation)
	if _, err := a.d.actOnLink(inv, now); err == nil {
		t.Error("the inviting user confirmed their own invitation")
	}
	if _, err := b.d.actOnLink(inv, now.Add(linkInvitationTTL+time.Hour)); err == nil {
		t.Error("an expired invitation was confirmed")
	}
	res, err := b.d.actOnLink(inv, now)
	if err != nil {
		t.Fatal(err)
	}
	reply := mustParseLink(t, res.Reply)

	// A reply to an invitation another machine made, or none.
	other := newMachine(t)
	newCloudUser(t, other)
	if _, err := other.d.actOnLink(reply, now); err == nil {
		t.Error("a reply was confirmed on a machine that made no invitation it answers")
	}

	// Another key replying under the invitation, after the first was confirmed.
	if _, err := a.d.actOnLink(reply, now); err != nil {
		t.Fatal(err)
	}
	c := newMachine(t)
	newCloudUser(t, c)
	cres, err := c.d.actOnLink(inv, now)
	if err != nil {
		t.Fatal(err)
	}
	second := mustParseLink(t, cres.Reply)
	if ask := a.d.previewLink(second, now); ask.Refused == "" {
		t.Errorf("a second key's reply is asked about: %+v", ask)
	}
	if _, err := a.d.actOnLink(second, now); err == nil {
		t.Error("a second key's reply to one invitation was recorded")
	}

	// A new invitation for Ben, whom the user already has under another key, is refused before any
	// link is made, and a reply naming a taken name with a new key meets the name's rule.
	if _, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now); err == nil {
		t.Error("an invitation was made for a name a colleague holds")
	}
	if err := a.d.cancelLinkInvitation(inv.Invitation); err != nil {
		t.Fatal(err)
	}
	if _, err := a.d.actOnLink(second, now); err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Errorf("a reply to a cancelled invitation: %v", err)
	}
}

// A reply to an invitation the inviting user cancelled is not asked about: its page says plainly that
// the invitation was cancelled and what each of the two can do next, and names the room's page where a
// new invitation is made.
func TestAReplyToACancelledInvitationSaysSoAndWhatToDoNext(t *testing.T) {
	a, b, _, _, room := linkPair(t)
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
	if err != nil {
		t.Fatal(err)
	}
	res, err := b.d.actOnLink(mustParseLink(t, invitation), now)
	if err != nil {
		t.Fatal(err)
	}
	a.use(t)
	if err := a.d.cancelLinkInvitation(mustParseLink(t, invitation).Invitation); err != nil {
		t.Fatal(err)
	}
	ask := a.d.previewLink(mustParseLink(t, res.Reply), now)
	if ask.Ask != "You cancelled this invitation" || strings.Contains(ask.Ask, "?") {
		t.Errorf("the reply's page asks %q, want it to say the invitation was cancelled", ask.Ask)
	}
	for _, want := range []string{"which you cancelled, so it adds nobody", "tell Ben yourself", "make a new invitation for them"} {
		if !strings.Contains(ask.Refused, want) {
			t.Errorf("the reply's page says %q, want %q", ask.Refused, want)
		}
	}
	if ask.RoomName != room.RoomName || ask.RoomPage != a.d.roomPageOf(room.RoomName) || ask.RoomPage == "" {
		t.Errorf("the reply's page names the room %q at %q, want %s's page", ask.RoomName, ask.RoomPage, room.RoomName)
	}
}

// On the link's page, the opener's passkey confirms the link on one of their machines through the
// relay: the machine says what to ask and gives a challenge, and acts only on a confirmation the
// user's passkey signed over the link and that challenge, once (D-404).
func TestALinksPageConfirmsItWithThePasskeyOnTheOpenersMachine(t *testing.T) {
	a, b, _, pb, room := linkPair(t)
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	frag := linkFragment(invitation)
	session := func(cred string) (net.Conn, *bufio.Reader) {
		client, server := net.Pipe()
		t.Cleanup(func() { client.Close() })
		go func() {
			defer server.Close()
			line, _ := json.Marshal(linkOpenLine{Credential: cred, Link: invitation})
			b.d.serveLink(server, bufio.NewReader(server), string(line))
		}()
		return client, bufio.NewReader(client)
	}
	readAnswer := func(r *bufio.Reader) (string, []byte) {
		head, err := r.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		f := strings.Fields(head)
		var n int
		_, _ = fmt.Sscan(f[2], &n)
		body := make([]byte, n)
		if _, err := io.ReadFull(r, body); err != nil {
			t.Fatal(err)
		}
		return f[0], body
	}

	// Another passkey's credential is refused before anything is asked.
	_, r := session("another-credential")
	if status, _ := readAnswer(r); status == "200" {
		t.Error("a page naming another passkey was answered")
	}

	c, r := session(b.d.id.Passkey)
	status, body := readAnswer(r)
	var open linkOpenAnswer
	if status != "200" || json.Unmarshal(body, &open) != nil || open.Challenge == "" || open.Ask.Refused != "" {
		t.Fatalf("the machine answered %s %s", status, body)
	}
	conf := newLinkConfirm(linkKindInvitation, frag, open.Challenge)
	h := conf.Hash()
	signed := pb.assert(t, h[:])
	conf.Assertion = &signed
	raw, _ := json.Marshal(conf)
	if _, err := c.Write(append(raw, '\n')); err != nil {
		t.Fatal(err)
	}
	status, body = readAnswer(r)
	var res linkResult
	if status != "200" || json.Unmarshal(body, &res) != nil || res.Error != "" || res.Reply == "" {
		t.Fatalf("the confirmation was answered %s %s", status, body)
	}
	if b.d.members.VerifiedBy(a.d.id.User) != verifiedByLink {
		t.Error("the passkey's confirmation recorded nothing")
	}

	// The same confirmation sent again, with its challenge spent, is refused.
	if err := b.d.checkLinkConfirm(conf, linkKindInvitation, frag); err == nil {
		t.Error("a confirmation whose challenge was spent was taken again")
	}
	// A confirmation another passkey signed is refused.
	fresh, _ := b.d.makePageChallenge(time.Now().Add(time.Minute))
	forged := newLinkConfirm(linkKindInvitation, frag, fresh)
	fh := forged.Hash()
	other := newSoftPasskey(t).assert(t, fh[:])
	forged.Assertion = &other
	if err := b.d.checkLinkConfirm(forged, linkKindInvitation, frag); err == nil {
		t.Error("a confirmation another passkey signed was taken")
	}
}

// A reply's page names the room's page on the computer that made the invitation, where its user
// cancels the invitation, so that the page can lead there once they decline the reply, which signs and
// sends nothing (D-465, a reply link says when the replier's machine is hosted, and the inviting user is
// told before admitting them).
func TestAReplysPageNamesTheRoomPageWhereItsInvitationIsCancelled(t *testing.T) {
	a, b, _, _, room := linkPair(t)
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
	if err != nil {
		t.Fatal(err)
	}
	res, err := b.d.actOnLink(mustParseLink(t, invitation), now)
	if err != nil {
		t.Fatal(err)
	}
	ask := a.d.previewLink(mustParseLink(t, res.Reply), now)
	if want := "http://" + addr() + "/room/" + room.RoomName; ask.Refused != "" || ask.RoomPage != want {
		t.Errorf("the reply's page names the room's page %q (refused %q), want %q", ask.RoomPage, ask.Refused, want)
	}
}

// What room-invite says after an invitation link names both ways a session of the colleague's comes
// into the room, since the inviting machine cannot tell which they take, and never that they join the
// moment the reply is confirmed (D-466, a session whose user sent the join with an invitation before
// being let in joins the room once let in).
func TestTheInvitationLinksWordsSayHowTheColleaguesSessionJoinsEitherWay(t *testing.T) {
	t.Setenv("COGMER_HOST", "claude")
	got := strings.Join(strings.Fields(linkInvitationNext("Ben", "misty-canyon")), " ")
	for _, want := range []string{"they are let in", "joins once they send a message in the session where they pasted the invitation's join command",
		"or once they send /cogmer:room-join misty-canyon in a session"} {
		if !strings.Contains(got, want) {
			t.Errorf("the words after the link are %q, want %q", got, want)
		}
	}
	if strings.Contains(got, "they join the room") {
		t.Errorf("the words after the link say the colleague joins on confirming: %q", got)
	}
}

// A user new to cogmer who opens an invitation accepts it with the tap that signs their first
// run, and the machine that run made takes that acceptance once, and only from the run that made
// its user's identity (D-404; D-397, a first run's records are signed by one passkey assertion).
func TestAFirstRunAcceptsAnInvitationOnceOnTheMachineItMade(t *testing.T) {
	a, b, _, pb, room := linkPair(t)
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	frag := linkFragment(invitation)
	accept := newLinkConfirm(linkKindInvitation, frag, "")
	first, ok := b.d.firstRunCustody()
	if !ok {
		t.Fatal("the machine holds no custody record a first run signed")
	}
	sign := func(custody [32]byte) LinkConfirm {
		fr := FirstRun{Scheme: firstRunScheme, Custody: HashString(custody), Accepts: HashString(accept.Hash())}
		h := fr.Hash()
		got := pb.assert(t, h[:])
		got.FirstRun = &fr
		c := accept
		c.Assertion = &got
		return c
	}
	if _, err := b.d.takeFirstRunAcceptance(linkAcceptedLine{Link: invitation, Record: sign(sha256.Sum256([]byte("another run")))}, time.Now()); err == nil {
		t.Error("an acceptance signed with another first run was taken")
	}
	signed := sign(first)
	res, err := b.d.takeFirstRunAcceptance(linkAcceptedLine{Link: invitation, Record: signed}, time.Now())
	if err != nil || res.Reply == "" {
		t.Fatalf("the first run's acceptance: %+v %v", res, err)
	}
	if b.d.members.VerifiedBy(a.d.id.User) != verifiedByLink {
		t.Error("the acceptance recorded nothing")
	}
	if _, err := b.d.takeFirstRunAcceptance(linkAcceptedLine{Link: invitation, Record: signed}, time.Now()); err == nil {
		t.Error("the first run's acceptance was taken twice")
	}
}

// Every colleague verified by the words reads as verified by the words, and confirming a link
// from a colleague the words verified leaves that so (D-404).
func TestTheWordsOutrankALink(t *testing.T) {
	a := newMachine(t)
	peer := testUserID(t)
	if err := a.d.members.Allow(peer, "Cai"); err != nil {
		t.Fatal(err)
	}
	if err := a.d.members.MarkVerified(peer); err != nil {
		t.Fatal(err)
	}
	if got := a.d.members.VerifiedBy(peer); got != verifiedByWords {
		t.Fatalf("a colleague the words verified reads as verified by %q", got)
	}
	if err := a.d.members.MarkVerifiedByLink(peer); err != nil {
		t.Fatal(err)
	}
	if got := a.d.members.VerifiedBy(peer); got != verifiedByWords {
		t.Errorf("a link replaced the words' verification with %q", got)
	}
}

// The hash a passkey signs to confirm a link is frozen, so that the link's page and every machine
// compute the same bytes and a later build never changes them (D-404).
func TestTheLinkConfirmationHashesAsFrozen(t *testing.T) {
	for _, c := range []struct {
		r    LinkConfirm
		want string
	}{
		{LinkConfirm{Scheme: 22, Kind: "i", Subject: "p256:A@example.test", LinkHash: "aGFzaA", Challenge: "Y2hhbGxlbmdl", At: 1767000000}, "e333fbabe0a603c54d39f1b047d61f1e2c0171cecb0e9ea217dbc52fc29a1934"},
		{LinkConfirm{Scheme: 22, Kind: "r", Subject: "p256:A@example.test", LinkHash: "aGFzaA"}, "a1ef5d163625fe879ac9b943fb47c149e77451767064396ff4b952c29acde0e7"},
	} {
		got := c.r.Hash()
		if hex.EncodeToString(got[:]) != c.want {
			t.Errorf("%+v hashes to %x, frozen as %s", c.r, got, c.want)
		}
	}
}

// The link's page reads the invitation and reply a daemon made, has the passkey sign with a first run
// only an invitation's acceptance, and asks first the machine a reply names, or the machine that opened
// an invitation's page, in Node (D-404, an invitation link and its reply verify two colleagues over a channel they trust, with no call) (D-466, a session whose user sent the join with an invitation joins the room once let in). It skips without Node.
func TestTheLinksPageReadsALink(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node on PATH")
	}
	a, b, _, _, room := linkPair(t)
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	res, err := b.d.actOnLink(mustParseLink(t, invitation), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	_, _, from := parsePairing(mustParseLink(t, invitation).Peer)
	// The same invitation as a hosted machine of the inviting user's makes it, naming their domain.
	_, domain, _ := splitUserID(a.d.id.User)
	hosted := mustParseLink(t, invitation)
	hosted.HostedBy = domain
	// The invitation the reply's confirmation adds, as the inviting machine makes it, with a challenge
	// that commits to it and one that commits to the same colleague in another room (D-497, the user's
	// tap that makes a change to who reads a room is the approval the change carries).
	reply := mustParseLink(t, res.Reply)
	sender, _, _ := parsePairing(reply.Peer)
	admission := memberChange{Kind: GuestInvite, User: a.d.id.User, Room: room.RoomID, Subject: sender, Lifts: []string{"bGlmdC0y", "bGlmdC0x"}, Nonce: newChangeNonce()}
	elsewhere := admission
	elsewhere.Room = "another-room-" + randomActValue()
	commit := func(c memberChange) string {
		h := c.hash()
		ch, err := a.d.makePageChallengeFor(time.Now().Add(time.Minute), h[:])
		if err != nil {
			t.Fatal(err)
		}
		return ch
	}
	// A challenge that carries only the start of the invitation's hash, as one would that commits to
	// another invitation sharing those bytes.
	h := admission.hash()
	partialHash := append(append([]byte{}, h[:16]...), make([]byte, 16)...)
	partial, err := a.d.makePageChallengeFor(time.Now().Add(time.Minute), partialHash)
	if err != nil {
		t.Fatal(err)
	}
	adm, _ := json.Marshal(map[string]any{"user": admission.User, "lifts": admission.Lifts, "nonce": admission.Nonce,
		"challenge": commit(admission), "elsewhere": commit(elsewhere), "partial": partial})
	cmd := exec.Command(node, "--test", "--test-reporter=tap", "link-confirm.test.mjs")
	cmd.Dir = filepath.Join("..", "..", "web", "sign")
	cmd.Env = append(os.Environ(), "COGMER_TEST_INVITATION="+invitation, "COGMER_TEST_REPLY="+res.Reply,
		"COGMER_TEST_ROOM="+room.RoomName, "COGMER_TEST_FROM="+firstNonEmpty(from, "a colleague"),
		"COGMER_TEST_NAME="+from, "COGMER_TEST_HOSTED_INVITATION="+linkURL(domain, hosted), "COGMER_TEST_HOST="+domain,
		"COGMER_TEST_REPLY_SENDER="+sender, "COGMER_TEST_REPLY_HASH="+linkHashOf(linkFragment(res.Reply)),
		"COGMER_TEST_ADMISSION="+string(adm))
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "# pass 7") {
		t.Fatalf("node --test: %v\n%s", err, out)
	}
}

// No command records a link's confirmation: the only code that acts on a link is the session in
// which the opener's passkey signs it on the link's page and a first run's acceptance, which the
// passkey also signs, and no route lets a command, a page of the daemon's or a cloud session's
// request act on one (D-404, an invitation link and its reply verify two colleagues over a channel they trust, with no call) (D-163, only a person's confirmation of a link records a verification).
func TestNoCommandPathConfirmsALink(t *testing.T) {
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", func(fi os.FileInfo) bool { return !strings.HasSuffix(fi.Name(), "_test.go") }, 0)
	if err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{"serveLink": true, "takeFirstRunAcceptance": true, "actOnConfirmed": true}
	acts := map[string]bool{"actOnConfirmed": true, "acceptInvitation": true, "acceptReply": true}
	for _, pkg := range pkgs {
		for name, f := range pkg.Files {
			for _, decl := range f.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					switch x := n.(type) {
					case *ast.CallExpr:
						if sel, ok := x.Fun.(*ast.SelectorExpr); ok && acts[sel.Sel.Name] && !allowed[fn.Name.Name] {
							t.Errorf("%s: %s acts on a link by calling %s, and only the passkey's confirmation may", name, fn.Name.Name, sel.Sel.Name)
						}
					case *ast.BasicLit:
						if v, err := strconv.Unquote(x.Value); err == nil && (v == "/link/accept" || v == "/self/link") {
							t.Errorf("%s: %s names the route %s, which would act on a link without the passkey", name, fn.Name.Name, v)
						}
					}
					return true
				})
			}
		}
	}
}

// A command given a link opens the link's page among its user's domain's signing pages, where the passkey of that
// domain signs, whatever domain the link came from (D-404).
func TestACommandGivenALinkOpensItsPageOnTheUsersDomain(t *testing.T) {
	a, _, _, _, room := linkPair(t)
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	page, err := linkPageFor("other.test", invitation)
	if err != nil {
		t.Fatal(err)
	}
	if want := "https://sign.other.test/i#" + linkFragment(invitation); page != want {
		t.Errorf("the command opens %s, want %s", page, want)
	}
	if _, err := linkPageFor("other.test", "https://other.test/i#garbage"); err == nil {
		t.Error("a link that is not one was given a page")
	}
}

// A reply names the room of the invitation it answers, and a reply naming another room adds nobody:
// the link's page asks to add the colleague to the room the reply names and signs only for that room,
// so a reply that named another room would otherwise have the tap admit them there (D-497).
func TestAReplyNamingAnotherRoomAddsNobody(t *testing.T) {
	a, b, _, _, room := linkPair(t)
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	res, err := b.d.actOnLink(mustParseLink(t, invitation), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	reply := mustParseLink(t, res.Reply)
	if reply.Room != room.RoomID || reply.RoomName != room.RoomName {
		t.Fatalf("the reply names room %q (%q), not the invitation's", reply.Room, reply.RoomName)
	}
	other, err := a.d.foundRoom(false, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	forged := reply
	forged.Room, forged.RoomName = other.RoomID, other.RoomName
	if ask := a.d.previewLink(forged, time.Now()); ask.Refused == "" {
		t.Fatalf("a reply naming another room was offered for confirming: %+v", ask)
	}
	if _, err := a.d.actOnLink(forged, time.Now()); err == nil {
		t.Fatal("a reply naming another room added its sender")
	}
	if g := a.d.guestList(other.RoomID); g != nil && g.Admitted[mustSender(reply)] {
		t.Fatal("the reply's sender is on the other room's guest list")
	}
}

func mustSender(p linkPayload) string {
	peer, _, _ := parsePairing(p.Peer)
	return peer
}
