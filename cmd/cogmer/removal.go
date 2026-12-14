package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"sort"
	"time"
)

// --- removing a machine, and certifying a new shared key, from the identity page ---
//
// Both acts happen in the daemon's page, where a person sees them and the model does
// not (D-231, a user's machines are managed from one command that opens the view).
// Removing a machine is a notice the user's passkey signs on the signing page, a machine's
// removal of itself included (D-220, a removal is a notice, and each room's cutoff is an
// event the user's machines post). Certifying a new shared key takes the passkey's signature
// too (D-309, a user's master key is a passkey for their domain's site). Every route here is
// guarded (D-087, the local API requires a header that a web page cannot send).

// The page's three answers to whether someone other than the user could still use the machine
// (D-220): yes or the user does not know, no because it was wiped or destroyed, and no because
// it is in the user's hands, which also has it asked to erase its key when it next answers
// (D-252, a removed machine the user holds is asked to erase its key when it next answers).
const (
	removeOthersCanUse = "others"
	removeWiped        = "wiped"
	removeHeld         = "held"
)

type removeRequest struct {
	Machine string `json:"machine"`
	// Answer is one of the three answers above. The machine the user is using is in their
	// hands, so a removal of it takes none.
	Answer string `json:"answer,omitempty"`
}

// removableMachine is the certificate of one of the user's machines that is not
// removed already, which is what the page offers to remove.
func (d *Daemon) removableMachine(machine string) (MachineCert, error) {
	if !d.id.HasUser() {
		return MachineCert{}, errors.New("this machine speaks for no user")
	}
	certs, _ := d.members.displayCerts(d.id.User)
	c, ok := certs[machine]
	if !ok {
		return MachineCert{}, errors.New("that is not one of your machines, or it is removed already")
	}
	return c, nil
}

// handleRemove sends the user to the signing page with the notice that removes one of their
// machines, and keeps it once the passkey signs it, when the identity loop sends it to every
// colleague and to the user's other machines until each acknowledges (D-225, a machine sends
// each removal to every colleague it knows until each acknowledges).
func (d *Daemon) handleRemove(w http.ResponseWriter, r *http.Request) {
	var req removeRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	page, err := d.removeMachine(req)
	if err != nil {
		writeJSON(w, passkeyPage{Error: err.Error()})
		return
	}
	writeJSON(w, page)
}

// removeMachine makes the notice the page asked for and has it wait for the passkey. The
// notice says whether someone other than the user could still use the machine, as the user
// answered, and a machine removing itself says that nobody could, since it is the machine the
// user is using (D-220).
func (d *Daemon) removeMachine(req removeRequest) (passkeyPage, error) {
	id := d.id
	if !IsP256ID(id.User) {
		return passkeyPage{}, errors.New("only your passkey removes a machine, and this machine's user has none")
	}
	if _, err := d.removableMachine(req.Machine); err != nil {
		return passkeyPage{}, err
	}
	self := req.Machine == id.PeerID
	switch {
	case self:
		req.Answer = ""
	case req.Answer != removeOthersCanUse && req.Answer != removeWiped && req.Answer != removeHeld:
		return passkeyPage{}, errors.New("say whether someone other than you could still use the machine")
	}
	notice, err := NewRemoval(id.User, req.Machine, req.Answer == removeOthersCanUse)
	if err != nil {
		return passkeyPage{}, err
	}
	act := &passkeyAct{created: time.Now(), queue: []any{notice}, finish: func(signed []any) (any, error) {
		return d.keepRemoval(signed[0].(Removal), req.Answer == removeHeld)
	}}
	return d.awaitPasskey(act, id.Passkey)
}

// keepRemoval keeps a notice the passkey signed. A machine the user said is in their hands is
// owed the request to erase its key (D-252), and a machine that removed itself erases its own
// key once the notice is delivered (eraseOnceDelivered).
func (d *Daemon) keepRemoval(notice Removal, held bool) (identityResult, error) {
	raw, err := json.Marshal(notice)
	if err != nil {
		return identityResult{}, err
	}
	if _, _, err := d.members.PutIdentityRecord(RecordRemoval, notice.User, raw); err != nil {
		return identityResult{}, err
	}
	h := notice.Hash()
	if notice.Machine == d.id.PeerID {
		if err := d.markRemovedItself(hex.EncodeToString(h[:])); err != nil {
			return identityResult{}, err
		}
	}
	if held && notice.Machine != d.id.PeerID {
		if err := d.members.oweErasure(notice.Machine, hex.EncodeToString(h[:])); err != nil {
			return identityResult{}, err
		}
	}
	log.Printf("identity: removed machine %s, notice %.16s", PeerName(notice.Machine), hex.EncodeToString(h[:]))
	d.notify()
	d.inBackground(func() { d.pushIdentityRecords(time.Now()) })
	return identityResult{Status: "removed"}, nil
}

