package main

import "testing"

// A machine whose user's master key comes from a recovery phrase, who belongs to no domain,
// registers with cogmer's relay and fetches cogmer's revocation list, whatever
// domain its environment names; a passkey user's machine uses its user's domain, and a
// machine with no user the domain it would make one under (D-372, a state directory from a release before passkey identities runs only in the move release, which moves it to a passkey identity).
func TestARecoveryPhraseUsersMachineFetchesFromCogmersDomain(t *testing.T) {
	phrase := &Daemon{id: &Identity{User: newStateUser("phrase").id()}}
	if got := phrase.fetchDomain(); got != defaultDomain {
		t.Errorf("a recovery-phrase user's machine registers at %s, not %s", got, defaultDomain)
	}
	if got := revocationsURL(phrase.fetchDomain()); got != "https://id."+defaultDomain+"/operator-revocations.json" {
		t.Errorf("a recovery-phrase user's machine fetches the list from %s", got)
	}
	passkey := &Daemon{id: &Identity{User: newSoftPasskey(t).ID(t)}}
	if got := passkey.fetchDomain(); got != testDomain {
		t.Errorf("a passkey user's machine registers at %s, not its domain %s", got, testDomain)
	}
	if got := (&Daemon{id: &Identity{}}).fetchDomain(); got != testDomain {
		t.Errorf("a machine with no user registers at %s, not %s", got, testDomain)
	}
}
