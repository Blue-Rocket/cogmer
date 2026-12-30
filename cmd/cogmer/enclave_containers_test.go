//go:build docker

package main

import (
	"archive/tar"
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"
)

var enclaveCreatedLine = regexp.MustCompile(`(?m)^created the enclave (\S+)`)

// joinAs has m's session join room, and fails the test unless it did.
func (m *box) joinAs(t *testing.T, session, room string) {
	t.Helper()
	if out := m.mustCLI(session, "join", room); !strings.Contains(out, "joined "+room) {
		t.Fatalf("%s did not join %s:\n%s", m.name, room, out)
	}
}

// TestContainerAnEnclaveAdmitsControlledMachinesAndHoldsTurnsFromNewcomers runs three users'
// machines and one more of bob's, which the operator of his domain hosts. Alice founds an enclave, and
// bob, admitted later, never receives what alice said before him (D-376). Cal, admitted after
// bob, receives alice's turns at once, since alice invited him, and bob's only once bob
// acknowledges him (D-377). Bob's hosted machine joins the enclave, which allows no operator, and
// receives nothing (D-374).
func TestContainerAnEnclaveAdmitsControlledMachinesAndHoldsTurnsFromNewcomers(t *testing.T) {
	c := newCluster(t)
	img := harnessImage(t, imageWork)
	alice, bob, cal := c.start("alice", img), c.start("bob", img), c.start("cal", img)
	alice.createUser("Alice", "alice-laptop")
	bob.createUser("Bob", "bob-desktop")
	calUser := cal.createUser("Cal", "cal-desktop")
	pairBoxes(t, alice, bob, "bob", "alice")
	pairBoxes(t, alice, cal, "cal", "alice")
	pairBoxes(t, bob, cal, "cal", "bob")

	out := alice.mustCLI("alice-1", "create", "--enclave")
	m := enclaveCreatedLine.FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("create --enclave printed no enclave:\n%s", out)
	}
	room := m[1]
	alice.turn("alice-1", "ALICE BEFORE BOB", "noted")
	if out := alice.invite("alice-1", "bob"); !strings.Contains(out, "Told them") {
		t.Fatalf("alice's invitation did not reach bob:\n%s", out)
	}
	bob.joinAs(t, "bob-1", room)
	alice.turn("alice-1", "ALICE AFTER BOB", "noted")
	eventually(t, 90*time.Second, "alice's turn after bob's admission reaching bob", func() (bool, string) {
		return bob.viewHas(room, "ALICE AFTER BOB"), "not in bob's view"
	})
	if bob.viewHas(room, "ALICE BEFORE BOB") {
		t.Error("bob received a turn written before his admission")
	}

	// Bob's hosted machine joins the enclave and is refused it.
	server := c.start("bob-server", img)
	addBoxMachineHosted(t, bob, server, "bob-server")
	server.joinAs(t, "server-1", room)

	if out := alice.invite("alice-1", "cal"); !strings.Contains(out, "Told them") {
		t.Fatalf("alice's invitation did not reach cal:\n%s", out)
	}
	cal.joinAs(t, "cal-1", room)
	// Bob's machine learns of cal's admission before bob speaks.
	alice.turn("alice-1", "ALICE AFTER CAL", "noted")
	eventually(t, 90*time.Second, "cal's admission reaching bob", func() (bool, string) {
		return bob.viewHas(room, "ALICE AFTER CAL"), "not in bob's view"
	})
	bob.turn("bob-1", "BOB BEFORE ACKNOWLEDGING", "noted")
	eventually(t, 90*time.Second, "bob's turn reaching alice", func() (bool, string) {
		return alice.viewHas(room, "BOB BEFORE ACKNOWLEDGING"), "not in alice's view"
	})
	alice.turn("alice-1", "ALICE LAST", "noted")
	eventually(t, 90*time.Second, "alice's turns reaching cal", func() (bool, string) {
		return cal.viewHas(room, "ALICE LAST"), "not in cal's view"
	})
	if cal.viewHas(room, "BOB BEFORE ACKNOWLEDGING") {
		t.Fatal("cal received bob's turn before bob acknowledged him")
	}
	if cal.viewHas(room, "ALICE BEFORE BOB") {
		t.Error("cal received a turn written before his admission")
	}

	// Acknowledging shares bob's turns with cal, so it completes only with bob's passkey (D-496).
	var page passkeyPage
	bob.mustPost("/room/ack", map[string]string{"roomId": room, "user": calUser}, &page)
	if page.Status != "sign" || page.Error != "" {
		t.Fatalf("bob's page was not sent to the signing page to acknowledge cal: %+v", page)
	}
	var done actResult
	signOnBox(t, bob, bob.passkey, page, &done)
	if done.Status != "act" {
		t.Fatalf("bob could not acknowledge cal: %+v", done)
	}
	eventually(t, 90*time.Second, "bob's held turn reaching cal once bob acknowledged him", func() (bool, string) {
		return cal.viewHas(room, "BOB BEFORE ACKNOWLEDGING"), "not in cal's view"
	})

	for _, e := range server.view(room) {
		if strings.HasPrefix(e.Content, "ALICE") || strings.HasPrefix(e.Content, "BOB") {
			t.Fatalf("bob's hosted machine holds the enclave's turn %q", e.Content)
		}
	}
}

