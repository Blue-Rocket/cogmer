package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// One tap approves a cloud task and signs in the browser that approves it (D-460, one passkey tap
// approves a cloud task and signs in the browser that approves it).

// approvalTask is a cloud task waiting for its user's passkey, with a create the user typed, serving
// its page through a test relay at base; the domain's copy of chains names the user of laptop a
// under the credential the page sends.
func approvalTask(t *testing.T) (a, c *machine, p *softPasskey, base string) {
	t.Helper()
	a = newMachine(t)
	p = newCloudUser(t, a)
	c = pendingTask(t)
	user := a.d.id.User
	realLookup, realRun := taskLookup, runTaskCommand
	t.Cleanup(func() { taskLookup, runTaskCommand = realLookup, realRun })
	taskLookup = func(_ *Daemon, cred string) ([]filedChain, error) {
		if cred != "the-credential" {
			return nil, errNoFiling
		}
		return []filedChain{{User: user, Stamp: a.d.id.Chain.Stamp}}, nil
	}
	runTaskCommand = func(taskIntent, []string) (string, error) { return "created", nil }
	var res taskIntentResponse
	c.local(t, "/task/intent", taskIntentRequest{Intent: taskIntent{Op: "create", Session: "the-session", Host: "claude"}}, &res)
	if res.Error != "" {
		t.Fatalf("the command was answered %+v", res)
	}
	_, _, base = useTestRelay(t)
	l := listenRelay(base, c.d.id.private, true)
	t.Cleanup(func() { _ = l.Close() })
	c.d.viewKey = l.key
	go c.d.ServeView(l.View())
	select {
	case <-l.first:
	case <-time.After(5 * time.Second):
		t.Fatal("the task did not register with the relay")
	}
	return a, c, p, base
}

// askedApproval is what a page that holds only the link is told a waiting task asks of the passkey.
func askedApproval(t *testing.T, page *pageSession) taskAsk {
	t.Helper()
	status, body := page.get("/task")
	var ask taskAsk
	if status != "200" || json.Unmarshal(body, &ask) != nil || ask.Record == nil {
		t.Fatalf("the task's page was answered %s %s", status, body)
	}
	return ask
}

// approvalFor is the page's approval of the certificate rec with the sign-in in, as passkey p signs
// it: one assertion over the approval record that names the hash of each.
func approvalFor(t *testing.T, p *softPasskey, rec CloudTask, in CloudSignIn) CloudTask {
	t.Helper()
	ap := TaskApproval{Scheme: taskApprovalScheme, Task: HashString(rec.Hash()), SignIn: HashString(in.Hash())}
	h := ap.Hash()
	a := p.assert(t, h[:])
	a.Approval = &ap
	rec.Assertion = &a
	return rec
}

