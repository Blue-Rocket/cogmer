//go:build chrome

package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/chromedp"
)

// bannerShown is a page expression that is the text of the banner a page shows above its header, or
// "" when it shows none. Either page's banner is found by its color, since that is what makes it one.
const bannerShown = `(() => {
	for (const d of document.querySelectorAll('div')) {
		if (getComputedStyle(d).backgroundColor !== 'rgb(255, 243, 205)' && d.id !== 'cogmerHostedBanner') continue;
		if (d.hidden || !d.getBoundingClientRect().height) continue;
		return d.innerText.trim();
	}
	return '';
})()`

// bannerOverHeader is a page expression that says how the banner showing s overlaps the page's
// header, or is "" when the banner ends above the header's top.
func bannerOverHeader(s string) string {
	return `(() => {
		const b = [...document.querySelectorAll('div')].find((d) => !d.hidden && d.getBoundingClientRect().height && d.innerText.includes(` + jsString(s) + `) && !d.querySelector('div'));
		const h = document.querySelector('header');
		if (!b || !h) return 'no banner or no header';
		const br = b.getBoundingClientRect(), hr = h.getBoundingClientRect();
		return br.bottom <= hr.top ? '' : 'the banner runs from ' + br.top + ' to ' + br.bottom + ' and the header from ' + hr.top + ' to ' + hr.bottom;
	})()`
}

// atWidth sets the browser's window to a laptop's or a phone's size.
func atWidth(t *testing.T, b *chromeBrowser, w, h int64, mobile bool) {
	t.Helper()
	if _, err := chromedp.Call(b.ctx, emulation.SetDeviceMetricsOverride, emulation.SetDeviceMetricsOverrideParams{Width: w, Height: h, DeviceScaleFactor: 1, Mobile: mobile}); err != nil {
		t.Fatalf("setting the window to %dx%d: %v", w, h, err)
	}
}

// headerBelowBanner checks, at a laptop's width and a phone's, that the banner showing s ends above
// the header, so that it moves the page down and covers none of it.
func headerBelowBanner(t *testing.T, b *chromeBrowser, s string) {
	t.Helper()
	for _, w := range []struct {
		w, h   int64
		mobile bool
	}{{1280, 900, false}, {390, 844, true}} {
		atWidth(t, b, w.w, w.h, w.mobile)
		got, err := eval[string](b, bannerOverHeader(s))
		if err != nil {
			t.Fatal(err)
		}
		if got != "" {
			t.Errorf("at %dpx wide, the banner saying %q covers the header: %s", w.w, s, got)
		}
	}
}

// The banner a cloud session's page shows, here that the page needs the link from the session, takes
// its own space above the header, so that the header's logo, room and status line stay in sight.
func TestChromeACloudSessionsPageBannerPushesTheHeaderDown(t *testing.T) {
	site := newCloudPageSite(t, "ws://127.0.0.1:1")
	b := openChrome(t, site)
	b.open(signBase(testDomain) + cloudPagePath)
	const says = "Open this page from the link"
	b.waitFor("the banner asking for the session's link", `(`+bannerShown+`).includes(`+jsString(says)+`)`)
	headerBelowBanner(t, b, says)
}

// The banner of a hosted user's page, here that the browser has to sign in, takes its own space above
// the header.
func TestChromeAHostedPagesBannerPushesTheHeaderDown(t *testing.T) {
	h := newHostedMachine(t)
	certifiedAtThePage(h.d)
	site := newChromeSite(t, h)
	b := openChrome(t, site)
	b.open("https://" + chromePageHost + "/#" + url.Values{"r": {h.room.RoomName}}.Encode())
	const says = "Sign in on this browser"
	b.waitFor("the banner asking the browser to sign in", bannerSays(says))
	headerBelowBanner(t, b, says)
}

