//go:build chrome

package main

import (
	"context"
	"net/url"
	"os"
	"testing"

	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
)

// The daemon's own page of a room another machine of the user's holds, in headless Chrome: the
// pane says where the room is held, and the page reads the room's turn from that machine through the
// daemon's dial at /relay/dial, with the WebCrypto handshake of web/view/relay-client.js (D-375, a
// user's page reads each ordinary room of theirs from a machine of theirs that holds it). Run with:
//
//	COGMER_CHROME=<chrome-headless-shell> go test -tags chrome -run Chrome ./cmd/cogmer
func TestChromeReadsARoomHeldOnAnotherMachineOnTheDaemonsPage(t *testing.T) {
	path := os.Getenv("COGMER_CHROME")
	if path == "" {
		t.Skip("COGMER_CHROME names no Chrome")
	}
	_, local, room := servedElsewhere(t)
	opts := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.ExecPath(path), chromedp.NoSandbox)
	actx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
	t.Cleanup(cancelAlloc)
	ctx, cancelTab := chromedp.NewContext(actx)
	t.Cleanup(cancelTab)
	b := &chromeBrowser{t: t, ctx: ctx}
	if err := chromedp.Listen(ctx, func(ev any) {
		switch ev := ev.(type) {
		case *runtime.EventConsoleAPICalled:
			for _, a := range ev.Args {
				t.Logf("console.%s: %s%s", ev.Type, a.Value, a.Description)
			}
		case *runtime.EventExceptionThrown:
			t.Logf("exception: %s", ev.ExceptionDetails.Text)
		}
	}); err != nil {
		t.Fatalf("starting Chrome: %v", err)
	}
	b.open("http://" + local + "/room/" + url.PathEscape(room.RoomName))
	b.waitFor("the turn the other machine holds", `document.getElementById('feed').innerText.includes('SAID ON THE MACHINE THAT HOLDS THE ROOM')`)
	b.waitFor("saying where the room is read from", `document.getElementById('elsewhere').innerText.includes('held on your laptop')`)
	b.waitFor("the pane naming the machine that holds the room", `document.getElementById('roomList').innerText.includes('held on your laptop')`)
}
