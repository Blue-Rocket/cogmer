package main

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"time"
)

// --- the user's email address, as the operator's file says (D-440) ---
//
// An operator that makes a machine for a user who gave it an email address writes the file
// `address.json` into the machine's state directory: the address, whether the user has confirmed it
// by the link the operator sent, and, while it is unconfirmed, when the machine pauses. A daemon
// follows the file and never whether it is hosted (D-365, a daemon's behavior never depends on
// whether it is hosted): while the address is unconfirmed it fetches, stores and serves no image, and
// once the date has passed with the address still unconfirmed it answers its peer routes with nothing
// but its health, until the operator writes that the address is confirmed. A machine with no file has
// no address to confirm and none of these limits. A file that does not read holds back images, which
// costs a user a picture for a while, and pauses nothing, which would cost them their rooms.

// operatorAddressFile is the operator's file in the state directory.
const operatorAddressFile = "address.json"

// operatorAddress is what the file says.
type operatorAddress struct {
	Address   string `json:"address"`
	Confirmed bool   `json:"confirmed"`
	// PausesAt is when the machine stops serving while the address is unconfirmed, in RFC 3339.
	PausesAt string `json:"pausesAt,omitempty"`
}

// addressView is what the machine's page is told: the address, whether it is confirmed, and
// whether the machine is paused until it is.
type addressView struct {
	Address   string `json:"address"`
	Confirmed bool   `json:"confirmed"`
	PausesAt  string `json:"pausesAt,omitempty"`
	Paused    bool   `json:"paused,omitempty"`
}

// readOperatorAddress reads the file as it now is: ok is false when there is none, and unread is
// true for a file that does not read.
func (d *Daemon) readOperatorAddress() (a operatorAddress, ok, unread bool) {
	raw, err := os.ReadFile(filepath.Join(d.homeDirectory(), operatorAddressFile))
	if errors.Is(err, os.ErrNotExist) {
		return a, false, false
	}
	if err != nil || json.Unmarshal(raw, &a) != nil {
		d.opSettings.mu.Lock()
		fresh := d.opSettings.loggedAddress != string(raw)
		d.opSettings.loggedAddress = string(raw)
		d.opSettings.mu.Unlock()
		if fresh {
			log.Printf("config: %s does not read, so this machine holds no images: %v", operatorAddressFile, err)
		}
		return operatorAddress{}, true, true
	}
	return a, true, false
}

// withholdsFiles reports whether the operator's file says the user's address is unconfirmed, or
// does not read, so that the machine fetches, stores and serves no image.
func (d *Daemon) withholdsFiles() bool {
	a, ok, unread := d.readOperatorAddress()
	return ok && (unread || !a.Confirmed)
}

// pausedForAddress reports whether the operator's date has passed while the address is unconfirmed,
// so that the machine serves its peer routes no further.
func (d *Daemon) pausedForAddress(now time.Time) bool {
	a, ok, unread := d.readOperatorAddress()
	if !ok || unread || a.Confirmed || a.PausesAt == "" {
		return false
	}
	at, err := time.Parse(time.RFC3339, a.PausesAt)
	return err == nil && !now.Before(at)
}

// addressView is what the page is told of the address, or nil when the operator wrote no file.
func (d *Daemon) addressView(now time.Time) *addressView {
	a, ok, unread := d.readOperatorAddress()
	if !ok || unread {
		return nil
	}
	return &addressView{Address: a.Address, Confirmed: a.Confirmed, PausesAt: a.PausesAt, Paused: d.pausedForAddress(now)}
}

// pausedRefusal is what a paused machine answers a peer.
const pausedRefusal = "this machine is paused until its user confirms their email address with its operator"