// A cloud session whose container pauses is gone from the relay, which is normal, so the page shows
// no banner for it: the header's status line says that the session is asleep and wakes when the user
// sends it a message, and the room's turns stay in sight.
func TestChromeACloudSessionsPageSaysQuietlyThatTheSessionIsAsleep(t *testing.T) {
	_, c, p, room, base := cloudServing(t)
	site := newCloudPageSite(t, base)
	b := openChrome(t, site)
	b.importPasskey(p.key, b64Strict.EncodeToString([]byte("the user's passkey")), "cloud-user")
	say1(t, c, room, "A TURN THE PAGE READ")
	var link viewLink
	c.local(t, "/view/link", map[string]string{"room": room.RoomName}, &link)
	b.open(link.URL)
	b.click("the page's sign-in button", `//button[normalize-space()="Sign in with my passkey"]`)
	b.waitFor("the session's turn and the live status line",
		`document.body.innerText.includes("A TURN THE PAGE READ") && document.getElementById('connText').textContent === 'live'`)

	// The page notes every banner it shows from here on, however briefly.
	if _, err := eval[bool](b, `(() => { window.bannersSeen = []; setInterval(() => { const s = `+bannerShown+`; if (s && !window.bannersSeen.includes(s)) window.bannersSeen.push(s); }, 50); return true; })()`); err != nil {
		t.Fatal(err)
	}
	site.pause()
	b.waitFor("the status line saying the session is asleep", `document.getElementById('connText').textContent.includes('asleep')`)
	time.Sleep(2 * time.Second)
	got, err := eval[string](b, `document.getElementById('connText').textContent`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "your session is asleep; it wakes when you send it a message") {
		t.Errorf("the status line of the asleep session's page says %q", got)
	}
	if seen, _ := eval[string](b, `window.bannersSeen.join(' | ')`); seen != "" {
		t.Errorf("the page showed a banner for the asleep session: %s", seen)
	}
	if shown, _ := eval[bool](b, `document.body.innerText.includes("A TURN THE PAGE READ")`); !shown {
		t.Error("the asleep session's page no longer shows the room's turn")
	}
}

// A hosted user's page opened on a room while the machine is asleep shows no banner for it, which is
// normal, and its header's status line says the machine is asleep, with a button that wakes it.
func TestChromeAHostedPageSaysQuietlyThatItsMachineIsAsleep(t *testing.T) {
	h := newHostedMachine(t)
	certifiedAtThePage(h.d)
	site := newChromeSite(t, h)
	site.asleep = true
	b := openChrome(t, site)
	b.open("https://" + chromePageHost + "/#" + url.Values{"r": {h.room.RoomName}}.Encode())
	b.waitFor("the status line saying the machine is asleep", `document.getElementById('connText').textContent.includes('your machine is asleep')`)
	if shown, _ := eval[string](b, bannerShown); shown != "" {
		t.Errorf("the page shows a banner for the asleep machine: %q", shown)
	}
	b.click("the status line's wake button", `//span[@id="connText"]//button[normalize-space()="Wake it"]`)
	b.waitFor("the woken machine asking this browser to sign in", bannerSays("Sign in on this browser"))
	site.mu.Lock()
	wakes := site.wakes
	site.mu.Unlock()
	if wakes == 0 {
		t.Error("the status line's wake button sent no wake ping")
	}
}

// A dial that reaches a machine that does not hold the key the link names is a fault, not a session
// asleep, and the header's status line says why the page could not reach the session, still with no
// banner. The machine closes the connection at the handshake's first message, which it cannot open,
// so the reason is that it closed.
func TestChromeACloudSessionsPageSaysWhyItCouldNotReachTheSession(t *testing.T) {
	_, c, _, room, base := cloudServing(t)
	site := newCloudPageSite(t, base)
	site.dialAs = c.d.viewKey
	b := openChrome(t, site)
	var link viewLink
	c.local(t, "/view/link", map[string]string{"room": room.RoomName}, &link)
	other, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	b.open(strings.Replace(link.URL, "m="+c.d.viewKey, "m="+relayKey(other), 1))
	b.waitFor("the status line saying why the page could not reach the session",
		`document.getElementById('connText').textContent.startsWith('could not reach your session (')`)
	if shown, _ := eval[string](b, bannerShown); shown != "" {
		t.Errorf("the page shows a banner for a session it could not reach: %q", shown)
	}
}
