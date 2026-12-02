package main

import (
	"crypto/sha256"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeDirectory is the copy of each user's chain that cogmer.ai keeps, in memory, which
// files a chain only when its head's assertion verifies under its user, a hosted machine's
// certificates only when they verify and name that user, keeping the latest of each hosted machine
// and dropping none a filing leaves out, and a stamp only when it stamps the
// user, keeping one held when a filing has none, and a machine's certificate and custody record
// only when they verify under the chain filed with them and the user's passkey, keeping the
// latest of each machine, as the directory does.
type fakeDirectory struct {
	mu    sync.Mutex
	filed map[string][]filedChain // by credential
}

func newFakeDirectory() *fakeDirectory { return &fakeDirectory{filed: map[string][]filedChain{}} }

func (f *fakeDirectory) Publish(user, credential string, chain []SharedKeyCert, hosting []Hosting, stamp *UserStamp, machine *FiledMachine) error {
	if len(chain) == 0 {
		return errors.New("no chain")
	}
	head := chain[len(chain)-1]
	if head.User != user || head.Assertion == nil || head.Assertion.VerifyBy(user, head.Hash()) != nil {
		return errors.New("the chain's head carries no assertion of its user")
	}
	var hosted []Hosting
	for _, h := range hosting {
		if _, err := h.Verify(user, h.Machine.Machine); err == nil {
			hosted = append(hosted, h)
		}
	}
	if stamp != nil && stamp.VerifyFor(user) != nil {
		stamp = nil
	}
	if machine != nil && !filesMachine(user, chain, *machine) {
		return errors.New("the machine's certificate or custody record does not verify")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, c := range f.filed[credential] {
		if c.User == user {
			f.filed[credential][i].Chain = append([]SharedKeyCert{}, chain...)
			f.filed[credential][i].Hosting = withHosted(c.Hosting, hosted)
			if c.Stamp == nil {
				f.filed[credential][i].Stamp = stamp
			}
			if machine != nil {
				f.filed[credential][i].Machines = withFiledMachine(c.Machines, *machine)
			}
			return nil
		}
	}
	fc := filedChain{User: user, Chain: append([]SharedKeyCert{}, chain...), Hosting: hosted, Stamp: stamp}
	if machine != nil {
		fc.Machines = []FiledMachine{*machine}
	}
	f.filed[credential] = append(f.filed[credential], fc)
	return nil
}

// withHosted keeps one pair of hosting certificates for each hosted machine, a later filing's
// replacing an earlier one, and drops none that a filing leaves out, since each hosted machine
// files only its own.
func withHosted(have, filed []Hosting) []Hosting {
	out := []Hosting{}
	for _, h := range have {
		kept := true
		for _, n := range filed {
			if n.Machine.Machine == h.Machine.Machine {
				kept = false
			}
		}
		if kept {
			out = append(out, h)
		}
	}
	return append(out, filed...)
}

// filesMachine is the directory's check of a machine it files: its certificate verifies under the
// shared key of the version it names in chain, and its custody record is the user's passkey's word
// on that machine.
func filesMachine(user string, chain []SharedKeyCert, m FiledMachine) bool {
	st := Resolve(user, RecordSet{Shared: chain})
	shared, err := PublicFromPeerID(st.SharedKeys[m.Certificate.SharedVersion])
	return err == nil && m.Certificate.User == user && m.Certificate.VerifyBy(shared) == nil &&
		m.Custody != nil && m.Custody.VerifyFor(user, m.Certificate.Machine) == nil
}

// withFiledMachine keeps one filing of each machine, a later version or serial replacing an
// earlier one.
func withFiledMachine(have []FiledMachine, m FiledMachine) []FiledMachine {
	out := []FiledMachine{}
	for _, h := range have {
		if h.Certificate.Machine != m.Certificate.Machine {
			out = append(out, h)
			continue
		}
		if h.Certificate.SharedVersion > m.Certificate.SharedVersion ||
			(h.Certificate.SharedVersion == m.Certificate.SharedVersion && h.Certificate.Serial > m.Certificate.Serial) {
			m = h
		}
	}
	return append(out, m)
}

func (f *fakeDirectory) Lookup(credential string) ([]filedChain, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.filed[credential]) == 0 {
		return nil, errors.New("no such passkey")
	}
	return f.filed[credential], nil
}

// identified is what the signing page hands back in identify mode: the credential and the
// passkey's answer to a challenge the page chose.
func identified(t *testing.T, p *softPasskey, credential string) passkeySigned {
	t.Helper()
	ch := sha256.Sum256([]byte("a challenge the signing page chose"))
	a := p.assert(t, ch[:])
	return passkeySigned{Credential: credential, AuthenticatorData: a.AuthenticatorData, ClientDataJSON: a.ClientDataJSON, Signature: a.Signature}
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
	if nk.Version != 2 || len(dir.filed["Y3JlZA"]) != 1 || len(dir.filed["Y3JlZA"][0].Chain) != 2 {
		t.Fatalf("the copy holds %+v after version %d", dir.filed["Y3JlZA"], nk.Version)
	}
	// Somebody files the user's credential under a chain of their own, which the
	// directory takes, since its head's assertion verifies under its own user.
	eve := newPasskeyUser(t, "eve")
	if err := dir.Publish(eve.id(t), "Y3JlZA", []SharedKeyCert{eve.cert(t, "one", nil, nil)}, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	unsigned := NewPasskeySharedCert(eve.id(t), nil, nil, eve.sharedKey("two").pub)
	if err := dir.Publish(eve.id(t), "Y3JlZA", []SharedKeyCert{unsigned}, nil, nil, nil); err == nil {
		t.Fatal("the directory filed a chain whose head carries no assertion")
	}

	fresh := newMachine(t)
	var refused passkeyPage
	fresh.local(t, "/identity/passkey/recover", createRequest{DisplayName: "Ann", MachineName: "new"}, &refused)
	if !strings.Contains(refused.Error, "none to reach") {
		t.Fatalf("a machine with no directory started a recovery: %+v", refused)
	}
	fresh.d.directory = dir
	var start passkeyPage
	fresh.local(t, "/identity/passkey/recover", createRequest{DisplayName: "Ann", MachineName: "new"}, &start)
	if start.Status != "identify" {
		t.Fatalf("the page was not sent to have the passkey say which it is: %+v", start)
	}
	var unknown passkeyPage
	fresh.local(t, "/identity/passkey/identified", identified(t, p, "b3RoZXI"), &unknown)
	if !strings.Contains(unknown.Error, "no copy") {
		t.Fatalf("a passkey with no copy was taken: %+v", unknown)
	}
	fresh.local(t, "/identity/passkey/recover", createRequest{DisplayName: "Ann", MachineName: "new"}, &start)
	var sign passkeyPage
	fresh.local(t, "/identity/passkey/identified", identified(t, p, "Y3JlZA"), &sign)
	if sign.Status != "sign" {
		t.Fatalf("the page was not sent to sign the next key: %+v", sign)
	}
	var done identityResult
	fresh.localSign(t, p, "Y3JlZA", sign, &done)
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
	for _, f := range dir.filed["Y3JlZA"] {
		if f.User == user && len(f.Chain) != 3 {
			t.Fatalf("the recovery did not publish the new key: %d certificates", len(f.Chain))
		}
	}
	// The lost machine's chain is now behind, so it is suspended wherever the new key is
	// known.
	if _, err := st.Check(*lost.d.id.Chain, lost.d.id.PeerID); err == nil || !strings.Contains(err.Error(), "suspended") {
		t.Fatalf("the lost machine is not suspended under the recovered key: %v", err)
	}
}

// A machine that recovers takes the user's stamp from the copy with the chain, so that it is
// stamped though the stamp service now refuses the user's domain, as it does once the domain's
// certificate has ended (D-370, a passkey user counts only with a stamp from cogmer's stamp
// service).
func TestARecoveredMachineTakesTheUsersStampFromTheCopy(t *testing.T) {
	dir := newFakeDirectory()
	lost := newMachine(t)
	lost.d.directory = dir
	p := newSoftPasskey(t)
	user := makePasskeyUser(t, lost, p)
	if f := dir.filed["Y3JlZA"]; len(f) != 1 || f[0].Stamp == nil || f[0].Stamp.VerifyFor(user) != nil {
		t.Fatalf("the copy holds no stamp of the user: %+v", f)
	}
	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "the domain has no current certificate of the root", http.StatusForbidden)
	}))
	t.Cleanup(refusing.Close)
	t.Setenv("COGMER_STAMP_URL", refusing.URL)

	fresh := newMachine(t)
	fresh.d.directory = dir
	var start passkeyPage
	fresh.local(t, "/identity/passkey/recover", createRequest{DisplayName: "Ann", MachineName: "new"}, &start)
	var sign passkeyPage
	fresh.local(t, "/identity/passkey/identified", identified(t, p, "Y3JlZA"), &sign)
	var done identityResult
	fresh.localSign(t, p, "Y3JlZA", sign, &done)
	if done.Status != "created" || fresh.d.id.User != user {
		t.Fatalf("the user was not recovered: %+v", done)
	}
	if s := fresh.d.id.Chain.Stamp; s == nil || s.VerifyFor(user) != nil {
		t.Fatalf("the recovered machine's chain carries no stamp of the user: %+v", s)
	}
}

