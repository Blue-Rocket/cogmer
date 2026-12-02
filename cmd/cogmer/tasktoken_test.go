package main

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// addToken has a's page make a token for room, signed by a's passkey, and unpacks its plugin into a
// synced plugins folder as a task's account would hold it, which it returns.
func addToken(t *testing.T, a *machine, room string) (string, tokenValue) {
	t.Helper()
	var page passkeyPage
	a.local(t, "/machines/token/add", tokenAddRequest{Name: "nightly", Rooms: []string{room}}, &page)
	if page.Status != "sign" {
		t.Fatalf("the page was not sent to sign the token's grant: %+v", page)
	}
	var res tokenAddResponse
	a.localSign(t, a.pk, page.Credential, page, &res)
	if res.Plugin == "" || res.PluginFile == "" {
		t.Fatalf("the token was not offered as a plugin: %+v", res)
	}
	raw, _ := base64.StdEncoding.DecodeString(res.Plugin)
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	dir := filepath.Join(root, "account", tokenPluginPrefix+cloudPluginDigits(a.d.id.User))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var value tokenValue
	for _, f := range zr.File {
		if f.Name != tokenFile {
			continue
		}
		rc, _ := f.Open()
		body, _ := io.ReadAll(rc)
		rc.Close()
		if err := os.WriteFile(filepath.Join(dir, tokenFile), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	v, key := readTokenPlugins(root)
	if v == nil || key == nil {
		t.Fatal("the token's plugin does not read")
	}
	value = *v
	return root, value
}

// A task with nobody there to approve it presents its user's token to one of the user's machines,
// which certifies it for three days in the rooms the passkey's grant names, and the task's chain
// verifies for every receiver; a withdrawn token certifies nothing (D-399).
func TestATokenTaskIsCertifiedByTheUsersMachineInTheRoomsItsGrantNames(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	room, err := a.d.members.CreateRoom(a.d.id.PeerID, false)
	if err != nil {
		t.Fatal(err)
	}
	root, value := addToken(t, a, room.RoomID)
	if len(value.Grant.Rooms) != 1 || value.Grant.Rooms[0] != room.RoomID {
		t.Fatalf("the grant names %v", value.Grant.Rooms)
	}
	prev := tokenEndpoint
	tokenEndpoint = func(_ *Daemon, m string) string {
		if m == a.d.id.PeerID {
			return a.addr
		}
		return ""
	}
	t.Cleanup(func() { tokenEndpoint = prev })

	c := pendingTask(t)
	v, key := readTokenPlugins(root)
	user, err := c.d.takeToken(v, key, time.Now())
	if err != nil || user != a.d.id.User {
		t.Fatalf("the task was not certified with its token: %v %s", err, user)
	}
	link, err := c.d.id.Chain.Verify(user, c.d.id.PeerID)
	if err != nil || link.Kind != KindTask {
		t.Fatalf("the token task's chain does not verify: %v", err)
	}
	if !c.d.id.Chain.taskJoined(user, room.RoomID) || c.d.id.Chain.taskJoined(user, "another-room") {
		t.Error("the token task takes part in other rooms than its grant names")
	}
	exp, _ := time.Parse(time.RFC3339, link.Expires)
	if d := time.Until(exp); d < taskCertTTL-time.Minute || d > taskCertTTL+time.Minute {
		t.Errorf("the token task is certified for %v", d)
	}
	if got := a.d.identityState().Tokens; len(got) != 1 || got[0].LastUsed == "" {
		t.Errorf("the machines page does not show the token's use: %+v", got)
	}

	// The chain without the machine's renewal, or with a grant another passkey signed, is no task.
	bare := *c.d.id.Chain
	bare.Renewal = nil
	if _, err := bare.Verify(user, c.d.id.PeerID); err == nil {
		t.Error("a token task's chain with no renewal verified")
	}
	forged := *c.d.id.Chain
	g := *forged.Grant
	h := g.Hash()
	other := newSoftPasskey(t).assert(t, h[:])
	g.Assertion = &other
	forged.Grant = &g
	if _, err := forged.Verify(user, c.d.id.PeerID); err == nil {
		t.Error("a grant another passkey signed verified")
	}

	// Withdrawn, the token certifies no further task.
	var res identityResult
	a.local(t, "/machines/token/withdraw", map[string]string{"token": value.Grant.Token}, &res)
	if res.Status != "withdrawn" {
		t.Fatalf("withdrawing: %+v", res)
	}
	d := pendingTask(t)
	if _, err := d.d.takeToken(v, key, time.Now()); err == nil {
		t.Error("a withdrawn token certified a task")
	}
}