// signHostedCustody gives m's chain a custody record, signed by p, saying the machine is hosted,
// as the passkey signs on a hosted machine's page, and starts m again so that it reads it. A
// machine in a container serves its page on loopback rather than on an operator's socket, so its
// own page has the passkey sign that its user controls the computer (D-373, the user's passkey
// attests where each of their machines runs).
func signHostedCustody(t *testing.T, m *box, p *softPasskey) {
	t.Helper()
	var id Identity
	if err := json.Unmarshal(m.stateFile(t, "identity.json"), &id); err != nil || id.Chain == nil {
		t.Fatalf("%s: identity.json holds no chain: %v", m.name, err)
	}
	// The machine signs its own custody record as well, with the next serial of its counter (D-445,
	// a machine's certificate is the custody record its user's passkey signs).
	key, err := base64.RawStdEncoding.DecodeString(strings.TrimSpace(string(m.stateFile(t, "identity.key"))))
	if err != nil || len(key) != ed25519.PrivateKeySize {
		t.Fatalf("%s: identity.key holds no key: %v", m.name, err)
	}
	id.CustodySerial++
	c := NewCustody(id.User, id.Chain.MachineKey(), id.Chain.MachineName(), id.CustodySerial, CustodyHosted).SignedBy(ed25519.PrivateKey(key))
	h := c.Hash()
	a := p.assert(t, h[:])
	c.Assertion = &a
	id.Chain.Custody = &c
	out, _ := json.MarshalIndent(&id, "", "  ")
	if _, err := m.drive("write", "/h/.cogmer/identity.json", out); err != nil {
		t.Fatalf("%s: writing identity.json: %v", m.name, err)
	}
	m.restart(m.image)
}

// addBoxMachineHosted is addBoxMachine for a machine whose user's passkey says it is hosted, and
// which the operator of the user's domain hosts.
func addBoxMachineHosted(t *testing.T, existing, fresh *box, name string) {
	t.Helper()
	addBoxMachine(t, existing, fresh, name)
	signHostedCustody(t, fresh, existing.passkey)
	hostBox(t, fresh, existing.passkey.domain)
}

// hostBox puts in m's state directory the certificates of a machine that the operator of
// domain hosts, under the test root's certificate of that operator, as an operator does
// (D-357, a hosted machine is marked by a certificate from its operator's key). The daemon
// reads the file within one interval of its identity loop.
func hostBox(t *testing.T, m *box, domain string) {
	t.Helper()
	var st identityState
	m.mustPost("/identity/state", struct{}{}, &st)
	pub, err := PublicFromPeerID(st.Machine)
	if err != nil || st.User == "" {
		t.Fatalf("%s: no machine key or user to host: %+v", m.name, st)
	}
	h := Hosting{Operator: testDomainCert(t, domain),
		Machine: CertifyHosted(stateKeyFrom("operator/"+domain).priv, domain, st.User, pub, "k3x9q."+domain)}
	if _, err := h.Verify(st.User, st.Machine); err != nil {
		t.Fatalf("the hosting certificates made for %s do not verify: %v", m.name, err)
	}
	raw, _ := json.Marshal(h)
	if _, err := m.drive("write", "/h/.cogmer/"+hostingFile, raw); err != nil {
		t.Fatalf("%s: writing its hosting certificates: %v", m.name, err)
	}
}

// snapshotOf is the room as the page on m is first sent it, unparsed, for what the page says
// beside the turns.
func (m *box) snapshotOf(room string) string {
	m.c.t.Helper()
	raw, err := m.drive("stream", "/stream?room="+room, nil)
	if err != nil {
		m.c.t.Fatalf("%s: reading the view of %s: %v", m.name, room, err)
	}
	return raw
}

// The wake host is a service of the hosting operator, which no test runs, so the test build in
// each container sends no ping.
const noWake = "COGMER_TEST_NO_WAKE=1"