// The page of a task that waits for its user is given, with the certificate to sign, a challenge for
// the sign-in of the browser that approves it, though the task has no user to issue a sign-in's own
// challenge for. One assertion over the approval record makes the task speak for the user, admits the
// browser's key and signs that connection in, so that it reads the task's rooms with no second tap; a
// later connection from that browser signs in with its key, and the user's laptop takes the task's
// chain, whose approval record it checks with the certificate.
func TestOneTapApprovesACloudTaskAndSignsInTheBrowserThatApprovesIt(t *testing.T) {
	a, c, p, base := approvalTask(t)
	page := openCloudPage(t, c, base)
	if status, _ := page.get("/signin/challenge"); status != "409" {
		t.Errorf("a task with no user gave a sign-in of its own a challenge: %s", status)
	}
	ask := askedApproval(t, page)
	if ask.SignInChallenge == "" {
		t.Fatalf("the task gave no challenge for the approving browser's sign-in: %+v", ask)
	}
	if again := askedApproval(t, openCloudPage(t, c, base)); again.SignInChallenge != ask.SignInChallenge {
		t.Errorf("the task gave another connection another challenge, %q not %q", again.SignInChallenge, ask.SignInChallenge)
	}
	key := newPageKey(t)
	in := CloudSignIn{Scheme: cloudSignInScheme, Session: c.d.id.PeerID, Page: cloudPageAddress(c.d.domain()), PageKey: key.public(), Challenge: ask.SignInChallenge}
	rec := approvalFor(t, p, *ask.Record, in)
	status, body := page.postJSON("/task/signed", taskSigned{Record: rec, Credential: "the-credential", SignIn: &in, Proof: key.proof(t, page.hash)})
	var reply taskSignedReply
	if status != "200" || json.Unmarshal(body, &reply) != nil || reply.User != a.d.id.User || !reply.SignedIn {
		t.Fatalf("the task was answered %s %s", status, body)
	}
	if status, body := page.get("/rooms"); status != "200" {
		t.Errorf("the connection that approved the task read no rooms: %s %s", status, body)
	}
	later := openCloudPage(t, c, base)
	if status, body := later.postJSON("/signin/key", viewKeyLine{Key: key.public(), Proof: key.proof(t, later.hash)}); status != "200" {
		t.Errorf("the approving browser signed a later connection in with its key and was answered %s %s", status, body)
	}
	if err := c.d.checkApprovalSignIn(rec, &in, key.proof(t, page.hash), page.hash); err == nil || !strings.Contains(err.Error(), "not waiting") {
		t.Errorf("the sign-in's challenge was taken again after the approval spent it: %v", err)
	}
	c.d.mu.Lock()
	id := *c.d.id
	c.d.mu.Unlock()
	if strings.Contains(mustJSON(t, id.Chain), key.public()) {
		t.Error("the task's chain carries the browser's key")
	}
	if _, err := a.d.members.checkLiveChain(id.User, id.PeerID, *id.Chain, time.Now()); err != nil {
		t.Errorf("the user's laptop refused the task an approval record certified: %v", err)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A task takes no approval whose sign-in does not hold, and signs no connection in for one: a sign-in
// the approval record does not name, an approval record that names another certificate, a challenge
// the task did not give, a sign-in for another session or another page, a browser key's proof over
// another connection's handshake, an approval whose sign-in the page did not send, and a sign-in with
// no approval record to name it. None of them spends the challenge, which the next good approval
// takes, and once taken it is not taken again.
func TestATaskTakesNoApprovalWhoseSignInDoesNotHold(t *testing.T) {
	_, c, p, base := approvalTask(t)
	page := openCloudPage(t, c, base)
	other := openCloudPage(t, c, base)
	ask := askedApproval(t, page)
	key := newPageKey(t)
	good := CloudSignIn{Scheme: cloudSignInScheme, Session: c.d.id.PeerID, Page: cloudPageAddress(c.d.domain()), PageKey: key.public(), Challenge: ask.SignInChallenge}
	with := func(f func(*CloudSignIn)) CloudSignIn { in := good; f(&in); return in }
	otherTask := *ask.Record
	otherTask.Expires = time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	plain := *ask.Record
	h := plain.Hash()
	asserted := p.assert(t, h[:])
	plain.Assertion = &asserted
	stranger := stateKeyFrom("not-this-task")
	for name, s := range map[string]taskSigned{
		"a sign-in the approval does not name": func() taskSigned {
			swapped := newPageKey(t)
			return taskSigned{Record: approvalFor(t, p, *ask.Record, good),
				SignIn: ptr(with(func(in *CloudSignIn) { in.PageKey = swapped.public() })), Proof: swapped.proof(t, page.hash)}
		}(),
		"an approval naming another certificate": {Record: func() CloudTask {
			r := approvalFor(t, p, otherTask, good)
			r.Expires = ask.Record.Expires
			return r
		}(), SignIn: &good, Proof: key.proof(t, page.hash)},
		"a challenge the task did not give": func() taskSigned {
			in := with(func(in *CloudSignIn) { in.Challenge = b64Strict.EncodeToString(make([]byte, approvalChallengeSize)) })
			return taskSigned{Record: approvalFor(t, p, *ask.Record, in), SignIn: &in, Proof: key.proof(t, page.hash)}
		}(),
		"a sign-in for another session": func() taskSigned {
			in := with(func(in *CloudSignIn) { in.Session = stranger.id })
			return taskSigned{Record: approvalFor(t, p, *ask.Record, in), SignIn: &in, Proof: key.proof(t, page.hash)}
		}(),
		"a sign-in for another page": func() taskSigned {
			in := with(func(in *CloudSignIn) { in.Page = "https://abc." + c.d.domain() })
			return taskSigned{Record: approvalFor(t, p, *ask.Record, in), SignIn: &in, Proof: key.proof(t, page.hash)}
		}(),
		"a proof over another connection's handshake": {Record: approvalFor(t, p, *ask.Record, good), SignIn: &good, Proof: key.proof(t, other.hash)},
		"an approval whose sign-in was not sent":      {Record: approvalFor(t, p, *ask.Record, good)},
		"a sign-in with no approval record":           {Record: plain, SignIn: &good, Proof: key.proof(t, page.hash)},
	} {
		s.Credential = "the-credential"
		if status, body := page.postJSON("/task/signed", s); status == "200" {
			t.Errorf("%s was taken: %s", name, body)
		}
		if c.d.id.HasUser() {
			t.Fatalf("%s made the task speak for its user", name)
		}
		if status, _ := page.get("/rooms"); status != "401" {
			t.Fatalf("%s signed the connection in", name)
		}
	}
	if c.d.heldApprovalChallenge() != ask.SignInChallenge {
		t.Fatal("a refused approval spent the sign-in's challenge")
	}
	rec := approvalFor(t, p, *ask.Record, good)
	if status, body := page.postJSON("/task/signed", taskSigned{Record: rec, Credential: "the-credential", SignIn: &good, Proof: key.proof(t, page.hash)}); status != "200" {
		t.Fatalf("the good approval after the refused ones was answered %s %s", status, body)
	}
	if c.d.heldApprovalChallenge() != "" {
		t.Error("the approval left its challenge to be taken again")
	}
}

// An approval record counts only for a task's certificate whose hash it names: a custody record or a
// join record whose assertion is over one is refused, and so is a certificate another approval record
// names. A first run that signs in the approving browser names the approval record in the task's
// field, and the certificate then verifies through both; a first-run record that names the certificate
// itself beside an approval record is refused. A later scheme of either record is not read.
func TestAnApprovalRecordCountsOnlyForTheCertificateItNames(t *testing.T) {
	f := newTaskFixture(t)
	rec := CloudTask{Scheme: cloudTaskScheme, Session: f.task.id, Expires: time.Now().Add(time.Hour).UTC().Format(time.RFC3339), Room: "room-a"}
	in := CloudSignIn{Scheme: cloudSignInScheme, Session: f.task.id, Page: cloudPageAddress(testDomain), PageKey: "BPageKey", Challenge: "Y2hhbGxlbmdl"}
	signed := approvalFor(t, f.u.p.key, rec, in)
	if err := signed.VerifyFor(f.u.id(), f.task.id); err != nil {
		t.Fatalf("a certificate an approval record names did not verify: %v", err)
	}
	// An approval record that names another kind of record's hash in the task's field counts for it
	// no more than for a certificate it does not name.
	join := NewCloudJoin(f.u.id(), f.task.id, "room-a")
	byJoin := TaskApproval{Scheme: taskApprovalScheme, Task: HashString(join.Hash()), SignIn: HashString(in.Hash())}
	h := byJoin.Hash()
	ja := f.u.p.key.assert(t, h[:])
	ja.Approval = &byJoin
	join.Assertion = &ja
	if err := join.VerifyFor(f.u.id(), f.task.id); err == nil {
		t.Error("a join record verified through an approval record that names it")
	}
	if err := ja.VerifyIn(f.u.id(), join.Hash(), slotCustody); err == nil {
		t.Error("an approval's assertion verified for a custody record")
	}
	another := rec
	another.Room = "room-b"
	moved := another
	moved.Assertion = signed.Assertion
	if err := moved.VerifyFor(f.u.id(), f.task.id); err == nil {
		t.Error("a certificate verified through an approval record that names another")
	}

	ap := *signed.Assertion.Approval
	fr := FirstRun{Scheme: firstRunScheme, Custody: HashString([32]byte{2}), Task: HashString(ap.Hash())}
	h = fr.Hash()
	a := f.u.p.key.assert(t, h[:])
	a.FirstRun, a.Approval = &fr, &ap
	first := rec
	first.Assertion = &a
	if err := first.VerifyFor(f.u.id(), f.task.id); err != nil {
		t.Errorf("a certificate a first run signed through its approval record did not verify: %v", err)
	}
	direct := FirstRun{Scheme: firstRunScheme, Custody: fr.Custody, Task: HashString(rec.Hash())}
	h = direct.Hash()
	b := f.u.p.key.assert(t, h[:])
	b.FirstRun, b.Approval = &direct, &ap
	both := rec
	both.Assertion = &b
	if err := both.VerifyFor(f.u.id(), f.task.id); err == nil {
		t.Error("a first-run record naming the certificate itself verified beside an approval record")
	}

	if _, err := (TaskApproval{Scheme: taskApprovalScheme + 2, Task: ap.Task, SignIn: ap.SignIn}).signingBytes(); err == nil || !strings.Contains(err.Error(), "upgrade") {
		t.Errorf("an approval record under a later scheme was read: %v", err)
	}
	if _, err := (CloudSignIn{Scheme: cloudSignInScheme + 2}).signingBytes(); err == nil || !strings.Contains(err.Error(), "upgrade") {
		t.Errorf("a sign-in under a later scheme was read: %v", err)
	}
}

// A user with no passkey yet who leaves a task's page to make one signs the task's approval record,
// with the browser's sign-in, in the first run's one tap, and the task's page opened again sends it:
// the task speaks for the user and the connection is signed in with no tap of its own, on a challenge
// the task kept while the user was away.
func TestAFirstRunsTapApprovesATaskAndSignsInTheBrowser(t *testing.T) {
	a, c, p, base := approvalTask(t)
	ask := askedApproval(t, openCloudPage(t, c, base))
	key := newPageKey(t)
	in := CloudSignIn{Scheme: cloudSignInScheme, Session: c.d.id.PeerID, Page: cloudPageAddress(c.d.domain()), PageKey: key.public(), Challenge: ask.SignInChallenge}
	rec := *ask.Record
	ap := TaskApproval{Scheme: taskApprovalScheme, Task: HashString(rec.Hash()), SignIn: HashString(in.Hash())}
	fr := FirstRun{Scheme: firstRunScheme, Custody: HashString([32]byte{2}), Task: HashString(ap.Hash())}
	h := fr.Hash()
	asserted := p.assert(t, h[:])
	asserted.FirstRun, asserted.Approval = &fr, &ap
	rec.Assertion = &asserted

	back := openCloudPage(t, c, base)
	status, body := back.postJSON("/task/signed", taskSigned{Record: rec, Credential: "the-credential", SignIn: &in, Proof: key.proof(t, back.hash)})
	var reply taskSignedReply
	if status != "200" || json.Unmarshal(body, &reply) != nil || reply.User != a.d.id.User || !reply.SignedIn {
		t.Fatalf("the task was answered %s %s", status, body)
	}
	if status, _ := back.get("/rooms"); status != "200" {
		t.Errorf("the page opened again read no rooms after the first run's tap: %s", status)
	}
}