// markRemovedItself records in identity.json the notice with which this machine removed itself.
func (d *Daemon) markRemovedItself(notice string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	next := *d.id
	next.RemovedItself = notice
	if err := saveIdentityIn(d.homeDirectory(), &next); err != nil {
		return err
	}
	d.id = &next
	return nil
}

// --- certifying a new shared key ---

type keyMachine struct {
	Machine string `json:"machine"`
	Name    string `json:"name"`
	Serial  uint64 `json:"serial"`
	Self    bool   `json:"self,omitempty"`
	Removed bool   `json:"removed,omitempty"`
	Current bool   `json:"current"`
}

type newKeyPreview struct {
	Version  uint64       `json:"version"`
	Machines []keyMachine `json:"machines"`
	Error    string       `json:"error,omitempty"`
}

func (d *Daemon) newKeyPreview() newKeyPreview {
	id := d.id
	if !id.HasUser() {
		return newKeyPreview{Error: "this machine speaks for no user"}
	}
	rs, _, err := d.members.IdentityRecords(id.User)
	if err != nil {
		return newKeyPreview{Error: err.Error()}
	}
	st := Resolve(id.User, rs)
	out := newKeyPreview{Version: st.Current + 1}
	for k, ms := range st.Machines {
		out.Machines = append(out.Machines, keyMachine{Machine: k, Name: d.members.machineName(id.User, k, ms.Cert.Name), Serial: ms.Cert.Serial,
			Self: k == id.PeerID, Removed: ms.Removed, Current: ms.Current})
	}
	sort.Slice(out.Machines, func(i, j int) bool {
		if out.Machines[i].Serial != out.Machines[j].Serial {
			return out.Machines[i].Serial < out.Machines[j].Serial
		}
		return out.Machines[i].Machine < out.Machines[j].Machine
	})
	return out
}

func (d *Daemon) handleNewKeyPreview(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, d.newKeyPreview())
}

type newKeyRequest struct {
	// Machines is the keys of the user's machines to certify again under the new key.
	// This machine is certified whether or not it is named.
	Machines []string `json:"machines"`
}

type newKeyResult struct {
	Status    string `json:"status,omitempty"`
	Version   uint64 `json:"version,omitempty"`
	Machines  int    `json:"machines,omitempty"`
	Suspended int    `json:"suspended,omitempty"`
	Error     string `json:"error,omitempty"`
}

// newKeyPlan is a new shared key made, waiting for the passkey to sign its certificate on the
// signing page (D-309, a user's master key is a passkey for their domain's site).
type newKeyPlan struct {
	st       *UserState
	version  uint64
	shared   ed25519.PrivateKey
	machines []string
}

// planNewKey makes the new shared key, whose certificate follows the current one, so that its
// version is one more.
func (d *Daemon) planNewKey(machines []string) (*newKeyPlan, error) {
	id := d.id
	if !id.HasUser() {
		return nil, errors.New("this machine speaks for no user; recover instead")
	}
	rs, _, err := d.members.IdentityRecords(id.User)
	if err != nil {
		return nil, err
	}
	st := Resolve(id.User, rs)
	_, shared, err := ed25519.GenerateKey(nil)
	if err != nil {
		return nil, err
	}
	return &newKeyPlan{st: st, version: st.Current + 1, shared: shared, machines: machines}, nil
}

