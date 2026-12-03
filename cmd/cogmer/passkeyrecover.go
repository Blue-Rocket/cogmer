package main

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// A passkey's user who has lost every machine recovers on a new one from a copy of the
// user's chain of shared-key certificates that the user's domain keeps (D-309, a user's master key
// is a passkey for their domain's site). A new certificate names the current one (D-310, a
// shared key's version is the length of the chain of certificates that leads to it), so a
// machine that holds none of the user's records cannot certify a key that outranks the
// chain without first fetching it. The copy holds only records the passkey signed, which
// the directory can withhold or serve stale and cannot forge, since a receiver accepts a
// certificate only when its chain verifies and the longest valid chain wins.

// chainDirectory is the copy of each passkey user's chain that the user's domain keeps. A
// machine publishes its user's chain, with the passkey's credential so that a new
// machine can find the user from the passkey alone, and a recovering machine looks up
// every chain filed under the credential the passkey answered with. The directory files a
// chain under a credential only when the passkey's assertion over the chain's head, which
// the head carries, verifies under the chain's user, so every chain filed is one its
// user's passkey signed. WebAuthn signs no credential's identifier, so nothing proves to
// the directory that the credential is that user's: a recovering machine takes the chain
// whose user's key verifies the assertion the passkey gave it, and a chain filed under
// another's credential is passed over rather than refusing the recovery. A machine publishes
// with the chain the certificates of each of the user's hosted machines it holds, which the
// directory files only when they verify and name the user, so that the signing page returns a
// signature to a hosted machine's page for a passkey made elsewhere (D-309), and the user's
// stamp, which the directory files only when it stamps the user, so that a machine that
// recovers takes it from the copy (D-370, a passkey user counts only with a stamp from
// cogmer's stamp service).
//
// Each machine also files its own certificate and custody record (D-402, every machine's
// certificate and custody record is filed with the domain's copy of chains) as machines, at most 64:
// the directory files them only when each is of kind machine, certified by the shared key of the
// chain version its certificate names, with a custody record saying the machine runs on a computer
// the user controls or one their domain's operator hosts, which the user's passkey signed, and refuses a
// filing that holds a cloud key whole. It keeps the newest certificate of each machine key, drops
// no machine a filing leaves out, and answers in a lookup every machine it holds that the shared
// key of any version of the chain it keeps certified. A reader keeps only those the head's shared
// key certified (machineKeys), so that a cloud task approved from a browser that never signed for
// the user's computer reaches it.
type chainDirectory interface {
	Publish(user, credential string, chain []SharedKeyCert, hosting []Hosting, stamp *UserStamp, machine *FiledMachine) error
	Lookup(credential string) ([]filedChain, error)
}

// FiledMachine is a machine's certificate and custody record as the directory files them.
type FiledMachine struct {
	Certificate MachineCert     `json:"machine"`
	Custody     *MachineCustody `json:"custody,omitempty"`
}

// filedChain is one chain the directory holds under a credential, with the certificates of
// the user's hosted machines, the user's stamp and each machine's certificate and custody record.
type filedChain struct {
	User     string          `json:"user"`
	Chain    []SharedKeyCert `json:"chain"`
	Hosting  []Hosting       `json:"hosting,omitempty"`
	Stamp    *UserStamp      `json:"stamp,omitempty"`
	Machines []FiledMachine  `json:"machines,omitempty"`
}

// machineKeys are the keys of the machines f files whose certificate the head of f's chain's
// shared key signed and whose custody record the user's passkey signed, so that the copy can
// leave a machine out and cannot add one.
func (f filedChain) machineKeys() []string {
	st := Resolve(f.User, RecordSet{Shared: f.Chain})
	if st.Current == 0 {
		return nil
	}
	shared, err := PublicFromPeerID(st.SharedKeys[st.Current])
	if err != nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, m := range f.Machines {
		c := m.Certificate
		if seen[c.Machine] || c.User != f.User || c.SharedVersion != st.Current || c.Kind != KindMachine || c.VerifyBy(shared) != nil {
			continue
		}
		if m.Custody == nil || m.Custody.VerifyFor(f.User, c.Machine) != nil || (m.Custody.Where != CustodyControlled && m.Custody.Where != CustodyHosted) {
			continue
		}
		seen[c.Machine] = true
		out = append(out, c.Machine)
	}
	return out
}

// assertionChallenge is the challenge an assertion's client data names, so that an
// assertion over a challenge the signing page chose can be checked against a key.
func assertionChallenge(a Assertion) ([32]byte, error) {
	var h [32]byte
	cdj, err := b64Strict.DecodeString(a.ClientDataJSON)
	if err != nil {
		return h, err
	}
	var cd clientData
	if err := json.Unmarshal(cdj, &cd); err != nil {
		return h, err
	}
	raw, err := b64Strict.DecodeString(cd.Challenge)
	if err != nil || len(raw) != 32 {
		return h, errors.New("the assertion's challenge is not 32 bytes")
	}
	copy(h[:], raw)
	return h, nil
}

