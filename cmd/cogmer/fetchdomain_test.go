package main

import "testing"

// A machine whose user's master key comes from a recovery phrase, who belongs to no domain,
// registers with cogmer's relay, so that a move's new identity reaches it there, whatever
// domain its environment names; a passkey user's machine uses its user's domain, and a
// machine with no user the domain it would make one under (D-372, an identity made from a
// recovery phrase only upgrades and moves to a passkey identity).
func TestARecoveryPhraseUsersMachineRegistersWithCogmersRelay(t *testing.T) {
	phrase := &Daemon{id: &Identity{User: newStateUser("phrase").id()}}
	if got := phrase.relayDomain(); got != defaultDomain {
		t.Errorf("a recovery-phrase user's machine registers at %s, not %s", got, defaultDomain)
	}
	passkey := &Daemon{id: &Identity{User: newSoftPasskey(t).ID(t)}}
	if got := passkey.relayDomain(); got != testDomain {
		t.Errorf("a passkey user's machine registers at %s, not its domain %s", got, testDomain)
	}
	if got := (&Daemon{id: &Identity{}}).relayDomain(); got != testDomain {
		t.Errorf("a machine with no user registers at %s, not %s", got, testDomain)
	}
}
