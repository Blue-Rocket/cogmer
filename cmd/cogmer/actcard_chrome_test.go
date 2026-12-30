//go:build chrome

package main

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// An act an assistant asked for that the user's message did not is shown over the computer's room page
// as a question whose safe answer is the large, focused button: the card asks whether the user really
// did it, says they never typed it, and Enter, like the large button, answers no and drops the act; the
// other answer is a small link to the signing page, where the passkey approves it (D-482, a request
// the user's message did not make is put to the user as a question whose safe answer is the easier one).
func TestChromeACardForAnActTheUserDidNotAskForDefaultsToNo(t *testing.T) {
	r := newPauseRig(t)
	rachel := newSoftPasskey(t).ID(t)
	if err := r.d.members.Record(rachel, "Rachel", "a link"); err != nil {
		t.Fatal(err)
	}
	local := httptest.NewServer(r.d.LocalRoutes())
	t.Cleanup(local.Close)
	t.Setenv("COGMER_ADDR", strings.TrimPrefix(local.URL, "http://"))
	b := openChrome(t, newCloudPageSite(t, "ws://127.0.0.1:1"))
	b.open(local.URL + "/room/" + url.PathEscape(r.room.RoomName))
	b.waitFor("the room's page", `!!document.getElementById('feed')`)

	r.post("/act/ask", actRequest{Act: actInvite, RoomID: r.room.RoomID, Peer: rachel})
	b.waitFor("the card asking whether the user really invited Rachel",
		`(() => { const c = document.querySelector('.actcard'); return !!c && c.innerText.includes('Did you really invite "Rachel" (') && c.innerText.includes('You never typed this'); })()`)
	focused, _ := eval[string](b, `document.activeElement && document.activeElement.textContent`)
	if focused != "No" {
		t.Errorf("the focused control is %q, want the No button", focused)
	}
	sizes, _ := eval[string](b, `(() => { const s = document.querySelector('.actcard .safe').getBoundingClientRect(), g = document.querySelector('.actcard .go').getBoundingClientRect(); return s.height + ' ' + g.height + ' ' + (s.width > g.width * 2) + ' ' + getComputedStyle(document.querySelector('.actcard .go')).fontSize; })()`)
	if f := strings.Fields(sizes); len(f) != 4 || f[2] != "true" || f[3] != "12px" {
		t.Errorf("the safe answer is not the larger: %s", sizes)
	}
	if !strings.Contains(r.d.cardFor(r.d.acts.acts[0]).Go, "Of course I did") {
		t.Error("the small answer is not the provocative one")
	}
	// Enter answers no.
	if _, err := eval[bool](b, `document.activeElement.dispatchEvent(new KeyboardEvent('keydown', {key: 'Enter', bubbles: true})); true`); err != nil {
		t.Fatal(err)
	}
	b.waitFor("the card gone", `!document.querySelector('.actcard')`)
	if got := r.post("/act/list", struct{}{})["acts"].([]any); len(got) != 0 {
		t.Fatalf("Enter left the act waiting: %v", got)
	}
	// A room with no turns yet draws its page without an error.
	if thrown := b.exceptions(); len(thrown) != 0 {
		t.Errorf("the room's page threw %q", thrown)
	}

	// An act the user asked for reads calmly, with the safe answer still the larger, and its small answer
	// leads to the identity page, which takes the act to the passkey.
	// The daemon reads that the user asked from the host's record of the command's turn.
	sid := "s-calm"
	if err := r.d.members.BindSession(sid, r.room.RoomID); err != nil {
		t.Fatal(err)
	}
	writeTranscript(t, inSession(t, sid), sid, userPrompt("u1", "typed", "please add Rachel to the room"), pendingCall("invite"))
	r.post("/act/ask", actRequest{Act: actInvite, RoomID: r.room.RoomID, Peer: rachel, Session: sid, Names: []string{"Rachel"}})
	b.waitFor("the calm card", `(() => { const c = document.querySelector('.actcard'); return !!c && c.innerText.includes('Add "Rachel" (') && c.innerText.includes(' to `+r.room.RoomName+`?') && !c.innerText.includes('You never typed this') && document.activeElement.textContent === 'Not now'; })()`)
	b.click("the small Add", `//button[@class="go" and normalize-space()="Add"]`)
	b.waitFor("the signing page showing what the passkey would approve", `location.hostname.startsWith('sign.') && document.body.innerText.includes('Letting a colleague in to a room') && document.body.innerText.includes('"Rachel" (')`)
}

// approvePageResume waits for the card a click on Resume sharing makes, checks the session is still
// paused, and approves the card as the user's passkey would, through what the daemon does once the
// passkey signs (D-479, an act that starts or widens the user's own sharing, or changes a name they give, completes only when their own message in its turn names it).
func approvePageResume(t *testing.T, d *Daemon, b *chromeBrowser, sid string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		d.acts.mu.Lock()
		var found *pendingAct
		for _, a := range d.acts.acts {
			if a.Req.FromPage && a.Req.Session == sid {
				found = a
			}
		}
		if found != nil {
			d.acts.drop(found.ID)
		}
		d.acts.mu.Unlock()
		if found != nil {
			if !d.members.SessionPaused(sid) {
				t.Fatal("the click resumed the session before the passkey approved it")
			}
			if _, err := d.resumeFromPage(sid); err != nil {
				t.Fatal(err)
			}
			_, _ = eval[bool](b, `(window.cogmerPollActs && window.cogmerPollActs(), true)`)
			b.waitFor("the card gone", `!document.querySelector('.actcard')`)
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("a click on Resume sharing made no card")
		}
		time.Sleep(50 * time.Millisecond)
	}
}
