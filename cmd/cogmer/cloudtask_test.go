package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A cloud task (D-387, the user's machines renew a
// cloud task's certificate for three days at a time, and a task none renews pauses its sharing; D-386, a cloud task is certified by one passkey assertion that also approves it for its first room).

// taskRecord is the passkey key's certificate of the task key session until expires, for room.
func taskRecord(t testing.TB, key *softPasskey, session string, expires time.Time, room, founds string) CloudTask {
	t.Helper()
	r := CloudTask{Scheme: cloudTaskScheme, Session: session, Expires: expires.UTC().Format(time.RFC3339), Room: room, Founds: founds}
	h := r.Hash()
	a := key.assert(t, h[:])
	r.Assertion = &a
	return r
}

// taskFixture is a passkey user, a task key and the colleague's membership that judges it.
type taskFixture struct {
	u    *hostedUser
	task stateKey
	m    *Membership
}

func newTaskFixture(t *testing.T) *taskFixture {
	return &taskFixture{u: &hostedUser{p: newPasskeyUser(t, "task-user"), t: t}, task: stateKeyFrom("task-user/task"), m: testMembership(t)}
}

func (f *taskFixture) chain(t *testing.T, expires time.Time, room string) Chain {
	rec := taskRecord(t, f.u.p.key, f.task.id, expires, room, "")
	return Chain{Task: &rec, User: f.u.id(), Stamp: testStamp(t, f.u.id())}
}

// A task's certificate verifies only as the user's passkey's word on that task's key: one signed by
// another passkey, for another key, with no signature, with only the user's presence, at another
// origin, naming a room and a founding both, or under a scheme this build does not know is refused,
// and a task's chain carries nothing a machine's carries (D-386, a cloud task is certified by one passkey assertion).
func TestATaskCertificateVerifiesOnlyAsItsUsersPasskeysWordOnItsKey(t *testing.T) {
	f := newTaskFixture(t)
	until := time.Now().Add(time.Hour)
	good := f.chain(t, until, "room-a")
	link, err := good.Verify(f.u.id(), f.task.id)
	if err != nil {
		t.Fatalf("a task's chain did not verify: %v", err)
	}
	if link.Kind != KindTask || link.Signer != f.task.id || link.Machine != f.task.id || link.Expires != good.Task.Expires {
		t.Errorf("the link is %+v", link)
	}
	other := newPasskeyUser(t, "someone-else")
	present := *f.u.p.key
	present.flags = flagUserPresent
	elsewhere := *f.u.p.key
	elsewhere.origin = "https://other." + testDomain
	for name, rec := range map[string]CloudTask{
		"signed by another passkey":   taskRecord(t, other.key, f.task.id, until, "room-a", ""),
		"for another key":             taskRecord(t, f.u.p.key, stateKeyFrom("x").id, until, "room-a", ""),
		"with only presence":          taskRecord(t, &present, f.task.id, until, "room-a", ""),
		"at another origin":           taskRecord(t, &elsewhere, f.task.id, until, "room-a", ""),
		"naming a room and founding":  taskRecord(t, f.u.p.key, f.task.id, until, "room-a", base64.RawURLEncoding.EncodeToString(make([]byte, taskNonceSize))),
		"founding with a short nonce": taskRecord(t, f.u.p.key, f.task.id, until, "", "AAAA"),
		"with no signature":           {Scheme: cloudTaskScheme, Session: f.task.id, Expires: until.UTC().Format(time.RFC3339)},
	} {
		bad := good
		bad.Task = &rec
		if _, err := bad.Verify(f.u.id(), f.task.id); err == nil {
			t.Errorf("a task's certificate %s verified", name)
		}
	}
	later := *good.Task
	later.Scheme = cloudTaskScheme + 1
	if _, err := later.signingBytes(); err == nil || !strings.Contains(err.Error(), "upgrade") {
		t.Errorf("a certificate under a later scheme was read: %v", err)
	}
	for name, bad := range map[string]Chain{
		"for another user":      {Task: good.Task, User: other.id(t)},
		"with a custody record": {Task: good.Task, User: f.u.id(), Custody: testCustody(t, f.u.p.key, f.u.id(), f.task.priv)},
	} {
		if _, err := bad.Verify(f.u.id(), f.task.id); err == nil {
			t.Errorf("a task's chain %s verified", name)
		}
	}
	if _, err := (Chain{User: f.u.id(), Custody: testCustody(t, f.u.p.key, f.u.id(), f.task.priv)}).Verify(f.u.id(), f.task.id); err == nil {
		t.Error("a machine's chain naming a task's user verified")
	}
}

// A receiver lets a task take part while its certificate runs and in the room the certificate
// approves, refuses it once the certificate has run out or the user removed the key, and asks it
// for no record of where it runs (D-386, a cloud task is certified by one passkey assertion).
func TestAReceiverTakesATaskInTheRoomItsCertificateApprovesWhileItRuns(t *testing.T) {
	f := newTaskFixture(t)
	c := f.chain(t, time.Now().Add(time.Hour), "room-a")
	link, err := f.m.checkLiveChain(f.u.id(), f.task.id, c, time.Now())
	if err != nil {
		t.Fatalf("a live task was refused: %v", err)
	}
	if err := f.m.checkJoined(f.u.id(), link, &c, "room-a"); err != nil {
		t.Errorf("a task was refused in the room its certificate approves: %v", err)
	}
	if err := f.m.checkJoined(f.u.id(), link, &c, "room-b"); !errors.Is(err, errNotJoined) {
		t.Errorf("a task was let into a room its certificate does not approve: %v", err)
	}
	joined := c
	joined.Joins = []CloudJoin{testJoin(t, f.u.p.key, f.u.id(), f.task.id, "room-b")}
	if err := f.m.checkJoined(f.u.id(), link, &joined, "room-b"); err != nil {
		t.Errorf("a task with a join record for a second room was refused there: %v", err)
	}
	if _, err := f.m.checkLiveChain(f.u.id(), f.task.id, c, time.Now().Add(2*time.Hour)); err == nil {
		t.Error("a task whose certificate ran out was taken for a live act")
	}
	if _, err := f.m.checkLiveChainFor(f.u.id(), f.task.id, c, time.Now().Add(2*time.Hour), true); err != nil {
		t.Errorf("a task whose certificate ran out was refused a renewal: %v", err)
	}

	// A task's events count until a removal of its key, and after it none counts while no room's
	// cutoff is posted (D-220, a removal is a notice, and each room's cutoff is an event the user's
	// machines post).
	st := f.m.UserState(f.u.id(), &c)
	if !st.CountsTask(f.task.id, "room-a", 9) {
		t.Error("a task's event did not count")
	}
	rem, err := NewRemoval(f.u.id(), f.task.id, true)
	if err != nil {
		t.Fatal(err)
	}
	h := rem.Hash()
	a := f.u.p.key.assert(t, h[:])
	rem.Assertion = &a
	st.Removals[rem.Hash()] = rem
	if st.CountsTask(f.task.id, "room-a", 1) {
		t.Error("a removed task's event counted with no cutoff posted")
	}
	if _, err := st.Check(c, f.task.id); err == nil {
		t.Error("a removed task was taken for a live act")
	}
}

// A renewal one of the user's machines signs with its own key, carrying its custody record, extends
// a task's certificate, and one by another key, by a machine no custody record of the user
// certifies, for another task, or running further past the passkey's certificate than a renewal may
// is refused; a renewal by a machine the user has removed extends nothing (D-387, the user's machines
// renew a cloud task's certificate for three days at a time).
func TestARenewalByAMachineOfTheUserExtendsATasksCertificate(t *testing.T) {
	f := newTaskFixture(t)
	first := time.Now().Add(time.Hour)
	c := f.chain(t, first, "")
	laptop := stateKeyFrom("task-user/laptop")
	cust := *testCustody(t, f.u.p.key, f.u.id(), laptop.priv)
	until := time.Now().Add(taskCertTTL)
	r := RenewTask(laptop.priv, f.u.id(), cust, f.task.id, until)
	renewed := c
	renewed.Renewal = &r
	link, err := renewed.Verify(f.u.id(), f.task.id)
	if err != nil {
		t.Fatalf("a renewed task's chain did not verify: %v", err)
	}
	if link.Expires != r.Expires || link.TaskExpires != c.Task.Expires {
		t.Errorf("the renewed link runs until %s, from %s", link.Expires, link.TaskExpires)
	}
	if _, err := f.m.checkLiveChain(f.u.id(), f.task.id, renewed, first.Add(time.Hour)); err != nil {
		t.Errorf("a renewed task was refused after its passkey's certificate ran out: %v", err)
	}
	stranger := stateKeyFrom("not-the-users-machine")
	other := newPasskeyUser(t, "someone-else")
	byStranger := RenewTask(stranger.priv, f.u.id(), cust, f.task.id, until)
	byStranger.Machine = laptop.id
	for name, bad := range map[string]TaskRenewal{
		"by another key than the one it names": byStranger,
		"by a machine of another user":         RenewTask(stranger.priv, other.id(t), *testCustody(t, other.key, other.id(t), stranger.priv), f.task.id, until),
		"for another task":                     RenewTask(laptop.priv, f.u.id(), cust, stateKeyFrom("x").id, until),
		"past a renewal's end":                 RenewTask(laptop.priv, f.u.id(), cust, f.task.id, first.Add(taskRenewSpan+time.Hour)),
	} {
		b := renewed
		b.Renewal = &bad
		if _, err := b.Verify(f.u.id(), f.task.id); err == nil {
			t.Errorf("a renewal %s verified", name)
		}
	}
	st := Resolve(f.u.id(), RecordSet{Custody: []MachineCustody{cust}, Removals: []Removal{f.u.p.remove(t, laptop.id)}})
	st.Tasks = map[string]bool{f.task.id: true}
	link, err = st.Check(renewed, f.task.id)
	if err != nil || link.Expires != c.Task.Expires {
		t.Errorf("a renewal by a removed machine extended the task to %s: %v", link.Expires, err)
	}
}

// pendingTask is a cloud task's daemon with no identity, whose page is reached by key.
func pendingTask(t *testing.T) *machine {
	t.Helper()
	c := newMachine(t)
	c.d.noCloudLoop = true
	c.d.startTask()
	if !c.d.isTask() {
		t.Fatal("the daemon did not become a task's")
	}
	c.d.viewKey = "the-task-key-at-the-relay"
	return c
}

// taskAskOf is what the task's page is told.
func taskAskOf(t *testing.T, c *machine) taskAsk {
	t.Helper()
	w := httptest.NewRecorder()
	c.d.handleTaskAsk(w, httptest.NewRequest(http.MethodGet, "/task", nil))
	var ask taskAsk
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &ask) != nil {
		t.Fatalf("the page was answered %d %s", w.Code, w.Body.String())
	}
	return ask
}

