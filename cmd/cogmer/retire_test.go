package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A removed machine the user holds is asked to erase its key when it next answers, by a request
// that carries the notice that removes it (D-252, a removed machine the user holds is asked to
// erase its key when it next answers).

// keysAt lists which of the files a retired machine erases are present in home.
func keysAt(home string) map[string]bool {
	out := map[string]bool{}
	for _, f := range []string{sharedKeyPathIn(home), filepath.Join(home, "identity.key"), filepath.Join(home, "identity.json")} {
		_, err := os.Stat(f)
		out[filepath.Base(f)] = err == nil
	}
	return out
}

// holdKeys makes sure each file a retired machine erases exists, so a test can tell
// that it was erased.
func holdKeys(t *testing.T, m *machine) {
	t.Helper()
	home := m.d.homeDirectory()
	for _, f := range []string{sharedKeyPathIn(home), filepath.Join(home, "identity.key"), filepath.Join(home, "identity.json")} {
		if _, err := os.Stat(f); err != nil {
			if err := os.WriteFile(f, []byte("held"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// noticeRemoving is the passkey p's notice that removes machine, one of user's.
func noticeRemoving(t *testing.T, p *softPasskey, user, machine string) Removal {
	t.Helper()
	r, err := NewRemoval(user, machine, false)
	if err != nil {
		t.Fatal(err)
	}
	h := r.Hash()
	a := p.assert(t, h[:])
	r.Assertion = &a
	return r
}

// retireRequest is a request that m signs for target under tag, carrying notice, as askToRetire
// builds one.
func retireRequest(t *testing.T, m *machine, tag, target string, notice Removal) selfListsRequest {
	t.Helper()
	payload, _ := json.Marshal(retirePayload{Machine: target, Notice: notice})
	chain := *m.d.id.Chain
	req := selfListsRequest{
		User: m.d.id.User, Signer: m.d.id.PeerID, Chain: &chain,
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		Nonce:     base64.RawURLEncoding.EncodeToString([]byte(time.Now().String())),
		Payload:   payload,
	}
	req.Signature = base64.RawURLEncoding.EncodeToString(ed25519.Sign(m.d.id.private,
		selfRequestBytes(tag, req.User, req.Signer, req.Timestamp, req.Nonce, req.Endpoint, req.Payload)))
	return req
}

func postRetire(t *testing.T, to *machine, req selfListsRequest) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(req)
	w := httptest.NewRecorder()
	to.d.PeerRoutes().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/self/retire", bytes.NewReader(body)))
	return w
}

// Removing a machine the user says is in their hands removes it at once and has the removing
// machine ask it to erase its key, over a connection that machine dials to the removed key, which
// it takes for nothing else; the machine erases its key and ends.
func TestAMachineTheUserHoldsIsRemovedAtOnceAndErasesItsKeyWhenAsked(t *testing.T) {
	a, b, p := twoPasskeyMachines(t)
	keepAddresses(t, a, b)
	exited := make(chan struct{}, 1)
	b.d.afterRetire = func() { exited <- struct{}{} }
	holdKeys(t, b)
	if res := removeOn(t, a, p, b.d.id.PeerID, removeHeld); res.Status != "removed" {
		t.Fatalf("removing: %+v", res)
	}
	a.d.background.Wait()
	if !a.d.members.UserState(a.d.id.User, nil).Machines[b.d.id.PeerID].Removed {
		t.Fatal("the machine is not removed at once")
	}
	if n := a.d.askErasures(time.Now()); n != 1 {
		t.Fatalf("%d machines erased their keys, want the one removed", n)
	}
	for f, held := range keysAt(b.d.homeDirectory()) {
		if held {
			t.Errorf("the machine still holds %s", f)
		}
	}
	select {
	case <-exited:
	case <-time.After(2 * time.Second):
		t.Error("the machine did not end after it erased its keys")
	}
	if n := a.d.askErasures(time.Now()); n != 0 {
		t.Errorf("a machine that erased its key was asked again")
	}
}

// A machine that does not answer is asked again at the intervals of a record until it does, and a
// removal the user did not say is of a machine in their hands asks nothing (D-268, a record is owed
// to no removed machine and for no more than a week of failed attempts).
func TestARemovedMachineIsAskedAgainUntilItAnswers(t *testing.T) {
	a, b, p := twoPasskeyMachines(t)
	c := newMachine(t)
	addMachine(t, a, c, "old")
	keepAddresses(t, a, b, c)
	b.d.afterRetire = func() {}
	if res := removeOn(t, a, p, c.d.id.PeerID, removeWiped); res.Status != "removed" {
		t.Fatalf("removing: %+v", res)
	}
	if n, _ := a.d.members.dueErasures(time.Now()); len(n) != 0 {
		t.Fatalf("a machine the user said was wiped is to be asked to erase its key: %+v", n)
	}
	if err := a.d.members.SetMachineEndpoint(b.d.id.PeerID, a.d.id.User, "127.0.0.1:1"); err != nil {
		t.Fatal(err)
	}
	if res := removeOn(t, a, p, b.d.id.PeerID, removeHeld); res.Status != "removed" {
		t.Fatalf("removing: %+v", res)
	}
	now := time.Now()
	if n := a.d.askErasures(now); n != 0 {
		t.Fatal("a machine nobody could reach was taken to have erased its key")
	}
	if due, _ := a.d.members.dueErasures(now); len(due) != 0 {
		t.Fatalf("a request that failed is due again at once: %+v", due)
	}
	keepAddresses(t, a, b)
	if n := a.d.askErasures(now.Add(propagationBackoff(1) + time.Second)); n != 1 {
		t.Fatal("the machine was not asked again once it answered")
	}
	if keysAt(b.d.homeDirectory())["identity.key"] {
		t.Error("the machine still holds its key")
	}
}

func TestAMachineErasesNothingForARequestItShouldNotObey(t *testing.T) {
	a, b := twoCloudMachines(t)
	p := passkeyOf(a)
	// a stranger: a machine of another user, with a chain of its own
	c := newMachine(t)
	cp := newSoftPasskey(t)
	makePasskeyUser(t, c, cp)
	exited := 0
	b.d.afterRetire = func() { exited++ }
	holdKeys(t, b)
	self := b.d.id.PeerID
	notice := noticeRemoving(t, p, b.d.id.User, self)

	cases := map[string]struct {
		req  selfListsRequest
		want int
	}{
		"a request signed for another route":   {retireRequest(t, a, selfListsTag, self, notice), http.StatusUnauthorized},
		"a request that names another machine": {retireRequest(t, a, selfRetireTag, a.d.id.PeerID, notice), http.StatusBadRequest},
		"a machine asking itself":              {retireRequest(t, b, selfRetireTag, self, notice), http.StatusUnauthorized},
		"a machine of another user":            {retireRequest(t, c, selfRetireTag, self, notice), http.StatusUnauthorized},
		"a request with no notice":             {retireRequest(t, a, selfRetireTag, self, Removal{}), http.StatusBadRequest},
		"a notice that removes another machine": {retireRequest(t, a, selfRetireTag, self,
			noticeRemoving(t, p, b.d.id.User, a.d.id.PeerID)), http.StatusBadRequest},
		"a notice another passkey signed": {retireRequest(t, a, selfRetireTag, self,
			noticeRemoving(t, cp, b.d.id.User, self)), http.StatusBadRequest},
	}
	// a task, whose chain is live
	task := approvedTask(t, a, "")
	cases["a cloud task"] = struct {
		req  selfListsRequest
		want int
	}{retireRequest(t, task, selfRetireTag, self, notice), http.StatusUnauthorized}
	noChain := retireRequest(t, a, selfRetireTag, self, notice)
	noChain.Chain = nil
	cases["a request with no chain"] = struct {
		req  selfListsRequest
		want int
	}{noChain, http.StatusUnauthorized}
	for name, c := range cases {
		if w := postRetire(t, b, c.req); w.Code != c.want {
			t.Errorf("%s: answered %d, want %d", name, w.Code, c.want)
		}
		for f, held := range keysAt(b.d.homeDirectory()) {
			if !held {
				t.Errorf("%s: the machine erased %s", name, f)
			}
		}
	}
	if exited != 0 {
		t.Errorf("the machine ended after a request it refused")
	}
	// and the right one is obeyed
	if w := postRetire(t, b, retireRequest(t, a, selfRetireTag, self, notice)); w.Code != http.StatusOK || exited != 1 {
		t.Errorf("a request from a machine of the user is answered %d, ended %d times", w.Code, exited)
	}
}
