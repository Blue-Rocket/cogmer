package main

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// whileWriting runs write over and over in four goroutines, a millisecond apart as the
// daemon's own writes are never back to back, while attempt runs n times, and returns
// how many attempts failed and the first error. A transaction that reads
// before it writes, begun deferred, fails at once with SQLITE_BUSY when another
// connection wrote in between, without waiting out busy_timeout, so a prompt hook's
// write lost to the daemon's other work loses the prompt.
func whileWriting(n int, write func(), attempt func() error) (int, error) {
	var stop atomic.Bool
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stop.Load() {
				write()
				time.Sleep(time.Millisecond)
			}
		}()
	}
	fails, first := 0, error(nil)
	for i := 0; i < n; i++ {
		if err := attempt(); err != nil {
			fails++
			if first == nil {
				first = err
			}
		}
	}
	stop.Store(true)
	wg.Wait()
	return fails, first
}

func TestReservingASequenceSucceedsWhileAnotherRoomIsWritten(t *testing.T) {
	setHome(t, t.TempDir())
	m, err := OpenMembership()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	for _, room := range []string{"room-a", "room-b"} {
		if err := m.RecordRoom(room, room, false); err != nil {
			t.Fatal(err)
		}
	}
	fails, first := whileWriting(500,
		func() { _, _ = m.ReserveSequence("room-b", "ed25519:other") },
		func() error { _, err := m.ReserveSequence("room-a", "ed25519:me"); return err })
	if fails > 0 {
		t.Fatalf("ReserveSequence failed %d of 500 times while another room was written; first: %v", fails, first)
	}
}

func TestStoringAnEventSucceedsWhileAnotherSignerIsWritten(t *testing.T) {
	s := testStore(t)
	me := &Identity{PeerID: "peer-me", UserID: "me"}
	other := &Identity{PeerID: "peer-other", UserID: "other"}
	var otherSeq atomic.Int64
	seq := int64(0)
	fails, first := whileWriting(500,
		func() {
			_, _ = s.Append(otherSeq.Add(1), other, "test", "other-session", EventUserPrompt, "their turn", nil)
		},
		func() error {
			seq++
			_, err := s.Append(seq, me, "test", "my-session", EventUserPrompt, fmt.Sprintf("turn %d", seq), nil)
			return err
		})
	if fails > 0 {
		t.Fatalf("Insert failed %d of 500 times while another signer was written; first: %v", fails, first)
	}
}
