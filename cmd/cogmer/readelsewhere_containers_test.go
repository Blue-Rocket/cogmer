//go:build docker

package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// TestContainerAPageReadsARoomOnlyAnotherMachineOfItsUserHolds runs this tree's binary on two
// machines of one user, both registered with the relay of the user's domain. The laptop is the user's
// first machine, and so their default machine, which keeps the turns of every ordinary room (D-443, the
// user's first machine is their default machine). The laptop creates a room and says a turn in it, and
// the desk holds only the room's structure (D-442, every non-cloud machine of a user holds the
// structure of the user's ordinary rooms). The desk's page lists the room as held on the laptop,
// and reads the turn from the laptop through the relay, as the page does: it dials the laptop's key
// with the page's Noise handshake, has the desk sign a read request for that session, and opens the
// session with it (D-375, a user's page reads each ordinary room of theirs from a
// machine of theirs that holds it). The desk holds none of the room's turns afterwards.
func TestContainerAPageReadsARoomOnlyAnotherMachineOfItsUserHolds(t *testing.T) {
	c := newCluster(t)
	img := harnessImage(t, imageWork)
	laptop := c.start("ann-laptop", img)
	laptop.createUser("Ann", "ann-laptop")
	desk := c.start("ann-desk", img)
	addBoxMachine(t, laptop, desk, "ann-desk")
	room := laptop.createRoom("laptop-1")
	laptop.turn("laptop-1", "SAID ON THE LAPTOP ALONE", "noted")

	var listed roomSummary
	eventually(t, 90*time.Second, "the desk listing the room as held on the laptop", func() (bool, string) {
		raw, err := desk.drive("get", "/rooms", nil)
		if err != nil {
			return false, err.Error()
		}
		var list []roomSummary
		if err := json.Unmarshal([]byte(raw), &list); err != nil {
			return false, raw
		}
		for _, s := range list {
			if s.Name == room && s.Elsewhere && len(s.Machines) == 1 && s.Machines[0].Name == "ann-laptop" {
				listed = s
				return true, ""
			}
		}
		return false, raw
	})

	key := listed.Machines[0].Key
	raw, err := base64.RawURLEncoding.DecodeString(key)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		t.Fatalf("the desk names the laptop by %q", key)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, c.relayDialURL(testDomain, key, relayProtoNoise), dialOptions())
	if err != nil {
		t.Fatalf("dialing the laptop through the relay: %v", err)
	}
	page := openPageSession(t, ctx, ws, ed25519.PublicKey(raw))
	var ans roomReadAnswer
	desk.mustPost("/room/read", roomReadAsk{Room: listed.RoomID, Machine: key, Session: sessionOf(page.hash)}, &ans)
	if ans.Error != "" || ans.Request == nil {
		t.Fatalf("the desk signed no read request: %+v", ans)
	}
	line, _ := json.Marshal(ans.Request)
	page.line("read " + string(line))
	if status, body := page.reply(); status != "200" {
		t.Fatalf("the laptop refused the desk's request: %s %s", status, body)
	}
	if status, body := page.get("/snapshot?room=" + url.QueryEscape(room)); status != "200" || !bytes.Contains(body, []byte("SAID ON THE LAPTOP ALONE")) {
		t.Fatalf("the page read the room from the laptop as %s %.300s", status, body)
	}

	if out, err := desk.drive("get", "/events?room="+url.QueryEscape(room), nil); err == nil && bytes.Contains([]byte(out), []byte("SAID ON THE LAPTOP ALONE")) {
		t.Fatal("the desk holds the room's turn after its page read it")
	}
}
