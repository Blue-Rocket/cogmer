package main

import (
	"os"
	"strings"
	"testing"
)

// One page is the daemon's view and the static pages that read a room through the daemon's lines, so the hooks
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

// staticPageScripts is the polling a page that reads a room through the daemon's lines runs,
// poll.js.
func staticPageScripts(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../web/view/poll.js")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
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
		"the hash of the room it holds":      "target + '&since=' + etag",
		"the answer that nothing changed":    "got.unchanged && state",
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
