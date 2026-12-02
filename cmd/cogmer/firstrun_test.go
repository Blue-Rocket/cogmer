package main

import (
	"encoding/hex"
	"strings"
	"testing"
	"time"
)

// firstRunOf is the first-run record over a user's first certificate, the custody record of a
// machine and, when given, a cloud task's certificate, and one assertion of p over it.
func firstRunOf(t *testing.T, p *softPasskey, cert SharedKeyCert, cust MachineCustody, task *CloudTask) (FirstRun, Assertion) {
	t.Helper()
	fr := FirstRun{Scheme: firstRunScheme, Shared: HashString(cert.Hash()), Custody: HashString(cust.Hash())}
	if task != nil {
		fr.Task = HashString(task.Hash())
	}
	h := fr.Hash()
	a := p.assert(t, h[:])
	a.FirstRun = &fr
	return fr, a
}

// One assertion over the first-run record counts for each record it names, the first certificate,
// the custody record and a cloud task's certificate, and for no record it does not name (D-397, a
// first run's records are signed by one passkey assertion over a record that names each of their
// hashes).
func TestOneFirstRunAssertionCountsForEachRecordItNamesAndNoOther(t *testing.T) {
	p := newSoftPasskey(t)
	user := p.ID(t)
	machine := stateKeyFrom("first/machine")
	task := stateKeyFrom("first/task")
	cert := NewPasskeySharedCert(user, nil, nil, stateKeyFrom("first/shared").pub)
	cust := NewCustody(user, machine.id, CustodyControlled, "")
	rec := CloudTask{Scheme: cloudTaskScheme, Session: task.id, Expires: time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}
	_, a := firstRunOf(t, p, cert, cust, &rec)

	cert.Assertion, cust.Assertion, rec.Assertion = &a, &a, &a
	if err := cert.Verify(); err != nil {
		t.Errorf("the first certificate did not verify through the first-run record: %v", err)
	}
	if err := cust.VerifyFor(user, machine.id); err != nil {
		t.Errorf("the custody record did not verify through the first-run record: %v", err)
	}
	if err := rec.VerifyFor(user, task.id); err != nil {
		t.Errorf("the task's certificate did not verify through the first-run record: %v", err)
	}

	other := NewCustody(user, stateKeyFrom("first/other").id, CustodyControlled, "")
	other.Assertion = &a
	if err := other.VerifyFor(user, other.Machine); err == nil || !strings.Contains(err.Error(), "does not name this record") {
		t.Errorf("a custody record the first-run record does not name was taken: %v", err)
	}
	// A first-run record changed after the passkey signed it signs nothing.
	changed := *a.FirstRun
	changed.Task = ""
	b := a
	b.FirstRun = &changed
	cert.Assertion = &b
	if err := cert.Verify(); err == nil {
		t.Error("a first-run record changed after signing still counted")
	}
	// A first-run record that lacks the certificate or the custody record is no first run.
	short := FirstRun{Scheme: firstRunScheme, Shared: HashString(cert.Hash())}
	c := a
	c.FirstRun = &short
	cert.Assertion = &c
	if err := cert.Verify(); err == nil || !strings.Contains(err.Error(), "custody record") {
		t.Errorf("a first-run record with no custody record was taken: %v", err)
	}
	// The root signs records apart, never through a first-run record.
	if err := verifyByRoot(p.rootID(t), &a, []byte("x")); err == nil {
		t.Error("a root assertion through a first-run record was taken")
	}
}

