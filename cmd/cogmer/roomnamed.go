package main

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"unicode"
)

// A cloud task's page that approves a join by a room's name finds the room's identifier on one of
// the user's machines before the user taps, so that the one assertion that certifies the task names
// the room (D-403, a task's page that joins a room by its name reads the room's identifier from one
// of the user's machines before the tap). The page dials a machine its browser remembers through the
// relay with the Noise handshake of D-341 (a page uses the same relay and dial, with a Noise
// handshake to the machine key's X25519 form) and opens with "room <json>", which names the user's
// passkey credential and the room's name. The machine answers that one question and ends the
// session.

// roomNamedLine is the JSON of the first line "room <json>".
type roomNamedLine struct {
	Credential string `json:"credential"`
	Name       string `json:"name"`
}

// roomNamedAnswer is the room the machine found.
type roomNamedAnswer struct {
	Room string `json:"room"`
	Name string `json:"name"`
}

// maxRoomName bounds the name a lookup asks for.
const maxRoomName = 128

// errNoRoomNamed is a lookup that finds no one ordinary room of that name.
var errNoRoomNamed = errors.New("none of your rooms, or more than one, has that name")

// roomNamed is the one ordinary room on this machine's user's room list whose name is q's, for a
// lookup that names the user's passkey credential. An enclave is never answered, since a task
// takes no part in one its user's other machines do not admit, and a room whose name more than one
// room carries is not answered, since the name does not say which.
func (d *Daemon) roomNamed(q roomNamedLine) (roomNamedAnswer, error) {
	d.mu.Lock()
	id := d.id
	d.mu.Unlock()
	switch {
	case !id.HasUser() || !IsP256ID(id.User) || id.Passkey == "" || d.isCloudSession():
		return roomNamedAnswer{}, errors.New("this machine answers no room lookup")
	case q.Credential != id.Passkey:
		return roomNamedAnswer{}, errors.New("the lookup names another passkey than this machine's user's")
	case q.Name == "" || len(q.Name) > maxRoomName || strings.IndexFunc(q.Name, unicode.IsControl) >= 0:
		return roomNamedAnswer{}, errors.New("the lookup names no room")
	}
	found := ""
	for rid, v := range d.members.lists(id.User).rooms {
		if v.Name != q.Name {
			continue
		}
		if found != "" {
			return roomNamedAnswer{}, errNoRoomNamed
		}
		found = rid
		if v.Enclave != nil || d.members.IsEnclave(rid) {
			return roomNamedAnswer{}, errNoRoomNamed
		}
	}
	if found == "" {
		return roomNamedAnswer{}, errNoRoomNamed
	}
	return roomNamedAnswer{Room: found, Name: q.Name}, nil
}

// serveRoomNamed answers a session whose first line was "room <json>", and the session ends.
func (d *Daemon) serveRoomNamed(c net.Conn, rest string) {
	var q roomNamedLine
	if err := json.Unmarshal([]byte(rest), &q); err != nil {
		_ = writeViewReply(c, http.StatusBadRequest, "text/plain", []byte("the lookup does not read\n"))
		return
	}
	a, err := d.roomNamed(q)
	if err != nil {
		_ = writeViewReply(c, http.StatusNotFound, "text/plain", []byte(err.Error()+"\n"))
		return
	}
	body, _ := json.Marshal(a)
	_ = writeViewReply(c, http.StatusOK, "application/json", body)
}
