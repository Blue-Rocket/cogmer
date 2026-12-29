//go:build chrome

package main

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// hostileMarkup is markup a colleague can put in their name, their machine's name and a turn, each
// of which would run script on the room page if any place that writes it there left it unescaped:
// the page allows inline script, so its safety rests on escaping alone.
const hostileMarkup = `<img src=x onerror=__p=1>`

// The daemon's own room page shows a colleague's name, their machine's name and their turn in the
// line that says who wrote a turn, in the guest list, in the colleagues' line and in the turn, and
// none of them runs script or loads an address, however they are written: each shows the markup as
// text.
func TestChromeTheRoomPageShowsAColleaguesMarkupAsTextAndRunsNone(t *testing.T) {
	r := newPauseRig(t)
	mallory := testMachine(t)
	mallory.UserDisplayName, mallory.NameChosen, mallory.MachineID = hostileMarkup, true, hostileMarkup
	if _, err := r.d.members.db.Exec(`INSERT INTO known_peers (peer_id, name, added_at) VALUES (?, '', '2026-01-01T00:00:00Z')`, mallory.Peer()); err != nil {
		t.Fatal(err)
	}
	if err := r.d.members.MarkVerified(mallory.Peer()); err != nil {
		t.Fatal(err)
	}
	if err := r.d.members.Invite(r.room.RoomID, mallory.Peer()); err != nil {
		t.Fatal(err)
	}
	const addr = "cr://CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC@relay.example.test"
	if err := r.d.members.SetMachineEndpoint(mallory.PeerID, mallory.Peer(), addr); err != nil {
		t.Fatal(err)
	}
	r.d.markPeerSeen(addr)
	r.d.noteSessions(r.room.RoomID, mallory.PeerID, &sessionsReport{InRoom: 1})
	turn := "MALLORY'S TURN " + hostileMarkup + " <script>__p=2</script> ![x](http://127.0.0.1:1/pixel.png?leak=1) <svg onload=__p=3>"
	r.seq++
	if _, err := r.store.Append(r.seq, mallory, r.room.RoomID, "mallory-session", EventUserPrompt, turn, nil); err != nil {
		t.Fatal(err)
	}

	local := httptest.NewServer(r.d.LocalRoutes())
	t.Cleanup(local.Close)
	t.Setenv("COGMER_ADDR", strings.TrimPrefix(local.URL, "http://"))
	b := openChrome(t, newCloudPageSite(t, "ws://127.0.0.1:1"))
	b.open(local.URL + "/room/" + url.PathEscape(r.room.RoomName))
	b.waitFor("the colleague's turn", `document.body.innerText.includes("MALLORY'S TURN")`)
	b.waitFor("the colleague in the colleagues' line", `document.getElementById('peers').textContent.includes(`+jsString(hostileMarkup)+`)`)

	for what, text := range map[string]string{
		"the line that says who wrote the turn": `(() => { const t = [...document.querySelectorAll('.turn')].find((x) => x.innerText.includes("MALLORY'S TURN")); return t ? t.querySelector('.who').textContent : ''; })()`,
		"the colleagues' line":                  `document.getElementById('peers').textContent`,
		"the turn":                              `(() => { const t = [...document.querySelectorAll('.turn')].find((x) => x.innerText.includes("MALLORY'S TURN")); return t ? t.querySelector('.md').textContent : ''; })()`,
	} {
		shown, err := eval[string](b, text)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(shown, hostileMarkup) {
			t.Errorf("%s does not show the colleague's markup as text: %q", what, shown)
		}
	}
	if ran, _ := eval[bool](b, `typeof __p !== 'undefined'`); ran {
		t.Error("markup a colleague wrote ran script on the room page")
	}
	if n, _ := eval[int](b, `document.querySelectorAll('img[src="x"], img[onerror], svg[onload], #feed script, img[src*="pixel.png"]').length`); n != 0 {
		t.Errorf("the room page holds %d elements a colleague's markup made", n)
	}
}

// The guest list of a room whose guests are its events names a guest the user has not named by the
// name they claim, and shows it as text.
func TestChromeTheRoomPagesGuestListShowsAClaimsMarkupAsText(t *testing.T) {
	ana, ben := newTestUser(t), newTestUser(t)
	a, rooms := newFounder(t, ana.machine(t, "laptop"), ana, 1)
	room := rooms[0]
	if _, err := a.d.members.db.Exec(`INSERT INTO known_peers (peer_id, name, added_at, verified_at) VALUES (?, '', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`, ben.id); err != nil {
		t.Fatal(err)
	}
	if err := a.d.InviteUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	chooseName(t, ben.id, hostileMarkup, 1)

	local := httptest.NewServer(a.d.LocalRoutes())
	t.Cleanup(local.Close)
	t.Setenv("COGMER_ADDR", strings.TrimPrefix(local.URL, "http://"))
	b := openChrome(t, newCloudPageSite(t, "ws://127.0.0.1:1"))
	b.open(local.URL + "/room/" + url.PathEscape(room.RoomName))
	b.waitFor("the guest in the guest list", `document.getElementById('guestList').textContent.includes(`+jsString(hostileMarkup)+`)`)
	if ran, _ := eval[bool](b, `typeof __p !== 'undefined'`); ran {
		t.Error("a guest's claim ran script on the room page")
	}
	if n, _ := eval[int](b, `document.querySelectorAll('img[src="x"], img[onerror]').length`); n != 0 {
		t.Errorf("the room page holds %d elements a guest's claim made", n)
	}
}
