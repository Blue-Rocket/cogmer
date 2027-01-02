//go:build docker

package main

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// TestContainerAHostedMachineJoinsAnIdentityMadeOnAComputer has alice, whose identity is on a
// computer of her own and who shares a room with bob, get a hosted machine that joins her identity
// (D-439, a user with an identity gets a hosted machine through the account service, which hands the
// machine's page the custody record their passkey signed). The new machine has no user and a claim
// file its operator wrote, and serves its page on its socket and through the relay. Its page opens the
// claim session through the relay of alice's domain, as a page does, and sends the custody record
// alice's passkey signed; the machine dials alice's computer through the relay and is added. Its
// operator's certificates then arrive and it joins alice's room. With alice's computer stopped, bob's
// turn reaches the hosted machine and a turn written there reaches bob, since each learned the other
// from a turn alice's computer relayed (D-103, an address belongs to a machine).
func TestContainerAHostedMachineJoinsAnIdentityMadeOnAComputer(t *testing.T) {
	const token = "the token from the add"
	c := newCluster(t)
	img := harnessImage(t, imageWork)
	alice := c.startWith("alice", img, noWake)
	alice.createUser("Alice", "alice-laptop")
	bob := c.startWith("bob", img, noWake)
	bob.createUser("Bob", "bob-desktop")
	pairBoxes(t, alice, bob, "bob", "alice")
	room := alice.createRoom("alice-1")
	if out := alice.invite("alice-1", "bob"); !strings.Contains(out, "Told them") {
		t.Fatalf("alice's invitation did not reach bob:\n%s", out)
	}
	if out := bob.mustCLI("bob-1", "join", room); !strings.Contains(out, "joined "+room) {
		t.Fatalf("bob did not join %s:\n%s", room, out)
	}
	laptop := machineKeyOn(t, alice)

	hosted := c.startWith("alice-hosted", img, noWake)
	if _, err := hosted.drive("write", "/h/.cogmer/"+claimFile, []byte(claimTokenHash(token)+"\n")); err != nil {
		t.Fatalf("writing the claim: %v", err)
	}
	var st identityState
	hosted.mustPost("/identity/state", struct{}{}, &st)
	pub, err := PublicFromPeerID(st.Machine)
	if err != nil || st.HasUser {
		t.Fatalf("the new machine has no key of its own, or a user already: %+v", st)
	}
	// The machine runs as its operator runs it, serving its page on a socket and through the relay
	// (D-325, a hosted daemon listens on a Unix socket that gives a connection no authority), which
	// is where its claim is taken.
	hosted.end("stop")
	hosted.extraEnv = []string{noWake, "COGMER_SOCKET=/h/.cogmer/daemon.sock"}
	hosted.runServingItsSocket(img)
	cust := NewCustody("", st.Machine, hostedMachineName(testDomain), 1, CustodyHosted)
	h := cust.Hash()
	a := alice.passkey.assert(t, h[:])
	cust.Assertion = &a

	var done claimedResult
	eventually(t, 90*time.Second, "the hosted machine added by alice's computer", func() (bool, string) {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		ws, _, err := websocket.Dial(ctx, c.relayDialURL(testDomain, base64.RawURLEncoding.EncodeToString(pub), relayProtoNoise), dialOptions())
		if err != nil {
			return false, "dialing the hosted machine through the relay: " + err.Error()
		}
		defer ws.CloseNow()
		page := openPageSession(t, ctx, ws, ed25519.PublicKey(pub))
		if status, body := page.get(claimLine(t, token, newPageKey(t), page.hash)); status != "200" {
			return false, "the claim: " + status + " " + string(body)
		}
		status, body := page.postJSON("/identity/passkey/join", hostedJoinRequest{Custody: cust, User: alice.passkey.ID(t), Credential: "Y3JlZA", Machines: []string{laptop}})
		done = claimedResult{}
		_ = json.Unmarshal(body, &done)
		return status == "200" && done.Status == "created", status + " " + string(body)
	})
	if done.User != alice.passkey.ID(t) || done.Chain == nil || done.Chain.Custody == nil || done.Chain.Custody.Where != CustodyHosted {
		t.Fatalf("the hosted machine was added as %+v", done)
	}
	hosted.passkey = alice.passkey
	// The issuer's pair arrives, as the host agent writes it once the account service takes the claim
	// (D-357, a hosted machine is marked by a certificate from its operator's key).
	h2 := Hosting{Operator: testDomainCert(t, testDomain),
		Machine: CertifyHosted(stateKeyFrom("operator/"+testDomain).priv, testDomain, done.User, ed25519.PublicKey(pub), hostedLabel+"."+testDomain)}
	if _, err := h2.Verify(done.User, st.Machine); err != nil {
		t.Fatalf("the hosting certificates made for the hosted machine do not verify: %v", err)
	}
	raw, _ := json.Marshal(h2)
	if _, err := hosted.drive("write", "/h/.cogmer/"+hostingFile, raw); err != nil {
		t.Fatalf("writing the hosted machine's certificates: %v", err)
	}
	c.servePublicName(hosted, testDomain)

	// The machine serves its page on its socket alone, so the test reads what it holds from what a
	// session there is given at each prompt.
	given := func(text string) func() (bool, string) {
		return func() (bool, string) {
			block := hosted.turn("hosted-1", "anything new?", "no")
			_, ok := findTurn(block, text)
			return ok, block
		}
	}
	hosted.joinAs(t, "hosted-1", room)
	alice.turn("alice-1", "ALICE BEFORE SHE SHUTS THE LAPTOP", "noted")
	eventually(t, 120*time.Second, "alice's turn reaching her hosted machine", given("ALICE BEFORE SHE SHUTS THE LAPTOP"))
	hosted.turn("hosted-1", "FROM ALICE'S HOSTED MACHINE", "noted")
	eventually(t, 120*time.Second, "the hosted machine's turn reaching bob", func() (bool, string) {
		return bob.viewHas(room, "FROM ALICE'S HOSTED MACHINE"), "not in bob's view"
	})
	alice.stop()
	bob.turn("bob-1", "BOB WHILE ALICE'S LAPTOP IS SHUT", "noted")
	eventually(t, 120*time.Second, "bob's turn reaching alice's hosted machine while her computer is off", given("BOB WHILE ALICE'S LAPTOP IS SHUT"))
	hosted.turn("hosted-1", "THE HOSTED MACHINE WHILE THE LAPTOP IS SHUT", "noted")
	eventually(t, 120*time.Second, "the hosted machine's turn reaching bob while alice's computer is off", func() (bool, string) {
		return bob.viewHas(room, "THE HOSTED MACHINE WHILE THE LAPTOP IS SHUT"), "not in bob's view"
	})
}

// runServingItsSocket starts m as run does, with its page on the socket its environment names, where
// the loopback page that run waits on is not served, so nothing waits for it.
func (m *box) runServingItsSocket(img string) {
	t := m.c.t
	t.Helper()
	m.image = img
	args := []string{"run", "-d", "--name", m.container, "--hostname", m.name,
		"--label", "cogmer-harness=" + m.c.id,
		"--network", m.c.network, "--network-alias", m.name,
		"-v", m.volume + ":/h"}
	args = append(args, m.c.hostArgs()...)
	for _, e := range m.env() {
		args = append(args, "-e", e)
	}
	args = append(args, img, "daemon")
	if out, err := exec.Command("docker", args...).CombinedOutput(); err != nil {
		t.Fatalf("starting %s: %v\n%s", m.name, err, out)
	}
	m.running = true
}
