package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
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

// makeLinkInvitation makes an invitation to roomID for a colleague the user calls label as the
// signing page's tap does, with the user's test passkey signing the invitation's record, and gives its
// link (D-499, making an invitation link takes the user's passkey, which signs the room the link invites
// to).
func (d *Daemon) makeLinkInvitation(roomID, label string, now time.Time) (string, error) {
	rec, err := d.prepareLinkInvite(roomID, label, false, false, now)
	if err != nil {
		return "", err
	}
	p := testPasskeyOf(d.id.User)
	if p == nil {
		return "", errors.New("no test made a passkey for this machine's user")
	}
	h := rec.Hash()
	a, err := p.assertion(h[:])
	if err != nil {
		return "", err
	}
	rec.Assertion = &a
	return d.makeSignedLinkInvitation(rec)
}

// approveAs has user's test passkey sign the invitation p names or answers, as it stands, as the
// signing page's tap does, for a test that changes what an invitation names and needs the approval to
// hold for the change.
func approveAs(t *testing.T, user string, p *linkPayload) {
	t.Helper()
	h := invitationRecord(user, *p).Hash()
	a := testPasskeyOf(user).assert(t, h[:])
	p.Approval = []string{a.AuthenticatorData, a.ClientDataJSON, a.Signature}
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
	if ask.Ask != "Nobody was added" {
		t.Errorf("the reply's page heads %q, want it to say nobody was added", ask.Ask)
	}
	for _, want := range []string{"You cancelled the invitation to \u201c" + room.RoomName + "\u201d", "let them know yourself", "make a new invitation for them"} {
		if !strings.Contains(ask.Refused, want) {
			t.Errorf("the reply's page says %q, want %q", ask.Refused, want)
		}
	}
	if ask.RoomName != room.RoomName || ask.RoomPage != a.d.roomPageOf(room.RoomName) || ask.RoomPage == "" {
		t.Errorf("the reply's page names the room %q at %q, want %s's page", ask.RoomName, ask.RoomPage, room.RoomName)
	}
}

