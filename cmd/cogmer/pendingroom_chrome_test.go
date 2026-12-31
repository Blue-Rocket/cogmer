//go:build chrome

package main

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// The page of a room a colleague let the user in to, which no session of theirs has joined and this
// machine does not hold, says who let them in, where that colleague's machine runs and how a session
// joins, and the room's entry in the list says the same and opens that page (D-506, a colleague is shown
// where a newcomer's machine runs before admitting them).
func TestChromeTheOfferedRoomsPageSaysWhereTheColleaguesMachineRunsAndHowToJoin(t *testing.T) {
	a, b, _, _, room := linkPair(t)
	now := time.Now()
	invitation, err := a.d.makeLinkInvitation(room.RoomID, "Ben", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.d.actOnLink(mustParseLink(t, invitation), now); err != nil {
		t.Fatal(err)
	}
	other, err := a.d.FoundRoom(false, false)
	if err != nil {
		t.Fatal(err)
	}
	b.use(t)
	if err := b.d.members.RecordOffer(Offer{RoomID: other.RoomID, RoomName: other.RoomName, Host: a.d.id.User, Endpoint: a.addr}); err != nil {
		t.Fatal(err)
	}
	host := b.d.inviterHostLine(other.RoomID, a.d.id.User, now)
	local := httptest.NewServer(b.d.LocalRoutes())
	t.Cleanup(local.Close)
	t.Setenv("COGMER_ADDR", strings.TrimPrefix(local.URL, "http://"))
	br := openChrome(t, newCloudPageSite(t, "ws://127.0.0.1:1"))
	br.open(local.URL + "/room/" + url.PathEscape(other.RoomName))
	want := "let you in to " + other.RoomName + ". Where their machine runs: " + host + ". To bring Claude in, send /cogmer:room-join " + other.RoomName
	br.waitFor("the offered room's page saying where the colleague's machine runs", `(() => { const n = document.getElementById("frontNote");
		return !!n && n.textContent.includes(`+jsString(want)+`); })()`)
	if title, _ := eval[string](br, `document.getElementById("room").textContent`); title != other.RoomName {
		t.Errorf("the page is headed %q", title)
	}
	if hrefs, _ := eval[string](br, `[...document.querySelectorAll("#roomList a.pending")].map((e) => e.getAttribute("href")).join(" ")`); !strings.Contains(" "+hrefs+" ", " /room/"+url.PathEscape(other.RoomName)+" ") {
		t.Errorf("the pending entries in the list link to %q", hrefs)
	}
}