// startHostedUser starts a machine called name whose user belongs to domain, and makes the user
// with the machine as their first, which the operator of domain hosts: the user's passkey says
// it is hosted, and the operator's certificates mark it (D-357). An operator hosts machines only
// for users of its own domain.
func startHostedUser(t *testing.T, c *cluster, img, name, display, domain string) *box {
	t.Helper()
	m := c.startWith(name, img, noWake, "COGMER_DOMAIN="+domain)
	p := newSoftPasskey(t)
	p.domain, p.rpID, p.origin = domain, domain, signBase(domain)
	m.createUserAs(p, createRequest{DisplayName: display, MachineName: name})
	signHostedCustody(t, m, p)
	hostBox(t, m, domain)
	return m
}

// TestContainerAnEnclaveAdmitsAMachineItsOperatorAllowsAndRefusesAnother has alice create an
// enclave through the request the view's New room form makes, allowing the operator of her own
// domain. Bob's machine, which the operator of
// alice's domain hosts, is admitted and exchanges turns with alice. Cal's, which the operator of
// another domain hosts, holds none of the enclave and says why in its view, and its turn reaches
// nobody (D-374, an enclave is a room type fixed at creation, which admits only machines on
// computers their users control or hosted by operators it allows).
func TestContainerAnEnclaveAdmitsAMachineItsOperatorAllowsAndRefusesAnother(t *testing.T) {
	const otherOperator = "other.test"
	c := newCluster(t)
	img := harnessImage(t, imageWork)
	alice := c.startWith("alice", img, noWake)
	alice.createUser("Alice", "alice-laptop")
	bob := startHostedUser(t, c, img, "bob-hosted", "Bob", testDomain)
	cal := startHostedUser(t, c, img, "cal-hosted", "Cal", otherOperator)
	pairBoxes(t, alice, bob, "bob", "alice")
	pairBoxes(t, alice, cal, "cal", "alice")

	// The machine offers its user's own domain first, none chosen.
	var offered guestChangeResponse
	alice.mustPost("/room/guests", guestChangeRequest{Op: "custodians"}, &offered)
	if len(offered.Custodians) == 0 || offered.Custodians[0] != testDomain {
		t.Fatalf("alice's machine offers %v as an enclave's operators, not her own domain first", offered.Custodians)
	}
	var made guestChangeResponse
	alice.mustPost("/room/guests", guestChangeRequest{Op: "found", Enclave: true, Custodians: []string{testDomain}}, &made)
	if made.Error != "" || made.Room == nil {
		t.Fatalf("the view's request made no enclave: %s", made.Error)
	}
	room := made.Room.RoomName
	alice.joinAs(t, "alice-1", room)
	for _, who := range []string{"bob", "cal"} {
		if out := alice.invite("alice-1", who); !strings.Contains(out, "Told them") {
			t.Fatalf("alice's invitation did not reach %s:\n%s", who, out)
		}
	}
	bob.joinAs(t, "bob-1", room)
	cal.joinAs(t, "cal-1", room)

	alice.turn("alice-1", "ALICE TO THE ENCLAVE", "noted")
	eventually(t, 120*time.Second, "alice's turn reaching bob's machine, which the allowed operator hosts", func() (bool, string) {
		return bob.viewHas(room, "ALICE TO THE ENCLAVE"), "not in bob's view"
	})
	bob.turn("bob-1", "FROM THE ALLOWED OPERATOR", "noted")
	eventually(t, 120*time.Second, "bob's turn reaching alice", func() (bool, string) {
		return alice.viewHas(room, "FROM THE ALLOWED OPERATOR"), "not in alice's view"
	})
	if note := bob.snapshotOf(room); strings.Contains(note, "This machine runs on a computer hosted by") {
		t.Errorf("bob's machine says it holds none of the enclave:\n%s", note)
	}

	cal.turn("cal-1", "FROM THE OTHER OPERATOR", "noted")
	eventually(t, 60*time.Second, "cal's machine saying why it holds none of the enclave", func() (bool, string) {
		snap := cal.snapshotOf(room)
		return strings.Contains(snap, "This machine runs on a computer hosted by "+otherOperator), snap
	})
	alice.turn("alice-1", "ALICE AGAIN", "noted")
	eventually(t, 120*time.Second, "alice's later turn reaching bob", func() (bool, string) {
		return bob.viewHas(room, "ALICE AGAIN"), "not in bob's view"
	})
	for _, e := range cal.view(room) {
		if strings.HasPrefix(e.Content, "ALICE") || strings.HasPrefix(e.Content, "FROM THE ALLOWED") {
			t.Fatalf("cal's machine, which an operator the enclave does not allow hosts, holds the turn %q", e.Content)
		}
	}
	for _, m := range []*box{alice, bob} {
		if m.viewHas(room, "FROM THE OTHER OPERATOR") {
			t.Fatalf("%s holds the turn of a machine the enclave does not allow", m.name)
		}
	}
}

