package main

import (
	"errors"
	"strings"
	"sync"
	"testing"
)

// fakeDirectory is the copy of each user's chain that cogmer.ai keeps, in memory.
type fakeDirectory struct {
	mu     sync.Mutex
	users  map[string]string // credential to user
	chains map[string][]SharedKeyCert
}

func newFakeDirectory() *fakeDirectory {
	return &fakeDirectory{users: map[string]string{}, chains: map[string][]SharedKeyCert{}}
}

func (f *fakeDirectory) Publish(user, credential string, chain []SharedKeyCert) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.users[credential] = user
	f.chains[user] = append([]SharedKeyCert{}, chain...)
	return nil
}

func (f *fakeDirectory) Lookup(credential string) (string, []SharedKeyCert, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	user, ok := f.users[credential]
	if !ok {
		return "", nil, errors.New("no such passkey")
	}
	return user, f.chains[user], nil
}

// A passkey's user who has lost every machine recovers on a new one: the passkey says
// which it is, the new machine fetches the user's chain from the copy cogmer.ai keeps and
// has the passkey sign a key on top of its head, so that the new key outranks every key
// before it and the lost machines are suspended (D-309; D-310, a shared key's version is
// the length of the chain of certificates that leads to it).
func TestAPasskeysUserRecoversOnANewMachineFromTheCopyOfTheirChain(t *testing.T) {
	dir := newFakeDirectory()
	lost := newMachine(t)
	lost.d.directory = dir
	p := newSoftPasskey(t)
	user := makePasskeyUser(t, lost, p)
	var page passkeyPage
	lost.local(t, "/machines/newkey/passkey", passkeyNewKeyRequest{}, &page)
	var nk newKeyResult
	lost.local(t, "/identity/passkey/signed", signedBy(t, p, "Y3JlZA", page), &nk)
	if nk.Version != 2 || len(dir.chains[user]) != 2 {
		t.Fatalf("the copy holds %d certificates after version %d", len(dir.chains[user]), nk.Version)
	}

	fresh := newMachine(t)
	var refused passkeyPage
	fresh.local(t, "/identity/passkey/recover", createRequest{DisplayName: "Ann", MachineName: "new"}, &refused)
	if !strings.Contains(refused.Error, "cannot reach") {
		t.Fatalf("a machine with no directory started a recovery: %+v", refused)
	}
	fresh.d.directory = dir
	var start passkeyPage
	fresh.local(t, "/identity/passkey/recover", createRequest{DisplayName: "Ann", MachineName: "new"}, &start)
	if start.Status != "identify" {
		t.Fatalf("the page was not sent to have the passkey say which it is: %+v", start)
	}
	var unknown passkeyPage
	fresh.local(t, "/identity/passkey/identified", map[string]string{"id": "b3RoZXI"}, &unknown)
	if !strings.Contains(unknown.Error, "no copy") {
		t.Fatalf("a passkey with no copy was taken: %+v", unknown)
	}
	fresh.local(t, "/identity/passkey/recover", createRequest{DisplayName: "Ann", MachineName: "new"}, &start)
	var sign passkeyPage
	fresh.local(t, "/identity/passkey/identified", map[string]string{"id": "Y3JlZA"}, &sign)
	if sign.Status != "sign" {
		t.Fatalf("the page was not sent to sign the next key: %+v", sign)
	}
	var done identityResult
	fresh.local(t, "/identity/passkey/signed", signedBy(t, p, "Y3JlZA", sign), &done)
	if done.Status != "created" || fresh.d.id.User != user || fresh.d.id.Chain.Shared.Version != 3 {
		t.Fatalf("the user was not recovered under version 3: %+v %+v", done, fresh.d.id)
	}
	st := fresh.d.members.UserState(user, nil)
	if st.Current != 3 || !st.Machines[fresh.d.id.PeerID].Current {
		t.Fatalf("the recovered machine is not current: current %d", st.Current)
	}
	if notices := fresh.d.members.KeyNotices(fresh.d.id); len(notices) != 0 {
		t.Fatalf("a recovered machine announces the keys it recovered: %+v", notices)
	}
	if len(dir.chains[user]) != 3 {
		t.Fatalf("the recovery did not publish the new key: %d certificates", len(dir.chains[user]))
	}
	// The lost machine's chain is now behind, so it is suspended wherever the new key is
	// known.
	if _, err := st.Check(*lost.d.id.Chain, lost.d.id.PeerID); err == nil || !strings.Contains(err.Error(), "suspended") {
		t.Fatalf("the lost machine is not suspended under the recovered key: %v", err)
	}
}
