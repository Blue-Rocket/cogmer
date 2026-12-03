package main

import (
	"errors"
	"fmt"
)

// --- the first run's one assertion ---
//
// A user's first run has the passkey sign several records at once: the first shared-key
// certificate, the custody record of the first machine and, when the first run starts from a
// cloud task or from an invitation, the task's certificate or the acceptance. Each is shown on
// the signing page, and the passkey signs once, over a record that names the hash of each, so
// that making an identity takes two taps of the passkey, one that makes it and one that signs,
// where one assertion over each record took four (D-397, a first run's records are signed by
// one passkey assertion over a record that names each of their hashes).
//
// The record is a passkey's record under scheme 9 and the tag peer-room/first-run/v9. An
// assertion over it travels inside each record it covers, beside that record's own fields, and
// a receiver accepts it for a record when the first-run record names that record's hash and the
// assertion verifies over the first-run record's hash. Each record's hash begins with its own
// tag, so a hash in one slot cannot be another kind of record's. A later format takes a new
// number, and this one is never edited, since receivers hold chains that carry it.

const firstRunScheme = 9

// FirstRun names, by hash, the records one passkey assertion signs in a user's first run. Shared
// and Custody are always set; Task is the cloud task's certificate the first run approves, and
// Accepts the acceptance of an invitation, each empty when the first run has none.
type FirstRun struct {
	Scheme  int    `json:"scheme"`
	Shared  string `json:"shared"`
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
	b.str(protocolNamespace + "/first-run/v9")
	b.num(firstRunScheme)
	for _, slot := range []struct {
		name, value string
		required    bool
	}{{"shared-key certificate", f.Shared, true}, {"custody record", f.Custody, true}, {"task", f.Task, false}, {"acceptance", f.Accepts, false}} {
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

// firstRunSlot is the field of a first-run record that may name a record of one kind: a first
// shared-key certificate, a custody record, a cloud task's certificate, or the acceptance of an
// invitation link. A record of any other kind has none, and no first run covers it.
type firstRunSlot int

const (
	slotNone firstRunSlot = iota
	slotShared
	slotCustody
	slotTask
	slotAccepts
)

// named is the hash the record names in slot, or "" for none.
func (f FirstRun) named(slot firstRunSlot) string {
	switch slot {
	case slotShared:
		return f.Shared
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
// for an assertion over a first-run record, that record's once it names hash in slot, the field of
// the record's kind. A record of a kind no first run signs passes slotNone, and is refused an
// assertion over a first-run record, so that one tap in a first run signs only the records
// the page showed for it (D-397, a first run's records are signed by one passkey assertion over a
// record that names each of their hashes).
func (a Assertion) signedOver(hash [32]byte, slot firstRunSlot) ([32]byte, error) {
	if a.FirstRun == nil {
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
