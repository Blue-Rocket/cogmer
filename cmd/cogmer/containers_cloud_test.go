//go:build docker

package main

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// Cloud sessions in containers (D-216, D-245, D-246, D-247): a cloud environment added
// on alice's machines page, and a third container started with nothing but the value
// in COGMER_CLOUD_KEY, which takes alice's lists from her machine, joins her room by
// name and speaks in it as alice.

// addCloudBox adds a cloud environment named name on m's machines page and starts a
// container called name with the value the page showed, registered with a relay on the
// host, through which the test reaches the session as its page does (D-382, a passkey
// user's cloud session's link opens a page on their domain that reads the room and
// signs the session's joining). It returns the container and the cloud key the value
// holds.
func addCloudBox(t *testing.T, c *cluster, m *box, name string) (*box, string) {
	t.Helper()
	res := addCloudOn(t, m, name)
	if res.Error != "" || !strings.HasPrefix(res.Value, cloudValuePrefix) {
		t.Fatalf("%s's page added no cloud environment: %s", m.name, res.Error)
	}
	cloud := c.startWith(name, harnessImage(t, imageWork), cloudKeyVar+"="+res.Value, "COGMER_RELAY_URL="+containerRelay(t, c))
	return cloud, res.Machine
}

// containerRelay is a relay served on the host, at the address the containers on c's
// network reach the host by, which the test process reaches at the same address.
func containerRelay(t *testing.T, c *cluster) string {
	t.Helper()
	if c.relay != "" {
		return c.relay
	}
	out, err := exec.Command("docker", "network", "inspect", "-f", "{{range .IPAM.Config}}{{.Gateway}}{{end}}", c.network).Output()
	gateway := strings.TrimSpace(string(out))
	if err != nil || gateway == "" {
		t.Fatalf("the gateway of %s: %v %q", c.network, err, out)
	}
	l, err := net.Listen("tcp", gateway+":0")
	if err != nil {
		t.Fatalf("listening at %s for the relay: %v", gateway, err)
	}
	srv := &http.Server{Handler: newRelayServer(testRelayConfig()).handler()}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	c.relay = "ws://" + l.Addr().String()
	return c.relay
}

// withClusterRelay has every machine c starts from now on register with containerRelay, as every
// machine of a passkey user registers with its domain's relay, so that a machine added with the
// passkey alone dials an existing one there by its key (D-398, a machine is added with the user's
// passkey alone).
func withClusterRelay(t *testing.T, c *cluster) {
	t.Helper()
	c.env = append(c.env, "COGMER_RELAY_URL="+containerRelay(t, c))
}

