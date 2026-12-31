//go:build chrome

package main

import (
	"context"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
)

// Eight tabs of the daemon's own room page, every one of them shown, as a headless browser shows every
// tab, hold one stream between them, so that they never use up the few connections a browser opens to
// one address: each tab opens and goes live, and a request from the last, such as making a link would
// send, is answered at once. A stream for each tab left a ninth request waiting until it timed out.
func TestChromeEightRoomPagesShareOneStream(t *testing.T) {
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
	address := local.URL + "/room/" + url.PathEscape(room.RoomName)
	evalIn := func(ctx context.Context, expression string) (bool, error) {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		yes := true
		return chromedp.Run(ctx, chromedp.Evaluate[bool](expression, func(p *runtime.EvaluateParams) { p.AwaitPromise = &yes }))
	}
	waitLive := func(ctx context.Context, which int) {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			if ok, err := evalIn(ctx, `document.getElementById('connText').textContent === 'live' && !document.getElementById('roomList').textContent.includes('Loading')`); err == nil && ok {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		var shows string
		ctx2, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		shows, _ = chromedp.Run(ctx2, chromedp.Evaluate[string](`document.getElementById('connText').textContent + ' | ' + document.getElementById('roomList').textContent`))
		t.Fatalf("tab %d never went live, with %d streams open; it shows %q", which, streams(), shows)
	}
	var tabs []context.Context
	for i := 1; i <= 8; i++ {
		ctx, cancel := chromedp.NewContext(b.ctx)
		t.Cleanup(cancel)
		// The tab is made on a context that lasts, since cancelling the one it was made on closes it.
		if err := chromedp.Do(ctx); err != nil {
			t.Fatal(err)
		}
		openCtx, stop := context.WithTimeout(ctx, 15*time.Second)
		if err := chromedp.Do(openCtx, chromedp.Navigate(address)); err != nil {
			stop()
			t.Fatalf("tab %d did not open, with %d streams open: %v", i, streams(), err)
		}
		stop()
		waitLive(ctx, i)
		tabs = append(tabs, ctx)
	}
	if n := streams(); n != 1 {
		t.Errorf("eight tabs hold %d streams, want one between them", n)
	}
	answered, err := evalIn(tabs[len(tabs)-1], `Promise.race([
		fetch('/rooms').then(r => r.ok),
		new Promise(done => setTimeout(() => done(false), 3000))])`)
	if err != nil || !answered {
		t.Errorf("a request from the last of eight tabs was not answered within 3s (%v)", err)
	}
	// The tab holding the stream closes, and another takes it over, so the rest stay live.
	if err := chromedp.Cancel(tabs[0]); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for streams() != 1 && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if n := streams(); n != 1 {
		t.Errorf("after the tab holding the stream closed, the rest hold %d streams, want one", n)
	}
}
