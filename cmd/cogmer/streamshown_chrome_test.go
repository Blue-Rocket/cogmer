//go:build chrome

package main

import (
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// The daemon's own room page holds its streams only while its tab is shown, so that a handful of
// tabs in the background never use up the few connections a browser opens to one address, which
// left a request from the tab in front, such as making a link, waiting until it timed out.
func TestChromeARoomPageInTheBackgroundHoldsNoStreamOpen(t *testing.T) {
	ana := newTestUser(t)
	a, rooms := newFounder(t, ana.machine(t, "laptop"), ana, 1)
	room := rooms[0]
	local := httptest.NewServer(a.d.LocalRoutes())
	t.Cleanup(local.Close)
	t.Setenv("COGMER_ADDR", strings.TrimPrefix(local.URL, "http://"))
	b := openChrome(t, newCloudPageSite(t, "ws://127.0.0.1:1"))
	streams := func() int {
		a.d.subsMu.Lock()
		defer a.d.subsMu.Unlock()
		return len(a.d.subs)
	}
	waitStreams := func(what string, ok func(int) bool) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for !ok(streams()) {
			if time.Now().After(deadline) {
				t.Fatalf("%s: the page holds %d streams", what, streams())
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	b.open(local.URL + "/room/" + url.PathEscape(room.RoomName))
	b.waitFor("the room page live", `document.getElementById('connText').textContent === 'live'`)
	waitStreams("the shown page", func(n int) bool { return n >= 2 })
	shown := func(hidden bool) string {
		state := "visible"
		if hidden {
			state = "hidden"
		}
		return fmt.Sprintf(`Object.defineProperty(document, 'hidden', {value: %t, configurable: true});
			Object.defineProperty(document, 'visibilityState', {value: %q, configurable: true});
			document.dispatchEvent(new Event('visibilitychange')); true`, hidden, state)
	}
	if _, err := eval[bool](b, shown(true)); err != nil {
		t.Fatal(err)
	}
	waitStreams("the page in the background", func(n int) bool { return n == 0 })
	if _, err := eval[bool](b, shown(false)); err != nil {
		t.Fatal(err)
	}
	waitStreams("the page shown again", func(n int) bool { return n >= 2 })
}
