//go:build chrome

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// joinWaitingInChrome is a session that waits for the user's passkey to approve its joining a room,
// whose page a browser opened, signed in to with a tap and shows the panel that asks for the approval.
func joinWaitingInChrome(t *testing.T) (*machine, Room, *chromeSite, *chromeBrowser) {
	t.Helper()
	_, c, p, room, base := cloudServing(t)
	site := newCloudPageSite(t, base)
	b := openChrome(t, site)
	b.importPasskey(p.key, b64Strict.EncodeToString([]byte("the user's passkey")), "cloud-user")
	say1(t, c, room, "A TURN THE PAGE READ")
	var link viewLink
	c.local(t, "/view/link", map[string]string{"room": room.RoomName}, &link)
	b.open(link.URL)
	b.click("the page's sign-in button", `//button[normalize-space()="Sign in with my passkey"]`)
	b.waitFor("the panel asking to approve the session's joining",
		`document.body.innerText.includes("This cloud session wants to join the room "+`+jsString(room.RoomName)+`)`)
	return c, room, site, b
}

// joinedWithTaps checks that the session holds its joining of room, after taps assertions of Chrome's
// authenticator.
func joinedWithTaps(t *testing.T, c *machine, room Room, b *chromeBrowser, taps int) {
	t.Helper()
	c.d.mu.Lock()
	joins := c.d.id.Chain.Joins
	c.d.mu.Unlock()
	if len(joins) != 1 || joins[0].Room != room.RoomID {
		t.Fatalf("the session's chain carries the joinings %+v", joins)
	}
	b.mu.Lock()
	used := b.used
	b.mu.Unlock()
	if used != taps {
		t.Errorf("Chrome's authenticator gave %d assertions, want %d", used, taps)
	}
}

// A session asleep when the user approves its joining a room takes the one tap the joining needs: the
// page says calmly that it is approved and the session asleep, keeps what the passkey signed, and
// sends it by itself once the session wakes (D-381, a passkey user's cloud session takes part in a
// room only with a record their passkey signs for that session and room; D-337, the relay refuses a
// dial to a key no machine has registered at once, and holds no dial).
func TestChromeApprovingASessionsJoiningWhileItIsAsleepTakesOneTapAndFinishesWhenItWakes(t *testing.T) {
	c, room, site, b := joinWaitingInChrome(t)
	site.pause()
	b.click("the panel's button", `//button[normalize-space()="Approve with my passkey"]`)
	b.waitFor("the note that the joining is approved and the session asleep", noteSaying("Approved."))
	wake(site)
	b.waitFor("the page saying the session is approved", `document.body.innerText.includes("You approved this session for the room "+`+jsString(room.RoomName)+`)`)
	// The sign-in and the joining.
	joinedWithTaps(t, c, room, b, 2)
}

// A session's page opened again while the session still sleeps, after the user approved its joining,
// asks no tap, says the same calm note, and sends the joining it kept once the session wakes.
func TestChromeASessionsPageOpenedAgainWhileItSleepsSendsTheKeptJoiningWithNoTap(t *testing.T) {
	c, room, site, b := joinWaitingInChrome(t)
	site.pause()
	b.click("the panel's button", `//button[normalize-space()="Approve with my passkey"]`)
	b.waitFor("the note that the joining is approved and the session asleep", noteSaying("Approved."))
	if _, err := eval[bool](b, `location.reload(); true`); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	b.waitFor("the same note on the page opened again, with nothing to press", noteSaying("Approved.")+
		` && ![...document.querySelectorAll("button")].some((x) => /approve/i.test(x.innerText) && x.offsetParent)`)
	wake(site)
	b.waitFor("the page saying the session is approved", `document.body.innerText.includes("You approved this session for the room "+`+jsString(room.RoomName)+`)`)
	joinedWithTaps(t, c, room, b, 2)
}

// signInWaitingInChrome is a session whose page a browser opened and that shows the panel asking the
// user to sign in, with the session's turn not yet read.
func signInWaitingInChrome(t *testing.T) (*machine, *chromeSite, *chromeBrowser) {
	t.Helper()
	_, c, p, room, base := cloudServing(t)
	site := newCloudPageSite(t, base)
	b := openChrome(t, site)
	b.importPasskey(p.key, b64Strict.EncodeToString([]byte("the user's passkey")), "cloud-user")
	say1(t, c, room, "A TURN THE PAGE READ")
	var link viewLink
	c.local(t, "/view/link", map[string]string{"room": room.RoomName}, &link)
	b.open(link.URL)
	b.waitFor("the panel asking to sign in", signInOffered)
	return c, site, b
}

// signInOffered is a page expression that is true when the page shows its sign-in button, ready.
const signInOffered = `[...document.querySelectorAll("button")].some((x) => x.innerText.trim() === "Sign in with my passkey" && !x.disabled && x.offsetParent)`