// An invitation cancelled before its colleague accepted it makes nobody the inviting user's colleague:
// the colleague's machine records the inviting user as verified, since the link reached them from the
// inviting user, but the inviting user's machine neither learns nor verifies the colleague, does not
// let them in, and so refuses any offer of a room from them, which only a verified colleague can make
// (D-404, an invitation link and its reply verify two colleagues over a channel they trust).
func TestACancelledInvitationMakesNobodyTheInvitersColleague(t *testing.T) {
	a, b, _, _, room := linkPair(t)
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.d.cancelLinkInvitation(mustParseLink(t, invitation).Invitation); err != nil {
		t.Fatal(err)
	}
	b.use(t)
	res, err := b.d.actOnLink(mustParseLink(t, invitation), now)
	if err != nil {
		t.Fatal(err)
	}
	a.use(t)
	if _, err := a.d.actOnLink(mustParseLink(t, res.Reply), now); err == nil {
		t.Fatal("a reply to a cancelled invitation was confirmed")
	}
	ben := b.d.id.User
	if a.d.members.Knows(ben) || a.d.members.IsVerified(ben) {
		t.Error("the inviting user's machine recorded the colleague of a cancelled invitation")
	}
	if a.d.members.IsGuest(room.RoomID, ben) {
		t.Error("the colleague of a cancelled invitation was let in to the room")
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
	// The inviting user's host says nothing of the colleague's, so the words name the command in each.
	t.Setenv("COGMER_HOST", "codex")
	got := strings.Join(strings.Fields(linkInvitationNext("Ben", "misty-canyon")), " ")
	for _, want := range []string{"they are let in", "joins once they send a message in the session where they pasted the invitation's join command",
		"or once they send /cogmer:room-join misty-canyon in a Claude Code session or $cogmer room-join misty-canyon in Codex"} {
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
// compute the same bytes and a later build never changes them (D-404). The hashes, and the room's
// commitment, were computed from the layout by a program apart from this code.
func TestTheLinkConfirmationHashesAsFrozen(t *testing.T) {
	if got := roomCommit("room-a", "aGFzaA"); got != "5Gp2MmAsQ1XJhiyLULxGm7UqCvDPNEYpoSvZPrsuwgs" {
		t.Errorf("the room's commitment is %s", got)
	}
	for _, c := range []struct {
		r    LinkConfirm
		want string
	}{
		{LinkConfirm{Scheme: 25, Kind: "i", Subject: "p256:A@example.test", LinkHash: "aGFzaA", RoomHash: "5Gp2MmAsQ1XJhiyLULxGm7UqCvDPNEYpoSvZPrsuwgs", Challenge: "Y2hhbGxlbmdl", At: 1767000000}, "1b9672aabcf66c6b395052cd98fa40bc8d2ecd4538454a2d57e4b9035b8d49f7"},
		{LinkConfirm{Scheme: 25, Kind: "r", Subject: "p256:A@example.test", LinkHash: "aGFzaA", RoomHash: "5Gp2MmAsQ1XJhiyLULxGm7UqCvDPNEYpoSvZPrsuwgs"}, "7faf1b205c23886c86b4d9a50d9e6e795a725092dfad02ad926778f722d5e085"},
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
	a, b, pa, _, room := linkPair(t)
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	res, err := b.d.actOnLink(mustParseLink(t, invitation), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	_, _, from := parsePairing(mustParseLink(t, invitation).Peer)
	// The same invitation as a hosted machine of the inviting user's makes it, carrying the custody
	// record their passkey signed saying the machine is hosted.
	_, domain, _ := splitUserID(a.d.id.User)
	hosted := mustParseLink(t, invitation)
	held := signedTestCustody(t, pa, NewCustody(a.d.id.User, a.d.id.PeerID, hostedMachineName(testDomain), 1, CustodyHosted), a.d.id.private)
	hosted.Runs = &linkRuns{Custody: &held}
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
	// The inviting user's passkey's confirmation of the reply, which the page hands only to a machine of
	// that user (D-499, making an invitation link takes the user's passkey, which signs the room the link
	// invites to).
	conf := newLinkConfirm(linkKindReply, linkFragment(res.Reply), "Yw")
	ca := testPasskeyOf(a.d.id.User).assert(t, func() []byte { h := conf.Hash(); return h[:] }())
	conf.Assertion = &ca
	signed, _ := json.Marshal(map[string]any{"scheme": conf.Scheme, "kind": conf.Kind, "subject": conf.Subject, "linkHash": conf.LinkHash,
		"roomHash": conf.RoomHash, "challenge": conf.Challenge, "at": conf.At, "link": conf.Link, "assertion": ca})
	// The record the inviting machine gives the reply's page for its invitation, with what the signing
	// page showed beside it.
	approved, _ := json.Marshal(linkInvitationsIn(a.d.homeDirectory(), time.Now())[mustParseLink(t, invitation).Invitation].record(a.d.id.User))
	cmd := exec.Command(node, "--test", "--test-reporter=tap", "link-confirm.test.mjs")
	cmd.Dir = filepath.Join("..", "..", "web", "sign")
	cmd.Env = append(os.Environ(), "COGMER_TEST_INVITATION="+invitation, "COGMER_TEST_REPLY="+res.Reply,
		"COGMER_TEST_ROOM="+room.RoomName, "COGMER_TEST_FROM="+firstNonEmpty(from, "a colleague"),
		"COGMER_TEST_NAME="+from, "COGMER_TEST_HOSTED_INVITATION="+linkURL(domain, hosted), "COGMER_TEST_HOST="+domain,
		"COGMER_TEST_REPLY_SENDER="+sender, "COGMER_TEST_REPLY_HASH="+linkHashOf(linkFragment(res.Reply)),
		"COGMER_TEST_ADMISSION="+string(adm), "COGMER_TEST_INVITER="+a.d.id.User, "COGMER_TEST_OTHER="+b.d.id.User,
		"COGMER_TEST_SIGNED="+string(signed), "COGMER_TEST_APPROVED="+string(approved), "COGMER_TEST_REPLY_ROOMHASH="+conf.RoomHash)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "# pass 11\n") {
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

// A reply is taken only as a copy of the invitation the inviting user's passkey approved: one that
// names the invitation's room under the name of another of the user's rooms, or carries an approval
// that does not verify, adds nobody, and an invitation whose room's name was changed after the passkey
// approved it gives the colleague nothing to confirm (D-499, making an invitation link takes the user's
// passkey, which signs the room the link invites to).
func TestAReplyNamingTheInvitationsRoomUnderAnotherRoomsNameAddsNobody(t *testing.T) {
	a, b, _, _, room := linkPair(t)
	other := foundAndSay(t, a, "ANOTHER ROOM")
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(other.RoomID, "Ben", now)
	if err != nil {
		t.Fatal(err)
	}
	inv := mustParseLink(t, invitation)
	if err := inv.approvedBy(a.d.id.User); err != nil {
		t.Fatalf("the invitation's approval does not verify: %v", err)
	}
	renamed := inv
	renamed.RoomName = room.RoomName
	b.use(t)
	if ask := b.d.previewLink(renamed, now); ask.Refused == "" {
		t.Errorf("an invitation whose room's name was changed after the passkey approved it was put to the colleague: %+v", ask)
	}
	res, err := b.d.actOnLink(inv, now)
	if err != nil {
		t.Fatal(err)
	}
	reply := mustParseLink(t, res.Reply)
	if reply.Shown != inv.Shown || reply.Made != inv.Made || strings.Join(reply.Approval, " ") != strings.Join(inv.Approval, " ") {
		t.Fatalf("the reply does not copy the invitation's approval: %+v", reply)
	}
	a.use(t)
	if ask := a.d.previewReply(reply, now); ask.Refused != "" {
		t.Fatalf("the genuine reply was refused: %+v", ask)
	}
	swapped := reply
	swapped.RoomName = room.RoomName
	forged := reply
	forged.Approval = append([]string{}, reply.Approval...)
	forged.Approval[2] = inv.Approval[0]
	for why, p := range map[string]linkPayload{"names the room under another room's name": swapped, "carries an approval that does not verify": forged} {
		if ask := a.d.previewReply(p, now); ask.Refused == "" {
			t.Errorf("a reply that %s was put to the user: %+v", why, ask)
		}
		if _, ok := a.d.admissionFor(p, now); ok {
			t.Errorf("a reply that %s was given an invitation to commit to", why)
		}
	}
}

// The passkey's approval makes the invitation it names once, and only an approval over the record the
// machine prepared, signed by its user's passkey, makes one (D-499, making an invitation link takes the
// user's passkey, which signs the room the link invites to).
func TestOnlyThePasskeysApprovalOfThePreparedInvitationMakesALinkAndOnce(t *testing.T) {
	a, _, _, pb, room := linkPair(t)
	a.use(t)
	waiting := func() int { made, _ := a.d.linksWaiting(time.Now()); return len(made) }
	sign := func(rec LinkInvite, p *softPasskey) LinkInvite {
		h := rec.Hash()
		as := p.assert(t, h[:])
		rec.Assertion = &as
		return rec
	}
	prepared, err := a.d.prepareLinkInvite(room.RoomID, "Ben", false, false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ahead, err := a.d.prepareLinkInvite(room.RoomID, "Ben", false, false, time.Now().Add(1000*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	renamed := sign(prepared, testPasskeyOf(a.d.id.User))
	renamed.RoomName = "another-room"
	relabelled := sign(prepared, testPasskeyOf(a.d.id.User))
	relabelled.Label = "Mallory"
	for why, rec := range map[string]LinkInvite{
		"an approval of another room's name": renamed,
		"another name beside the approval":   relabelled,
		"another user's passkey":             sign(prepared, pb),
		"no approval":                        prepared,
		"an approval dated far ahead":        sign(ahead, testPasskeyOf(a.d.id.User)),
	} {
		if u, err := a.d.makeSignedLinkInvitation(rec); err == nil || waiting() != 0 {
			t.Errorf("%s made the link %q", why, u)
		}
	}
	signed := sign(prepared, testPasskeyOf(a.d.id.User))
	if u, err := a.d.makeSignedLinkInvitation(signed); err != nil || !isLinkArg(u, linkKindInvitation) || waiting() != 1 {
		t.Fatalf("the passkey's approval made %q (%v), %d waiting", u, err, waiting())
	}
	if u, err := a.d.makeSignedLinkInvitation(signed); err == nil || waiting() != 1 {
		t.Errorf("the same approval made a second link %q", u)
	}
}

// An invitation opened by someone already in its room who verified its sender says so and gives no
// reply; one opened by someone removed from the room, or by someone in it through a chain, asks as usual,
// with a note, since only the inviter's confirmation decides whether it puts them back.
func TestAnInvitationSaysWhatIsTrueOfAMemberAndOfSomeoneRemoved(t *testing.T) {
	a, _, _, _, room := linkPair(t)
	p := linkPayload{Room: room.RoomID, RoomName: room.RoomName, Made: time.Now().Unix()}
	var st *errInvitationStanding
	if err := standingRefusal(roomStanding{In: true, Member: true}, p, "Tara"); !errors.As(err, &st) || st.heading != "You are already in "+room.RoomName ||
		!strings.Contains(st.why, "nothing to accept") {
		t.Fatalf("a member's invitation reads %v", err)
	}
	for _, s := range []roomStanding{{Removed: true, RemovedBy: "Tara"}, {In: true}, {}} {
		if err := standingRefusal(s, p, "Tara"); err != nil {
			t.Fatalf("an invitation opened with standing %+v is refused: %v", s, err)
		}
	}
	// The inviting user is a member of their own room, so their machine reads them as one.
	if !a.d.standingIn(room.RoomID, a.d.id.User).In {
		t.Fatal("the room's founder does not stand as a member of it")
	}
}

// A reply in which the copy of the inviting machine's key was changed on the way reads as not matching
// the invitation it answers, and adds nobody, as a reply changed in any other part its sender copied does.
func TestAReplyWithTheInvitingMachineChangedAddsNobody(t *testing.T) {
	a, b, _, _, room := linkPair(t)
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Dev", now)
	if err != nil {
		t.Fatal(err)
	}
	res, err := b.d.actOnLink(mustParseLink(t, invitation), now)
	if err != nil || res.Reply == "" {
		t.Fatalf("the colleague's confirmation: %+v %v", res, err)
	}
	reply := mustParseLink(t, res.Reply)
	if ask := a.d.previewLink(reply, now); ask.Refused != "" {
		t.Fatalf("the reply as sent is refused: %+v", ask)
	}
	changed := reply
	changed.Machine = b.d.id.PeerID
	ask := a.d.previewLink(changed, now)
	if ask.Ask != nobodyAdded || !strings.Contains(ask.Refused, "doesn’t match the invitation") {
		t.Fatalf("a reply naming another machine is asked %+v", ask)
	}
	if _, err := a.d.actOnLink(changed, now); err == nil {
		t.Fatal("a reply naming another machine added the colleague")
	}
}

// A reply the inviting user confirmed already, opened again, says the colleague was added and asks
// nothing, rather than asking to add them again.
func TestAConfirmedReplyOpenedAgainSaysTheColleagueWasAdded(t *testing.T) {
	a, b, _, _, room := linkPair(t)
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Dev", now)
	if err != nil {
		t.Fatal(err)
	}
	res, err := b.d.actOnLink(mustParseLink(t, invitation), now)
	if err != nil {
		t.Fatal(err)
	}
	reply := mustParseLink(t, res.Reply)
	if _, err := a.d.actOnLink(reply, now); err != nil {
		t.Fatal(err)
	}
	ask := a.d.previewLink(reply, now)
	if !ask.Done || ask.Ask != "Nothing to confirm" || !strings.Contains(ask.Refused, "You added Dev to \u201c"+room.RoomName+"\u201d with this reply") {
		t.Fatalf("the confirmed reply, opened again, is asked %+v", ask)
	}
}

// The room status lists the invitations by link to the session's room that wait for a reply, so that a
// session asked which invitations are open answers from it, and says when none is open.
func TestTheRoomStatusListsTheRoomsOpenInvitations(t *testing.T) {
	r := Room{RoomID: "r1", RoomName: "solar-wildwood"}
	var b strings.Builder
	renderOpenInvitations(&b, r, []linkWaiting{{Room: "r1", For: "Pia"}, {Room: "r2", For: "Zoe"}, {Room: "r1", For: "Kit"}})
	if got := b.String(); !strings.Contains(got, `waiting for a reply: "Kit", "Pia".`) || strings.Contains(got, "Zoe") || !strings.Contains(got, "room-cancel-invite") {
		t.Errorf("the room status says %q", got)
	}
	b.Reset()
	renderOpenInvitations(&b, r, []linkWaiting{{Room: "r2", For: "Zoe"}})
	if got := b.String(); !strings.Contains(got, "No invitation by link to solar-wildwood made on this machine is open.") {
		t.Errorf("the room status with none open says %q", got)
	}
}

// An invitation for a name the user already calls a colleague by says that colleague is in the room
// when they are, rather than telling the user how to invite them, and otherwise says how to invite them
// without a link.
func TestAnInvitationForAColleagueInTheRoomSaysTheyAreAlreadyThere(t *testing.T) {
	a, _, _, _, room := linkPair(t)
	a.use(t)
	in, out := newTestUser(t), newTestUser(t)
	if err := a.d.members.Allow(in.id, "Cal"); err != nil {
		t.Fatal(err)
	}
	if err := a.d.members.Allow(out.id, "Dee"); err != nil {
		t.Fatal(err)
	}
	if err := a.d.InviteUser(room.RoomID, in.id); err != nil {
		t.Fatal(err)
	}
	for _, fromPage := range []bool{false, true} {
		_, err := a.d.prepareLinkInvite(room.RoomID, "Cal", false, fromPage, time.Now())
		if err == nil || !strings.Contains(err.Error(), "Cal is already in "+room.RoomName) || strings.Contains(err.Error(), "already call") {
			t.Errorf("from a page %v: an invitation for a colleague in the room says %v", fromPage, err)
		}
		_, err = a.d.prepareLinkInvite(room.RoomID, "Dee", false, fromPage, time.Now())
		if err == nil || !strings.Contains(err.Error(), "you already call a colleague Dee") {
			t.Errorf("from a page %v: an invitation for a colleague outside the room says %v", fromPage, err)
		}
	}
}
