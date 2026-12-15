package main

import "testing"

// A passkey user's machine registers with its user's domain's relay and fetches that domain's
// revocation list, whatever domain its environment names, and a machine with no user uses the
// domain it would make one under.
func TestAMachineFetchesFromItsUsersDomain(t *testing.T) {
	passkey := &Daemon{id: &Identity{User: newSoftPasskey(t).ID(t)}}
	if got := passkey.domain(); got != testDomain {
		t.Errorf("a passkey user's machine registers at %s, not its domain %s", got, testDomain)
	}
	if got := (&Daemon{id: &Identity{}}).domain(); got != testDomain {
		t.Errorf("a machine with no user registers at %s, not %s", got, testDomain)
	}
}