// A machine of a passkey's user that a longer or winning chain leaves uncertified is
// told so on its page and in the notice, and signs a new key on top of the current one
// with the passkey, which certifies it again (D-309, a recovered key that loses the tie).
func TestASuspendedMachineSignsANewKeyOnTheCurrentOne(t *testing.T) {
	a := newMachine(t)
	p := newSoftPasskey(t)
	user := makePasskeyUser(t, a, p)
	c1 := a.d.id.Chain.Shared
	// Another key of the same user, made elsewhere, follows the first.
	other := NewPasskeySharedCert(user, &c1, nil, stateKeyFrom("elsewhere").pub)
	h := other.Hash()
	as := p.assert(t, h[:])
	other.Assertion = &as
	putNoticeRecord(t, a.d.members, RecordShared, user, other)
	var st identityState
	a.local(t, "/identity/state", struct{}{}, &st)
	if !st.Suspended {
		t.Fatal("the page does not say this machine is suspended")
	}
	notices := a.d.members.KeyNotices(a.d.id)
	if len(notices) != 1 || !strings.Contains(notices[0].Text, "sign a new key on top of it") {
		t.Fatalf("the notice does not offer to sign again: %+v", notices)
	}
	var page passkeyPage
	a.local(t, "/machines/newkey/passkey", passkeyNewKeyRequest{}, &page)
	var res newKeyResult
	a.local(t, "/identity/passkey/signed", signedBy(t, p, "Y3JlZA", page), &res)
	if res.Version != 3 {
		t.Fatalf("the new key is %+v, want version 3 on the current one", res)
	}
	var after identityState
	a.local(t, "/identity/state", struct{}{}, &after)
	if after.Suspended {
		t.Fatal("the machine is suspended after signing a new key on the current one")
	}
}