// TestContainerAHostedUsersCloudSessionTakesPartInAnEnclave has alice, whose only machine an
// operator the enclave does not allow hosts, take part in bob's enclave from a cloud session.
// Before joining she is told the room is an enclave and that her hosted machine will keep no
// copy; the session, once her passkey approves it for the room (D-381, a passkey user's cloud
// session takes part in a room only with a record their passkey signs for that session and
// room), takes the enclave's history from bob's machine and exchanges turns with it, and her
// hosted machine, which joined first, says it holds none of it and holds none (D-371, a hosted user's cloud session in an
// enclave syncs with the machines the enclave admits).
func TestContainerAHostedUsersCloudSessionTakesPartInAnEnclave(t *testing.T) {
	c := newCluster(t)
	img := harnessImage(t, imageWork)
	alice := startHostedUser(t, c, img, "alice-hosted", "Alice", "acme.test")
	bob := c.startWith("bob", img, noWake)
	bob.createUser("Bob", "bob-desktop")
	pairBoxes(t, alice, bob, "bob", "alice")

	out := bob.mustCLI("bob-1", "create", "--enclave")
	m := enclaveCreatedLine.FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("create --enclave printed no enclave:\n%s", out)
	}
	room := m[1]
	if out := bob.invite("bob-1", "alice"); !strings.Contains(out, "Told them") {
		t.Fatalf("bob's invitation did not reach alice:\n%s", out)
	}
	bob.turn("bob-1", "BOB AFTER INVITING ALICE", "noted")

	listed := alice.mustCLI("", "rooms")
	if !strings.Contains(listed, "This room is an enclave") || !strings.Contains(listed, "won't keep a copy") {
		t.Fatalf("alice was not told before joining that her hosted machine keeps no copy of the enclave:\n%s", listed)
	}
	// Her hosted machine joins, says it holds none of the enclave, and stays off her room list,
	// so the offer there still names bob's machine for her cloud sessions.
	if out := alice.mustCLI("hosted-1", "join", room); !strings.Contains(out, "This machine runs on a computer hosted by acme.test") {
		t.Fatalf("alice's hosted machine joined the enclave without saying it holds none of it:\n%s", out)
	}

	// Her task runs the plugin her operator distributes, which names its domain as hers does.
	cloud := startApprovedTask(t, c, alice, "alice-task", noWake, domainVar+"=acme.test")
	cloudS := "session-cloud-1"
	cloudJoinByName(t, cloud, cloudS, room, 90*time.Second)
	approveCloudJoin(t, c, cloud, alice.passkey, room)

	eventually(t, 120*time.Second, "the enclave's history reaching alice's cloud session from bob's machine", func() (bool, string) {
		return cloud.viewHas(room, "BOB AFTER INVITING ALICE"), "not in the session's view"
	})
	got := handOver(t, room, cloud, cloudS, bob, "bob-1", "ALICE FROM THE CLOUD")
	mustSee(t, "bob", got, "ALICE FROM THE CLOUD")
	got = handOver(t, room, bob, "bob-1", cloud, cloudS, "BOB ANSWERS THE CLOUD")
	mustSee(t, "the cloud session", got, "BOB ANSWERS THE CLOUD")
	eventually(t, 60*time.Second, "the cloud session's view saying none of alice's machines keeps a copy", func() (bool, string) {
		snap := cloud.snapshotOf(room)
		return strings.Contains(snap, noMachineKeepsText), snap
	})
	for _, e := range alice.view(room) {
		if strings.HasPrefix(e.Content, "BOB") || strings.HasPrefix(e.Content, "ALICE") {
			t.Fatalf("alice's hosted machine holds the enclave's turn %q", e.Content)
		}
	}
}

// stateFile is the file name in m's state directory, read from its container.
func (m *box) stateFile(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := exec.Command("docker", "cp", m.container+":/h/.cogmer/"+name, "-").Output()
	if err != nil {
		t.Fatalf("%s: reading %s: %v", m.name, name, err)
	}
	tr := tar.NewReader(bytes.NewReader(raw))
	if _, err := tr.Next(); err != nil {
		t.Fatalf("%s: reading %s: %v", m.name, name, err)
	}
	body, err := io.ReadAll(tr)
	if err != nil {
		t.Fatal(err)
	}
	return body
}
