package main

import (
	"errors"
	"fmt"
)

// --- the first run's one assertion ---
//
// A user's first run has the passkey sign several records at once: the custody record of the first
// machine and, when the first run starts from a cloud task or from an invitation, the task's
// certificate or the acceptance. Each is shown on
// the signing page, and the passkey signs once, over a record that names the hash of each, so
// that making an identity takes two taps of the passkey, one that makes it and one that signs,
// where one assertion over each record took four (D-397, a first run's records are signed by
// one passkey assertion over a record that names each of their hashes).
//
// The record is a passkey's record under scheme 15 and the tag peer-room/first-run/v15, whose
// fields after the scheme are the hashes of the custody record, the task's certificate and the
// acceptance, each a string of 32 bytes or empty. The task's field names the task's approval record,
// which names the certificate and the sign-in of the browser that approves it, when the first run
// signs that browser in as well (D-460, one passkey tap approves a cloud task and signs in the
// browser that approves it). An
// assertion over it travels inside each record it covers, beside that record's own fields, and
// a receiver accepts it for a record when the first-run record names that record's hash and the
// assertion verifies over the first-run record's hash. Each record's hash begins with its own
// tag, so a hash in one slot cannot be another kind of record's. A later format takes a new
// number, and this one is never edited, since receivers hold chains that carry it.

const firstRunScheme = 15

// FirstRun names, by hash, the records one passkey assertion signs in a user's first run. Custody
// is always set; Task is the cloud task's certificate the first run approves, or its approval record,
// and Accepts the
// acceptance of an invitation, each empty when the first run has none.
type FirstRun struct {
	Scheme  int    `json:"scheme"`
	Custody string `json:"custody"`
	Task    string `json:"task,omitempty"`
	Accepts string `json:"accepts,omitempty"`
}

// hashSlot decodes one of the record's hashes, which is empty or 32 bytes.
func hashSlot(name, s string, required bool) ([]byte, error) {
	if s == "" {
		if required {
			return nil, fmt.Errorf("the first-run record names no %s", name)
		}
		return nil, nil
	}
	raw, err := b64Strict.DecodeString(s)
	if err != nil || len(raw) != 32 {
		return nil, fmt.Errorf("the first-run record's %s is not a 32-byte hash", name)
	}
	return raw, nil
}

func (f FirstRun) signingBytes() ([]byte, error) {
	if f.Scheme != firstRunScheme {
		return nil, unknownScheme("first-run record", f.Scheme)
	}
	var b idBytes
	b.str(protocolNamespace + "/first-run/v15")
	b.num(firstRunScheme)
	for _, slot := range []struct {
		name, value string
		required    bool
	}{{"custody record", f.Custody, true}, {"task", f.Task, false}, {"acceptance", f.Accepts, false}} {
		raw, err := hashSlot(slot.name, slot.value, slot.required)
		if err != nil {
			return nil, err
		}
		b.str(string(raw))
	}
	return b, nil
}

// Hash is the challenge the passkey signs.
func (f FirstRun) Hash() [32]byte { return recordHash(f.signingBytes()) }

// firstRunSlot is the field of a first-run record that may name a record of one kind: a custody
// record, a cloud task's certificate, or the acceptance of an invitation link. A record of any other kind has none, and no first run covers it.
type firstRunSlot int

const (
	slotNone firstRunSlot = iota
	slotCustody
	slotTask
	slotAccepts
	// slotRetires is a restore record's field for the retirement of a restored machine's old
	// key, which no first-run record has.
	slotRetires
)

// named is the hash the record names in slot, or "" for none.
func (f FirstRun) named(slot firstRunSlot) string {
	switch slot {
	case slotCustody:
		return f.Custody
	case slotTask:
		return f.Task
	case slotAccepts:
		return f.Accepts
	}
	return ""
}

