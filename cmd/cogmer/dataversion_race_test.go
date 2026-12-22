package main

import (
	"sync"
	"testing"
)

// Two entry points that find a new state directory at the same moment both upgrade it, as a
// command does when it starts the daemon itself, in a session whose hooks have not run, and
// then goes on to its own work while the daemon starts. Each must finish without an error,
// since an upgrade that fails marks the directory and stops the daemon (D-256, the databases
// are copied before the state directory is migrated, and a program that cannot migrate it
// stops). On a Mac, the Codex command run this way failed with "database is locked" and left
// no daemon running.
func TestTwoUpgradesOfANewStateDirectoryAtOnceBothSucceed(t *testing.T) {
	for round := 0; round < 20; round++ {
		useHome(t)
		const n = 6
		var wg sync.WaitGroup
		errs := make([]error, n)
		start := make(chan struct{})
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				errs[i] = upgradeStateDirectory(0)
			}(i)
		}
		close(start)
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("round %d: upgrade %d of %d run at once failed: %v", round, i+1, n, err)
			}
		}
		if v, err := storedDataVersion(); v != dataVersion || err != nil {
			t.Fatalf("round %d: the version after the upgrades is %d, %v; want %d", round, v, err, dataVersion)
		}
	}
}
