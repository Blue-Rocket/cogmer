//go:build chrome

package main

import (
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// A name typed into Invite a colleague by link that the user already calls a colleague by, who is not
// in the room, makes no link: the click goes straight to the signing page with the invitation of that
// colleague, which completes only on the user's passkey (D-478, an act that changes who may read a room
// or whom the user knows completes only on the user's passkey or a colleague's own act).
func TestChromeTheRoomPagesInviteOfAKnownColleagueGoesStraightToThePasskey(t *testing.T) {
	ana, ben := newPasskeyTestUser(t, "ana"), newPasskeyTestUser(t, "ben")
	a, rooms := newFounder(t, ana.machine(t, "laptop"), ana, 1)
	room := rooms[0]
	if err := a.d.members.Allow(ben.id, "Ben"); err != nil {
		t.Fatal(err)
	}
	local := httptest.NewServer(a.d.LocalRoutes())
	t.Cleanup(local.Close)
	t.Setenv("COGMER_ADDR", strings.TrimPrefix(local.URL, "http://"))
	b := openChrome(t, newCloudPageSite(t, "ws://127.0.0.1:1"))
	b.open(local.URL + "/room/" + url.PathEscape(room.RoomName))
	if _, err := eval[bool](b, `(window.cogmerGoSign = u => { window.__signUrl = u; }, true)`); err != nil {
		t.Fatal(err)
	}
	b.click("Invite a colleague by link", `//button[normalize-space()="Invite a colleague by link"]`)
	b.waitFor("the name field", `!!document.getElementById('inviteName')`)
	if _, err := eval[bool](b, `(document.getElementById('inviteName').value = 'Ben', true)`); err != nil {
		t.Fatal(err)
	}
	b.click("Invite", `//div[@id="invite"]//button[normalize-space()="Invite"]`)
	b.waitFor("the signing page's address", `!!window.__signUrl`)
	signURL, _ := eval[string](b, `window.__signUrl`)
	u, err := url.Parse(signURL)
	if err != nil {
		t.Fatal(err)
	}
	frag, _ := url.ParseQuery(u.Fragment)
	if ret := frag.Get("return"); ret != local.URL+"/room/"+url.PathEscape(room.RoomName) {
		t.Errorf("the signing page would bring the user back to %q, not the room's page", ret)
	}
	raw, err := base64.RawURLEncoding.DecodeString(frag.Get("record"))
	if err != nil {
		t.Fatalf("the signing page's address carries no record: %s", signURL)
	}
	var rec ActApproval
	if err := json.Unmarshal(raw, &rec); err != nil || rec.Act != actInvite || rec.Subject != ben.id || !rec.FromPage {
		t.Fatalf("the signing page would be asked to approve %s", raw)
	}
	if g := a.d.guestList(room.RoomID); g != nil && g.Admitted[ben.id] {
		t.Fatal("the click admitted the colleague before the passkey approved it")
	}
}
