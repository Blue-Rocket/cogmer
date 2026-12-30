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

// The room page's guest list has a Remove button beside each other guest, which asks first whether
// to remove them for everyone, with "No" as the large default: "No" changes nothing, and removing
// them goes to the user's passkey, whose approval revokes them from the room's guest list (D-235, a
// room's one guest list, changed by any guest through events in the room) (D-478, an act that changes
// who may read a room or whom the user knows completes only on the user's passkey or a colleague's own
// act). The question names the guest as the user's records do, never by the name the guest claims.
func TestChromeTheRoomPageRemovesAGuestOnlyAfterAsking(t *testing.T) {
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
	b.waitFor("the guest's Remove button", `!!document.querySelector('#guestList button.removeGuest')`)
	if _, err := eval[bool](b, `(document.getElementById('guests').open = true)`); err != nil {
		t.Fatal(err)
	}
	if n, _ := eval[int](b, `document.querySelectorAll('#guestList button.removeGuest').length`); n != 1 {
		t.Fatalf("the guest list has %d Remove buttons, want one, beside the guest and not the user", n)
	}
	admitted := func() bool {
		store, err := a.d.storeFor(room.RoomID)
		if err != nil {
			t.Fatal(err)
		}
		g, _, err := a.d.resolveRoomGuests(store, room.RoomID)
		if err != nil {
			t.Fatal(err)
		}
		return g.Admitted[ben.id]
	}

	b.click("the guest's Remove button", `//button[contains(@class,"removeGuest")]`)
	b.waitFor("the question", `!!document.querySelector('.dialog h1')`)
	q, _ := eval[string](b, `document.querySelector('.dialog h1').textContent`)
	if !strings.HasPrefix(q, "Did you really mean to cut "+PeerName(ben.id)+" off from ") || !strings.HasSuffix(q, " from "+room.RoomName+" for everyone?") ||
		strings.Contains(q, hostileMarkup) {
		t.Errorf("the question reads %q", q)
	}
	if text, _ := eval[string](b, `document.querySelector('.dialog').textContent`); !strings.Contains(text, "not from a message you typed") {
		t.Errorf("the question does not say that no typed message asked for it: %q", text)
	}
	if focused, _ := eval[string](b, `document.activeElement.className+' '+document.activeElement.textContent`); focused != "safe No" {
		t.Errorf("the dialog opens with %q focused, not the large No", focused)
	}
	b.click("the large No", `//button[@class="safe"]`)
	b.waitFor("the dialog closed", `!document.querySelector('.dialog')`)
	if !admitted() {
		t.Fatal("answering No removed the guest")
	}

	// The signing page is not served here, so the address the page would go to is caught.
	if _, err := eval[bool](b, `(window.cogmerGoSign = u => { window.__signUrl = u; }, true)`); err != nil {
		t.Fatal(err)
	}
	b.click("the guest's Remove button", `//button[contains(@class,"removeGuest")]`)
	b.waitFor("the question", `!!document.querySelector('.dialog button.small')`)
	b.click("the small Remove button", `//div[@class="dialog"]//button[@class="small"]`)
	b.waitFor("the signing page's address", `!!window.__signUrl`)
	if !admitted() {
		t.Fatal("the click removed the guest before the passkey approved it")
	}
	signURL, _ := eval[string](b, `window.__signUrl`)
	u, err := url.Parse(signURL)
	if err != nil {
		t.Fatal(err)
	}
	frag, _ := url.ParseQuery(u.Fragment)
	raw, err := base64.RawURLEncoding.DecodeString(frag.Get("record"))
	if err != nil {
		t.Fatalf("the signing page's address carries no record: %s", signURL)
	}
	var rec ActApproval
	if err := json.Unmarshal(raw, &rec); err != nil || rec.Act != actRevoke || rec.Subject != ben.id || !rec.FromPage {
		t.Fatalf("the signing page would be asked to approve %s", raw)
	}
	cred := frag.Get("id")
	if cred == "" {
		cred = "Y3JlZA"
	}
	m := &machine{d: a.d}
	var done actResult
	m.local(t, "/identity/passkey/signed", signedBy(t, ana.passkey.key, cred, passkeyPage{Record: rec}), &done)
	if done.Status != "act" {
		t.Fatalf("the passkey's approval was answered %+v", done)
	}
	if admitted() {
		t.Error("the approved removal left the guest on the room's guest list")
	}
	b.waitFor("the guest shown as revoked", `document.getElementById('guestList').textContent.includes('revoked by you')`)
	if ran, _ := eval[bool](b, `typeof __p !== 'undefined'`); ran {
		t.Error("a guest's claim ran script on the room page")
	}
}
