package main

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"
)

// --- removing a machine from the identity page ---
//
// Removing a machine happens in the daemon's page, where a person sees it and the model does
// not (D-231, a user's machines are managed from one command that opens the view). It is a notice
// the user's passkey signs on the signing page, a machine's removal of itself included (D-220, a
// removal is a notice, and each room's cutoff is an event the user's machines post), and certifies
// nothing anew (D-445, a machine's certificate is the custody record its user's passkey signs, and
// a user has no shared key). Every route here is guarded (D-087, the local API requires a header
// that a web page cannot send).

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

// removableMachine is the custody record of one of the user's machines that is not removed
// already, which is what the page offers to remove.
func (d *Daemon) removableMachine(machine string) (MachineCustody, error) {
	if !d.id.HasUser() {
		return MachineCustody{}, errors.New("this machine speaks for no user")
	}
	c, ok := d.members.countingMachines(d.id.User)[machine]
	if !ok {
		return MachineCustody{}, errors.New("that is not one of your machines, or it is removed already")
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
// user is using (D-220). It names the machines the removed machine had put on the list this
// machine takes, so that they stay on every list (D-222, a machine tells every machine it knows
// of each machine it adds, until each has acknowledged).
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
	added := d.members.UserState(id.User, nil).AddedBy(req.Machine, id.PeerID)
	notice, err := NewRemoval(id.User, req.Machine, req.Answer == removeOthersCanUse, added)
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