// restart has c's daemon lose what it holds only in memory, as a session whose container's restore
// starts it again does, and, with forget, the key its sign-in challenges are made with too, as a
// session that kept nothing of the challenge it gave.
func restart(t *testing.T, c *machine, forget bool) {
	t.Helper()
	h := &c.d.hostedPage
	h.mu.Lock()
	defer h.mu.Unlock()
	h.challengeKey, h.spent = nil, nil
	if forget {
		if err := os.Remove(filepath.Join(c.d.homeDirectory(), pageChallengeKeyFile)); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
}

// signedInWithOneTap checks that the page reads the session's turn after one assertion of Chrome's
// authenticator.
func signedInWithOneTap(t *testing.T, b *chromeBrowser) {
	t.Helper()
	b.waitFor("the session's turn, read once the page is signed in", `document.body.innerText.includes("A TURN THE PAGE READ")`)
	b.mu.Lock()
	used := b.used
	b.mu.Unlock()
	if used != 1 {
		t.Errorf("Chrome's authenticator gave %d assertions, want 1, the sign-in", used)
	}
}

// A browser that signs in to a session that fell asleep after the page asked it for a challenge
// takes one tap: the page signs the challenge it was shown, says calmly that it is signed and the
// session asleep, and sends the sign-in by itself once the session wakes (D-422, a cloud session's
// page reads nothing until the user's passkey signs in that browser, which admits a key the page
// keeps), while the relay refuses a dial to the session (D-337, the relay refuses a dial to a key no
// machine has registered at once, and holds no dial).
func TestChromeSigningInToASessionWhileItIsAsleepTakesOneTapAndFinishesWhenItWakes(t *testing.T) {
	_, site, b := signInWaitingInChrome(t)
	site.pause()
	b.click("the page's sign-in button", `//button[normalize-space()="Sign in with my passkey"]`)
	b.waitFor("the note that the browser signed and the session is asleep", noteSaying("Signed."))
	wake(site)
	signedInWithOneTap(t, b)
}

// A session's page opened again while the session still sleeps, after the user signed in, asks no
// tap, says the same calm note, and sends the sign-in it kept once the session wakes.
func TestChromeASessionsPageOpenedAgainWhileItSleepsSendsTheKeptSignInWithNoTap(t *testing.T) {
	_, site, b := signInWaitingInChrome(t)
	site.pause()
	b.click("the page's sign-in button", `//button[normalize-space()="Sign in with my passkey"]`)
	b.waitFor("the note that the browser signed and the session is asleep", noteSaying("Signed."))
	if _, err := eval[bool](b, `location.reload(); true`); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	b.waitFor("the same note on the page opened again, with nothing to press", noteSaying("Signed.")+
		` && ![...document.querySelectorAll("button")].some((x) => /sign in/i.test(x.innerText) && x.offsetParent)`)
	wake(site)
	signedInWithOneTap(t, b)
}

// A session that restarts while asleep, keeping what it wrote to disk, takes the sign-in the page kept
// once it wakes, with no second tap, since the key the session makes its challenges with is on disk.
func TestChromeAKeptSignInReachesASessionThatRestartedWhileAsleep(t *testing.T) {
	c, site, b := signInWaitingInChrome(t)
	site.pause()
	b.click("the page's sign-in button", `//button[normalize-space()="Sign in with my passkey"]`)
	b.waitFor("the note that the browser signed and the session is asleep", noteSaying("Signed."))
	restart(t, c, false)
	wake(site)
	signedInWithOneTap(t, b)
}

// A session that wakes no longer knowing the challenge the page's kept sign-in answers refuses it,
// and the page asks calmly for one more sign-in, with no red text and no error's own words, which one
// more tap completes (D-460, one passkey tap approves a cloud task and signs in the browser that
// approves it).
func TestChromeASessionThatForgotTheSignInWhileAsleepIsAskedCalmlyForOneMore(t *testing.T) {
	c, site, b := signInWaitingInChrome(t)
	site.pause()
	b.click("the page's sign-in button", `//button[normalize-space()="Sign in with my passkey"]`)
	b.waitFor("the note that the browser signed and the session is asleep", noteSaying("Signed."))
	restart(t, c, true)
	wake(site)
	b.waitFor("the calm request to sign in once more, with the sign-in button", `(() => {
		const line = [...document.querySelectorAll("p")].find((p) => p.offsetParent && p.innerText === "Your session restarted while asleep; sign in again to see its rooms.");
		return !!line && getComputedStyle(line).color !== "rgb(164, 0, 0)" &&
			!/connection closed|Error|did not answer|not waiting|not signed in/.test(document.body.innerText);
	})() && `+signInOffered)
	b.click("the page's sign-in button again", `//button[normalize-space()="Sign in with my passkey"]`)
	b.waitFor("the session's turn, read once the page is signed in", `document.body.innerText.includes("A TURN THE PAGE READ")`)
	b.mu.Lock()
	used := b.used
	b.mu.Unlock()
	if used != 2 {
		t.Errorf("Chrome's authenticator gave %d assertions, want 2: the sign-in the session forgot and the one after", used)
	}
}
