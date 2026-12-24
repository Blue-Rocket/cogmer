//go:build chrome

package main

import (
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/chromedp"
)

// A hosted user who opens their page while their machine is asleep can reach every control on it,
// is told in the rooms pane that the machine is asleep rather than that the rooms are loading, with no
// banner, and
// wakes the machine from the page with one click, while opening the page alone sends no wake ping
// (D-347, a hosted page that only watches never wakes its machine, and a request the user makes sends
// a wake ping first). Each control is checked at a laptop's width and at a phone's by asking the
// browser what is at the control's centre, which is what a click there reaches.
func TestChromeHostedPageOnAnAsleepMachineCanBeWokenFromThePage(t *testing.T) {
	h := newHostedMachine(t)
	certifiedAtThePage(h.d)
	site := newChromeSite(t, h)
	site.asleep = true
	b := openChrome(t, site)
	width := func(w, ht int64, mobile bool) {
		t.Helper()
		if _, err := chromedp.Call(b.ctx, emulation.SetDeviceMetricsOverride, emulation.SetDeviceMetricsOverrideParams{Width: w, Height: ht, DeviceScaleFactor: 1, Mobile: mobile}); err != nil {
			t.Fatalf("setting the window to %dx%d: %v", w, ht, err)
		}
	}
	// covered names each shown control among those selector picks whose centre is under something
	// else.
	covered := func(selector string) string {
		t.Helper()
		got, err := eval[string](b, `(() => {
			const out = [];
			for (const el of document.querySelectorAll(`+jsString(selector)+`)) {
				const r = el.getBoundingClientRect();
				if (!r.width || !r.height) continue;
				const hit = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
				if (!hit || !(hit === el || el.contains(hit))) out.push(JSON.stringify(el.textContent.trim()) + ' is under ' + (hit ? hit.id || hit.tagName : 'nothing'));
			}
			return out.join('; ');
		})()`)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	roomsSay := func() string {
		t.Helper()
		got, err := eval[string](b, `document.getElementById('roomList').innerText`)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	const page = "header button, header a, #rooms button, #rooms a, #cogmerHostedBanner button"

	width(1280, 900, false)
	b.open("https://" + chromePageHost + "/")
	b.waitFor("the rooms pane saying the machine is asleep, with the page's buttons", `document.getElementById('roomList').innerText.includes('Wake your machine') && !!document.getElementById('cogmerMachinesButton')`)
	// The rooms pane asks again every 1.5s, and the page keeps away from the machine meanwhile.
	time.Sleep(2 * time.Second)
	if c := covered(page); c != "" {
		t.Errorf("at 1280px wide, a control of the asleep page is covered: %s", c)
	}
	// A machine asleep is normal, and the page says so without its banner.
	if shown, _ := eval[bool](b, `!document.getElementById('cogmerHostedBanner').hidden`); shown {
		t.Error("the asleep page shows its banner")
	}
	if s := roomsSay(); strings.Contains(s, "Loading") || !strings.Contains(s, "Wake your machine") {
		t.Errorf("the rooms pane of the asleep page says %q, want that the machine is asleep and a way to wake it", s)
	}

	width(390, 844, true)
	time.Sleep(200 * time.Millisecond)
	if c := covered("header button, header a, #cogmerHostedBanner button"); c != "" {
		t.Errorf("at 390px wide, a control of the asleep page is covered: %s", c)
	}
	b.click("the button that opens the rooms pane", `//button[@id="roomsToggle"]`)
	if c := covered("#rooms button, #rooms a"); c != "" {
		t.Errorf("at 390px wide, a control of the open rooms pane is covered: %s", c)
	}
	if s := roomsSay(); !strings.Contains(s, "Wake your machine") {
		t.Errorf("the rooms pane of the asleep page at 390px wide says %q, want a way to wake the machine", s)
	}

	site.mu.Lock()
	wakes := site.wakes
	site.mu.Unlock()
	if wakes != 0 {
		t.Fatalf("opening the page sent %d wake pings, want none", wakes)
	}
	b.click("the rooms pane's wake button", `//div[@id="roomList"]//button[normalize-space()="Wake your machine"]`)
	b.waitFor("the woken machine asking this browser to sign in", bannerSays("Sign in on this browser"))
	site.mu.Lock()
	wakes = site.wakes
	site.mu.Unlock()
	if wakes == 0 {
		t.Error("the wake button sent no wake ping")
	}
}