// publishChain sends the user's chain to the directory, when there is one, so that the
// user can recover from it after losing every machine. A failure is logged and changes
// nothing here: the chain is the user's own records, which every machine holds, and the
// next certificate publishes it again.
func (d *Daemon) publishChain() {
	if d.directory == nil || !d.id.HasUser() || !IsP256ID(d.id.User) || d.id.Passkey == "" {
		return
	}
	chain, ok := d.sharedChain()
	if !ok {
		return
	}
	own := Chain{Shared: d.id.Chain.Shared}
	d.withStamp(&own)
	machine := d.ownFiling()
	// A machine files only its own records, since one that has not heard of another machine's
	// newer certificates would file stale ones for it (D-402, every machine's certificate and
	// custody record is filed with the domain's copy of chains): a hosted machine files its
	// operator's certificates of itself, and any other machine files none.
	var hosting []Hosting
	if h := d.id.Chain.Hosting; h != nil {
		hosting = []Hosting{*h}
	}
	if err := d.directory.Publish(d.id.User, d.id.Passkey, chain, hosting, own.Stamp, machine); err != nil {
		log.Printf("identity: the copy of your keys at %s was not updated: %v", d.domain(), err)
		return
	}
	d.markFiled(machine)
}

// ownFiling is this machine's certificate and custody record, or nil for a cloud session or a
// machine whose chain carries no custody record.
func (d *Daemon) ownFiling() *FiledMachine {
	c := d.id.Chain
	// A cloud key is never filed, and the copy refuses a filing that holds one whole.
	if c == nil || c.IsSession() || c.IsTask() || c.Custody == nil || c.Machine.Machine != d.id.PeerID || c.Machine.Kind != KindMachine ||
		(c.Custody.Where != CustodyControlled && c.Custody.Where != CustodyHosted) {
		return nil
	}
	return &FiledMachine{Certificate: c.Machine, Custody: c.Custody}
}

// filedMachineFile holds the hash of this machine's certificate and custody record as last filed,
// so that a machine whose certificate changed files it again at its next daily check.
const filedMachineFile = "filed-machine"

func filingHash(m *FiledMachine) string {
	if m == nil {
		return ""
	}
	raw, _ := json.Marshal(m)
	return HashString(sha256.Sum256(raw))
}

func (d *Daemon) markFiled(m *FiledMachine) {
	if m == nil {
		return
	}
	_ = os.WriteFile(filepath.Join(d.homeDirectory(), filedMachineFile), []byte(filingHash(m)+"\n"), 0o600)
}

// fileIfChanged files this machine's chain and its own certificate and custody record when they
// differ from what it last filed, as after another machine certified it under a new shared key.
func (d *Daemon) fileIfChanged() {
	if d.directory == nil || !d.id.HasUser() || !IsP256ID(d.id.User) || d.id.Passkey == "" {
		return
	}
	m := d.ownFiling()
	if m == nil {
		return
	}
	raw, _ := os.ReadFile(filepath.Join(d.homeDirectory(), filedMachineFile))
	if strings.TrimSpace(string(raw)) == filingHash(m) {
		return
	}
	d.publishChain()
}

// sharedChain is the user's chain of shared-key certificates from version 1 to the head, as
// this machine holds it, and false when it lacks one of them.
func (d *Daemon) sharedChain() ([]SharedKeyCert, bool) {
	st := d.members.UserState(d.id.User, nil)
	var chain []SharedKeyCert
	for v := uint64(1); v <= st.Current; v++ {
		h, ok := st.SharedCerts[v]
		if !ok {
			return nil, false
		}
		c, ok := d.ownSharedCert(HashString(h))
		if !ok {
			return nil, false
		}
		chain = append(chain, c)
	}
	return chain, len(chain) > 0
}

// pendingRecover is a recovery waiting for the passkey to say which it is.
type pendingRecover struct {
	created          time.Time
	display, machine string
}

// handlePasskeyRecover starts a recovery on a machine with no identity: the page sends
// the user to the signing page to have the passkey answer, which names its credential.
func (d *Daemon) handlePasskeyRecover(w http.ResponseWriter, r *http.Request) {
	var req createRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	switch {
	case d.isCloudSession():
		writeJSON(w, passkeyPage{Error: cloudNoPhrase})
		return
	case d.id.HasUser():
		writeJSON(w, passkeyPage{Error: "This machine speaks for a user already."})
		return
	case d.directory == nil:
		writeJSON(w, passkeyPage{Error: fmt.Sprintf("Recovering with your passkey needs the copy of your keys that %s keeps, and this machine has none to reach.", d.domain())})
		return
	}
	display, machine := sanitizeName(req.DisplayName), sanitizeName(req.MachineName)
	if display == "" || machine == "" {
		writeJSON(w, passkeyPage{Error: "Give the name your colleagues will see and this machine's name."})
		return
	}
	d.flows.mu.Lock()
	d.flows.passkeyRecover = &pendingRecover{created: time.Now(), display: display, machine: machine}
	d.flows.mu.Unlock()
	writeJSON(w, passkeyPage{Status: "identify"})
}

