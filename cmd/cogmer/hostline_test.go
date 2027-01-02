package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The line shown of a newcomer's machine before they are admitted is "Hosted by" the operator's domain
// for a machine whose operator's certificates verify and count now, "Self-hosted" for one their passkey
// says runs on a computer they control, and "Host unknown" when no record is carried and for one their
// passkey says is hosted with no certificate, which every colleague's daemon refuses, though the user's
// own domain is kept for the room's pages (D-506, a colleague is shown where a newcomer's machine runs
// before admitting them; D-412, a hosted machine with no operator's certificate is refused).
func TestTheHostLineSaysWhereANewcomersMachineRuns(t *testing.T) {
	now := time.Now()
	m := newMachine(t).d.members
	f := newHostedFixture(t, now.Add(-time.Hour), now.Add(24*time.Hour))
	user := f.user.id()
	controlled := signedTestCustody(t, f.user.p.key, NewCustody(user, f.machine.id, "laptop", 1, CustodyControlled), f.machine.priv)
	for _, c := range []struct {
		name     string
		runs     *linkRuns
		want     string
		hostedBy string
		pair     bool
	}{
		{"certified by its operator", &linkRuns{Custody: f.chain.Custody, Hosting: f.chain.Hosting}, "Hosted by " + testDomain, testDomain, true},
		{"certified, though the passkey says the user controls it", &linkRuns{Custody: &controlled, Hosting: f.chain.Hosting}, "Hosted by " + testDomain, testDomain, true},
		{"hosted by the passkey's word alone", &linkRuns{Custody: f.chain.Custody}, "Host unknown", testDomain, false},
		{"on a computer the user controls", &linkRuns{Custody: &controlled}, "Self-hosted", "", false},
		{"no records", nil, "Host unknown", "", false},
		{"no custody record", &linkRuns{Hosting: f.chain.Hosting}, "Host unknown", "", false},
	} {
		line, hostedBy, pair := m.hostLine(user, c.runs, now)
		if line != c.want || hostedBy != c.hostedBy || (pair != nil) != c.pair {
			t.Errorf("%s: the line is %q, hosted by %q, certificates kept %v; want %q, %q, %v", c.name, line, hostedBy, pair != nil, c.want, c.hostedBy, c.pair)
		}
	}
}

// A carried operator's certificate the root did not sign, a machine certificate the operator's key did
// not sign, one whose operator the root revoked or whose period has ended, and a custody record the
// newcomer's passkey or machine did not sign are each shown as "Host unknown", never as hosted or
// self-hosted (D-506, a colleague is shown where a newcomer's machine runs before admitting them).
func TestAForgedOrUncountedRecordShowsHostUnknown(t *testing.T) {
	now := time.Now()
	m := newMachine(t).d.members
	f := newHostedFixture(t, now.Add(-time.Hour), now.Add(24*time.Hour))
	user := f.user.id()
	controlled := signedTestCustody(t, f.user.p.key, NewCustody(user, f.machine.id, "laptop", 1, CustodyControlled), f.machine.priv)

	forgedOp := *f.chain.Hosting
	forgedOp.Operator = signOperator(t, newSoftRoot(t), testDomain, f.opKey, now.Add(-time.Hour), now.Add(24*time.Hour))

	forgedMachine := *f.chain.Hosting
	impostor := stateKeyFrom("operator/impostor")
	forgedMachine.Machine = CertifyHosted(impostor.priv, testDomain, user, f.machine.pub, "k3x9q."+testDomain)

	ended := *f.chain.Hosting
	ended.Operator = signOperator(t, f.root, testDomain, f.opKey, now.Add(-48*time.Hour), now.Add(-time.Hour))

	stranger := newPasskeyUser(t, "stranger")
	byStranger := signedTestCustody(t, stranger.key, NewCustody(user, f.machine.id, "laptop", 1, CustodyControlled), f.machine.priv)
	unsignedByMachine := controlled
	unsignedByMachine.Signature = ""
	other := stateKeyFrom("hosted-user/other")
	byOtherMachine := signedTestCustody(t, f.user.p.key, NewCustody(user, f.machine.id, "laptop", 1, CustodyControlled), other.priv)

	for _, c := range []struct {
		name string
		user string
		runs *linkRuns
	}{
		{"an operator certificate the root did not sign", user, &linkRuns{Custody: &controlled, Hosting: &forgedOp}},
		{"a machine certificate another key signed", user, &linkRuns{Custody: &controlled, Hosting: &forgedMachine}},
		{"an operator certificate whose period ended", user, &linkRuns{Custody: f.chain.Custody, Hosting: &ended}},
		{"a custody record another passkey signed", user, &linkRuns{Custody: &byStranger}},
		{"a custody record its machine did not sign", user, &linkRuns{Custody: &unsignedByMachine}},
		{"a custody record another machine signed", user, &linkRuns{Custody: &byOtherMachine}},
		{"records of another user's machine", stranger.id(t), &linkRuns{Custody: &controlled}},
	} {
		if line, hostedBy, pair := m.hostLine(c.user, c.runs, now); line != hostUnknown || hostedBy != "" || pair != nil {
			t.Errorf("%s: the line is %q, hosted by %q, certificates kept %v; want %q and nothing kept", c.name, line, hostedBy, pair != nil, hostUnknown)
		}
	}

	// An operator the root revoked counts for nothing.
	if _, err := m.HoldRevocations(signRevocations(t, f.root, 1, f.opKey.id)); err != nil {
		t.Fatal(err)
	}
	if line, _, _ := m.hostLine(user, &linkRuns{Custody: f.chain.Custody, Hosting: f.chain.Hosting}, now); line != hostUnknown {
		t.Errorf("a machine of a revoked operator shows %q, want %q", line, hostUnknown)
	}
}

