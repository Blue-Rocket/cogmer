package main

import (
	"os"
	"strings"
	"testing"
)

// One page is the daemon's view and the static page that reads a cloud session's room, so the hooks
// that let the second replace the first's connections are in the page and nothing else differs
// (D-302). Where no cogmerView exists the page opens an EventSource and links to /room/ as before.
func TestTheViewPageHasTheHooksTheStaticPageFillsAndKeepsItsOwnWays(t *testing.T) {
	for what, want := range map[string]string{
		"the place the build adds the script":  "<!-- cogmer:view-hooks -->",
		"the view object":                      "window.cogmerView || null",
		"the room":                             "const ROOM = VIEW ? VIEW.room : (location.pathname.startsWith('/room/')",
		"the stream of a room":                 "VIEW ? VIEW.stream('/stream?room=' + encodeURIComponent(ROOM)) : new EventSource('/stream?room='",
		"the stream of the rooms":              "VIEW ? VIEW.stream('/rooms/stream') : new EventSource('/rooms/stream')",
		"the link to a room":                   "VIEW ? VIEW.roomHref(r.name) : '/room/'+encodeURIComponent(r.name)",
		"an action in a hosted page's session": "if(VIEW&&VIEW.post) return VIEW.post(path,body);",
	} {
		if n := strings.Count(string(uiPage), want); n != 1 {
			t.Errorf("%s: the page holds %q %d times, want once", what, want, n)
		}
	}
}

// The static page carries a security policy of its own, since the daemon cannot send one for a page it
// does not serve (D-212, the room page's security policy allows only the daemon's own images and
// requests). A mistake in the renderer must not make the browser fetch an address a colleague chose:
// the page loads no image but one made from bytes it fetched through the daemon, runs no code from
// elsewhere and contacts nothing but its own files, the relay map and a relay.
func TestTheStaticPagesPolicyLoadsNoImageFromAnAddressAndContactsOnlyTheRelay(t *testing.T) {
	b, err := os.ReadFile("../../web/view/policy.txt")
	if err != nil {
		t.Fatal(err)
	}
	policy := strings.TrimSpace(string(b))
	for _, want := range []string{
		"default-src 'none'",
		"img-src blob:",
		"connect-src 'self' https://tailcat.dev wss:",
		"base-uri 'none'",
		"form-action 'none'",
		"'wasm-unsafe-eval'",
	} {
		if !strings.Contains(policy, want) {
			t.Errorf("the page's policy lacks %q: %s", want, policy)
		}
	}
	for _, banned := range []string{"'unsafe-eval'", "img-src 'self'", "img-src *", "http:", "https: ", "connect-src *", "script-src *", "data:"} {
		if strings.Contains(policy, banned) {
			t.Errorf("the page's policy holds %q: %s", banned, policy)
		}
	}
	if strings.Contains(policy, "\n") {
		t.Error("the policy is more than one line, which a meta tag cannot hold")
	}
	// The daemon's own page keeps loading no image from an address either.
	if !strings.Contains(roomPagePolicy, "default-src 'none'") || strings.Contains(roomPagePolicy, "img-src *") {
		t.Errorf("the daemon's page policy changed: %s", roomPagePolicy)
	}
}

// The rooms pane says it is loading until the first list arrives, and says there are no rooms only
// after a list that holds none.
func TestTheRoomsPaneDoesNotSayThereAreNoRoomsBeforeItHasAList(t *testing.T) {
	page := string(uiPage)
	loading := strings.Index(page, "if(!loaded){")
	none := strings.Index(page, "No rooms yet.")
	if loading < 0 || none < 0 || loading > none {
		t.Fatalf("the pane's loading state (%d) does not come before its no-rooms message (%d)", loading, none)
	}
	if !strings.Contains(page, "rooms=JSON.parse(m.data)||[]; loaded=true; render();") {
		t.Error("the first list does not end the loading state")
	}
	if !strings.Contains(page, "setInterval(render,60000);\n  render();\n  connect();") {
		t.Error("the pane is not drawn until the first list or the first minute, so it is blank while connecting")
	}
}

// staticPageScripts is the static page's own scripts, viewer.js and the polling it shares with a
// hosted page, poll.js, as one text.
func staticPageScripts(t *testing.T) string {
	t.Helper()
	var src string
	for _, f := range []string{"../../web/view/viewer.js", "../../web/view/poll.js"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src += string(b)
	}
	return src
}

// The banner that holds the page's timings goes when the page connects, so the steps stay in a line
// at the foot of the page once the first data arrives, for a user timing a first draw on a phone.
func TestTheStaticPageKeepsItsTimingsOnceTheRoomHasDrawn(t *testing.T) {
	src := staticPageScripts(t)
	for what, want := range map[string]string{
		"a line of its own for the timings": "timing.id = 'cogmerViewTiming'",
		"the first data marks the trail":    "detail('first data'); showTiming();",
		"the steps shown":                   "timing.textContent = trail.join(",
		"a tap hides it":                    "timing.addEventListener('click'",
		"the wait it says to expect":        "the first time this opens on a phone it can take 20 seconds",
		"the hash of the room it holds":     "target + '&since=' + etag",
		"the answer that nothing changed":   "got.unchanged && state",
	} {
		if n := strings.Count(src, want); n != 1 {
			t.Errorf("%s: the static page's scripts hold %q %d times, want once", what, want, n)
		}
	}
}

// A page that is sent some of a room's turns asks for the earlier ones, and the room's drawing counts
// what it was told and does not take the turns the reader asked for as news (D-308).
func TestThePagedStaticPageAsksForEarlierTurnsAndTheDrawingCountsWhatItWasTold(t *testing.T) {
	src := staticPageScripts(t)
	for what, want := range map[string]string{
		"the request for earlier turns":      "'&before=' + encodeURIComponent(first)",
		"the button above the feed":          "b.id = 'cogmerViewEarlier'",
		"a newer page in place of its turns": "loaded.filter((e) => e.o < win[0].o).concat(win)",
		"an earlier page in front":           ".concat(loaded)",
		"the reader's place kept":            "window.scrollTo(0, y + document.documentElement.scrollHeight - h)",
		"the turns that appear nowhere go":   "loaded = loaded.filter((e) => !hidden.has(e.eventId))",
		"the marks follow":                   "if (marks[e.eventId]) e.marked = marks[e.eventId]; else delete e.marked;",
	} {
		if n := strings.Count(src, want); n != 1 {
			t.Errorf("%s: the static page's scripts hold %q %d times, want once", what, want, n)
		}
	}
	for what, want := range map[string]string{
		"the count of turns no session holds": "state.paged?(state.notGiven||0)",
		"no news from earlier turns":          "!state.noArrival",
	} {
		if n := strings.Count(string(uiPage), want); n != 1 {
			t.Errorf("%s: the page holds %q %d times, want once", what, want, n)
		}
	}
}