// approveCloudJoin does what the user does on the cloud session's page for room: it
// takes the link the session's commands print, dials the key the link names through the
// relay with the page's Noise handshake, opens with the token, asks for the join record
// of the room the link names, has the user's passkey sign it as on the user's domain,
// and sends it back over the same connection (D-381, a passkey user's cloud session
// takes part in a room only with a record their passkey signs for that session and room).
func approveCloudJoin(t *testing.T, c *cluster, cloud *box, p *softPasskey, room string) {
	t.Helper()
	var link viewLink
	cloud.mustPost("/view/link", map[string]string{"room": room}, &link)
	want := "https://" + p.domain + cloudPagePath + "#"
	if !strings.HasPrefix(link.URL, want) || !link.WaitsForJoin {
		t.Fatalf("the cloud session's link is %+v, not its page on %s waiting for approval", link, p.domain)
	}
	frag, err := url.ParseQuery(strings.TrimPrefix(link.URL, want))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(frag.Get("m"))
	if err != nil || len(raw) != ed25519.PublicKeySize {
		t.Fatalf("the link names no key: %q", frag.Get("m"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, containerRelay(t, c)+"/dial?"+url.Values{"key": {frag.Get("m")}, "proto": {relayProtoNoise}}.Encode(), nil)
	if err != nil {
		t.Fatalf("dialing the cloud session through the relay: %v", err)
	}
	page := openPageSession(t, ctx, ws, ed25519.PublicKey(raw))
	page.line(frag.Get("k"))
	status, body := page.get("/join?room=" + url.QueryEscape(frag.Get("r")))
	var ask joinAsk
	if status != "200" || json.Unmarshal(body, &ask) != nil || ask.Joined || ask.Record == nil {
		t.Fatalf("the cloud session's page was answered %s %s", status, body)
	}
	if status, body := page.postJSON("/join/signed", testJoin(t, p, ask.Record.User, ask.Record.Session, ask.Record.Room)); status != "200" {
		t.Fatalf("the cloud session did not take the signed record: %s %s", status, body)
	}
}

// addCloudOn adds a cloud environment named name on m's machines page, having m's passkey sign
// that the user made the cloud key when the page sends the user to the signing page (D-379, a
// passkey user's cloud key counts only with a record their passkey signs).
func addCloudOn(t *testing.T, m *box, name string) cloudAddResponse {
	t.Helper()
	var raw json.RawMessage
	m.mustPost("/machines/cloud/add", cloudAddRequest{Name: name}, &raw)
	var page passkeyPage
	var res cloudAddResponse
	if json.Unmarshal(raw, &page) == nil && page.Status == "sign" && m.passkey != nil {
		signThrough(t, m.passkey, page.Credential, page, func(s passkeySigned) []byte {
			var out json.RawMessage
			m.mustPost("/identity/passkey/signed", s, &out)
			return out
		}, &res)
		return res
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatal(err)
	}
	return res
}

// cloudJoinByName has session on m join room by its name, retrying while m has not yet
// fetched the user's lists, and returns the command's last output.
func cloudJoinByName(t *testing.T, m *box, session, room string, within time.Duration) {
	t.Helper()
	out := ""
	eventually(t, within, m.name+" joining "+room+" by name", func() (bool, string) {
		out, _ = m.cli(session, "join", room)
		return strings.Contains(out, "joined "+room), out
	})
}

func TestContainerCloudSessionSpeaksAsItsUserUntilItsKeyIsRemoved(t *testing.T) {
	c := newCluster(t)
	r := pairedRoom(t, c, harnessImage(t, imageWork), true)
	handOver(t, r.name, r.alice, r.aliceS, r.bob, r.bobS, "alice says the parser is done")

	cloud, cloudKey := addCloudBox(t, c, r.alice, "alice-web")
	cloudS := "session-cloud-1"
	cloudJoinByName(t, cloud, cloudS, r.name, 60*time.Second)
	approveCloudJoin(t, c, cloud, r.alice.passkey, r.name)

	// The session's turn reaches bob as alice's, from her cloud environment, and
	// reaches alice's machine as her own (D-232, D-233).
	got := handOver(t, r.name, cloud, cloudS, r.bob, r.bobS, "alice in the cloud says the build is green")
	tr := mustSee(t, "bob", got, "alice in the cloud says the build is green")
	if tr.Label != "alice" || !tr.Verified || tr.YourUser {
		t.Fatalf("bob was given the cloud session's turn labeled %q, verified %v, as his own %v", tr.Label, tr.Verified, tr.YourUser)
	}
	if tr.Machine == nil || tr.Machine.Name != "alice-web" {
		t.Fatalf("bob was given the cloud session's turn with machine %+v", tr.Machine)
	}
	eventually(t, 60*time.Second, "the cloud turn reaching alice's machine", func() (bool, string) {
		return r.alice.viewHas(r.name, "alice in the cloud says the build is green"), "not in the view"
	})
	tr = mustSee(t, "alice", r.alice.turn(r.aliceS, "what did I do in the cloud?", "noted"), "alice in the cloud says the build is green")
	if !tr.YourUser || tr.Label != "you" {
		t.Fatalf("alice's machine was given her cloud turn labeled %q, as her own %v", tr.Label, tr.YourUser)
	}
	// And the cloud session is given bob's turn.
	got = handOver(t, r.name, r.bob, r.bobS, cloud, cloudS, "bob says welcome to the cloud")
	mustSee(t, "the cloud session", got, "bob says welcome to the cloud")

	// Nothing the session holds or prints carries the value or its key.
	if out := cloud.mustCLI(cloudS, "whoami"); strings.Contains(out, cloudValuePrefix) {
		t.Fatal("whoami in the cloud session prints the value")
	}
	if strings.Contains(cloud.logs(), cloudValuePrefix) {
		t.Fatal("the cloud session's daemon logs the value")
	}

	// Alice removes the cloud environment on her page as not stolen, so the page
	// proposes the last of the session's turns her machine holds (D-250). Once bob holds
	// the removal, bob still counts the session's earlier turn and refuses its next one.
	var p removeProposeResponse
	r.alice.mustPost("/machines/remove/propose", removeProposeRequest{Machine: cloudKey}, &p)
	if !p.Cloud || len(p.Sessions) != 1 || p.Sessions[0].Proposed == 0 || p.Sessions[0].Started == "" {
		t.Fatalf("alice's page proposed %+v for her cloud environment", p)
	}
	var res identityResult
	r.alice.mustPost("/machines/remove", removeRequest{Machine: cloudKey}, &res)
	if res.Status != "removed" {
		t.Fatalf("alice's page did not remove the cloud key: %+v", res)
	}
	eventually(t, 60*time.Second, "bob refusing the removed cloud key", func() (bool, string) {
		cloud.turn(cloudS, "probe after removal", "noted")
		return strings.Contains(r.bob.logs(), "has been removed"), "bob's log does not say the machine is removed"
	})
	cloud.turn(cloudS, "alice in the cloud after removal", "noted")
	time.Sleep(10 * time.Second)
	if r.bob.viewHas(r.name, "alice in the cloud after removal") {
		t.Fatal("bob took a turn from a removed cloud key")
	}
	if r.alice.viewHas(r.name, "alice in the cloud after removal") {
		t.Fatal("alice's machine took a turn from a removed cloud key")
	}
	for _, who := range []*box{r.bob, r.alice} {
		found := false
		for _, e := range who.view(r.name) {
			if e.Content == "alice in the cloud says the build is green" {
				found = true
				if e.Marked != "" {
					t.Errorf("%s marks the retired environment's earlier turn: %s", who.name, e.Marked)
				}
			}
		}
		if !found {
			t.Errorf("%s no longer shows the retired environment's earlier turn", who.name)
		}
	}
}

func TestContainerCloudSessionWaitsForItsUsersMachineAndCatchesUp(t *testing.T) {
	c := newCluster(t)
	r := pairedRoom(t, c, harnessImage(t, imageWork), true)
	handOver(t, r.name, r.alice, r.aliceS, r.bob, r.bobS, "alice says the parser is done")

	res := addCloudOn(t, r.alice, "alice-web")
	r.alice.disconnect()
	cloud := c.startWith("alice-web", harnessImage(t, imageWork), cloudKeyVar+"="+res.Value, "COGMER_RELAY_URL="+containerRelay(t, c))
	cloudS := "session-cloud-1"

	// With none of alice's machines reachable, the session knows no room, and its hooks
	// add nothing and show nothing.
	time.Sleep(5 * time.Second)
	if out, _ := cloud.cli(cloudS, "join", r.name); strings.Contains(out, "joined") {
		t.Fatalf("the cloud session joined a room with no lists:\n%s", out)
	}
	if given := cloud.turn(cloudS, "anything?", "no"); strings.TrimSpace(given) != "" {
		t.Fatalf("a session in no room was given:\n%s", given)
	}

	r.alice.connect()
	cloudJoinByName(t, cloud, cloudS, r.name, 90*time.Second)
	approveCloudJoin(t, c, cloud, r.alice.passkey, r.name)
	got := handOver(t, r.name, cloud, cloudS, r.bob, r.bobS, "alice in the cloud, once her laptop woke")
	mustSee(t, "bob", got, "alice in the cloud, once her laptop woke")
}

// A passkey user's cloud session that joins a room by name takes part in it only once the
// user's passkey signs, on the session's page, that the session joins that room: until
// then bob's machine and alice's own refuse its turn and leave it on offer, and the
// session's assistant is told where the user approves it; once the session's page has the
// passkey sign the record, the turn it wrote before reaches both, and so does the next
// (D-381, a passkey user's cloud session takes part in a room only with a record their
// passkey signs for that session and room; D-382, a passkey user's cloud session's link
// opens a page on their domain that reads the room and signs the session's joining).
func TestContainerCloudSessionTakesPartInARoomOnlyOnceItsUserApprovesItOnItsPage(t *testing.T) {
	c := newCluster(t)
	r := pairedRoom(t, c, harnessImage(t, imageWork), true)
	handOver(t, r.name, r.alice, r.aliceS, r.bob, r.bobS, "alice says the parser is done")

	cloud, _ := addCloudBox(t, c, r.alice, "alice-web")
	cloudS := "session-cloud-1"
	cloudJoinByName(t, cloud, cloudS, r.name, 60*time.Second)

	given := cloud.turn(cloudS, "alice in the cloud before approving", "noted")
	if !strings.Contains(given, "has not yet approved this cloud session") || !strings.Contains(given, cloudPagePath+"#") {
		t.Fatalf("the waiting session was not told where its user approves it; it was given:\n%s", given)
	}
	time.Sleep(15 * time.Second)
	for _, m := range []*box{r.bob, r.alice} {
		if m.viewHas(r.name, "alice in the cloud before approving") {
			t.Fatalf("%s took a turn from a cloud session its user had not approved for the room", m.name)
		}
	}

	approveCloudJoin(t, c, cloud, r.alice.passkey, r.name)
	for _, m := range []*box{r.bob, r.alice} {
		eventually(t, 90*time.Second, "the turn written before approval reaching "+m.name, func() (bool, string) {
			cloud.turn(cloudS, "probe after approving", "noted")
			return m.viewHas(r.name, "alice in the cloud before approving"), "not in the view"
		})
	}
	got := handOver(t, r.name, cloud, cloudS, r.bob, r.bobS, "alice in the cloud once approved")
	mustSee(t, "bob", got, "alice in the cloud once approved")
	got = handOver(t, r.name, r.bob, r.bobS, cloud, cloudS, "bob answers the approved session")
	mustSee(t, "the cloud session", got, "bob answers the approved session")
}

// approveTask does what the user does on a cloud task's page the first time: it takes the link the
// task's command printed, dials the key it names through the relay with the page's Noise handshake,
// opens with the token, asks for the task's certificate, has the user's passkey sign it as on the
// user's domain, and sends it with what the browser remembers, the user and their machine (D-386, a
// cloud task with no cloud value is certified by one passkey assertion that also approves it for
// its first room; D-389, a task finds its user and the user's machines from the domain's copy of
// chains and from what the browser on the domain remembers).
func approveTask(t *testing.T, c *cluster, link string, p *softPasskey, machine string) {
	t.Helper()
	want := "https://" + p.domain + cloudPagePath + "#"
	i := strings.Index(link, want)
	if i < 0 {
		t.Fatalf("no link to the task's page in:\n%s", link)
	}
	frag, err := url.ParseQuery(strings.Fields(link[i+len(want):])[0])
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(frag.Get("m"))
	if err != nil || len(raw) != ed25519.PublicKeySize {
		t.Fatalf("the link names no key: %q", frag.Get("m"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, containerRelay(t, c)+"/dial?"+url.Values{"key": {frag.Get("m")}, "proto": {relayProtoNoise}}.Encode(), nil)
	if err != nil {
		t.Fatalf("dialing the task through the relay: %v", err)
	}
	page := openPageSession(t, ctx, ws, ed25519.PublicKey(raw))
	page.line(frag.Get("k"))
	status, body := page.get("/task")
	var ask taskAsk
	if status != "200" || json.Unmarshal(body, &ask) != nil || ask.Record == nil {
		t.Fatalf("the task's page was answered %s %s", status, body)
	}
	rec := *ask.Record
	h := rec.Hash()
	a := p.assert(t, h[:])
	rec.Assertion = &a
	signed := taskSigned{Record: rec, Credential: "the-users-passkey", User: p.ID(t), Machines: []string{machine}}
	if status, body := page.postJSON("/task/signed", signed); status != "200" {
		t.Fatalf("the task did not take its certificate: %s %s", status, body)
	}
}

// A Cowork task with no cloud value joins its user's room by name from the link its command printed:
// the user approves the task on its page with their passkey, the task finds its user's machine and
// takes the lists from it, the join the user typed completes by itself, the user approves the task
// for that room, and the task and a colleague then exchange turns (D-386; D-388, a command in a cloud
// task with no identity and no cloud value runs once the user approves the task on the link it
// prints).
func TestContainerCloudTaskWithNoValueJoinsItsUsersRoomOnceTheUserApprovesIt(t *testing.T) {
	c := newCluster(t)
	c.env = []string{"COGMER_RELAY_URL=" + containerRelay(t, c)}
	img := harnessImage(t, imageWork)
	r := pairedRoom(t, c, img, true)
	handOver(t, r.name, r.alice, r.aliceS, r.bob, r.bobS, "alice says the parser is done")
	var st identityState
	r.alice.mustPost("/identity/state", struct{}{}, &st)
	laptop := ""
	for _, m := range st.Machines {
		if m.Self {
			laptop = m.Machine
		}
	}
	if laptop == "" {
		t.Fatalf("alice's machine names no key of its own: %+v", st.Machines)
	}

	task := c.startWith("alice-task", img, "CLAUDE_CODE_REMOTE=true", "COGMER_SYNCED_PLUGINS=/h/no-plugins")
	taskS := "session-task-1"
	out, _ := task.cli(taskS, "join", r.name)
	if !strings.Contains(out, "approve it") || !strings.Contains(out, cloudPagePath+"#") || strings.Contains(out, "own computers") {
		t.Fatalf("the task's join did not print the link that approves it:\n%s", out)
	}
	approveTask(t, c, out, r.alice.passkey, laptop)

	// Once the task holds the user's lists, the join the user typed completes, and the task asks the
	// user to approve it for that room.
	eventually(t, 3*time.Minute, "the task joining "+r.name+" by itself", func() (bool, string) {
		var link viewLink
		if err := task.post("/view/link", map[string]string{"room": r.name}, &link); err != nil {
			return false, err.Error()
		}
		return link.WaitsForJoin, link.URL
	})
	approveCloudJoin(t, c, task, r.alice.passkey, r.name)
	task.turn(taskS, "alice in the task, first", "noted")
	for _, m := range []*box{r.alice, r.bob} {
		eventually(t, 3*time.Minute, "the task's first turn reaching "+m.name, func() (bool, string) {
			task.turn(taskS, "probe from the task", "noted")
			return m.viewHas(r.name, "alice in the task, first"), "not in the view"
		})
	}
	got := handOver(t, r.name, task, taskS, r.bob, r.bobS, "alice in the task once approved")
	mustSee(t, "bob", got, "alice in the task once approved")
	got = handOver(t, r.name, r.bob, r.bobS, task, taskS, "bob answers the task")
	mustSee(t, "the task", got, "bob answers the task")
}
