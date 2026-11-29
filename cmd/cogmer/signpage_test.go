package main

import (
	"encoding/hex"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"testing"
)

// The signing page computes the challenge from the record it shows (D-330, a record the
// passkey signs is a WebAuthn assertion over the hash of its fields), so its encoding has
// to be the daemon's, or every assertion it gives fails to verify. This runs the page's
// encoding under node, when node is installed, against the hashes the daemon gives, and
// checks what the page shows of each record and which addresses it returns to.
func TestTheSigningPageEncodesARecordAsTheDaemonDoes(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed, so the signing page's script cannot run here")
	}
	u := newPasskeyUser(t, "ann")
	c1 := u.cert(t, "one", nil, nil)
	h1 := c1.Hash()
	c2 := NewPasskeySharedCert(u.id(t), &c1, &h1, u.sharedKey("two").pub)
	m := stateKeyFrom("ann/lost")
	r3, _ := NewPasskeyRemoval(u.id(t), m.id, []RoomCutoff{{Room: "room-b", Sequence: 5}, {Room: "room-a", Sequence: 0}})
	r4, _ := NewPasskeyCloudRemoval(u.id(t), m.id, []SessionCutoff{{Room: "room-a", Session: stateKeyFrom("s").id, Sequence: 3}})
	signIn := PageSignIn{Scheme: pageSignInScheme, User: u.id(t), Machine: relayKey(stateKeyFrom("ann/hosted").pub),
		Page: "https://k3x9.cogmer.ai", PageKey: "BPageKey", Challenge: "Y2hhbGxlbmdl"}
	hx := func(h [32]byte) string { return hex.EncodeToString(h[:]) }
	type rec struct {
		Name     string   `json:"name"`
		Record   any      `json:"record"`
		Disowned any      `json:"disowned,omitempty"`
		Hash     string   `json:"hash"`
		Shows    []string `json:"shows"`
	}
	cases := map[string]any{
		"records": []rec{
			{Name: "first", Record: c1, Hash: hx(c1.Hash()), Shows: []string{"your first shared key", u.id(t), u.sharedKey("one").id}},
			{Name: "disowning", Record: c2, Disowned: c1, Hash: hx(c2.Hash()), Shows: []string{"Version: 2", "did not make: version 1, " + u.sharedKey("one").id + ", and every key after it"}},
			{Name: "removal", Record: r3, Hash: hx(r3.Hash()), Shows: []string{"removing a machine", m.id}},
			{Name: "cloud removal", Record: r4, Hash: hx(r4.Hash()), Shows: []string{"removing a cloud environment"}},
			{Name: "sign-in", Record: signIn, Hash: hx(signIn.Hash()), Shows: []string{"signing in to your page", "Page: https://k3x9.cogmer.ai", signIn.Machine}},
		},
		// A sign-in, an address the page would return to, and whether the page signs it: only for
		// the hosted page it returns to (D-345).
		"signIns": [][3]any{
			{signIn, "https://k3x9.cogmer.ai/", true},
			{signIn, "https://other.cogmer.ai/", false},
			{signIn, "http://127.0.0.1:4782/identity", false},
			{c1, "http://127.0.0.1:4782/identity", true},
		},
		// Each address, the passkey's user handle (nil before the passkey answers), and
		// whether the page returns there: a hosted page only when the handle names it.
		"returns": [][3]any{
			{"http://127.0.0.1:4782/identity", nil, true},
			{"http://127.0.0.1:4782/identity", "random", true},
			{"http://localhost:51234/identity", "", true},
			{"https://k3x9.cogmer.ai/identity", nil, true},
			{"https://k3x9.cogmer.ai/identity", "k3x9", true},
			{"https://k3x9.cogmer.ai/identity", "other", false},
			{"https://k3x9.cogmer.ai/identity", "", false},
			{"https://cogmer.ai/identity", nil, false},
			{"https://a.b.cogmer.ai/", nil, false},
			{"http://k3x9.cogmer.ai/", "k3x9", false},
			{"https://k3x9.cogmer.ai:8443/", "k3x9", false},
			{"https://evil.example/", nil, false},
			{"https://cogmer.ai.evil.example/", nil, false},
			{"https://user@127.0.0.1/", nil, false},
			{"javascript:alert(1)", nil, false},
			{"", nil, false},
		},
	}
	raw, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, "record.test.mjs", string(raw))
	cmd.Dir = filepath.Join("..", "..", "web", "sign")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the signing page disagrees with the daemon: %v\n%s", err, out)
	}
}
