package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// --- a restored machine waiting for its user's passkey ---
//
// `cogmer rekey` gives a machine restored from a copy taken while it ran a new key (D-367, a
// machine restored from a copy taken while it ran is given a new key), and no record the user's
// passkey signed says where that key runs, so every colleague's machine and every other machine of
// the user's refuses it for a live act (D-373, the user's passkey attests where each of their
// machines runs). The re-key leaves a mark in the state directory, and while the mark is there and
// the chain carries no custody record for the machine's key, the machine's status, its page and
// the start of each Claude Code session say that it was restored, that colleagues cannot reach it until the user
// signs, and where to sign. The machine keeps everything it holds meanwhile, and once the passkey
// signs the custody record and the retirement of the old key with one assertion, the record joins
// its chain, is filed with the domain's copy of chains, and the machine sends the retirement and
// what else it owes.

// restoredMarkFile is the mark `cogmer rekey` leaves. It holds the old key, which the retirement
// names; the file's presence is what the session-start hook tests for, without running the
// program.
const restoredMarkFile = "restored"

func restoredMarkPath(dir string) string { return filepath.Join(dir, restoredMarkFile) }

// markRestored leaves the mark in dir, naming old, the key the re-key retires.
func markRestored(dir, old string) error {
	return writeSynced(restoredMarkPath(dir), []byte(old+"\n"))
}

// restoredOldKey is the old key the mark in dir names, or "" when there is no mark or it names
// no key.
func restoredOldKey(dir string) string {
	raw, err := os.ReadFile(restoredMarkPath(dir))
	if err != nil {
		return ""
	}
	old := strings.TrimSpace(string(raw))
	if _, err := PublicFromPeerID(old); err != nil {
		return ""
	}
	return old
}

// awaitsCustody reports whether id is a passkey user's machine whose chain carries no custody
// record for its own key.
func awaitsCustody(id *Identity) bool {
	if id == nil || !id.HasUser() || !IsP256ID(id.User) || id.Chain == nil {
		return false
	}
	c := id.Chain
	if c.IsTask() {
		return false
	}
	return c.Custody == nil || c.Custody.Machine != id.PeerID
}

// restoredAwaiting reports whether the machine whose state directory is dir was given a new key
// after a restore and its user's passkey has not yet signed where it runs. A mark left beside a
// chain that carries the record is removed.
func restoredAwaiting(dir string, id *Identity) bool {
	path := restoredMarkPath(dir)
	if _, err := os.Stat(path); err != nil {
		return false
	}
	if awaitsCustody(id) {
		return true
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("identity: the mark of a restore was not removed: %v", err)
	}
	return false
}

// restoredText is what /cogmer:self-status and the start of each Claude Code session say on a restored machine
// that waits for its user's passkey. A hosted machine runs no session and its user runs no command
// on it, so its page says this in its own words (hosted.js).
func restoredText() string {
	return commandText("This machine was restored with a new key, so your colleagues' machines refuse it until " +
		"your passkey signs where it runs. It keeps everything it holds meanwhile, and shares it once you sign. " +
		"To sign, run /cogmer:self-machines and tap Sign with my passkey on the page it opens.")
}

// restoredNotice is the line for a restored machine that waits for its user's passkey, read from
// the state directory without the daemon, or "".
func restoredNotice() string {
	dir := homeDir()
	if _, err := os.Stat(restoredMarkPath(dir)); err != nil {
		return ""
	}
	// The notice leaves the migration to the daemon and the commands, so it reads no identity file
	// of an older data version, which it could misread into removing the mark.
	if v, err := storedDataVersion(); err != nil || v != dataVersion {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(dir, "identity.json"))
	if err != nil {
		return ""
	}
	var id Identity
	if json.Unmarshal(raw, &id) != nil || !restoredAwaiting(dir, &id) {
		return ""
	}
	return "cogmer: " + restoredText()
}

// writeRestoredNotice gives /cogmer:self-status the line for a restored machine that waits for its
// user's passkey.
func writeRestoredNotice(w io.Writer, id *Identity) {
	if restoredAwaiting(homeDir(), id) {
		fmt.Fprintf(w, "\n%s\n", restoredText())
	}
}

