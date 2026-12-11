//go:build docker

package main

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// Cloud tasks in containers (D-386, a cloud task is certified by one passkey assertion that also
// approves it for its first room; D-245, a cloud session takes its user's lists only from one of the
// user's machines): a container started as a cloud sandbox, which a command there sends to its page,
// where alice's passkey approves it; the task then takes alice's lists from her machine, joins her
// room by name and speaks in it as alice.

// machineKeyOn is the key of m's own machine, as its identity page names it.
func machineKeyOn(t *testing.T, m *box) string {
	t.Helper()
	var st identityState
	m.mustPost("/identity/state", struct{}{}, &st)
	for _, x := range st.Machines {
		if x.Self {
			return x.Machine
		}
	}
	t.Fatalf("%s's machine names no key of its own: %+v", m.name, st.Machines)
	return ""
}

// startApprovedTask starts a container called name as a cloud sandbox, runs /cogmer:start there,
// which prints the link to the task's page, and has m's passkey approve the task on that page for
// no room, as the user does (D-388, a command in a cloud task with no identity runs once the user
// approves the task on the link it prints). The task then reaches m's machine through the relay of
// its user's domain.
func startApprovedTask(t *testing.T, c *cluster, m *box, name string, extraEnv ...string) *box {
	t.Helper()
	laptop := machineKeyOn(t, m)
	env := append([]string{"CLAUDE_CODE_REMOTE=true"}, extraEnv...)
	task := c.startWith(name, harnessImage(t, imageWork), env...)
	out, _ := task.cli("session-setup", "start")
	approveTask(t, c, out, m.passkey, laptop)
	return task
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
	want := signBase(p.domain) + cloudPagePath + "#"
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
	ws, _, err := websocket.Dial(ctx, c.relayDialURL(p.domain, frag.Get("m"), relayProtoNoise), dialOptions())
	if err != nil {
		t.Fatalf("dialing the cloud session through the relay: %v", err)
	}
	page := openPageSession(t, ctx, ws, ed25519.PublicKey(raw))
	page.line(frag.Get("k"))
	// The page reads the join record only once the user's passkey signs it in (D-422, a cloud
	// session's page reads nothing until the user's passkey signs in that browser).
	status, body := page.get("/signin/challenge")
	var ch pageChallengeReply
	if status != "200" || json.Unmarshal(body, &ch) != nil {
		t.Fatalf("the cloud session's page asked for a challenge and was answered %s %s", status, body)
	}
	key := newPageKey(t)
	rec := PageSignIn{Scheme: pageSignInScheme, User: ch.User, Machine: ch.Machine, Page: cloudPageAddress(p.domain),
		PageKey: key.public(), Challenge: ch.Challenge}
	h := rec.Hash()
	if status, body := page.postJSON("/signin", pageSignInLine{Record: rec, Assertion: p.assert(t, h[:]), Proof: key.proof(t, page.hash)}); status != "200" {
		t.Fatalf("the cloud session's page signed in with the user's passkey and was answered %s %s", status, body)
	}
	status, body = page.get("/join?room=" + url.QueryEscape(frag.Get("r")))
	var ask joinAsk
	if status != "200" || json.Unmarshal(body, &ask) != nil || ask.Joined || ask.Record == nil {
		t.Fatalf("the cloud session's page was answered %s %s", status, body)
	}
	if status, body := page.postJSON("/join/signed", testJoin(t, p, ask.Record.User, ask.Record.Session, ask.Record.Room)); status != "200" {
		t.Fatalf("the cloud session did not take the signed record: %s %s", status, body)
	}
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

func TestContainerATaskSpeaksAsItsUser(t *testing.T) {
	c := newCluster(t)
	r := pairedRoom(t, c, harnessImage(t, imageWork), true)
	handOver(t, r.name, r.alice, r.aliceS, r.bob, r.bobS, "alice says the parser is done")

	task := startApprovedTask(t, c, r.alice, "alice-task")
	taskS := "session-task-1"
	cloudJoinByName(t, task, taskS, r.name, 90*time.Second)
	approveCloudJoin(t, c, task, r.alice.passkey, r.name)

	// The task's turn reaches bob as alice's, and reaches alice's machine as her own (D-232, D-233).
	got := handOver(t, r.name, task, taskS, r.bob, r.bobS, "alice in the cloud says the build is green")
	tr := mustSee(t, "bob", got, "alice in the cloud says the build is green")
	if tr.Label != "alice" || !tr.Verified || tr.YourUser {
		t.Fatalf("bob was given the task's turn labeled %q, verified %v, as his own %v", tr.Label, tr.Verified, tr.YourUser)
	}
	eventually(t, 60*time.Second, "the task's turn reaching alice's machine", func() (bool, string) {
		return r.alice.viewHas(r.name, "alice in the cloud says the build is green"), "not in the view"
	})
	tr = mustSee(t, "alice", r.alice.turn(r.aliceS, "what did I do in the cloud?", "noted"), "alice in the cloud says the build is green")
	if !tr.YourUser || tr.Label != "you" {
		t.Fatalf("alice's machine was given her task's turn labeled %q, as her own %v", tr.Label, tr.YourUser)
	}
	// And the task is given bob's turn.
	got = handOver(t, r.name, r.bob, r.bobS, task, taskS, "bob says welcome to the cloud")
	mustSee(t, "the task", got, "bob says welcome to the cloud")
}

func TestContainerATaskWaitsForItsUsersMachineAndCatchesUp(t *testing.T) {
	c := newCluster(t)
	r := pairedRoom(t, c, harnessImage(t, imageWork), true)
	handOver(t, r.name, r.alice, r.aliceS, r.bob, r.bobS, "alice says the parser is done")

	task := startApprovedTask(t, c, r.alice, "alice-task")
	r.alice.disconnect()
	taskS := "session-task-1"

	// With none of alice's machines reachable, the task learns no room, and its hooks add nothing
	// and show nothing.
	time.Sleep(5 * time.Second)
	if given := task.turn(taskS, "anything?", "no"); strings.TrimSpace(given) != "" {
		t.Fatalf("a session in no room was given:\n%s", given)
	}

	r.alice.connect()
	cloudJoinByName(t, task, taskS, r.name, 90*time.Second)
	approveCloudJoin(t, c, task, r.alice.passkey, r.name)
	got := handOver(t, r.name, task, taskS, r.bob, r.bobS, "alice in the cloud, once her laptop woke")
	mustSee(t, "bob", got, "alice in the cloud, once her laptop woke")
}

// A task that joins a room by name, which its certificate does not name, takes part in it only once
// the user's passkey signs, on the task's page, that the task joins that room: until then bob's
// machine and alice's own refuse its turn and leave it on offer, and the task's assistant is told
// where the user approves it; once the task's page has the passkey sign the record, the turn it
// wrote before reaches both, and so does the next (D-381, a passkey user's cloud session takes part
// in a room only with a record their passkey signs for that session and room; D-382, a passkey
// user's cloud session's link opens a page on their domain that reads the room and signs the
// session's joining).
func TestContainerATaskTakesPartInARoomOnlyOnceItsUserApprovesItOnItsPage(t *testing.T) {
	c := newCluster(t)
	r := pairedRoom(t, c, harnessImage(t, imageWork), true)
	handOver(t, r.name, r.alice, r.aliceS, r.bob, r.bobS, "alice says the parser is done")

	task := startApprovedTask(t, c, r.alice, "alice-task")
	taskS := "session-task-1"
	cloudJoinByName(t, task, taskS, r.name, 90*time.Second)

	given := task.turn(taskS, "alice in the cloud before approving", "noted")
	if !strings.Contains(given, "has not yet approved this cloud session") || !strings.Contains(given, cloudPagePath+"#") {
		t.Fatalf("the waiting task was not told where its user approves it; it was given:\n%s", given)
	}
	time.Sleep(15 * time.Second)
	for _, m := range []*box{r.bob, r.alice} {
		if m.viewHas(r.name, "alice in the cloud before approving") {
			t.Fatalf("%s took a turn from a task its user had not approved for the room", m.name)
		}
	}

	approveCloudJoin(t, c, task, r.alice.passkey, r.name)
	for _, m := range []*box{r.bob, r.alice} {
		eventually(t, 90*time.Second, "the turn written before approval reaching "+m.name, func() (bool, string) {
			task.turn(taskS, "probe after approving", "noted")
			return m.viewHas(r.name, "alice in the cloud before approving"), "not in the view"
		})
	}
	got := handOver(t, r.name, task, taskS, r.bob, r.bobS, "alice in the cloud once approved")
	mustSee(t, "bob", got, "alice in the cloud once approved")
	got = handOver(t, r.name, r.bob, r.bobS, task, taskS, "bob answers the approved task")
	mustSee(t, "the task", got, "bob answers the approved task")
}

// approveTask does what the user does on a cloud task's page the first time: it takes the link the
// task's command printed, dials the key it names through the relay with the page's Noise handshake,
// opens with the token, asks for the task's certificate, has the user's passkey sign it as on the
// user's domain, and sends it with what the browser remembers, the user and their machine (D-386, a
// cloud task is certified by one passkey assertion that also approves it for its first room; D-389, a task finds its user and the user's machines from the domain's copy of
// chains and from what the browser on the domain remembers).
func approveTask(t *testing.T, c *cluster, link string, p *softPasskey, machine string) {
	t.Helper()
	want := signBase(p.domain) + cloudPagePath + "#"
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
	ws, _, err := websocket.Dial(ctx, c.relayDialURL(p.domain, frag.Get("m"), relayProtoNoise), dialOptions())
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

// A Cowork task joins its user's room by name from the link its command printed:
// the user approves the task on its page with their passkey, the task finds its user's machine and
// takes the lists from it, the join the user typed completes by itself, the user approves the task
// for that room, and the task and a colleague then exchange turns (D-386; D-388, a command in a cloud
// task with no identity runs once the user approves the task on the link it prints).
func TestContainerACloudTaskJoinsItsUsersRoomOnceTheUserApprovesIt(t *testing.T) {
	c := newCluster(t)
	img := harnessImage(t, imageWork)
	r := pairedRoom(t, c, img, true)
	handOver(t, r.name, r.alice, r.aliceS, r.bob, r.bobS, "alice says the parser is done")
	laptop := machineKeyOn(t, r.alice)

	task := c.startWith("alice-task", img, "CLAUDE_CODE_REMOTE=true")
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
