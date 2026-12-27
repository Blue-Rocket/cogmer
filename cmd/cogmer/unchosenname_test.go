package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// A cloud session runs the create its user approved at once, before any machine of the user's has
// answered its first fetch with the name the user chose, so the founding it signs carries no name,
// and its turns carry the chosen name once the fetch brings it (D-461, an event written while the
// user's name is not chosen carries no name).
func TestACloudSessionThatFoundsARoomBeforeItsNameIsChosenSignsTheFoundingWithNoName(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	nonce := newNonce(t)
	c := foundingTask(t, a, nonce)
	c.d.mu.Lock()
	guessed := *c.d.id
	guessed.UserDisplayName, guessed.NameChosen = "Someone", false
	c.d.id = &guessed
	c.d.mu.Unlock()

	c.use(t)
	room, err := c.d.foundRoom(false, false, nonce, nil)
	if err != nil {
		t.Fatal(err)
	}
	store, err := c.d.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	evs, err := store.ListRoom(room.RoomID)
	if err != nil || len(evs) != 1 {
		t.Fatalf("the room holds %+v, %v", evs, err)
	}
	if got := evs[0].UserDisplayName; got != "" {
		t.Errorf("the founding is signed with the name %q, which nobody chose", got)
	}
	if err := evs[0].Verify(); err != nil {
		t.Errorf("a founding with no name does not verify: %v", err)
	}

	fetchFrom(t, c, a)
	if !c.d.id.NameChosen || c.d.id.UserDisplayName != "Ann" {
		t.Fatalf("the fetch gave the session the name %q, chosen %v", c.d.id.UserDisplayName, c.d.id.NameChosen)
	}
	turn, err := c.d.appendLocal(store, room, "s", EventUserPrompt, "hello", nil)
	if err != nil {
		t.Fatal(err)
	}
	if turn.UserDisplayName != "Ann" {
		t.Errorf("a turn written once the name is chosen carries %q", turn.UserDisplayName)
	}
}