// custodySigned is what follows the passkey's signature over this machine's custody record: the
// mark of a restore goes, the record is filed with the domain's copy of chains, and the records the
// machine owes are sent at once rather than at the next round.
func (d *Daemon) custodySigned() {
	_, err := os.Stat(restoredMarkPath(d.homeDirectory()))
	restored := err == nil
	d.restoredAwaiting()
	d.notify()
	// On a restored machine every attempt so far was refused for want of the record, not for want
	// of the receiver, so each record owed starts its week again (D-268, a record is owed to no
	// removed machine and for no more than a week of failed attempts; D-419, a machine given a new
	// key after a restore waits for its user's passkey to sign where it runs) and is due now.
	if restored {
		if err := d.members.retryPushesNow(); err != nil {
			log.Printf("identity: the records owed were not made due: %v", err)
		}
		// The retirement of the old key stops a designation of it counting, so the new key takes
		// that designation over at once, before the user's other machines settle on another
		// default (carryDefault; D-443, the user's first machine is their default machine until
		// the user designates another).
		d.settleDefault()
	}
	d.inBackground(func() {
		d.publishChain()
		d.pushIdentityRecords(time.Now())
	})
}

// restoredAwaiting is restoredAwaiting for this daemon's own state directory and identity.
func (d *Daemon) restoredAwaiting() bool {
	return restoredAwaiting(d.homeDirectory(), d.id)
}

// custodyAsk is what a hosted page's "custody" line is answered: whether this machine needs its
// user's passkey to sign where it runs, whether a re-key is why, and the record to sign, with the
// credential the signing page asks the passkey for.
type custodyAsk struct {
	Needed     bool            `json:"needed"`
	Restored   bool            `json:"restored,omitempty"`
	Record     *MachineCustody `json:"record,omitempty"`
	Credential string          `json:"credential,omitempty"`
	// Retires is the retirement of the old key of a machine given a new key, which the passkey
	// signs with Record in one assertion over the restore record that names both (D-397).
	Retires *Removal `json:"retires,omitempty"`
}

// custodyLine is a hosted page's "custody <json>" line: what the passkey gave for the record the
// "custody" line named.
type custodyLine struct {
	Assertion Assertion `json:"assertion"`
}

// serveCustody answers a hosted page's "custody" line, which needs no sign-in, so that the user
// signs once on the signing page whether or not this browser is signed in to the machine (D-373,
// the user's passkey attests where each of their machines runs). With nothing after the verb it
// gives the record to sign, which the machine builds with the next serial of its counter and signs
// with its own key (D-445, a machine's certificate is the custody record its user's passkey signs),
// and keeps until the passkey signs it, so that a page that asks again is given the same record.
// With what the passkey gave, it takes the record into this machine's chain. It needs no proof that
// the page is the user's: the record is fixed by this machine's user, key, name and answer, it
// counts only with the user's passkey's assertion made at `sign.` under the user's domain (D-411, a
// passkey's assertion counts only when made at `sign.` under the user's domain), and taking it does
// only what the user signed. The session serves nothing else.
func (d *Daemon) serveCustody(c net.Conn, rest string) {
	reply := func(status int, v any) {
		body, _ := json.Marshal(v)
		_ = writeViewReply(c, status, "application/json", body)
	}
	id := d.id
	if !awaitsCustody(id) {
		reply(200, custodyAsk{})
		return
	}
	if rest == "" {
		record, err := d.awaitedCustody()
		if err != nil {
			reply(500, passkeyPage{Error: err.Error()})
			return
		}
		ask := custodyAsk{Needed: true, Restored: d.restoredAwaiting(), Record: &record, Credential: id.Passkey}
		if ret, ok := d.retirementFor(); ok {
			ask.Retires = &ret
		}
		// The assertion is checked against the retirement given here, so that an entry of the old
		// key's arriving meanwhile, which would change the machines it names, does not refuse it.
		d.flows.mu.Lock()
		d.flows.retires = ask.Retires
		d.flows.mu.Unlock()
		reply(200, ask)
		return
	}
	var l custodyLine
	if err := json.Unmarshal([]byte(rest), &l); err != nil {
		reply(400, passkeyPage{Error: "what the passkey gave does not read"})
		return
	}
	d.flows.mu.Lock()
	kept, keptRetires := d.flows.custody, d.flows.retires
	d.flows.mu.Unlock()
	if kept == nil {
		reply(400, passkeyPage{Error: "this machine holds no record waiting for your passkey; ask for it again"})
		return
	}
	a := Assertion{AuthenticatorData: l.Assertion.AuthenticatorData, ClientDataJSON: l.Assertion.ClientDataJSON, Signature: l.Assertion.Signature}
	var err error
	if _, ok := d.retirementFor(); ok && keptRetires == nil {
		err = errors.New("this machine holds no retirement waiting for your passkey; ask for it again")
	} else if ok {
		var p restorePair
		if p, err = (restorePair{Custody: *kept, Retirement: *keptRetires}).signed(a, id.User); err == nil {
			err = d.keepRestore(p)
		}
	} else {
		record := *kept
		record.Assertion = &a
		err = d.setOwnCustody(record)
	}
	if err != nil {
		reply(400, passkeyPage{Error: err.Error()})
		return
	}
	d.flows.mu.Lock()
	d.flows.custody, d.flows.retires = nil, nil
	d.flows.mu.Unlock()
	d.custodySigned()
	reply(200, identityResult{Status: "attested", User: id.User})
}