// Every way an invitation link is made, from the room's page, by a command the user typed, and by a
// session the user's message did not ask, leads to a reply whose confirmation shows the line before the
// passkey's tap, on a computer and on a hosted machine alike, and the command given the reply prints the
// same line for the session to tell its user; a reply whose records were altered shows "Host unknown"
// (D-506, a colleague is shown where a newcomer's machine runs before admitting them).
func TestEveryRouteToAdmissionByLinkShowsTheLine(t *testing.T) {
	for _, hostedInviter := range []bool{false, true} {
		for _, route := range []struct {
			name              string
			unasked, fromPage bool
		}{{"the room's page", false, true}, {"a command the user typed", false, false}, {"a session's own request", true, false}} {
			t.Run(route.name, func(t *testing.T) {
				a, b, pa, _, room := linkPair(t)
				if hostedInviter {
					// The inviting machine is hosted: its user's passkey says so, and it runs under its
					// operator's hosting file, as a machine whose page is the hosted page does.
					c := signedTestCustody(t, pa, NewCustody(a.d.id.User, a.d.id.PeerID, hostedMachineName(testDomain), 1, CustodyHosted), a.d.id.private)
					a.d.id.Chain.Custody = &c
					if err := os.WriteFile(filepath.Join(a.d.homeDirectory(), hostingFile), []byte("{}"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				now := time.Now()
				rec, err := a.d.prepareLinkInvite(room.RoomID, "Ben", route.unasked, route.fromPage, now)
				if err != nil {
					t.Fatal(err)
				}
				h := rec.Hash()
				sig := pa.assert(t, h[:])
				rec.Assertion = &sig
				invitation, err := a.d.makeSignedLinkInvitation(rec)
				if err != nil {
					t.Fatal(err)
				}
				res, err := b.d.actOnLink(mustParseLink(t, invitation), now)
				if err != nil {
					t.Fatal(err)
				}
				a.use(t)
				reply := mustParseLink(t, res.Reply)
				if got := a.d.previewLink(reply, now).Host; got != hostSelf {
					t.Errorf("confirming the reply shows %q, want %q", got, hostSelf)
				}
				if got := a.d.members.replyHostLine(res.Reply, now); got != hostSelf {
					t.Errorf("the command given the reply prints %q, want %q", got, hostSelf)
				}
				altered := reply
				c := *reply.Runs.Custody
				c.Where = CustodyHosted
				altered.Runs = &linkRuns{Custody: &c}
				if got := a.d.previewLink(altered, now).Host; got != hostUnknown {
					t.Errorf("confirming a reply whose custody record was altered shows %q, want %q", got, hostUnknown)
				}
			})
		}
	}
}

// Inviting a colleague the user knows, which needs no link, shows the line of where the colleague's
// machine runs on the card before the passkey, on the signing page's record, under the digest of what
// that page shows, and in what the session is told once they are added (D-506, a colleague is shown where
// a newcomer's machine runs before admitting them).
func TestInvitingAKnownColleagueShowsTheLine(t *testing.T) {
	now := time.Now()
	a := newMachine(t)
	newCloudUser(t, a)
	room := foundAndSay(t, a, "FROM THE INVITER")
	f := newHostedFixture(t, now.Add(-time.Hour), now.Add(24*time.Hour))
	user := f.user.id()
	if got := a.d.members.colleagueHostLine(user, now); got != hostUnknown {
		t.Errorf("a colleague of whose machines nothing is kept shows %q, want %q", got, hostUnknown)
	}
	if err := a.d.members.StoreChain(f.chain); err != nil {
		t.Fatal(err)
	}
	want := "Hosted by " + testDomain
	act := &pendingAct{ID: "x", Req: actRequest{Act: actInvite, RoomID: room.RoomID, Peer: user, Asked: true}, Salt: "c2FsdA"}
	if got := a.d.cardFor(act).Host; got != want {
		t.Errorf("the card shows %q, want %q", got, want)
	}
	rec := a.d.approvalRecord(act)
	if rec.Host != want {
		t.Errorf("the signing page's record shows %q, want %q", rec.Host, want)
	}
	other := rec
	other.Host = hostSelf
	if other.shownDigest() == rec.Shown {
		t.Error("the digest of what the signing page shows does not cover the line")
	}
	if (memberProof{Act: &rec}).bare().Act.Host != "" {
		t.Error("an event that carries the approval carries the line")
	}

	// A colleague whose only machine their passkey says runs on a computer they control.
	g := newPasskeyUser(t, "self-hoster")
	box := stateKeyFrom("self-hoster/laptop")
	cust := signedTestCustody(t, g.key, NewCustody(g.id(t), box.id, "laptop", 1, CustodyControlled), box.priv)
	if err := a.d.members.StoreChain(Chain{Stamp: testStamp(t, g.id(t)), Custody: &cust}); err != nil {
		t.Fatal(err)
	}
	if got := a.d.members.colleagueHostLine(g.id(t), now); got != hostSelf {
		t.Errorf("a colleague on a computer they control shows %q, want %q", got, hostSelf)
	}

	// A colleague whose only machine their passkey says is hosted, with no operator's certificate kept,
	// is shown as unknown, since every colleague's daemon refuses that machine (D-412).
	h := newPasskeyUser(t, "uncertified")
	hbox := stateKeyFrom("uncertified/box")
	hcust := signedTestCustody(t, h.key, NewCustody(h.id(t), hbox.id, hostedMachineName(testDomain), 1, CustodyHosted), hbox.priv)
	if err := a.d.members.StoreChain(Chain{Stamp: testStamp(t, h.id(t)), Custody: &hcust}); err != nil {
		t.Fatal(err)
	}
	if got := a.d.members.colleagueHostLine(h.id(t), now); got != hostUnknown {
		t.Errorf("a colleague hosted by their passkey's word alone shows %q, want %q", got, hostUnknown)
	}
}

// The page that makes a new user's identity with an invitation carried in shows, before its tap, the
// line the machine verified from the invitation's records, and "Host unknown" for an invitation whose
// record was altered (D-469, an invitation link says when the inviting user's machine is hosted, and the
// colleague is told before accepting).
func TestTheIdentityPageShowsTheLineOfACarriedInvitation(t *testing.T) {
	a, b, _, _, room := linkPair(t)
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	p := mustParseLink(t, invitation)
	c := *p.Runs.Custody
	c.Where = CustodyHosted
	p.Runs = &linkRuns{Custody: &c}
	_, domain, _ := splitUserID(a.d.id.User)
	for _, l := range []struct{ link, want string }{{invitation, hostSelf}, {linkURL(domain, p), hostUnknown}} {
		if err := b.d.savePendingCommand(pendingCommand{Intent: taskIntent{Op: "join", Session: "s1", Host: "claude", Args: []string{l.link}}, Asked: time.Now()}); err != nil {
			t.Fatal(err)
		}
		if v := b.d.pendingView(); v == nil || v.Host != l.want {
			t.Errorf("the identity page's kept invitation shows %+v, want the line %q", v, l.want)
		}
	}
}

// The approval of inviting a known colleague completes when what this machine keeps of where the
// colleague's machine runs changes between the signing page's opening and the passkey's answer: the
// record checked is the one the signing page showed and the passkey signed, not one made again.
func TestAnInvitationApprovedWhileTheColleaguesHostLineChangesCompletes(t *testing.T) {
	now := time.Now()
	a := newMachine(t)
	p := newSoftPasskey(t)
	makePasskeyUser(t, a, p)
	room, err := a.d.foundRoom(false, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	f := newHostedFixture(t, now.Add(-time.Hour), now.Add(24*time.Hour))
	user := f.user.id()
	if err := a.d.members.Allow(user, "bob"); err != nil {
		t.Fatal(err)
	}
	if err := a.d.members.MarkVerified(user); err != nil {
		t.Fatal(err)
	}
	req := actRequest{Act: actInvite, RoomID: room.RoomID, Peer: user, Asked: true, FromPage: true}
	var asked struct{ ID string }
	a.local(t, "/act/ask", req, &asked)
	var page passkeyPage
	a.local(t, "/act/approve", map[string]string{"id": asked.ID}, &page)
	if got := a.d.members.colleagueHostLine(user, now); got != hostUnknown {
		t.Fatalf("before the chain arrives the colleague shows %q, want %q", got, hostUnknown)
	}
	// The colleague's chain arrives while the signing page is open, which changes their line.
	if err := a.d.members.StoreChain(f.chain); err != nil {
		t.Fatal(err)
	}
	var done actResult
	a.localSign(t, p, "Y3JlZA", page, &done)
	if done.Status != "act" {
		t.Fatalf("the approval answered %+v", done)
	}
}

// hostNewcomer makes b's machine one its user's passkey says is hosted, as a new hosted machine's
// first run does, with no operator's certificate yet, and gives a function that has the operator put
// the machine's certificates in its state directory, as the account service has the host agent do once
// the hosted page's claim reaches it.
func hostNewcomer(t *testing.T, b *machine, pb *softPasskey) (certify func()) {
	t.Helper()
	op := newTestOperator(t)
	c := signedTestCustody(t, pb, NewCustody(b.d.id.User, b.d.id.PeerID, hostedMachineName(testDomain), 1, CustodyHosted), b.d.id.private)
	b.d.id.Chain.Custody = &c
	return func() {
		pub, err := PublicFromPeerID(b.d.id.PeerID)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(Hosting{Operator: op.cert, Machine: CertifyHosted(op.key.priv, testDomain, b.d.id.User, pub, "k3x9q."+testDomain)})
		if err := os.MkdirAll(b.d.homeDirectory(), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(b.d.homeDirectory(), hostingFile), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// A new hosted user who signs up from an invitation accepts it moments after the operator writes their
// machine's certificates, before the machine's own periodic read of them, and the reply carries them,
// so that the inviting user reads "Hosted by" the operator before admitting them (D-506, a colleague is
// shown where a newcomer's machine runs before admitting them).
func TestAReplyMadeJustAfterTheOperatorCertifiesTheMachineCarriesItsCertificates(t *testing.T) {
	a, b, _, pb, room := linkPair(t)
	certify := hostNewcomer(t, b, pb)
	certify()
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Dana", now)
	if err != nil {
		t.Fatal(err)
	}
	b.use(t)
	res, err := b.d.actOnLink(mustParseLink(t, invitation), now)
	if err != nil {
		t.Fatal(err)
	}
	a.use(t)
	if got, want := a.d.previewLink(mustParseLink(t, res.Reply), now).Host, hostedByLine(testDomain); got != want {
		t.Errorf("confirming the reply shows %q, want %q", got, want)
	}
}

// A reply made before the operator's certificates reach a new hosted machine is given again, on the
// accepted invitation's page, carrying them once they have, so that the reply the user sends shows the
// inviting user "Hosted by" the operator (D-506, a colleague is shown where a newcomer's machine runs
// before admitting them).
func TestAnAcceptedInvitationsReplyCarriesCertificatesThatArriveAfterIt(t *testing.T) {
	a, b, _, pb, room := linkPair(t)
	certify := hostNewcomer(t, b, pb)
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Dana", now)
	if err != nil {
		t.Fatal(err)
	}
	b.use(t)
	p := mustParseLink(t, invitation)
	first, err := b.d.actOnLink(p, now)
	if err != nil {
		t.Fatal(err)
	}
	a.use(t)
	if got := a.d.previewLink(mustParseLink(t, first.Reply), now).Host; got != hostUnknown {
		t.Fatalf("a reply made before the certificates shows %q, want %q", got, hostUnknown)
	}
	certify()
	b.use(t)
	again, ok := b.d.acceptedLink(p, now)
	if !ok {
		t.Fatal("the accepted invitation's page does not give the reply again")
	}
	a.use(t)
	if got, want := a.d.previewLink(mustParseLink(t, again.Reply), now).Host, hostedByLine(testDomain); got != want {
		t.Errorf("the reply given again shows %q, want %q", got, want)
	}
}
