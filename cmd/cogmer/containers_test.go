//go:build docker

package main

// --- machines in containers ---
//
// Each machine here is a Docker container with its own state directory, key, daemon
// and address, on a network made for one test. A test drives it through the entry
// points a user's machine has: the cogmer commands a slash command runs, the hooks a
// host runs around each turn, and the requests the daemon's browser pages make. No
// real Claude Code runs; a turn is a made-up transcript fed through the hooks.
//
// The images are built FROM scratch, from the working tree and, to write a state directory of
// release 0.10.5, from main, with the cogmer binary and testdata/containerdriver, which makes the page's requests from
// inside the container, since the local routes listen on loopback only. Run with:
//
//	go test -tags docker -run Container ./cmd/cogmer

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// --- images ---

const (
	imageWork = "cogmer-harness-work"
	imageMain = "cogmer-harness-main"
	// imageOlderData is the working tree built to know data version 0, to stand for a
	// program older than the data it finds (D-244, a program that finds a newer data
	// version touches nothing).
	imageOlderData = "cogmer-harness-older-data"
)

var (
	imagesMu    sync.Mutex
	imagesBuilt = map[string]string{} // repository -> tag built by this process
	runTag      = randomHex(4)
	dockerOK    bool
	dockerWhy   string
	dockerOnce  sync.Once
)