// retirementFor is the retirement of the old key the mark of a restore names, which the passkey
// signs with this machine's custody record (D-367, a machine restored from a copy taken while it
// ran is given a new key, and its old key is retired with every event it signed still counting),
// or false when no mark names one.
func (d *Daemon) retirementFor() (Removal, bool) {
	old := restoredOldKey(d.homeDirectory())
	if old == "" || old == d.id.PeerID || !IsP256ID(d.id.User) {
		return Removal{}, false
	}
	r, err := NewRetirement(d.id.User, old)
	return r, err == nil
}

// keepRestore keeps the retirement the passkey signed, owes it to the domain's copy of chains, which
// then leaves the old key out of every lookup (D-402, every machine's custody record is filed with
// the domain's copy of chains), and then puts the custody record into this machine's chain, which
// ends the wait, so that the mark that names the old key stays until the retirement is kept.
func (d *Daemon) keepRestore(p restorePair) error {
	raw, err := json.Marshal(p.Retirement)
	if err != nil {
		return err
	}
	if _, _, err := d.members.PutIdentityRecord(RecordRemoval, d.id.User, raw); err != nil {
		return err
	}
	if err := d.oweFiling(p.Retirement.Hash()); err != nil {
		return err
	}
	return d.setOwnCustody(p.Custody)
}

// awaitedCustody is the custody record a hosted page's "custody" line has the passkey sign: the
// one this machine built for an earlier line, while it is still for this machine's key, name and
// answer, or else a new one with the next serial.
func (d *Daemon) awaitedCustody() (MachineCustody, error) {
	id := d.id
	name, where := id.ownName(), d.custodyAnswer()
	d.flows.mu.Lock()
	kept := d.flows.custody
	d.flows.mu.Unlock()
	if kept != nil && kept.User == id.User && kept.Machine == id.PeerID && kept.Name == name && kept.Where == where {
		return *kept, nil
	}
	record, err := d.ownCustody(id.User, name, where)
	if err != nil {
		return MachineCustody{}, err
	}
	d.flows.mu.Lock()
	d.flows.custody = &record
	d.flows.mu.Unlock()
	return record, nil
}

// retryPushesNow makes every record owed and not acknowledged due now, with no failed attempt
// counted, those given up on among them.
func (m *Membership) retryPushesNow() error {
	_, err := m.db.Exec(`UPDATE identity_push SET attempts = 0, next_try = '' WHERE acked_at IS NULL`)
	return err
}
