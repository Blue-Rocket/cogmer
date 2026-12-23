package main

import (
	"sync"
	"testing"
)

// A command and the daemon open the membership store at the same moment, as on a first run, and
// each open writes the store's schema. Neither may fail because the other is writing it.
func TestOpeningTheMembershipStoreFromSeveralProcessesAtOnceNeverFails(t *testing.T) {
	for round := 0; round < 20; round++ {
		useHome(t)
		m, err := OpenMembership()
		if err != nil {
			t.Fatalf("round %d: the first open failed: %v", round, err)
		}
		m.Close()
		const n = 8
		var wg sync.WaitGroup
		errs := make([]error, n)
		start := make(chan struct{})
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				m, err := OpenMembership()
				if err == nil {
					m.Close()
				}
				errs[i] = err
			}(i)
		}
		close(start)
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("round %d: open %d of %d at once failed: %v", round, i+1, n, err)
			}
		}
	}
}