// finishNewKey keeps the new key's certificate, certifies again each machine the user kept,
// and has this machine take the new key and its new chain.
func (d *Daemon) finishNewKey(plan *newKeyPlan, sharedCert SharedKeyCert) (newKeyResult, error) {
	id := d.id
	st, version, shared := plan.st, plan.version, plan.shared
	records := []pendingRecord{{RecordShared, sharedCert}}
	// The machines the user kept, under their own keys, names, kinds and serials. A
	// removed machine is certified again too when kept, since a suspended machine's
	// turns count for nothing.
	want := map[string]bool{id.PeerID: true}
	for _, m := range plan.machines {
		want[m] = true
	}
	var own MachineCert
	certified, suspended := 0, 0
	for k, ms := range st.Machines {
		if !want[k] {
			suspended++
			continue
		}
		pub, err := PublicFromPeerID(k)
		if err != nil {
			continue
		}
		c := CertifyMachine(shared, id.User, version, pub, ms.Cert.Kind, ms.Cert.Name, ms.Cert.Serial)
		if k == id.PeerID {
			own = c
		}
		records = append(records, pendingRecord{RecordMachine, c})
		certified++
	}
	if own.Machine == "" {
		return newKeyResult{}, errors.New("this machine's own certificate is not among your records")
	}
	for _, rec := range records {
		raw, err := json.Marshal(rec.body)
		if err != nil {
			return newKeyResult{}, err
		}
		if _, _, err := d.members.PutIdentityRecord(rec.kind, id.User, raw); err != nil {
			return newKeyResult{}, err
		}
	}
	// The user made this key here, so this machine tells them nothing of it (D-311).
	d.members.markKeyNotice(id.User, sharedCert.Hash(), "made")
	if err := d.becomeUser(id.User, "", Chain{Shared: sharedCert, Machine: own}, shared, version); err != nil {
		return newKeyResult{}, err
	}
	log.Printf("identity: certified shared key version %d, %d machine(s) certified again", version, certified)
	d.notify()
	return newKeyResult{Status: "certified", Version: version, Machines: certified, Suspended: suspended}, nil
}

// pendingRecord is a record made while a new key is certified, kept once all are made.
type pendingRecord struct {
	kind string
	body any
}

// --- the new shared key reaching the user's other machines ---

// sharedKeyGift is the shared key one of the user's machines sends another over the
// pinned connection of an exchange of the user's records, so that every machine the
// user keeps holds the current key (D-219, every machine the user adds holds the
// shared key). It travels only between two machines of the user, each of which has
// proved its key on the connection and its chain in the request.
type sharedKeyGift struct {
	Version uint64 `json:"version"`
	Key     string `json:"key"`
}

// giftFor is the current shared key for machine, when this machine holds it and
// machine is a current, unremoved machine of the user that holds an older one.
func (d *Daemon) giftFor(machine string, theirs uint64) *sharedKeyGift {
	if !d.id.HasUser() {
		return nil
	}
	shared, version, ok, err := loadSharedKeyIn(d.homeDirectory())
	if err != nil || !ok || theirs >= version {
		return nil
	}
	st := d.members.UserState(d.id.User, nil)
	if version != st.Current || st.SharedKeys[version] != PeerIDFromPublic(shared.Public().(ed25519.PublicKey)) {
		return nil
	}
	ms, ok := st.Machines[machine]
	// Only a machine holds the shared key (D-219, a user is a master key that certifies
	// machines through a shared key).
	if !ok || !ms.Current || ms.Removed || ms.Cert.Kind != KindMachine {
		return nil
	}
	return &sharedKeyGift{Version: version, Key: base64.RawURLEncoding.EncodeToString(shared)}
}

// heldSharedVersion is the version of the shared key this machine holds, 0 for none.
func (d *Daemon) heldSharedVersion() uint64 {
	_, v, ok, err := loadSharedKeyIn(d.homeDirectory())
	if err != nil || !ok {
		return 0
	}
	return v
}

// acceptGift keeps a shared key another of the user's machines sent, when it is the
// winning key of the user's current version, newer than the one held, and this machine
// is certified under it and not removed.
func (d *Daemon) acceptGift(g *sharedKeyGift, from string) {
	if g == nil || !d.id.HasUser() || g.Version <= d.heldSharedVersion() {
		return
	}
	st := d.members.UserState(d.id.User, nil)
	if g.Version != st.Current {
		return
	}
	raw, err := base64.RawURLEncoding.DecodeString(g.Key)
	if err != nil || len(raw) != ed25519.PrivateKeySize {
		return
	}
	key := ed25519.PrivateKey(raw)
	if PeerIDFromPublic(key.Public().(ed25519.PublicKey)) != st.SharedKeys[g.Version] {
		log.Printf("lists: %s sent a shared key that is not the user's key of version %d; it was not kept", PeerName(from), g.Version)
		return
	}
	if ms, ok := st.Machines[d.id.PeerID]; !ok || !ms.Current || ms.Removed {
		return
	}
	if err := saveSharedKeyIn(d.homeDirectory(), key, g.Version); err != nil {
		log.Printf("lists: could not keep the shared key of version %d: %v", g.Version, err)
		return
	}
	log.Printf("lists: this machine now holds the shared key of version %d, from %s", g.Version, PeerName(from))
}