// A task with no identity asks, for a create, the passkey's certificate that names the room it will
// found; one tap of the user's passkey makes it speak for the user it finds under the credential,
// with the user's stamp and machines from the domain's copy; the daemon then runs the create with
// the record's nonce, and the room it founds is the one every receiver takes the task in (D-386, a cloud task is certified by one passkey assertion).
func TestOneTapCertifiesATaskAndApprovesTheRoomItCreates(t *testing.T) {
	a := newMachine(t)
	p := newCloudUser(t, a)
	c := pendingTask(t)

	var res taskIntentResponse
	c.local(t, "/task/intent", taskIntentRequest{Intent: taskIntent{Op: "create", Session: "the-session", Host: "claude"}}, &res)
	if res.Error != "" || !strings.HasPrefix(res.URL, signBase(testDomain)+cloudPagePath+"#") {
		t.Fatalf("the command was answered %+v", res)
	}
	ask := taskAskOf(t, c)
	if ask.Record == nil || ask.Record.Founds == "" || ask.Record.Room != "" || ask.Record.Session != c.d.id.PeerID || ask.Op != "create" {
		t.Fatalf("the task asks for %+v", ask)
	}
	exp, _ := time.Parse(time.RFC3339, ask.Record.Expires)
	if d := time.Until(exp); d < taskCertTTL-time.Minute || d > taskCertTTL+time.Minute {
		t.Errorf("the task asks for a certificate of %v", d)
	}

	user := a.d.id.User
	taskLookup = func(_ *Daemon, credential string) ([]filedChain, error) {
		if credential != "the-credential" {
			return nil, errNoFiling
		}
		return []filedChain{{User: newPasskeyUser(t, "other").id(t)}, {User: user, Stamp: a.d.id.Chain.Stamp}}, nil
	}
	ran := make(chan []string, 1)
	realRun := runTaskCommand
	runTaskCommand = func(in taskIntent, env []string) (string, error) { ran <- env; return "created blue-fox", nil }
	t.Cleanup(func() {
		taskLookup = func(d *Daemon, credential string) ([]filedChain, error) {
			return newHTTPDirectory(chainsURL(d.domain())).Lookup(credential)
		}
		runTaskCommand = realRun
	})

	rec := *ask.Record
	h := rec.Hash()
	asserted := p.assert(t, h[:])
	rec.Assertion = &asserted
	// Signed by another passkey, or for another room, the record makes the task speak for nobody.
	other := taskRecord(t, newSoftPasskey(t), c.d.id.PeerID, exp, "", rec.Founds)
	if _, err := c.d.takeTaskRecord(taskSigned{Record: other, Credential: "the-credential"}, time.Now()); err == nil {
		t.Error("a record another passkey signed was taken")
	}
	moved := taskRecord(t, p, c.d.id.PeerID, exp, "another-room", "")
	if _, err := c.d.takeTaskRecord(taskSigned{Record: moved, Credential: "the-credential"}, time.Now()); err == nil {
		t.Error("a record for another room than the one the task asked for was taken")
	}
	got, err := c.d.takeTaskRecord(taskSigned{Record: rec, Credential: "the-credential", Machines: []string{a.d.id.PeerID}}, time.Now())
	if err != nil || got != user {
		t.Fatalf("the task did not take its certificate: %v %q", err, got)
	}
	if !c.d.id.HasUser() || c.d.id.User != user || c.d.id.Chain.Stamp == nil || c.d.id.Passkey != "the-credential" {
		t.Fatalf("the task's identity is %+v", c.d.id)
	}
	// Once the task speaks for its user, a connection that holds only the link's token is told nothing
	// of its command or what it holds, and a signed-in one is told all of it (D-422, a cloud session's
	// page reads nothing until the user's passkey signs in that browser).
	for _, s := range []*viewSession{{}, {signedIn: true}} {
		for path, secret := range map[string]string{"/task": `"op":"create"`, "/healthz": c.d.id.PeerID} {
			rec := httptest.NewRecorder()
			c.d.viewMux(s).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
			if told := strings.Contains(rec.Body.String(), secret); rec.Code != 200 || told != s.signedIn {
				t.Errorf("%s on a connection signed in %v was answered %d %s", path, s.signedIn, rec.Code, rec.Body.String())
			}
		}
	}
	if ms := c.d.loadTask().Machines; len(ms) != 1 || ms[0].Machine != a.d.id.PeerID || !strings.HasPrefix(ms[0].Endpoint, schemeRelay+"://") {
		t.Errorf("the task keeps the machines %+v", ms)
	}
	select {
	case env := <-ran:
		if !strings.Contains(strings.Join(env, " "), taskNonceVar+"="+rec.Founds) || !strings.Contains(strings.Join(env, " "), "CLAUDE_CODE_SESSION_ID=the-session") {
			t.Errorf("the create ran with %v", env)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the create the user approved did not run")
	}

	// The create founds the room the record names, which the user's machine takes the task in.
	c.use(t)
	var founded guestChangeResponse
	c.local(t, "/room/guests", guestChangeRequest{Op: "found", Founds: rec.Founds}, &founded)
	nonce, _ := base64.RawURLEncoding.DecodeString(rec.Founds)
	if founded.Error != "" || founded.Room == nil || founded.Room.RoomID != RoomIDFor(user, nonce) {
		t.Fatalf("the create founded %+v", founded)
	}
	c.local(t, "/room/guests", guestChangeRequest{Op: "found", Founds: base64.RawURLEncoding.EncodeToString(make([]byte, taskNonceSize))}, &founded)
	if founded.Error == "" {
		t.Error("a room was founded with a nonce the task's record does not name")
	}
	chain := *c.d.id.Chain
	link, err := a.d.members.checkLiveChain(user, c.d.id.PeerID, chain, time.Now())
	if err != nil {
		t.Fatalf("the user's machine refused the task: %v", err)
	}
	if err := a.d.members.checkJoined(user, link, &chain, RoomIDFor(user, nonce)); err != nil {
		t.Errorf("the user's machine refused the task in the room it created: %v", err)
	}
	if ask := taskAskOf(t, c); ask.Record != nil || ask.User != user {
		t.Errorf("a certified task still asks for %+v", ask)
	}
	// A record of another user is never taken once the task speaks for one.
	again := taskRecord(t, newSoftPasskey(t), c.d.id.PeerID, exp, "", "")
	if _, err := c.d.takeTaskRecord(taskSigned{Record: again, User: newPasskeyUser(t, "x").id(t)}, time.Now()); err == nil {
		t.Error("a task took a certificate of another user")
	}
}

// The user's machine renews a task whose certificate runs out soon when the task fetches the user's
// lists, even one whose certificate has run out, and the task's sharing, paused while it had run
// out, goes on; a renewal never runs further past the passkey's certificate than a renewal may
// (D-387, the user's machines renew a cloud task's certificate).
func TestTheUsersMachineRenewsATaskAndAPausedTaskGoesOn(t *testing.T) {
	a := newMachine(t)
	p := newCloudUser(t, a)
	c := pendingTask(t)
	user := a.d.id.User
	taskLookup = func(_ *Daemon, _ string) ([]filedChain, error) {
		return []filedChain{{User: user, Stamp: a.d.id.Chain.Stamp}}, nil
	}
	t.Cleanup(func() {
		taskLookup = func(d *Daemon, credential string) ([]filedChain, error) {
			return newHTTPDirectory(chainsURL(d.domain())).Lookup(credential)
		}
	})
	// A certificate that has run out is given the task directly, as a task left asleep holds one.
	now := time.Now()
	rec := taskRecord(t, p, c.d.id.PeerID, now.Add(time.Minute), "", "")
	if _, err := c.d.takeTaskRecord(taskSigned{Record: rec, Credential: "cred"}, now); err != nil {
		t.Fatal(err)
	}
	ran := *c.d.id.Chain
	later := now.Add(2 * time.Minute)
	c.d.mu.Lock()
	paused := c.d.taskPaused(later)
	c.d.mu.Unlock()
	if !paused {
		t.Fatal("a task whose certificate ran out is not paused")
	}
	if _, err := a.d.members.checkLiveChain(user, c.d.id.PeerID, ran, later); err == nil {
		t.Error("a task whose certificate ran out was taken for a live act")
	}

	link, err := a.d.members.checkLiveChainFor(user, c.d.id.PeerID, ran, later, true)
	if err != nil {
		t.Fatal(err)
	}
	r := a.d.renewalFor(link, later)
	if r == nil {
		t.Fatal("the user's machine gave the task no renewal")
	}
	if until, _ := time.Parse(time.RFC3339, r.Expires); until.Sub(later) < taskCertTTL-time.Minute {
		t.Errorf("the renewal runs until %s", r.Expires)
	}
	if err := c.d.takeRenewal(*r); err != nil {
		t.Fatal(err)
	}
	c.d.mu.Lock()
	paused = c.d.taskPaused(later)
	c.d.mu.Unlock()
	if paused {
		t.Error("a renewed task is still paused")
	}
	if _, err := a.d.members.checkLiveChain(user, c.d.id.PeerID, *c.d.id.Chain, later); err != nil {
		t.Errorf("a renewed task was refused: %v", err)
	}
	renewed, _ := c.d.id.Chain.Verify(user, c.d.id.PeerID)
	if again := a.d.renewalFor(renewed, later); again != nil {
		t.Error("a task renewed just now was renewed again")
	}
	// Near the end of the time a renewal may run to, a renewal stops there.
	first, _ := time.Parse(time.RFC3339, rec.Expires)
	edge := first.Add(taskRenewSpan - time.Hour)
	edgeLink := ChainLink{Kind: KindTask, Signer: c.d.id.PeerID, Expires: edge.Format(time.RFC3339), TaskExpires: rec.Expires}
	if r := a.d.renewalFor(edgeLink, edge.Add(-time.Minute)); r == nil || r.Expires != first.Add(taskRenewSpan).UTC().Format(time.RFC3339) {
		t.Errorf("a renewal near the end runs until %+v", r)
	}
}

// A paused task's session is told once, at a prompt, that its sharing is paused, with the link where
// the user approves it again, and the page asks the passkey for a new certificate that names no room
// (D-387, the user's machines renew a cloud task's certificate).
func TestAPausedTaskSaysSoOnceAndItsPageAsksForANewCertificate(t *testing.T) {
	a := newMachine(t)
	p := newCloudUser(t, a)
	c := pendingTask(t)
	user := a.d.id.User
	taskLookup = func(_ *Daemon, _ string) ([]filedChain, error) { return []filedChain{{User: user}}, nil }
	t.Cleanup(func() {
		taskLookup = func(d *Daemon, credential string) ([]filedChain, error) {
			return newHTTPDirectory(chainsURL(d.domain())).Lookup(credential)
		}
	})
	rec := taskRecord(t, p, c.d.id.PeerID, time.Now().Add(2*time.Second), "", "")
	if _, err := c.d.takeTaskRecord(taskSigned{Record: rec, Credential: "cred"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2100 * time.Millisecond)
	c.d.mu.Lock()
	first := c.d.taskPausedNotice("s1")
	second := c.d.taskPausedNotice("s1")
	c.d.mu.Unlock()
	if !strings.Contains(first, "paused") || !strings.Contains(first, cloudPagePath) || second != "" {
		t.Errorf("the session was told %q, then %q", first, second)
	}
	ask := taskAskOf(t, c)
	if !ask.Paused || ask.Record == nil || ask.Record.Room != "" || ask.Record.Founds != "" {
		t.Fatalf("the paused task's page asks for %+v", ask)
	}
	again := *ask.Record
	h := again.Hash()
	asserted := p.assert(t, h[:])
	again.Assertion = &asserted
	if _, err := c.d.takeTaskRecord(taskSigned{Record: again}, time.Now()); err != nil {
		t.Fatalf("the paused task did not take a new certificate: %v", err)
	}
	c.d.mu.Lock()
	paused := c.d.taskPaused(time.Now())
	c.d.mu.Unlock()
	if paused {
		t.Error("a task approved again is still paused")
	}
}

// A task whose certificate has run out fetches its user's lists from one of the user's machines over
// the connection every cloud session uses, and the answer carries the renewal that ends its pause
// (D-387, the user's machines renew a cloud task's certificate).
func TestAnExpiredTaskIsRenewedWhenItFetchesItsUsersLists(t *testing.T) {
	a := newMachine(t)
	p := newCloudUser(t, a)
	c := pendingTask(t)
	user := a.d.id.User
	taskLookup = func(_ *Daemon, _ string) ([]filedChain, error) {
		return []filedChain{{User: user, Stamp: a.d.id.Chain.Stamp}}, nil
	}
	t.Cleanup(func() {
		taskLookup = func(d *Daemon, credential string) ([]filedChain, error) {
			return newHTTPDirectory(chainsURL(d.domain())).Lookup(credential)
		}
	})
	rec := taskRecord(t, p, c.d.id.PeerID, time.Now().Add(2*time.Second), "", "")
	if _, err := c.d.takeTaskRecord(taskSigned{Record: rec, Credential: "cred"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2100 * time.Millisecond)
	c.use(t)
	if err := c.d.fetchListsFrom(cloudMachine{Machine: a.d.id.PeerID, Endpoint: a.addr}); err != nil {
		t.Fatalf("the expired task's fetch failed: %v", err)
	}
	c.d.mu.Lock()
	paused := c.d.taskPaused(time.Now())
	renewal := c.d.id.Chain.Renewal
	c.d.mu.Unlock()
	if paused || renewal == nil {
		t.Fatalf("the fetch did not renew the task: paused %v, renewal %+v", paused, renewal)
	}
	if _, err := a.d.members.checkLiveChain(user, c.d.id.PeerID, *c.d.id.Chain, time.Now()); err != nil {
		t.Errorf("the renewed task was refused: %v", err)
	}
}

// The user's machine takes the turns of a task the user approved for a room, which no machine
// certificate names, as it takes a machine's, and the task takes the machine's (D-386, a cloud task is certified by one passkey assertion that also approves it for its first
// room).
func TestAUsersMachinePullsTheTurnsOfATaskApprovedForTheRoom(t *testing.T) {
	a := newMachine(t)
	p := newCloudUser(t, a)
	user := a.d.id.User
	room := foundAndSay(t, a, "FROM THE LAPTOP")
	c := pendingTask(t)
	realLookup := taskLookup
	defer func() { taskLookup = realLookup }()
	taskLookup = func(_ *Daemon, _ string) ([]filedChain, error) {
		return []filedChain{{User: user, Stamp: a.d.id.Chain.Stamp}}, nil
	}
	c.d.mu.Lock()
	st := c.d.loadTask()
	st.Intent = &taskIntent{Op: "join", Room: room.RoomID}
	_ = c.d.saveTask(st)
	c.d.mu.Unlock()
	realRun := runTaskCommand
	runTaskCommand = func(in taskIntent, env []string) (string, error) { return "", nil }
	defer func() { runTaskCommand = realRun }()
	rec := taskRecord(t, p, c.d.id.PeerID, time.Now().Add(time.Hour), room.RoomID, "")
	if _, err := c.d.takeTaskRecord(taskSigned{Record: rec, Credential: "x"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	c.use(t)
	if err := c.d.members.RecordRoom(room.RoomID, room.RoomName, false); err != nil {
		t.Fatal(err)
	}
	if err := c.d.fetchListsFrom(cloudMachine{Machine: a.d.id.PeerID, Endpoint: a.addr}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.d.pullFrom(a.addr); err != nil || !holds(t, c, room, "FROM THE LAPTOP") {
		t.Fatalf("the task did not take the laptop's turn: %v", err)
	}
	say1(t, c, room, "FROM THE TASK")
	a.use(t)
	if err := a.d.members.RecordMachineAddress(c.d.id.PeerID, user, c.addr); err != nil {
		t.Fatal(err)
	}
	if err := a.d.members.RecordRoomMachine(room.RoomID, c.d.id.PeerID, user); err != nil {
		t.Fatal(err)
	}
	if _, err := a.d.pullFrom(c.addr); err != nil {
		t.Fatalf("the laptop's pull from the task failed: %v", err)
	}
	if !holds(t, a, room, "FROM THE TASK") {
		t.Error("laptop lacks the task's turn")
	}
}

// A cloud task's page names to the browser the passkey the task names, or else the one the browser
// remembers, so that the user is not asked to choose among passkeys (D-389, a task finds its user and
// the user's machines from the domain's copy of chains and from what the browser on the domain
// remembers). A named passkey that does not answer, as one the authenticator no longer holds does,
// is named no more: the next press names none, so that the platform offers any passkey for the site,
// and the browser stops naming a remembered credential that failed until a passkey answers, while
// it keeps the credential, the user and the machines. web/sign/cloud-task.test.mjs runs the page's
// own script under node, when node is installed.
func TestTheCloudTasksPageNamesNoPasskeyThatDidNotAnswerInNode(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed, so the cloud task page's script cannot run here")
	}
	cmd := exec.Command(node, "--test", "--test-reporter=tap", "cloud-task.test.mjs")
	cmd.Dir = filepath.Join("..", "..", "web", "sign")
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "# pass 7") {
		t.Fatalf("node --test: %v\n%s", err, out)
	}
}
