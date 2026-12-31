package main

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// homeOf is the HOME a test peer's state directory is in, read from where its store keeps images.
func homeOf(p *offlinePeer) string {
	if p.d.home != "" {
		return filepath.Dir(p.d.home)
	}
	return filepath.Dir(filepath.Dir(filepath.Dir(p.store.imageDir)))
}

// twoNorasRoom is the room usability run 19 found the names in: Tara, who calls herself Nora, made it
// and let in Ben and Cleo; Cleo let in Dev, who also calls herself Nora and whom Cleo calls Nora P.
// Tara's machine does not know Dev, and Dev's does not know Tara.
func twoNorasRoom(t *testing.T) *chainRoom {
	t.Helper()
	c := newChainRoomNamed(t, chainNames{Machines: [4]string{"Nora", "Ben", "Lin", "Nora"},
		BenCallsTara: "Nora", TaraCallsBen: "Ben", TaraCallsCleo: "Lin", CleoCallsTara: "Nora", CleoCallsDev: "Nora P", DevCallsCleo: "Lin"})
	c.vouchAll(t)
	c.sayAll(t)
	c.syncLinks(t)
	return c
}

// viewAs moves the process to p's state directory, with the name its user chose, so that what reads
// the state directory reads p's.
func viewAs(t *testing.T, p *offlinePeer, own string) {
	t.Helper()
	setHome(t, homeOf(p))
	writeOwnName(t, p.d.id.User, own)
}

// namesShownFor is the name each place that names somebody in a room names peer by on p's machine: the
// room's list of who is in it, their turns, the line saying who let them in, the room's status, the
// colleague list, and the card that asks before removing them.
func namesShownFor(t *testing.T, p *offlinePeer, room Room, peer string) map[string]string {
	t.Helper()
	out := map[string]string{}
	st, err := p.d.snapshot(room)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range st.Guests {
		if g.PeerID == peer {
			out["the room's list"] = g.Name
		}
	}
	for _, e := range st.Events {
		switch {
		case e.PeerID == peer && e.EventType == EventUserPrompt && out["their turn"] == "":
			out["their turn"] = e.Label
		case isStructureEventType(e.EventType) && strings.HasPrefix(e.Content, "let ") && e.PeerID != peer:
			if g, ok := guestEventFrom(Event{EventType: e.EventType, Content: e.Content}); ok && g.Subject != peer {
				continue
			}
			out["who let them in"] = strings.TrimSuffix(strings.TrimPrefix(e.Content, "let "), " in")
		}
	}
	m := p.d.members
	trust := m.RoomTrust(room.RoomID, p.d.id.Peer())
	vouchName, _ := m.vouchNames(trust)
	_, status := guestTrust(m, trust, peer, m.ShownAs(peer), vouchName)
	out["the room's status"] = unquote(status)
	for _, line := range strings.Split(unknownGuestsText(m, p.d.id.Peer()), "\n") {
		if i := strings.Index(line, `"`); strings.Contains(line, peer) && i >= 0 {
			if j := strings.Index(line[i+1:], `"`); j >= 0 {
				out["the colleague list"] = line[i+1 : i+1+j]
			}
		}
	}
	card := p.d.cardFor(&pendingAct{ID: "x", Req: actRequest{Act: actRevoke, RoomID: room.RoomID, Peer: peer, Asked: true}})
	if i, j := strings.Index(card.Heading, "\u201c"), strings.Index(card.Heading, "\u201d"); i >= 0 && j > i {
		out["the card asking to remove them"] = card.Heading[i+len("\u201c") : j]
	} else {
		out["the card asking to remove them"] = card.Heading
	}
	return out
}

// unquote is a name as the room's status quotes it, without the quotation.
func unquote(s string) string {
	return strings.TrimSuffix(strings.TrimPrefix(s, `"`), `"`)
}

// Every place that names somebody in a room names them alike: a guest a colleague let in whom the user
// has not named is shown everywhere by the name that colleague gave them (D-471, a guest accepted through
// a chain is shown by the name the guest who verified them gave them), and a name given through a vouch
// that looks like the user's own name is told apart from it by the end of the key (D-316, a colleague the
// user has not named is shown by their claim).
func TestEveryPlaceNamesAGuestAColleagueLetInAlike(t *testing.T) {
	c := twoNorasRoom(t)

	viewAs(t, c.tara, "Nora")
	for place, name := range namesShownFor(t, c.tara, c.room, c.devU.id) {
		if name != "Nora P" {
			t.Errorf("on the room maker's machine, %s names the guest Lin let in %q, want %q", place, name, "Nora P")
		}
	}

	viewAs(t, c.dev, "Nora")
	want := "Nora" + standInMark + keyEnd(c.taraU.id, standInChars)
	got := namesShownFor(t, c.dev, c.room, c.taraU.id)
	delete(got, "the colleague list") // the room maker is no guest this machine lists apart
	delete(got, "who let them in")    // nobody let the room's maker in
	for place, name := range got {
		if name != want {
			t.Errorf("on the machine of the guest who also calls herself Nora, %s names the room's maker %q, want %q", place, name, want)
		}
	}
}

// A guest a colleague let in, whom this machine does not know, is put to the user's passkey for removal
// by the remove command the plugin runs, through the daemon as the command reaches it, when the user
// types any name a page or the colleague list shows them by, with any mark a keyboard has in place of the
// one between a name and the end of a key (D-316; D-471).
func TestTheRemoveCommandReachesAGuestAColleagueLetInByEveryNameShown(t *testing.T) {
	c := twoNorasRoom(t)
	viewAs(t, c.tara, "Nora")
	d, m := c.tara.d, c.tara.d.members
	local := httptest.NewServer(d.LocalRoutes())
	t.Cleanup(local.Close)
	t.Setenv("COGMER_ADDR", strings.TrimPrefix(local.URL, "http://"))
	sid := "s-remove"
	if err := m.BindSession(sid, c.room.RoomID); err != nil {
		t.Fatal(err)
	}
	inSession(t, sid)
	claimed := m.shownAs([]string{c.devU.id})[c.devU.id]
	if !strings.HasPrefix(claimed, "Nora"+standInMark) {
		t.Fatalf("the guest's claim is shown as %q, want it told apart from the user's own name", claimed)
	}
	end := keyEnd(c.devU.id, standInChars)
	forms := []string{"Nora P", claimed, "Nora." + end, "Nora-" + end, "Nora " + end, "Nora" + end, c.devU.id}
	for i, typed := range forms {
		prompt := "/cogmer:room-remove " + typed
		cmd, _ := parseTypedCommand(prompt, "/cogmer:")
		d.noteTyped(sid, "p-"+string(rune('a'+i)), prompt, cmd)
		var err error
		out := string(captureStdout(t, func() { err = revokeNamed(m, d.id, c.room, strings.Fields(typed)) }))
		if err != nil || !strings.Contains(out, "this completes only when you confirm it with your passkey") {
			t.Errorf("/cogmer:room-remove %s was not put to the passkey: %v\n%s", typed, err, out)
		}
	}
}