func TestMain(m *testing.M) {
	forgetInheritedHome()
	_ = os.Setenv(domainVar, testDomain)
	installTestRoot()
	installPeersRelay()
	code := m.Run()
	imagesMu.Lock()
	for repo, tag := range imagesBuilt {
		_ = exec.Command("docker", "image", "rm", "-f", repo+":"+tag).Run()
	}
	imagesMu.Unlock()
	removeSharedBuilds()
	removeContainerCA()
	os.Exit(code)
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// requireDocker skips the test when no Docker daemon answers.
func requireDocker(t *testing.T) {
	t.Helper()
	dockerOnce.Do(func() {
		out, err := exec.Command("docker", "info", "--format", "{{.ServerVersion}}").CombinedOutput()
		dockerOK, dockerWhy = err == nil, strings.TrimSpace(string(out))
	})
	if !dockerOK {
		t.Skipf("docker is not answering, so no container test runs (start dockerd first): %s", dockerWhy)
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		t.Fatalf("finding the repository: %v", err)
	}
	return strings.TrimSpace(string(out))
}

// image returns the image of repo, building it the first time this process asks.
// imageWork is built from the working tree, and imageMain from the commit main names.
// imageOlderData is the working tree with the tag that lowers its data version.
func harnessImage(t *testing.T, repo string) string {
	t.Helper()
	imagesMu.Lock()
	defer imagesMu.Unlock()
	if tag, ok := imagesBuilt[repo]; ok {
		return repo + ":" + tag
	}
	root := repoRoot(t)
	src := root
	if repo == imageMain {
		dir, err := os.MkdirTemp("", "cogmer-main-src-")
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(dir)
		archive := exec.Command("git", "-C", root, "archive", "--format=tar", "main")
		untar := exec.Command("tar", "-x", "-C", dir)
		pipe, err := archive.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		untar.Stdin = pipe
		if err := untar.Start(); err != nil {
			t.Fatal(err)
		}
		if err := archive.Run(); err != nil {
			t.Fatalf("git archive main: %v", err)
		}
		if err := untar.Wait(); err != nil {
			t.Fatalf("extracting main: %v", err)
		}
		src = dir
	}
	ctx, err := os.MkdirTemp("", "cogmer-image-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(ctx)
	tags := "testroot"
	if repo == imageOlderData {
		tags += " olderdataversion"
	}
	goBuild(t, src, filepath.Join(ctx, "cogmer"), "./cmd/cogmer", tags)
	goBuild(t, root, filepath.Join(ctx, "containerdriver"), "./cmd/cogmer/testdata/containerdriver", "")
	dockerfile := "FROM scratch\nCOPY cogmer /cogmer\nCOPY containerdriver /containerdriver\nENTRYPOINT [\"/cogmer\"]\n"
	if err := os.WriteFile(filepath.Join(ctx, "Dockerfile"), []byte(dockerfile), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("docker", "build", "-q", "-t", repo+":"+runTag, ctx).CombinedOutput(); err != nil {
		t.Fatalf("docker build %s: %v\n%s", repo, err, out)
	}
	imagesBuilt[repo] = runTag
	return repo + ":" + runTag
}

func goBuild(t *testing.T, dir, out, pkg, tags string) {
	t.Helper()
	cmd := exec.Command("go", "build", "-tags", tags, "-o", out, pkg)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build %s in %s: %v\n%s", pkg, dir, err, b)
	}
}

// --- a network of machines ---

// cluster is one test's network and every machine on it.
type cluster struct {
	t       *testing.T
	id      string
	network string
	// relays are the relay of each of containerDomains, sites the names id.<domain> and
	// wake.<domain> of each, and edge the container, at edgeIP, that every machine reaches them and
	// the hosted machines' public names at, by routes.
	relays map[string]*clusterRelay
	sites  *clusterSites
	edge   string
	edgeIP string
	routes []string
	// env is set in the daemon's environment of every machine started after it is set.
	env      []string
	mu       sync.Mutex
	machines []*box
}

// newCluster makes a network for t, and removes it, its containers and their state
// volumes when t ends, whether it passed or not.
func newCluster(t *testing.T) *cluster {
	t.Helper()
	requireDocker(t)
	c := &cluster{t: t, id: "ch" + randomHex(4)}
	c.network = c.id + "-net"
	if out, err := exec.Command("docker", "network", "create", "--label", "cogmer-harness="+c.id, c.network).CombinedOutput(); err != nil {
		t.Fatalf("docker network create: %v\n%s", err, out)
	}
	t.Cleanup(c.remove)
	c.startRelays()
	return c
}

func (c *cluster) remove() {
	if c.t.Failed() {
		for _, m := range c.machines {
			c.t.Logf("--- log of %s ---\n%s", m.name, tail(m.logs(), 80))
		}
		if c.edge != "" {
			c.t.Logf("--- log of the edge ---\n%s", tail(c.edgeLog(), 40))
		}
	}
	ids, _ := exec.Command("docker", "ps", "-aq", "--filter", "label=cogmer-harness="+c.id).Output()
	if f := strings.Fields(string(ids)); len(f) > 0 {
		_ = exec.Command("docker", append([]string{"rm", "-f"}, f...)...).Run()
	}
	vols, _ := exec.Command("docker", "volume", "ls", "-q", "--filter", "label=cogmer-harness="+c.id).Output()
	if f := strings.Fields(string(vols)); len(f) > 0 {
		_ = exec.Command("docker", append([]string{"volume", "rm", "-f"}, f...)...).Run()
	}
	_ = exec.Command("docker", "network", "rm", c.network).Run()
}

func tail(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// machine is one container. Its state lives in a volume, so the machine can be
// stopped and started again, on another image, with the same key and rooms.
type box struct {
	// passkey is the passkey of the machine's user, once it has one, which signs where each of
	// the user's machines runs (D-373, the user's passkey attests where each of their machines
	// runs).
	passkey *softPasskey
	// typedSeq numbers the records of commands the user typed, so each is a new message.
	typedSeq  int
	c         *cluster
	name      string // its hostname, and the name it is reached by on the network
	container string
	volume    string
	image     string
	oldLogs   string // what earlier containers of this machine logged
	running   bool
	extraEnv  []string // set for this machine beside env's, such as a cloud sandbox's marks

	mu       sync.Mutex
	sessions map[string]*boxSession
}

// session is an agent session on a machine, whose transcript the hooks read.
type boxSession struct {
	id         string
	transcript string
	lines      []string
}

// start makes a machine called name, running a daemon from img, and waits until the
// daemon answers.
func (c *cluster) start(name, img string) *box {
	c.t.Helper()
	return c.startWith(name, img)
}

// startWith is start with variables set in the daemon's environment beside the
// machine's own, as a cloud sandbox sets CLAUDE_CODE_REMOTE.
func (c *cluster) startWith(name, img string, extraEnv ...string) *box {
	c.t.Helper()
	m := &box{c: c, name: name, container: c.id + "-" + name, volume: c.id + "-" + name, sessions: map[string]*boxSession{}, extraEnv: extraEnv}
	if out, err := exec.Command("docker", "volume", "create", "--label", "cogmer-harness="+c.id, m.volume).CombinedOutput(); err != nil {
		c.t.Fatalf("docker volume create: %v\n%s", err, out)
	}
	c.mu.Lock()
	c.machines = append(c.machines, m)
	c.mu.Unlock()
	m.run(img)
	return m
}

func (m *box) run(img string) {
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
	m.waitHealthy()
}

// env is the machine's environment: its state under /h, no behavior checks, the test
// authority among the roots it trusts, a peer listener other containers can reach, and Claude
// Code as the host. The edge reaches a hosted machine's peer listener there, as the proxy in
// front of hosted machines does.
//
// main's binary, of release 0.10.5, runs here only to write a state directory of that release,
// and has no relay: it is given its container's name in COGMER_PEER_ENDPOINT, a setting of that
// release, so that its daemon starts as a user of that release had it. This tree's binary reads no
// such setting and reaches every machine through the relays.
func (m *box) env() []string {
	env := []string{
		"HOME=/h", "COGMER_HOME=/h/.cogmer", "COGMER_PREFLIGHT=off", "SSL_CERT_FILE=" + caInContainer,
		"COGMER_PEER_ADDR=0.0.0.0:4783", "COGMER_HOST=claude",
		"COGMER_DOMAIN=" + testDomain,
	}
	if strings.HasPrefix(m.image, imageMain+":") {
		env = append(env, "COGMER_PEER_ENDPOINT="+m.name+":4783")
	}
	return append(env, append(append([]string{}, m.c.env...), m.extraEnv...)...)
}

func (m *box) waitHealthy() {
	t := m.c.t
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		_, err := m.drive("get", "/healthz", nil)
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the daemon on %s did not answer within 30s: %v\n%s", m.name, err, tail(m.logs(), 40))
		}
		time.Sleep(300 * time.Millisecond)
	}
}

// stop ends the daemon with SIGTERM, as `cogmer stop` does, and removes the
// container. The state volume stays.
func (m *box) stop() { m.end("stop") }

// kill ends the daemon with SIGKILL, as a crash or a power cut would.
func (m *box) kill() { m.end("kill") }

func (m *box) end(how string) {
	t := m.c.t
	t.Helper()
	if !m.running {
		return
	}
	if out, err := exec.Command("docker", how, m.container).CombinedOutput(); err != nil {
		t.Fatalf("docker %s %s: %v\n%s", how, m.name, err, out)
	}
	m.oldLogs = m.logs()
	if out, err := exec.Command("docker", "rm", "-f", m.container).CombinedOutput(); err != nil {
		t.Fatalf("removing %s: %v\n%s", m.name, err, out)
	}
	m.running = false
}

// restart starts the machine again on img, with the state it had.
func (m *box) restart(img string) {
	m.c.t.Helper()
	m.end("stop")
	m.run(img)
}

// disconnect takes the machine off the network, and connect puts it back under its
// name, so a partition can be made and healed.
func (m *box) disconnect() {
	if out, err := exec.Command("docker", "network", "disconnect", m.c.network, m.container).CombinedOutput(); err != nil {
		m.c.t.Fatalf("disconnecting %s: %v\n%s", m.name, err, out)
	}
}

func (m *box) connect() {
	if out, err := exec.Command("docker", "network", "connect", "--alias", m.name, m.c.network, m.container).CombinedOutput(); err != nil {
		m.c.t.Fatalf("connecting %s: %v\n%s", m.name, err, out)
	}
}

// logs is everything the machine's daemons have logged, across restarts.
func (m *box) logs() string {
	if !m.running {
		return m.oldLogs
	}
	out, _ := exec.Command("docker", "logs", m.container).CombinedOutput()
	return m.oldLogs + string(out)
}

// exec runs a program in the container. stdin may be nil.
func (m *box) exec(env []string, stdin []byte, argv ...string) (stdout, stderr string, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	args := []string{"exec"}
	if stdin != nil {
		args = append(args, "-i")
	}
	for _, e := range env {
		args = append(args, "-e", e)
	}
	args = append(args, m.container)
	args = append(args, argv...)
	cmd := exec.CommandContext(ctx, "docker", args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	err = cmd.Run()
	return o.String(), e.String(), err
}

// cli runs a cogmer command as a slash command would, from inside the session named,
// or at a terminal when session is empty. It returns stdout and stderr together.
func (m *box) cli(session string, args ...string) (string, error) {
	var env []string
	if session != "" {
		env = append(env, "CLAUDE_CODE_SESSION_ID="+session)
		m.typed(session, args)
	}
	out, errOut, err := m.exec(env, nil, append([]string{"/cogmer"}, args...)...)
	return out + errOut, err
}

// typed hands the machine's daemon, through its prompt hook, the user of session typing the command
// that runs args, as the host does before the command's shell line runs (D-479, an act that starts or widens the user's own sharing, or changes a name they give, completes only when their own message in its turn names it).
func (m *box) typed(session string, args []string) {
	m.c.t.Helper()
	if len(args) == 0 || typedCommands[args[0]] == "" {
		return
	}
	m.typedSeq++
	prompt := strings.TrimSpace("/cogmer:" + typedCommands[args[0]] + " " + strings.Join(args[1:], " "))
	// Through the program's own prompt hook, which reaches the daemon however the machine serves it.
	payload, _ := json.Marshal(map[string]any{"session_id": session, "prompt_id": fmt.Sprintf("%s-typed-%d", m.name, m.typedSeq), "prompt": prompt, "cwd": "/h"})
	if _, errOut, err := m.exec([]string{"CLAUDE_CODE_SESSION_ID=" + session}, payload, "/cogmer", "hook", "prompt"); err != nil {
		m.c.t.Fatalf("%s: handing the daemon the typed command: %v %s", m.name, err, errOut)
	}
}

// invite runs the invite command from session as the user typing it, and approves the invitation
// with the user's passkey on their page, as the user does, returning what the page then says (D-478,
// an act that changes who may read a room or whom the user knows completes only on the user's passkey
// or a colleague's own act).
func (m *box) invite(session, who string) string {
	t := m.c.t
	t.Helper()
	out := m.mustCLI(session, "invite", who)
	if !strings.Contains(out, "confirm it with your passkey") {
		t.Fatalf("%s: the invitation of %s does not wait for the passkey:\n%s", m.name, who, out)
	}
	return m.approveActs(out)
}

// approveActs approves, with the user's passkey, the act a command the user typed opened the signing
// page for, whose address the command's output out gives, and returns what the page says once it is
// done. A command the user types puts no card on the page (D-482, a request the user's message did not
// make is put to the user as a question whose safe answer is the easier one).
func (m *box) approveActs(out string) string {
	t := m.c.t
	t.Helper()
	if m.passkey == nil {
		t.Fatalf("%s's user has no passkey to approve with", m.name)
	}
	var signURL string
	for _, line := range strings.Split(out, "\n") {
		if l := strings.TrimSpace(line); strings.HasPrefix(l, "https://sign.") && strings.Contains(l, "record=") {
			signURL = l
		}
	}
	u, err := url.Parse(signURL)
	if signURL == "" || err != nil {
		t.Fatalf("%s: the command gave no signing page's address:\n%s", m.name, out)
	}
	frag, _ := url.ParseQuery(u.Fragment)
	raw, err := base64.RawURLEncoding.DecodeString(frag.Get("record"))
	if err != nil {
		t.Fatalf("%s: the signing page's address carries no record: %s", m.name, signURL)
	}
	var rec ActApproval
	_ = json.Unmarshal(raw, &rec)
	h := rec.Hash()
	a := m.passkey.assert(t, h[:])
	var done struct {
		actResult
		Error string `json:"error"`
	}
	m.mustPost("/identity/passkey/signed", passkeySigned{Credential: boxCredential, AuthenticatorData: a.AuthenticatorData,
		ClientDataJSON: a.ClientDataJSON, Signature: a.Signature}, &done)
	if done.Status != "act" {
		t.Fatalf("%s: the passkey's approval answered %+v", m.name, done)
	}
	return done.Done
}

// mustCLI is cli that fails the test when the command fails.
func (m *box) mustCLI(session string, args ...string) string {
	m.c.t.Helper()
	out, err := m.cli(session, args...)
	if err != nil {
		m.c.t.Fatalf("%s: cogmer %s: %v\n%s", m.name, strings.Join(args, " "), err, out)
	}
	return out
}

// drive runs the driver, which makes a request the daemon's page makes, or writes a file.
func (m *box) drive(act, arg string, stdin []byte) (string, error) {
	if stdin == nil {
		stdin = []byte{}
	}
	out, errOut, err := m.exec(nil, stdin, "/containerdriver", act, arg)
	if err != nil {
		return out, fmt.Errorf("%v: %s", err, strings.TrimSpace(errOut))
	}
	return out, nil
}

// post makes a request of a page, with body as JSON, and decodes the reply into out.
func (m *box) post(path string, body, out any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	reply, err := m.drive("post", path, raw)
	if err != nil {
		return fmt.Errorf("%s %s: %w", m.name, path, err)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal([]byte(reply), out)
}

func (m *box) mustPost(path string, body, out any) {
	m.c.t.Helper()
	if err := m.post(path, body, out); err != nil {
		m.c.t.Fatal(err)
	}
}

// --- what a session is given, and what the view shows ---

// viewEvent is a turn as the room view serves it.
type viewEvent struct {
	PeerID    string `json:"peerId"`
	Signer    string `json:"signer"`
	MachineID string `json:"machineId"`
	EventType string `json:"eventType"`
	Content   string `json:"content"`
	// Marked says why a turn does not count, empty for one that counts.
	Marked string `json:"marked"`
}

// view is the room's turns as the browser view on this machine shows them.
func (m *box) view(room string) []viewEvent {
	m.c.t.Helper()
	raw, err := m.drive("get", "/events?room="+room, nil)
	if err != nil {
		m.c.t.Fatalf("%s: reading the view of %s: %v", m.name, room, err)
	}
	var out struct {
		Events []viewEvent `json:"events"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		m.c.t.Fatalf("%s: the view of %s did not read: %v", m.name, room, err)
	}
	return out.Events
}

func (m *box) viewHas(room, text string) bool {
	for _, e := range m.view(room) {
		if e.Content == text {
			return true
		}
	}
	return false
}

// injectedTurnSeen is a turn as the injected block gives it to a session.
type injectedTurnSeen struct {
	Speaker  string `json:"speaker"`
	Label    string `json:"label"`
	PeerName string `json:"peerName"`
	Verified bool   `json:"verified"`
	// VouchedAs is the name and the way in of a colleague accepted through a chain of the room's
	// guests (D-470, a room accepts the people its verified members verified).
	VouchedAs *struct {
		Name string `json:"name"`
		By   string `json:"by"`
		How  string `json:"how"`
	} `json:"vouchedAs"`
	YourUser bool `json:"yourUser"`
	Machine  *struct {
		Name string `json:"name"`
	} `json:"machine"`
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// injectedTurns reads the turns out of what a prompt hook gave its session.
func injectedTurns(block string) []injectedTurnSeen {
	i := strings.Index(block, `{"turns":`)
	if i < 0 {
		return nil
	}
	var out struct {
		Turns []injectedTurnSeen `json:"turns"`
	}
	if err := json.NewDecoder(strings.NewReader(block[i:])).Decode(&out); err != nil {
		return nil
	}
	return out.Turns
}

func findTurn(block, text string) (injectedTurnSeen, bool) {
	for _, tr := range injectedTurns(block) {
		if tr.Text == text {
			return tr, true
		}
	}
	return injectedTurnSeen{}, false
}

// turn runs one turn of a session as Claude Code would: the prompt hook, then the
// transcript the host writes, holding the user's prompt and the hook's output, then
// the stop hook with the assistant's reply. It returns what the prompt hook gave the
// session, which is what the model would read.
func (m *box) turn(sessionID, prompt, reply string) string {
	t := m.c.t
	t.Helper()
	m.mu.Lock()
	s, ok := m.sessions[sessionID]
	if !ok {
		s = &boxSession{id: sessionID, transcript: "/h/transcripts/" + sessionID + ".jsonl"}
		m.sessions[sessionID] = s
	}
	m.mu.Unlock()
	promptID := randomHex(8)
	payload, _ := json.Marshal(map[string]any{
		"session_id": sessionID, "prompt": prompt, "prompt_id": promptID, "cwd": "/h",
		"transcript_path": s.transcript, "hook_event_name": "UserPromptSubmit",
	})
	given, errOut, err := m.exec(nil, payload, "/cogmer", "hook", "prompt")
	if err != nil || strings.Contains(errOut, "daemon unreachable") {
		t.Fatalf("%s: the prompt hook failed: %v %s", m.name, err, errOut)
	}
	user, _ := json.Marshal(map[string]any{
		"type": "user", "promptSource": "typed", "isSidechain": false, "sessionId": sessionID,
		"promptId": promptID, "message": map[string]any{"role": "user", "content": prompt},
	})
	s.lines = append(s.lines, string(user))
	if strings.TrimSpace(given) != "" {
		att, _ := json.Marshal(map[string]any{"type": "attachment", "attachment": map[string]any{
			"type": "hook_success", "hookName": "UserPromptSubmit", "hookEvent": "UserPromptSubmit",
			"content": strings.TrimSpace(given)}})
		s.lines = append(s.lines, string(att))
	}
	if _, err := m.drive("write", s.transcript, []byte(strings.Join(s.lines, "\n")+"\n")); err != nil {
		t.Fatalf("%s: writing the transcript: %v", m.name, err)
	}
	stop, _ := json.Marshal(map[string]any{
		"session_id": sessionID, "prompt_id": promptID, "transcript_path": s.transcript, "cwd": "/h",
		"last_assistant_message": reply, "hook_event_name": "Stop",
	})
	if _, errOut, err := m.exec(nil, stop, "/cogmer", "hook", "stop"); err != nil || strings.Contains(errOut, "daemon unreachable") {
		t.Fatalf("%s: the stop hook failed: %v %s", m.name, err, errOut)
	}
	return given
}

// eventually polls cond until it holds or the time is up, and then fails with what
// cond last said.
func eventually(t *testing.T, within time.Duration, what string, cond func() (bool, string)) {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		ok, why := cond()
		if ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s did not happen within %s: %s", what, within, why)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// --- acts a person does ---

var invitationLinkLine = regexp.MustCompile(`https://sign\.\S+/i#[A-Za-z0-9_-]+`)

// signingPageLine is the signing page's address, with the record the passkey is asked to sign, as a
// command prints it.
var signingPageLine = regexp.MustCompile(`https://sign\.\S+/sign/#\S+`)

// inviteByLink runs the invite command from session for a name no colleague has, as the user typing
// it, and signs the invitation the signing page the command names shows, with the user's passkey, as
// the user does there, returning the link the page the user comes back to shows (D-499, making an
// invitation link takes the user's passkey, which signs the room the link invites to).
func (m *box) inviteByLink(session, who string) string {
	t := m.c.t
	t.Helper()
	out := m.mustCLI(session, "invite", who)
	page := signingPageLine.FindString(out)
	if page == "" || invitationLinkLine.MatchString(out) {
		t.Fatalf("%s's invitation of %s names no signing page, or a link before the passkey's tap:\n%s", m.name, who, out)
	}
	var done actResult
	m.mustPost("/identity/passkey/signed", signedFromURL(t, m.passkey, page), &done)
	if !invitationLinkLine.MatchString(done.Link) {
		t.Fatalf("%s's passkey's tap on the invitation of %s gave %+v", m.name, who, done)
	}
	return done.Link
}

// pairBoxes has the users of a and b become verified colleagues the one way there is, an
// invitation link and its reply (D-451, a colleague is verified only by an invitation link and
// its reply): a's user invites b's to a room of its own, made in a session for the purpose, b's
// user confirms the invitation with their passkey on its page, and a's user confirms the reply,
// whose room's offer then reaches b's machine.
// aCallsB is what a's user calls b's, and b's user then calls a's bCallsA.
func pairBoxes(t *testing.T, a, b *box, aCallsB, bCallsA string) {
	t.Helper()
	session := "pairing-" + aCallsB
	a.createRoom(session)
	invitation := a.inviteByLink(session, aCallsB)
	var res linkResult
	b.confirmLink(t, invitation, linkKindInvitation, &res)
	if res.Error != "" || res.Reply == "" {
		t.Fatalf("%s's confirmation of the invitation gave %+v", b.name, res)
	}
	var added linkResult
	a.confirmLink(t, res.Reply, linkKindReply, &added)
	if added.Error != "" || added.Added != aCallsB {
		t.Fatalf("%s's confirmation of the reply gave %+v", a.name, added)
	}
	p, _, err := parseLink(invitation)
	if err != nil {
		t.Fatal(err)
	}
	inviter, _, _ := parsePairing(p.Peer)
	b.mustCLI("renaming-"+bCallsA, "rename", inviter, bCallsA)
	// The reply's confirmation sends the room's offer once. A hosted machine's chain carries its
	// operator's certificates only once its daemon has read the file hostBox writes, and until then
	// neither machine connects to the other, so the offer is sent again until it arrives, as the
	// user would invite again.
	eventually(t, 90*time.Second, a.name+"'s offer reaching "+b.name, func() (bool, string) {
		out, err := a.cli(session, "invite", aCallsB)
		if err != nil {
			return false, err.Error()
		}
		return strings.Contains(out, "Told them"), out
	})
}

// confirmLink has m's user confirm link on its page, as a browser does: the page reaches m through
// its domain's relay, m says what to ask and gives a challenge, and the user's passkey signs the
// confirmation (D-404, an invitation link and its reply verify two colleagues over a channel they
// trust). The machine's answer is decoded into out.
func (m *box) confirmLink(t *testing.T, link, kind string, out *linkResult) {
	t.Helper()
	if m.passkey == nil {
		t.Fatalf("%s's user has no passkey to confirm a link with", m.name)
	}
	machine := machineKeyOn(t, m)
	pub, err := PublicFromPeerID(machine)
	if err != nil {
		t.Fatalf("%s names its machine by %q: %v", m.name, machine, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	// A machine that just made its user registers its key with the relay again, so the page, as a
	// browser would on reloading, tries again for a while before it gives up.
	var ws *websocket.Conn
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(time.Second) {
		ws, _, err = websocket.Dial(ctx, m.c.relayDialURL(m.passkey.domain, relayKey(pub), relayProtoNoise), dialOptions())
		if err == nil || time.Now().After(deadline) {
			break
		}
	}
	if err != nil {
		t.Fatalf("dialing %s through the relay: %v", m.name, err)
	}
	page := openPageSession(t, ctx, ws, pub)
	open, _ := json.Marshal(linkOpenLine{Credential: boxCredential, Link: link})
	page.line("link " + string(open))
	status, body := page.reply()
	var ask linkOpenAnswer
	if status != "200" || json.Unmarshal(body, &ask) != nil || ask.Challenge == "" || ask.Ask.Refused != "" {
		t.Fatalf("%s answered the link's page %s %s", m.name, status, body)
	}
	conf := newLinkConfirm(kind, linkFragment(link), ask.Challenge)
	h := conf.Hash()
	signed := m.passkey.assert(t, h[:])
	conf.Assertion = &signed
	line, _ := json.Marshal(conf)
	page.line(string(line))
	status, body = page.reply()
	if status != "200" || json.Unmarshal(body, out) != nil {
		t.Fatalf("%s answered the confirmation %s %s", m.name, status, body)
	}
}

// boxCredential is the credential of the passkey each machine's user makes on its identity page.
const boxCredential = "Y3JlZA"

// createUser makes the machine's user identity on the identity page with a passkey, the
// software authenticator standing in for the browser and the signing page: the page makes
// the passkey, and the passkey signs the first certificate. It returns the user's
// identifier.
func (m *box) createUser(display, machineName string) string {
	m.c.t.Helper()
	return m.createUserWith(newSoftPasskey(m.c.t), display, machineName)
}

// createUserWith is createUser with the passkey p, which may belong to a domain of its own.
func (m *box) createUserWith(p *softPasskey, display, machineName string) string {
	m.c.t.Helper()
	return m.createUserAs(p, createRequest{DisplayName: display, MachineName: machineName})
}

// createUserAs is createUserWith for the identity page's request req, which says where the
// first machine runs as well as the names.
func (m *box) createUserAs(p *softPasskey, req createRequest) string {
	t := m.c.t
	t.Helper()
	m.passkey = p
	var start passkeyPage
	m.mustPost("/identity/passkey/create", req, &start)
	if start.Error != "" {
		t.Fatalf("%s: the identity page made no passkey: %s", m.name, start.Error)
	}
	spki, err := x509.MarshalPKIXPublicKey(&p.key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	_ = spki
	var res identityResult
	m.mustPost("/identity/passkey/created", createdBy(t, p, boxCredential, start), &res)
	if res.Error != "" || res.User == "" {
		t.Fatalf("%s: the identity page made no user: %s", m.name, res.Error)
	}
	return res.User
}

// addBoxMachine adds fresh, a machine with no user identity, to the user of existing with the
// user's passkey alone (D-398, a machine is added with the user's passkey alone): fresh's page sends
// the user to the signing page, the passkey signs where fresh runs, and fresh asks existing, which the
// browser remembers, to add it. name is what the user calls fresh.
func addBoxMachine(t *testing.T, existing, fresh *box, name string) {
	t.Helper()
	addBoxMachineWith(t, existing, fresh, name, createRequest{})
}

// addBoxMachineWith is addBoxMachine with custody as the user's answer to where fresh runs.
func addBoxMachineWith(t *testing.T, existing, fresh *box, name string, custody createRequest) {
	t.Helper()
	if existing.passkey == nil {
		t.Fatalf("%s's user has no passkey to add %s with", existing.name, fresh.name)
	}
	var st identityState
	existing.mustPost("/identity/state", struct{}{}, &st)
	self := ""
	for _, m := range st.Machines {
		if m.Self {
			self = m.Machine
		}
	}
	req := custody
	req.DisplayName, req.MachineName = "ignored", name
	var start passkeyPage
	fresh.mustPost("/identity/passkey/create", req, &start)
	if start.Error != "" || len(start.Templates) != 1 {
		t.Fatalf("%s: the page did not send the user to the signing page: %+v", fresh.name, start)
	}
	raw, _ := json.Marshal(start.Templates[0])
	var c MachineCustody
	_ = json.Unmarshal(raw, &c)
	h := c.Hash()
	a := existing.passkey.assert(t, h[:])
	var res identityResult
	eventually(t, 60*time.Second, fresh.name+" added by "+existing.name, func() (bool, string) {
		res = identityResult{}
		if err := fresh.post("/identity/passkey/joined", joinedRequest{
			passkeySigned: passkeySigned{Credential: "Y3JlZA", AuthenticatorData: a.AuthenticatorData, ClientDataJSON: a.ClientDataJSON, Signature: a.Signature},
			User:          existing.passkey.ID(t), Machines: []string{self}}, &res); err != nil {
			return false, err.Error()
		}
		return res.Status == "joined", res.Status + " " + res.Error
	})
	fresh.passkey = existing.passkey
}

var createdLine = regexp.MustCompile(`(?m)^created (\S+)`)

// createRoom makes a room from session, and returns its name.
func (m *box) createRoom(session string) string {
	m.c.t.Helper()
	out := m.mustCLI(session, "create")
	match := createdLine.FindStringSubmatch(out)
	if match == nil {
		m.c.t.Fatalf("%s: create printed no room:\n%s", m.name, out)
	}
	return match[1]
}

// --- scenarios ---

// room is two users, each with a session in one room.
type sharedRoom struct {
	name         string
	alice, bob   *box
	aliceS, bobS string
}

// pairedRoom starts alice and bob on img, makes their user identities when withUsers,
// pairs them, and has alice create a room, invite bob, and bob join it.
func pairedRoom(t *testing.T, c *cluster, img string, withUsers bool) *sharedRoom {
	t.Helper()
	r := &sharedRoom{alice: c.start("alice", img), bob: c.start("bob", img), aliceS: "session-alice-1", bobS: "session-bob-1"}
	if withUsers {
		r.alice.createUser("Alice", "alice-laptop")
		r.bob.createUser("Bob", "bob-desktop")
	}
	pairBoxes(t, r.alice, r.bob, "bob", "alice")
	r.name = r.alice.createRoom(r.aliceS)
	out := r.alice.invite(r.aliceS, "bob")
	if !strings.Contains(out, "Told them") {
		t.Fatalf("alice's invitation did not reach bob:\n%s", out)
	}
	out = r.bob.mustCLI(r.bobS, "join", r.name)
	if !strings.Contains(out, "joined "+r.name) {
		t.Fatalf("bob did not join %s:\n%s", r.name, out)
	}
	return r
}

// handOver has from say text in its session, waits until to's view holds it, and
// returns what to's session is given at its next prompt.
func handOver(t *testing.T, roomName string, from *box, fromS string, to *box, toS, text string) string {
	t.Helper()
	from.turn(fromS, text, "noted: "+text)
	eventually(t, 60*time.Second, "the turn "+text+" reaching "+to.name, func() (bool, string) {
		return to.viewHas(roomName, text), "not in the view"
	})
	return to.turn(toS, "what is new from "+from.name+"?", "nothing to add")
}

func mustSee(t *testing.T, who, block, text string) injectedTurnSeen {
	t.Helper()
	tr, ok := findTurn(block, text)
	if !ok {
		t.Fatalf("%s's next prompt was not given %q; it was given:\n%s", who, text, block)
	}
	return tr
}

// TestContainerWorkTurnCrossesAPartitionAndACrash runs this tree's binary: two users pair and
// share a room, bob's machine is taken off the network while alice speaks, then killed and started
// again on the same state, and alice's turns reach bob's session once each is over.
func TestContainerWorkTurnCrossesAPartitionAndACrash(t *testing.T) {
	c := newCluster(t)
	img := harnessImage(t, imageWork)
	r := pairedRoom(t, c, img, true)

	r.bob.disconnect()
	r.alice.turn(r.aliceS, "alice says this while bob is cut off", "noted")
	time.Sleep(3 * time.Second)
	if r.bob.viewHas(r.name, "alice says this while bob is cut off") {
		t.Fatal("a turn reached bob while his machine was off the network")
	}
	r.bob.connect()
	eventually(t, 60*time.Second, "the turn reaching bob once the network is back", func() (bool, string) {
		return r.bob.viewHas(r.name, "alice says this while bob is cut off"), "not in bob's view"
	})
	mustSee(t, "bob", r.bob.turn(r.bobS, "anything new?", "no"), "alice says this while bob is cut off")

	r.bob.kill()
	r.alice.turn(r.aliceS, "alice says this while bob is down", "noted")
	r.bob.restart(img)
	got := handOver(t, r.name, r.alice, r.aliceS, r.bob, r.bobS, "alice says this after bob is back")
	mustSee(t, "bob", got, "alice says this while bob is down")
	mustSee(t, "bob", got, "alice says this after bob is back")
}

// TestContainerUsersMachineAddedWithThePasskeySharesTheRoom runs this tree's binary: two
// users make their identities in the identity page, pair, and share a room, and bob
// adds a second machine with his passkey. A turn from bob's second machine
// reaches alice as bob's, and reaches bob's first machine marked as bob's own (D-232,
// a user's own turn from another session is injected as a report marked as the user's).
func TestContainerUsersMachineAddedWithThePasskeySharesTheRoom(t *testing.T) {
	c := newCluster(t)
	r := pairedRoom(t, c, harnessImage(t, imageWork), true)

	got := handOver(t, r.name, r.alice, r.aliceS, r.bob, r.bobS, "alice says the parser is done")
	mustSee(t, "bob", got, "alice says the parser is done")

	laptop := c.start("bob-laptop", harnessImage(t, imageWork))
	addBoxMachine(t, r.bob, laptop, "bob-laptop")
	laptopS := "session-bob-2"
	out := laptop.mustCLI(laptopS, "join", r.name)
	if !strings.Contains(out, "joined "+r.name) {
		t.Fatalf("bob's laptop did not join %s by name:\n%s", r.name, out)
	}

	laptop.turn(laptopS, "bob on the laptop says the deploy is green", "noted")
	for _, to := range []struct {
		m *box
		s string
	}{{r.alice, r.aliceS}, {r.bob, r.bobS}} {
		eventually(t, 60*time.Second, "the laptop's turn reaching "+to.m.name, func() (bool, string) {
			return to.m.viewHas(r.name, "bob on the laptop says the deploy is green"), "not in the view"
		})
	}
	got = r.alice.turn(r.aliceS, "anything from bob?", "no")
	tr := mustSee(t, "alice", got, "bob on the laptop says the deploy is green")
	if tr.Label != "bob" || !tr.Verified || tr.YourUser {
		t.Fatalf("alice was given the laptop's turn labeled %q, verified %v, as her own %v", tr.Label, tr.Verified, tr.YourUser)
	}
	if tr.Machine == nil || tr.Machine.Name != "bob-laptop" {
		t.Fatalf("alice was given the laptop's turn with machine %+v", tr.Machine)
	}
	got = r.bob.turn(r.bobS, "what did I do on the laptop?", "deployed")
	tr = mustSee(t, "bob", got, "bob on the laptop says the deploy is green")
	if !tr.YourUser || tr.Label != "you" {
		t.Fatalf("bob's desktop was given his laptop's turn labeled %q, as his own %v", tr.Label, tr.YourUser)
	}

	got = handOver(t, r.name, r.alice, r.aliceS, laptop, laptopS, "alice says welcome, laptop")
	mustSee(t, "bob's laptop", got, "alice says welcome, laptop")
}

// TestContainerUsersOfTwoDomainsShareARoom runs this tree's binary: alice is a user of one
// domain and bob of another, as a user of cogmer.ai and a user of an operator's own service
// are, and the two pair, share a room and are each given the other's turns as verified (D-368,
// a user's identifier names the domain their passkey belongs to). A machine checks bob's
// records against bob's domain, so a check fixed to one domain fails here.
func TestContainerUsersOfTwoDomainsShareARoom(t *testing.T) {
	c := newCluster(t)
	img := harnessImage(t, imageWork)
	r := &sharedRoom{alice: c.start("alice", img), bob: c.startWith("bob", img, "COGMER_DOMAIN="+otherDomain),
		aliceS: "session-alice-1", bobS: "session-bob-1"}
	alice := r.alice.createUser("Alice", "alice-laptop")
	p := newSoftPasskey(t)
	p.domain, p.rpID, p.origin = otherDomain, otherDomain, signBase(otherDomain)
	bob := r.bob.createUserWith(p, "Bob", "bob-desktop")
	if !strings.HasSuffix(alice, "@"+testDomain) || !strings.HasSuffix(bob, "@"+otherDomain) {
		t.Fatalf("the users are %s and %s, not one of each domain", alice, bob)
	}
	pairBoxes(t, r.alice, r.bob, "bob", "alice")
	r.name = r.alice.createRoom(r.aliceS)
	if out := r.alice.invite(r.aliceS, "bob"); !strings.Contains(out, "Told them") {
		t.Fatalf("alice's invitation did not reach bob:\n%s", out)
	}
	if out := r.bob.mustCLI(r.bobS, "join", r.name); !strings.Contains(out, "joined "+r.name) {
		t.Fatalf("bob did not join %s:\n%s", r.name, out)
	}
	got := handOver(t, r.name, r.alice, r.aliceS, r.bob, r.bobS, "alice says the parser is done")
	if tr := mustSee(t, "bob", got, "alice says the parser is done"); !tr.Verified {
		t.Fatalf("bob was given alice's turn as unverified")
	}
	got = handOver(t, r.name, r.bob, r.bobS, r.alice, r.aliceS, "bob says the tests pass")
	if tr := mustSee(t, "alice", got, "bob says the tests pass"); tr.Label != "bob" || !tr.Verified {
		t.Fatalf("alice was given bob's turn labeled %q, verified %v", tr.Label, tr.Verified)
	}
}

// TestContainerWorkATurnOnAColleaguesQuietMachineIsNotStranded runs this tree's binary:
// bob writes on his laptop and then on his desktop, so alice's machine polls only the
// desktop and sets the laptop aside. The desktop goes off the network, and alice's
// machine is cut off while bob writes on the laptop, so the laptop's nudge does not reach
// her. Once alice is back, the turn reaches her with nothing more written, by the nudge
// sent again or by her machine polling the laptop while the desktop does not answer
// (D-306, a machine nudges the machines it shares a room with when it writes an event).
//
// It is skipped while a user's second machine reaches colleagues only through the first:
// in this arrangement alice's machine never polls the laptop, so the laptop's turn waits
// on the desktop with or without nudges (the item in docs/open.md on a user's second
// machine in a room).
func TestContainerWorkATurnOnAColleaguesQuietMachineIsNotStranded(t *testing.T) {
	t.Skip("a user's second machine reaches colleagues only through the first; see docs/open.md")
	c := newCluster(t)
	img := harnessImage(t, imageWork)
	r := pairedRoom(t, c, img, true)
	laptop := c.start("bob-laptop", img)
	addBoxMachine(t, r.bob, laptop, "bob-laptop")
	laptopS := "session-bob-2"
	if out := laptop.mustCLI(laptopS, "join", r.name); !strings.Contains(out, "joined "+r.name) {
		t.Fatalf("bob's laptop did not join %s:\n%s", r.name, out)
	}

	laptop.turn(laptopS, "bob on the laptop first", "noted")
	eventually(t, 60*time.Second, "the laptop's first turn reaching alice", func() (bool, string) {
		return r.alice.viewHas(r.name, "bob on the laptop first"), "not in alice's view"
	})
	handOver(t, r.name, r.bob, r.bobS, r.alice, r.aliceS, "bob on the desktop last")

	r.bob.disconnect()
	r.alice.disconnect()
	laptop.turn(laptopS, "bob on the laptop while alice is cut off", "noted")
	time.Sleep(3 * time.Second)
	if r.alice.viewHas(r.name, "bob on the laptop while alice is cut off") {
		t.Fatal("the turn reached alice while her machine was off the network")
	}
	r.alice.connect()
	eventually(t, 90*time.Second, "the laptop's turn reaching alice with bob's desktop off the network", func() (bool, string) {
		return r.alice.viewHas(r.name, "bob on the laptop while alice is cut off"), "not in alice's view"
	})
}

// TestContainerWorkANudgeBringsATurnBeforeTheNextSlowPoll runs this tree's binary on two
// machines: alice's machine sends nothing for 45 seconds, so bob's polls of it slow to
// every 20, and a turn alice then writes reaches bob within 3 seconds, by the nudge her
// machine sends when it writes (D-306, a machine nudges the machines it shares a room
// with when it writes an event).
func TestContainerWorkANudgeBringsATurnBeforeTheNextSlowPoll(t *testing.T) {
	c := newCluster(t)
	r := pairedRoom(t, c, harnessImage(t, imageWork), true)
	handOver(t, r.name, r.alice, r.aliceS, r.bob, r.bobS, "alice says this before the quiet")
	time.Sleep(45 * time.Second)
	r.alice.turn(r.aliceS, "alice says this after the quiet", "noted")
	eventually(t, 3*time.Second, "alice's turn reaching bob after the quiet", func() (bool, string) {
		return r.bob.viewHas(r.name, "alice says this after the quiet"), "not in bob's view"
	})
}
