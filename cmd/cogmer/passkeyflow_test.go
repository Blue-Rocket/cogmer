package main

import (
	"crypto/x509"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// signedBy is what the signing page hands back for the record a page response names,
// as softPasskey signs it.
func signedBy(t *testing.T, p *softPasskey, credential string, page passkeyPage) passkeySigned {
	t.Helper()
	raw, _ := json.Marshal(page.Record)
	var probe struct{ Scheme int }
	_ = json.Unmarshal(raw, &probe)
	var h [32]byte
	switch probe.Scheme {
	case passkeySharedScheme:
		var c SharedKeyCert
		_ = json.Unmarshal(raw, &c)
		h = c.Hash()
	case custodyScheme:
		var c MachineCustody
		_ = json.Unmarshal(raw, &c)
		h = c.Hash()
		// A restored machine's custody record goes with the retirement of its old key, and the
		// signing page has the passkey sign the restore record that names both (D-397).
		if page.Retires != nil {
			h = restorePair{Custody: c, Retirement: *page.Retires}.record().Hash()
		}
	default:
		var r Removal
		_ = json.Unmarshal(raw, &r)
		h = r.Hash()
	}
	a := p.assert(t, h[:])
	return passkeySigned{Credential: credential, AuthenticatorData: a.AuthenticatorData, ClientDataJSON: a.ClientDataJSON, Signature: a.Signature}
}

// createdBy is what the signing page hands back after making p's passkey in the visit that start
// sends the user on: the passkey's credential and public key, and its one signature over the
// first-run record that names each record the daemon sent with the user filled in, as the page
// fills it in (D-397, a first run's records are signed by one passkey assertion over a record that
// names each of their hashes).
func createdBy(t *testing.T, p *softPasskey, credential string, start passkeyPage) passkeyCreated {
	t.Helper()
	out, fr := createdWith(t, p, credential, start, "")
	h := fr.Hash()
	a := p.assert(t, h[:])
	out.Signed = []passkeySigned{{Credential: credential, AuthenticatorData: a.AuthenticatorData, ClientDataJSON: a.ClientDataJSON, Signature: a.Signature}}
	return out
}

// createdWith is the passkey made and the first-run record the page would have it sign, naming
// task as the task's certificate's hash.
func createdWith(t *testing.T, p *softPasskey, credential string, start passkeyPage, task string) (passkeyCreated, FirstRun) {
	t.Helper()
	spki, err := x509.MarshalPKIXPublicKey(&p.key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	out := passkeyCreated{Credential: credential, PublicKey: b64Strict.EncodeToString(spki), Task: task}
	fr := FirstRun{Scheme: firstRunScheme, Task: task}
	for _, tmpl := range start.Templates {
		raw, _ := json.Marshal(tmpl)
		var probe struct{ Scheme int }
		_ = json.Unmarshal(raw, &probe)
		switch probe.Scheme {
		case passkeySharedScheme:
			var c SharedKeyCert
			_ = json.Unmarshal(raw, &c)
			c.User = p.ID(t)
			fr.Shared = HashString(c.Hash())
		case custodyScheme:
			var c MachineCustody
			_ = json.Unmarshal(raw, &c)
			c.User = p.ID(t)
			fr.Custody = HashString(c.Hash())
		default:
			t.Fatalf("the daemon sent a record under scheme %d to sign with a new passkey", probe.Scheme)
		}
	}
	return out, fr
}

// signThrough posts the passkey's signature of page's record and of each record the daemon
// sends after it, as the user going back and forth to the signing page does, and decodes the
// last answer into out: making a user signs the first certificate and then where the machine
// runs (D-373, the user's passkey attests where each of their machines runs).
func signThrough(t *testing.T, p *softPasskey, credential string, page passkeyPage, post func(signed passkeySigned) []byte, out any) {
	t.Helper()
	for i := 0; i < 8; i++ {
		raw := post(signedBy(t, p, credential, page))
		var next passkeyPage
		if json.Unmarshal(raw, &next) == nil && next.Status == "sign" && next.Error == "" {
			page = next
			continue
		}
		if out != nil {
			if err := json.Unmarshal(raw, out); err != nil {
				t.Fatalf("the last answer does not read: %v in %s", err, raw)
			}
		}
		return
	}
	t.Fatal("the daemon asked for more than eight signatures")
}

// localSign is signThrough on m's page.
func (m *machine) localSign(t *testing.T, p *softPasskey, credential string, page passkeyPage, out any) {
	t.Helper()
	signThrough(t, p, credential, page, func(s passkeySigned) []byte {
		return []byte(m.local(t, "/identity/passkey/signed", s, nil))
	}, out)
}

// A user is made on the daemon's page with a passkey: the signing page makes the
// passkey and hands back its public key, the daemon makes shared key 1, and the
// passkey's signature over its certificate makes the identity (D-309, a user's master key
// is a passkey for their domain's site). The browser is the software authenticator.
func makePasskeyUser(t *testing.T, m *machine, p *softPasskey) string {
	t.Helper()
	var start passkeyPage
	m.local(t, "/identity/passkey/create", createRequest{DisplayName: "Ann", MachineName: "laptop"}, &start)
	if start.Status != "create" || start.Create != "Ann" {
		t.Fatalf("the page was not sent to make a passkey: %+v", start)
	}
	spki, err := x509.MarshalPKIXPublicKey(&p.key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	if len(start.Templates) != 2 {
		t.Fatalf("the page was not sent the first certificate and the custody record to sign with the new passkey: %+v", start.Templates)
	}
	var first passkeyPage
	m.local(t, "/identity/passkey/created", passkeyCreated{Credential: "Y3JlZA", PublicKey: HashString([32]byte{}) + ""}, &first)
	if first.Error == "" {
		t.Fatal("a public key that is no key was taken")
	}
	// The passkey alone, or its two signatures in the wrong order, makes no identity: the page
	// signs the first certificate and the custody record in the visit that makes the passkey.
	m.local(t, "/identity/passkey/created", passkeyCreated{Credential: "Y3JlZA", PublicKey: b64Strict.EncodeToString(spki)}, &first)
	if first.Error == "" || m.d.id.HasUser() {
		t.Fatalf("a passkey handed back with no signature made the identity: %+v", first)
	}
	// A signature over the first certificate alone, as a page that signed each record apart would
	// give, makes no identity: the first run's records are signed together.
	apart, fr := createdWith(t, p, "Y3JlZA", start, "")
	certHash, _ := b64Strict.DecodeString(fr.Shared)
	one := p.assert(t, certHash)
	apart.Signed = []passkeySigned{{Credential: "Y3JlZA", AuthenticatorData: one.AuthenticatorData, ClientDataJSON: one.ClientDataJSON, Signature: one.Signature}}
	m.local(t, "/identity/passkey/created", apart, &first)
	if first.Error == "" || m.d.id.HasUser() {
		t.Fatalf("a signature over the certificate alone made the identity: %+v", first)
	}
	var done identityResult
	m.local(t, "/identity/passkey/created", createdBy(t, p, "Y3JlZA", start), &done)
	if done.Status != "created" || done.User != p.ID(t) {
		t.Fatalf("the identity was not made: %+v", done)
	}
	m.pk = p
	return done.User
}

func TestAUserIsMadeWithAPasskeyThroughTheSigningPage(t *testing.T) {
	m := newMachine(t)
	p := newSoftPasskey(t)
	user := makePasskeyUser(t, m, p)
	id := m.d.id
	if !id.HasUser() || id.User != user || id.Passkey != "Y3JlZA" || id.UserDisplayName != "Ann" || id.MachineID != "laptop" {
		t.Fatalf("this machine is not the passkey's user: %+v", id)
	}
	if st := m.d.members.UserState(user, nil); st.Current != 1 || !st.Machines[id.PeerID].Current {
		t.Fatalf("the first key and this machine are not current: %+v", st)
	}
	raw, err := os.ReadFile(filepath.Join(m.d.homeDirectory(), "identity.json"))
	var saved Identity
	if err != nil || json.Unmarshal(raw, &saved) != nil || saved.Passkey != "Y3JlZA" {
		t.Fatalf("identity.json does not keep the passkey's credential: %s %v", raw, err)
	}
}

// A new shared key for a passkey's user follows the current one, can disown it, and is
// signed on the signing page, with the certificate it disowns shown there; a signature
// from another passkey, or over a record nothing waits for, is refused.
func TestAPasskeysNewKeyFollowsTheCurrentOneAndCanDisownIt(t *testing.T) {
	m := newMachine(t)
	p := newSoftPasskey(t)
	user := makePasskeyUser(t, m, p)

	var page passkeyPage
	m.local(t, "/machines/newkey/passkey", passkeyNewKeyRequest{DisownFrom: 1}, &page)
	if page.Status != "sign" || page.Disowned == nil || page.Credential != "Y3JlZA" {
		t.Fatalf("the page was not sent to sign a disowning key with the key it disowns: %+v", page)
	}
	var refused passkeyPage
	m.local(t, "/identity/passkey/signed", signedBy(t, newSoftPasskey(t), "other", page), &refused)
	if !strings.Contains(refused.Error, "choose the one you made cogmer with") {
		t.Fatalf("another passkey's signature was not refused as such: %+v", refused)
	}
	// The refused signature ended the wait, so the user starts again.
	m.local(t, "/machines/newkey/passkey", passkeyNewKeyRequest{DisownFrom: 1}, &page)
	var res newKeyResult
	m.local(t, "/identity/passkey/signed", signedBy(t, p, "Y3JlZA", page), &res)
	if res.Status != "certified" || res.Version != 2 {
		t.Fatalf("the new key was not certified: %+v", res)
	}
	st := m.d.members.UserState(user, nil)
	if st.Current != 2 || !st.Disowned[1] || !st.Machines[m.d.id.PeerID].Current {
		t.Fatalf("version 2 does not disown 1 with this machine current: current %d, disowned %v", st.Current, st.Disowned)
	}
	if notices := m.d.members.KeyNotices(m.d.id); len(notices) != 0 {
		t.Fatalf("the machine that made the key announces it: %+v", notices)
	}
	var stale passkeyPage
	m.local(t, "/identity/passkey/signed", signedBy(t, p, "Y3JlZA", page), &stale)
	if !strings.Contains(stale.Error, "Nothing here was waiting") {
		t.Fatalf("a signature over a record nothing waits for was taken: %+v", stale)
	}
}

// The daemon's page asks only this machine's name, and the signing page asks the name colleagues will
// see of a user who says they are new to cogmer, and hands it back with the passkey (D-426, the signing
// page asks whether the user is new to cogmer before it asks for a passkey). A passkey handed back with
// no name makes no identity.
func TestANewUsersNameComesBackFromTheSigningPage(t *testing.T) {
	m := newMachine(t)
	p := newSoftPasskey(t)
	var start passkeyPage
	m.local(t, "/identity/passkey/create", createRequest{MachineName: "laptop"}, &start)
	if start.Status != "create" || start.Create != "" {
		t.Fatalf("the page was not sent to make a passkey with the name left to the signing page: %+v", start)
	}
	created := createdBy(t, p, "Y3JlZA", start)
	var refused identityResult
	m.local(t, "/identity/passkey/created", created, &refused)
	if refused.Status == "created" || !strings.Contains(refused.Error, "no name") || m.d.id.HasUser() {
		t.Fatalf("a passkey handed back with no name made an identity: %+v", refused)
	}
	created.Name = "Ann"
	var done identityResult
	m.local(t, "/identity/passkey/created", created, &done)
	if done.Status != "created" || m.d.id.UserDisplayName != "Ann" {
		t.Fatalf("the name the signing page handed back is not the user's: %+v %q", done, m.d.id.UserDisplayName)
	}
}