// handlePasskeyIdentified takes the credential the passkey answered with, fetches the
// user's chain from the directory, verifies it, and sends the user to sign a new shared
// key on top of its head, which certifies this machine. Every machine of the user's not
// certified under the new key is suspended (D-234, a machine not certified under the
// current shared key is suspended until it is certified again).
func (d *Daemon) handlePasskeyIdentified(w http.ResponseWriter, r *http.Request) {
	var req passkeySigned
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	d.flows.mu.Lock()
	pr := d.flows.passkeyRecover
	d.flows.mu.Unlock()
	if pr == nil || time.Since(pr.created) > passkeyTTL || d.id.HasUser() || d.directory == nil {
		writeJSON(w, passkeyPage{Error: "Nothing here was waiting for your passkey. Start again from this page."})
		return
	}
	filed, err := d.directory.Lookup(req.Credential)
	if err != nil {
		writeJSON(w, passkeyPage{Error: fmt.Sprintf("%s has no copy of the keys of that passkey: %v", d.domain(), err)})
		return
	}
	// The passkey's answer names its key only by verifying under it, so the chain taken is
	// the one whose user's key verifies the answer.
	answer := Assertion{AuthenticatorData: req.AuthenticatorData, ClientDataJSON: req.ClientDataJSON, Signature: req.Signature}
	challenge, err := assertionChallenge(answer)
	var user string
	var chain []SharedKeyCert
	var stamp *UserStamp
	for _, f := range filed {
		if err == nil && answer.VerifyBy(f.User, challenge) == nil {
			user, chain = f.User, f.Chain
			if f.Stamp != nil && f.Stamp.VerifyFor(user) == nil && !d.members.stampKeyWithdrawn(f.Stamp.KeyCert.Key) {
				stamp = f.Stamp
			}
			break
		}
	}
	if user == "" {
		writeJSON(w, passkeyPage{Error: d.domain() + " has no copy of the keys of that passkey."})
		return
	}
	st := Resolve(user, RecordSet{Shared: chain})
	head, ok := st.SharedCerts[st.Current]
	if !ok {
		writeJSON(w, passkeyPage{Error: "The copy of your keys at " + d.domain() + " holds no certificate that verifies."})
		return
	}
	for _, c := range chain {
		raw, err := json.Marshal(c)
		if err == nil {
			_, _, _ = d.members.PutIdentityRecord(RecordShared, user, raw)
		}
	}
	sharedPub, shared, err := ed25519.GenerateKey(nil)
	if err != nil {
		writeJSON(w, passkeyPage{Error: err.Error()})
		return
	}
	version := st.Current + 1
	cert := SharedKeyCert{Scheme: passkeySharedScheme, User: user, Version: version,
		SharedKey: PeerIDFromPublic(sharedPub), Previous: HashString(head)}
	credential := req.Credential
	act := &passkeyAct{created: time.Now(), queue: []any{cert}, finish: func(signed []any) (any, error) {
		c := signed[0].(SharedKeyCert)
		chain := Chain{Shared: c,
			Machine: CertifyMachine(shared, user, version, d.id.private.Public().(ed25519.PublicKey), KindMachine, pr.machine, 1)}
		// A machine that recovers holds none of the user's records, so it takes the user's
		// stamp from the copy, and asks the stamp service only when the copy has none (D-370).
		// A colleague that already holds one accepts the user without it.
		if stamp != nil {
			chain.Stamp = stamp
		} else if s, err := requestStamp(context.Background(), user); err == nil {
			chain.Stamp = &s
		} else {
			log.Printf("identity: no stamp for the recovered user: %v", err)
		}
		d.flows.mu.Lock()
		d.flows.passkeyRecover, d.flows.passkeyUser = nil, ""
		d.flows.mu.Unlock()
		// The keys before it were the user's before this machine was, and this one the
		// user made here, so none of them is a notice here (D-311).
		for _, h := range st.SharedCerts {
			d.members.markKeyNotice(user, h, "held")
		}
		d.members.markKeyNotice(user, c.Hash(), "made")
		if err := d.becomeUser(user, pr.display, chain, shared, version); err != nil {
			return nil, err
		}
		if err := d.setPasskey(credential); err != nil {
			return nil, err
		}
		d.publishChain()
		log.Printf("identity: recovered user %.24s with a passkey, shared key version %d", user, version)
		d.notify()
		return identityResult{Status: "created", User: user}, nil
	}}
	d.flows.mu.Lock()
	d.flows.passkeyUser = user
	d.flows.mu.Unlock()
	next, err := d.awaitPasskey(act, credential)
	if err != nil {
		writeJSON(w, passkeyPage{Error: err.Error()})
		return
	}
	writeJSON(w, next)
}