// unnamedFounding is a room founded by ana while her name is not chosen, and the machine of a
// colleague, ben, who verified her and gave her no name, holding the room.
func unnamedFounding(t *testing.T) (a, b *offlinePeer, room Room, anaPeer string) {
	t.Helper()
	ana, ben := newTestUser(t), newTestUser(t)
	id := ana.machine(t, "cloud session")
	id.UserDisplayName, id.NameChosen = "Someone", false
	a, rooms := newFounder(t, id, ana, 1)
	room = rooms[0]
	b = newUserPeer(t, room.RoomID, room.RoomName, ben.machine(t, "desktop"))
	anaPeer = a.d.id.Peer()
	benPeer := b.d.id.Peer()
	for _, step := range []func() error{
		func() error { return a.d.members.Allow(benPeer, testLabel(benPeer)) },
		func() error { return a.d.members.MarkVerified(benPeer) },
		func() error { return a.d.members.Invite(room.RoomID, benPeer) },
		func() error { return b.d.members.Allow(anaPeer, "") },
		func() error { return b.d.members.MarkVerified(anaPeer) },
		func() error { return b.d.members.Invite(room.RoomID, anaPeer) },
		func() error { return a.d.InviteUser(room.RoomID, ben.id) },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	pull(t, b, a)
	if b.d.members.Label(anaPeer) != "" {
		t.Fatalf("ben gave ana the name %q", b.d.members.Label(anaPeer))
	}
	return a, b, room, anaPeer
}

// setName gives a's identity name, chosen or not, as a machine of the user's writes it.
func setName(a *offlinePeer, name string, chosen bool) {
	a.d.mu.Lock()
	next := *a.d.id
	next.UserDisplayName, next.NameChosen = name, chosen
	a.d.id = &next
	a.d.mu.Unlock()
}

// anaEvents is what ben's view shows of ana's events.
func anaEvents(t *testing.T, b *offlinePeer, room Room, anaPeer string) (uiState, []uiEvent) {
	t.Helper()
	st, err := b.d.snapshot(room)
	if err != nil {
		t.Fatal(err)
	}
	var out []uiEvent
	for _, e := range st.Events {
		if e.PeerID == anaPeer {
			out = append(out, e)
		}
	}
	if len(out) == 0 {
		t.Fatalf("ben's view shows nothing of ana's: %+v", st.Events)
	}
	return st, out
}

// A colleague the user has not named, whose events carry no name, is shown by the name derived
// from their key, and once a turn of theirs carries a name, by that claim with the end of their key,
// on every turn of theirs, a later one with no name included (D-316, a colleague the user has not
// named is shown by their claim with the end of their key; D-461, an event written while the
// user's name is not chosen carries no name).
func TestAColleaguesEventWithNoNameIsShownByTheDerivedNameUntilATurnOfTheirsCarriesOne(t *testing.T) {
	a, b, room, anaPeer := unnamedFounding(t)
	derived := PeerName(anaPeer)

	st, evs := anaEvents(t, b, room, anaPeer)
	for _, e := range evs {
		if e.Display != "" || e.Label != "" || e.PeerName != derived {
			t.Errorf("a nameless event of ana's is shown with name %q, label %q, derived name %q", e.Display, e.Label, e.PeerName)
		}
	}
	md := exportMarkdown(st, time.Now())
	if !strings.Contains(md, "\n## "+derived+", ") || strings.Contains(md, "\n## , ") {
		t.Errorf("the export does not show a nameless event by the derived name %s:\n%s", derived, md)
	}
	if strings.Contains(md, "("+derived) {
		t.Errorf("the export shows the derived name twice:\n%s", md)
	}
	page := string(uiPage)
	if !strings.Contains(page, "const who=e.label||e.userDisplayName||(derived?e.peerName:'');") {
		t.Error("the page shows a nameless turn with no name")
	}

	setName(a, "Ann", true)
	if _, err := a.d.appendLocal(a.store, room, "s", EventUserPrompt, "hello", nil); err != nil {
		t.Fatal(err)
	}
	// A later event with no name, as a cloud session of hers writes before its name arrives.
	setName(a, "Someone", false)
	if _, err := a.d.appendLocal(a.store, room, "s2", EventUserPrompt, "from the cloud", nil); err != nil {
		t.Fatal(err)
	}
	pull(t, b, a)
	want := "Ann·" + keyEnd(anaPeer, 4)
	_, evs = anaEvents(t, b, room, anaPeer)
	for _, e := range evs {
		if e.Label != want {
			t.Errorf("ana's event %q is shown by %q, want her claim with the end of her key, %q", e.Content, e.Label, want)
		}
	}
}

// The block injected into a colleague's session gives a turn with no name no speaker, and says
// what stands for it; room-log does the same (D-090, attribution in the injected block is
// structured; D-461, an event written while the user's name is not chosen carries no name).
func TestTheInjectedBlockGivesATurnWithNoNameNoSpeakerAndTheNamesThatStandForIt(t *testing.T) {
	a, b, room, anaPeer := unnamedFounding(t)
	if _, err := a.d.appendLocal(a.store, room, "s", EventUserPrompt, "no name yet", nil); err != nil {
		t.Fatal(err)
	}
	pull(t, b, a)
	// The writer's own view shows a turn of theirs with no name as theirs, by "you".
	own, err := a.d.snapshot(room)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range own.Events {
		if e.Content == "no name yet" && (e.Label != "you" || !e.Mine) {
			t.Errorf("the writer's own view shows a turn of theirs with no name by %q, mine %v", e.Label, e.Mine)
		}
	}
	turns := func() []map[string]any {
		var nameless []Event
		for _, e := range heldEvents(t, b, room.RoomID) {
			if e.PeerID == anaPeer && e.EventType == EventUserPrompt {
				nameless = append(nameless, e)
			}
		}
		block := FormatTeamContext(nameless, receivingFacts{m: b.d.members, self: b.d.id.Peer()})
		if !strings.Contains(block, `A turn with no "speaker" carries no name of its writer's own`) {
			t.Errorf("the block does not say what stands for a missing speaker:\n%s", block)
		}
		start, end := strings.Index(block, `{"turns":`), strings.LastIndex(block, "}\n")
		var p struct {
			Turns []map[string]any `json:"turns"`
		}
		if start < 0 || end < start || json.Unmarshal([]byte(block[start:end+1]), &p) != nil || len(p.Turns) == 0 {
			t.Fatalf("the block holds no turns:\n%s", block)
		}
		return p.Turns
	}
	for _, turn := range turns() {
		if _, ok := turn["speaker"]; ok {
			t.Errorf("a turn with no name has the speaker %q", turn["speaker"])
		}
		if turn["peerName"] != PeerName(anaPeer) || turn["tellApartAs"] != nil {
			t.Errorf("a turn with no name, of a colleague with no claim, is attributed as %+v", turn)
		}
	}

	setName(a, "Ann", true)
	if _, err := a.d.appendLocal(a.store, room, "s", EventAssistantMessage, "named now", nil); err != nil {
		t.Fatal(err)
	}
	pull(t, b, a)
	for _, turn := range turns() {
		if _, ok := turn["speaker"]; ok {
			t.Errorf("a turn with no name has the speaker %q", turn["speaker"])
		}
		if want := "Ann·" + keyEnd(anaPeer, 4); turn["tellApartAs"] != want {
			t.Errorf("a turn with no name is told apart as %v, want %q", turn["tellApartAs"], want)
		}
	}

	log := formatRoomLog(room, heldEvents(t, b, room.RoomID), func(Event) standing { return standingCounts }, "FENCE")
	if strings.Contains(log, `"speaker":""`) || !strings.Contains(log, `A turn with no "speaker" carries no name of its writer's own`) {
		t.Errorf("room-log prints a turn with no name with an empty speaker, or does not say what names it:\n%s", log)
	}
}