// signedOver is the hash an assertion carried by a record with hash signs: the record's own, or,
// for an assertion over a first-run record or a restore record, that record's once it names hash in
// slot, the field of the record's kind. A record of a kind no first run or restore signs passes
// slotNone, and is refused an assertion over either, so that one tap signs only the records the page
// showed for it (D-397, a first run's records are signed by one passkey assertion over a record that
// names each of their hashes, as are a restored machine's custody record and retirement).
func (a Assertion) signedOver(hash [32]byte, slot firstRunSlot) ([32]byte, error) {
	// An approval record names a task's certificate, and is itself what the passkey signed or what a
	// first run names in the task's field (D-460, one passkey tap approves a cloud task and signs in
	// the browser that approves it).
	if a.Approval != nil {
		if a.Restore != nil {
			return [32]byte{}, errors.New("an assertion over an approval record is over no restore record")
		}
		h, err := a.Approval.signedOver(hash, slot)
		if err != nil {
			return [32]byte{}, err
		}
		hash = h
	}
	switch {
	case a.FirstRun != nil && a.Restore != nil:
		return [32]byte{}, errors.New("an assertion is over a first-run record or a restore record, not both")
	case a.Restore != nil:
		return a.Restore.signedOver(hash, slot)
	case a.FirstRun == nil:
		return hash, nil
	}
	if slot == slotNone {
		return [32]byte{}, errors.New("a first run's assertion signs no record of this kind")
	}
	if _, err := a.FirstRun.signingBytes(); err != nil {
		return [32]byte{}, err
	}
	if n := a.FirstRun.named(slot); n == "" || n != HashString(hash) {
		return [32]byte{}, errors.New("the first-run record the passkey signed does not name this record in its field")
	}
	return a.FirstRun.Hash(), nil
}

// --- a restore's one assertion ---
//
// A machine restored under a new key has the passkey sign two records with one tap: the custody
// record of its new key and the retirement of its old key, over a restore record that names the
// hash of each (D-367, a machine restored from a copy taken while it ran is given a new key, and its
// old key is retired with every event it signed still counting; D-397). The record is a passkey's
// record under scheme 16 and the tag peer-room/restore/v16, whose fields after the scheme are the
// two hashes, each as a string of 32 bytes. The custody field takes only a custody record, and the
// retirement's field only a removal notice marked as a retirement.

const restoreScheme = 16

// RestoreRecord names, by hash, the custody record of a restored machine's new key and the
// retirement of its old key, which one passkey assertion signs.
type RestoreRecord struct {
	Scheme  int    `json:"scheme"`
	Custody string `json:"custody"`
	Retires string `json:"retires"`
}

func (r RestoreRecord) signingBytes() ([]byte, error) {
	if r.Scheme != restoreScheme {
		return nil, unknownScheme("restore record", r.Scheme)
	}
	var b idBytes
	b.str(protocolNamespace + "/restore/v16")
	b.num(restoreScheme)
	for _, f := range []struct{ name, value string }{{"custody record", r.Custody}, {"retirement", r.Retires}} {
		raw, err := b64Strict.DecodeString(f.value)
		if err != nil || len(raw) != 32 {
			return nil, fmt.Errorf("the restore record's %s is not a 32-byte hash", f.name)
		}
		b.str(string(raw))
	}
	return b, nil
}

// Hash is the challenge the passkey signs.
func (r RestoreRecord) Hash() [32]byte { return recordHash(r.signingBytes()) }

// signedOver is the restore record's hash once it names hash in slot, the custody record's field
// or the retirement's: every other kind of record is refused.
func (r RestoreRecord) signedOver(hash [32]byte, slot firstRunSlot) ([32]byte, error) {
	var named string
	switch slot {
	case slotCustody:
		named = r.Custody
	case slotRetires:
		named = r.Retires
	default:
		return [32]byte{}, errors.New("a restore's assertion signs no record of this kind")
	}
	if _, err := r.signingBytes(); err != nil {
		return [32]byte{}, err
	}
	if named != HashString(hash) {
		return [32]byte{}, errors.New("the restore record the passkey signed does not name this record in its field")
	}
	return r.Hash(), nil
}
