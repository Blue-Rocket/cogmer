package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// pagedRoom is two machines in a room, the first holding n turns of about 500 bytes, each
// carrying its machine's chain, about 3.3KB as an event on the wire, with pages of 4 events
// and an answer limit that a page stays under and one answer of the whole room passes.
func syncPagedRoom(t *testing.T, n int) (a, b *offlinePeer, room Room) {
	t.Helper()
	room = Room{RoomID: "paged-room", RoomName: "paged"}
	a = newOfflinePeer(t, room.RoomID, room.RoomName)
	b = newOfflinePeer(t, room.RoomID, room.RoomName)
	introduce(t, a, b, room.RoomID)
	for i := 0; i < n; i++ {
		a.say(t, room.RoomID, "s", EventUserPrompt, strings.Repeat("x", 500))
	}
	setPaging(t, 4, 16<<10)
	return a, b, room
}

func setPaging(t *testing.T, events int, limit int64) {
	t.Helper()
	oldEvents, oldBytes, oldLimit := syncPageEvents, syncPageBytes, syncAnswerLimit
	syncPageEvents, syncPageBytes, syncAnswerLimit = events, 1<<20, limit
	t.Cleanup(func() { syncPageEvents, syncPageBytes, syncAnswerLimit = oldEvents, oldBytes, oldLimit })
}

// A room larger than the most a poll reads of one answer arrives whole in one poll, a page
// at a time (D-366, a sync answer carries a bounded page of events and the asker asks again
// from what it then holds).
func TestALargeRoomArrivesInPagesUnderTheAnswerLimit(t *testing.T) {
	a, b, room := syncPagedRoom(t, 40)
	n, err := b.d.pullFrom(a.addr)
	if err != nil {
		t.Fatalf("a poll of a room larger than one answer may be failed: %v", err)
	}
	if n != 40 {
		t.Fatalf("one poll stored %d of the room's 40 turns", n)
	}
	if got := len(eventIDs(t, b.store, room.RoomID)); got != 40 {
		t.Fatalf("the machine holds %d of the room's 40 turns", got)
	}
}

// A poll from a machine of a wire version before the one that pages is answered with this
// machine's version and no events, which every earlier version reports as a peer whose older
// side is to upgrade, since none reads the sentence of a refusal (D-366, a sync answer carries a
// bounded page of events).
func TestAnOlderVersionsPollIsAnsweredWithTheNewerVersionAndNothingElse(t *testing.T) {
	a, b, room := syncPagedRoom(t, 1)
	body, _ := json.Marshal(map[string]any{"protocol": minWireVersion - 1, "roomId": room.RoomID, "have": map[string]int64{}})
	resp, err := mustClient(t, b, a.addr).Post(peerURL("/sync"), "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out syncResponse
	if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &out) != nil || out.Protocol != wireVersion || len(out.Events) != 0 {
		t.Fatalf("a poll of protocol v%d was answered %d: %s", minWireVersion-1, resp.StatusCode, raw)
	}
	if speaks(minWireVersion - 1) {
		t.Fatal("this test needs a version below the floor")
	}
	// A newer version than this machine speaks is refused with which side to upgrade.
	body, _ = json.Marshal(map[string]any{"protocol": wireVersion + 1, "roomId": room.RoomID, "have": map[string]int64{}})
	resp2, err := mustClient(t, b, a.addr).Post(peerURL("/sync"), "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	why, _ := io.ReadAll(resp2.Body)
	if resp2.StatusCode != http.StatusBadRequest || !strings.Contains(string(why), "reads protocol") {
		t.Fatalf("a poll of protocol v%d was answered %d: %s", wireVersion+1, resp2.StatusCode, why)
	}
}

// An answer from a machine of a wire version before the one that pages is not read, and the
// poll says which side to upgrade.
func TestAnOlderVersionsAnswerIsReportedWithWhichSideToUpgrade(t *testing.T) {
	a, b, room := syncPagedRoom(t, 1)
	setPaging(t, 4, 1<<30)
	turn, err := a.store.ListRoom(room.RoomID)
	if err != nil || len(turn) != 1 {
		t.Fatalf("setup: %v", err)
	}
	older := servePeerTLSHandler(t, a.d, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, syncResponse{Protocol: minWireVersion - 1, RoomID: room.RoomID, Events: []wireEvent{toWire(turn[0])}})
	}))
	if _, err := b.d.pullFrom(older); err == nil || !strings.Contains(err.Error(), "upgrade the older side") {
		t.Fatalf("an answer of protocol v%d was not reported as the older side's: %v", minWireVersion-1, err)
	}
	if got := len(eventIDs(t, b.store, room.RoomID)); got != 0 {
		t.Fatalf("the machine stored %d events of an older version's answer", got)
	}
}

// An answer past the most a poll reads is refused rather than read into memory.
func TestAnAnswerPastTheLimitIsRefused(t *testing.T) {
	a, b, room := syncPagedRoom(t, 1)
	turn, err := a.store.ListRoom(room.RoomID)
	if err != nil || len(turn) != 1 {
		t.Fatalf("setup: %v", err)
	}
	whole := make([]wireEvent, 40)
	for i := range whole {
		whole[i] = toWire(turn[0])
	}
	big := servePeerTLSHandler(t, a.d, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, syncResponse{Protocol: wireVersion, RoomID: room.RoomID, Events: whole})
	}))
	if _, err := b.d.pullFrom(big); err == nil || !strings.Contains(err.Error(), "more than") {
		t.Fatalf("an answer past the limit was read: %v", err)
	}
}

func mustClient(t *testing.T, p *offlinePeer, addr string) *http.Client {
	t.Helper()
	c, err := p.d.syncClient(addr)
	if err != nil {
		t.Fatal(err)
	}
	return c
}