// The bytes scheme 9 signs, which the hosting side's records port and the signing page computes: a
// frozen record and its hash, which no edit of this code may change (D-058, an event is verified
// under the scheme it was signed with).
func TestTheFirstRunRecordHashesAsFrozen(t *testing.T) {
	h := func(b byte) string {
		var x [32]byte
		for i := range x {
			x[i] = b
		}
		return HashString(x)
	}
	for _, c := range []struct {
		fr   FirstRun
		want string
	}{
		{FirstRun{Scheme: 9, Shared: h(1), Custody: h(2)}, "9310f2d8f7af33a1940f1af41bb2f3beab953f3bebd4bf28b2642f8007b16d1e"},
		{FirstRun{Scheme: 9, Shared: h(1), Custody: h(2), Task: h(3)}, "63fd33e17c3528bdea3b071964486f2b7d72aee226c25fb11a4f32a4fb80265c"},
		{FirstRun{Scheme: 9, Shared: h(1), Custody: h(2), Accepts: h(4)}, "aeea04c3419b1d747f1ee0774c32b42bf758f8bb06c6f05eea18ec3f3e6b9b9a"},
	} {
		got := c.fr.Hash()
		if hex.EncodeToString(got[:]) != c.want {
			t.Errorf("%+v hashes to %x, frozen as %s", c.fr, got, c.want)
		}
	}
}

// A user who leaves a cloud task's page to make their identity approves the task with the same
// one tap that signs their first key and where their machine runs: the machine takes the first-run
// record that names the task, and the task takes the same assertion as its certificate (D-397).
func TestTheFirstRunsOneTapAlsoApprovesTheTaskItStartedFrom(t *testing.T) {
	c := pendingTask(t)
	var res taskIntentResponse
	c.local(t, "/task/intent", taskIntentRequest{Intent: taskIntent{Op: "start", Session: "the-session", Host: "claude"}}, &res)
	ask := taskAskOf(t, c)
	if ask.Record == nil {
		t.Fatalf("the task asks for nothing: %+v", ask)
	}
	rec := *ask.Record

	m := newMachine(t)
	p := newSoftPasskey(t)
	var start passkeyPage
	m.local(t, "/identity/passkey/create", createRequest{DisplayName: "Ann", MachineName: "laptop"}, &start)
	created, fr := createdWith(t, p, "Y3JlZA", start, HashString(rec.Hash()))
	h := fr.Hash()
	a := p.assert(t, h[:])
	created.Signed = []passkeySigned{{Credential: "Y3JlZA", AuthenticatorData: a.AuthenticatorData, ClientDataJSON: a.ClientDataJSON, Signature: a.Signature}}
	var done identityResult
	m.local(t, "/identity/passkey/created", created, &done)
	if done.Status != "created" || done.User != p.ID(t) {
		t.Fatalf("the identity was not made from the first run that names a task: %+v", done)
	}
	if fr2 := m.d.id.Chain.Shared.Assertion.FirstRun; fr2 == nil || fr2.Task != HashString(rec.Hash()) {
		t.Fatalf("the first certificate does not carry the first-run record that names the task: %+v", fr2)
	}

	a.FirstRun = &fr
	rec.Assertion = &a
	user, err := c.d.takeTaskRecord(taskSigned{Record: rec, User: done.User}, time.Now())
	if err != nil || user != done.User {
		t.Fatalf("the task did not take the first run's assertion as its certificate: %v %s", err, user)
	}
}

// The bytes a custody record of a machine that is not hosted signs, frozen for the hosting side's
// chain copy to file and check (D-373, the user's passkey attests where each of their machines
// runs): the same record a hosted machine carries, with "controlled" or "held" and a holder.
func TestTheCustodyRecordHashesAsFrozen(t *testing.T) {
	for _, c := range []struct {
		rec  MachineCustody
		want string
	}{
		{NewCustody("p256:AAAA@cogmer.ai", "ed25519:BBBB", CustodyControlled, ""), "3843abef8cd46c344417204cbe40479e6ec25c253c55e043d0e18750e23c3896"},
		{NewCustody("p256:AAAA@cogmer.ai", "ed25519:BBBB", CustodyHeld, "acme.example"), "4de74b1fcdd853360597115be8dfb09326b2a9f74959eeed3b18814ded775871"},
	} {
		if got := c.rec.Hash(); hex.EncodeToString(got[:]) != c.want {
			t.Errorf("%+v hashes to %x, frozen as %s", c.rec, got, c.want)
		}
	}
}
