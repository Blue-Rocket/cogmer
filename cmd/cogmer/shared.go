package main

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
)

// --- whether this machine shared a room with a colleague ---
//
// `cogmer shared` answers, as one JSON object on standard output, whether this machine's user
// shared a room held here with a colleague: a room whose guest list names a user other than this
// machine's own. The host agent of a hosted machine runs it to tell a machine that was used from
// one that was made and never shared, which the operator may reclaim, and never reclaims or
// replaces a machine that answers true or that it cannot ask. It reads the state directory and
// changes nothing in it.

// sharedReport is what `cogmer shared` prints.
type sharedReport struct {
	// Shared is true when a room held here names a guest other than this machine's user.
	Shared bool `json:"shared"`
	// User is this machine's user, or empty for a machine that speaks for none.
	User string `json:"user"`
	// Rooms is how many rooms held here name such a guest, and Colleagues how many distinct
	// users other than this machine's they name.
	Rooms      int `json:"rooms"`
	Colleagues int `json:"colleagues"`
}

// sharedState is the report for the identity and membership given.
func sharedState(m *Membership, id *Identity) (sharedReport, error) {
	r := sharedReport{}
	self := id.PeerID
	if id.HasUser() {
		r.User, self = id.User, id.User
	}
	rooms, err := m.Rooms()
	if err != nil {
		return r, err
	}
	others := map[string]bool{}
	for _, room := range rooms {
		guests, err := m.Guests(room.RoomID)
		if err != nil {
			return r, err
		}
		with := false
		for _, g := range guests {
			if g != self && g != id.PeerID {
				others[g], with = true, true
			}
		}
		if with {
			r.Rooms++
		}
	}
	keys := make([]string, 0, len(others))
	for k := range others {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	r.Colleagues, r.Shared = len(keys), len(keys) > 0
	return r, nil
}

func runShared(args []string) {
	if len(args) != 0 {
		fmt.Fprintln(os.Stderr, "usage: cogmer shared   (prints whether this machine shared a room with a colleague, as JSON)")
		os.Exit(2)
	}
	id, err := LoadIdentity()
	if err != nil {
		fmt.Fprintf(os.Stderr, "cogmer shared: %v\n", err)
		os.Exit(1)
	}
	m, err := OpenMembership()
	if err != nil {
		fmt.Fprintf(os.Stderr, "cogmer shared: %v\n", err)
		os.Exit(1)
	}
	defer m.Close()
	r, err := sharedState(m, id)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cogmer shared: %v\n", err)
		os.Exit(1)
	}
	out, _ := json.Marshal(r)
	fmt.Println(string(out))
}
