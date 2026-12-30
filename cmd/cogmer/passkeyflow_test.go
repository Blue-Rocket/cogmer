package main

import (
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// recordOfSignURL is the record a signing page's address carries, as the page reads it.
func recordOfSignURL(t *testing.T, signURL string) json.RawMessage {
	t.Helper()
	_, frag, ok := strings.Cut(signURL, "#")
	v, err := url.ParseQuery(frag)
	if !ok || err != nil || v.Get("mode") != "sign" {
		t.Fatalf("%s is not the signing page's address with a record to sign", signURL)
	}
	raw, err := base64.RawURLEncoding.DecodeString(v.Get("record"))
	if err != nil {
		t.Fatalf("the record in %s does not read: %v", signURL, err)
	}
	return raw
}

// signedFromURL is what the signing page hands back for the record its address carries.
func signedFromURL(t *testing.T, p *softPasskey, signURL string) passkeySigned {
	t.Helper()
	return signedBy(t, p, "Y3JlZA", passkeyPage{Record: recordOfSignURL(t, signURL)})
}

// signedBy is what the signing page hands back for the record a page response names,
// as softPasskey signs it.
func signedBy(t *testing.T, p *softPasskey, credential string, page passkeyPage) passkeySigned {
	t.Helper()
	raw, _ := json.Marshal(page.Record)
	var probe struct{ Scheme int }
	_ = json.Unmarshal(raw, &probe)
	var h [32]byte
	switch probe.Scheme {
	case custodyScheme:
		var c MachineCustody
		_ = json.Unmarshal(raw, &c)
		h = c.Hash()
		// A restored machine's custody record goes with the retirement of its old key, and the
		// signing page has the passkey sign the restore record that names both (D-397).
		if page.Retires != nil {
			h = restorePair{Custody: c, Retirement: *page.Retires}.record().Hash()
		}
	case actApprovalScheme:
		var a ActApproval
		_ = json.Unmarshal(raw, &a)
		h = a.Hash()
	case linkInviteScheme:
		var l LinkInvite
		_ = json.Unmarshal(raw, &l)
		h = l.Hash()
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
// last answer into out.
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

// A user is made on the daemon's page with a passkey: the signing page makes the passkey and hands
// back its public key, and the passkey's one signature over the first-run record that names the
// machine's custody record makes the identity (D-309, a user's master key is a passkey for their
// domain's site; D-397, a first run's records are signed by one passkey assertion over a record that names each of their hashes). The browser is the software authenticator.
func makePasskeyUser(t *testing.T, m *machine, p *softPasskey) string {
	t.Helper()
	var start passkeyPage
	// The page names back the kept command it shows, as identity.html does.
	kept := ""
	if pv := m.d.identityState().Pending; pv != nil {
		kept = pv.Digest
	}
	m.local(t, "/identity/passkey/create", createRequest{DisplayName: "Ann", MachineName: "laptop", Kept: kept}, &start)
	if start.Status != "create" || start.Create != "Ann" {
		t.Fatalf("the page was not sent to make a passkey: %+v", start)
	}
	spki, err := x509.MarshalPKIXPublicKey(&p.key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	if len(start.Templates) != 1 {
		t.Fatalf("the page was not sent the custody record alone to sign with the new passkey: %+v", start.Templates)
	}
	var first passkeyPage
	m.local(t, "/identity/passkey/created", passkeyCreated{Credential: "Y3JlZA", PublicKey: HashString([32]byte{}) + ""}, &first)
	if first.Error == "" {
		t.Fatal("a public key that is no key was taken")
	}
	// The passkey alone makes no identity: the page signs the first run's records in the visit that
	// makes the passkey.
	m.local(t, "/identity/passkey/created", passkeyCreated{Credential: "Y3JlZA", PublicKey: b64Strict.EncodeToString(spki)}, &first)
	if first.Error == "" || m.d.id.HasUser() {
		t.Fatalf("a passkey handed back with no signature made the identity: %+v", first)
	}
	// A signature over the custody record alone, as a page that signed each record apart would
	// give, makes no identity: the first run's records are signed together.
	apart, fr := createdWith(t, p, "Y3JlZA", start, "")
	custHash, _ := b64Strict.DecodeString(fr.Custody)
	one := p.assert(t, custHash)
	apart.Signed = []passkeySigned{{Credential: "Y3JlZA", AuthenticatorData: one.AuthenticatorData, ClientDataJSON: one.ClientDataJSON, Signature: one.Signature}}
	m.local(t, "/identity/passkey/created", apart, &first)
	if first.Error == "" || m.d.id.HasUser() {
		t.Fatalf("a signature over the custody record alone made the identity: %+v", first)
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
	if st := m.d.members.UserState(user, nil); !st.Current(id.PeerID) {
		t.Fatalf("this machine does not count: %+v", st)
	}
	raw, err := os.ReadFile(filepath.Join(m.d.homeDirectory(), "identity.json"))
	var saved Identity
	if err != nil || json.Unmarshal(raw, &saved) != nil || saved.Passkey != "Y3JlZA" {
		t.Fatalf("identity.json does not keep the passkey's credential: %s %v", raw, err)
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
