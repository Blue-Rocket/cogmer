package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Who reaches a hosted daemon is decided by the directory its socket is in (D-325), so the
// daemon refuses a directory any other account could enter, one whose group could put a
// socket of its own in the daemon's place, and one another account owns.
func TestTheSocketDirectoryKeepsOtherAccountsOut(t *testing.T) {
	const self, other = 1001, 1002
	for _, tc := range []struct {
		perm os.FileMode
		uid  int
		ok   bool
	}{
		{0o700, self, true},
		{0o750, self, true},
		{0o710, self, true},
		{0o755, self, false},
		{0o751, self, false},
		{0o701, self, false},
		{0o770, self, false},
		{0o730, self, false},
		{0o777, self, false},
		{0o700, other, false},
		{0o750, other, false},
		{0o700, 0, false},
	} {
		err := socketDirModeError("/run/cogmer/alice", tc.perm, tc.uid, self)
		if (err == nil) != tc.ok {
			t.Errorf("mode %04o owned by %d: error %v, want ok=%v", tc.perm, tc.uid, err, tc.ok)
		}
	}
}

// The same check, read from a real directory's mode and owner.
func TestARealSocketDirectoryIsCheckedByItsModeAndOwner(t *testing.T) {
	if !modesMeanSomething() {
		t.Skip("Windows has no mode bits, and refuses the socket")
	}
	dir := t.TempDir()
	for perm, ok := range map[os.FileMode]bool{0o700: true, 0o750: true, 0o755: false, 0o770: false} {
		if err := os.Chmod(dir, perm); err != nil {
			t.Fatal(err)
		}
		if err := checkSocketDir(dir); (err == nil) != ok {
			t.Errorf("mode %04o: error %v, want ok=%v", perm, err, ok)
		}
	}
	if err := checkSocketDir(filepath.Join(dir, "missing")); err == nil {
		t.Error("a missing directory was accepted; the daemon would make one nobody chose the group of")
	}
}

// A path longer than the kernel holds is refused with its length, where bind would say only
// "invalid argument".
func TestASocketPathTooLongIsRefusedWithItsLength(t *testing.T) {
	path := "/" + strings.Repeat("d", maxSocketPath) + "/daemon.sock"
	if _, _, err := listenLocalSocket(path); err == nil || !strings.Contains(err.Error(), "bytes long") {
		t.Errorf("a path of %d bytes: %v", len(path), err)
	}
}

// Reaching the socket proves nothing about who is connecting, since the proxy only relays
// bytes to it (D-325). So the socket answers whether the daemon is up and nothing of the
// user's: no room, no identity, no route that changes something, whatever a request carries.
// The page's session at /session gives nothing before the page signs in inside it, which
// TestAnUnauthenticatedHostedSessionGetsNothing checks.
func TestTheSocketGivesAConnectionNothingOfTheUsers(t *testing.T) {
	d, room := testDaemon(t)
	h := d.SocketHandler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/healthz answered %d", rec.Code)
	}
	var health map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &health); err != nil {
		t.Fatal(err)
	}
	for k := range health {
		if k != "ok" && k != "version" {
			t.Errorf("/healthz on the socket carries %q, which says something about the user", k)
		}
	}

	for _, path := range []string{
		"/", "/room/" + room.RoomName, "/events?room=" + room.RoomID, "/export?room=" + room.RoomID,
		"/stream", "/rooms", "/rooms/stream", "/peers", "/self", "/image/x", "/identity",
		"/hook/prompt", "/hook/stop", "/cloud/take", "/view/link", "/pair/new", "/offer/send",
		"/room/guests", "/verify/start", "/verify/confirm", "/identity/state",
		"/machines/cloud/add", "/machines/remove", "/machines/newkey",
		"/identity/passkey/create", "/identity/passkey/created", "/identity/passkey/signed",
		"/machines/newkey/passkey", "/identity/notice/dismiss", "/identity/passkey/recover", "/identity/passkey/identified",
		"/identity/move/start", "/identity/move/finish", "/identity/move/afresh",
		"/sync", "/blob",
	} {
		for _, method := range []string{"GET", "POST"} {
			req := httptest.NewRequest(method, path, strings.NewReader("{}"))
			req.Header.Set(localGuardHeader, localGuardValue)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusServiceUnavailable {
				t.Errorf("%s %s on the socket answered %d, want %d: %s",
					method, path, rec.Code, http.StatusServiceUnavailable, rec.Body)
			}
		}
	}
}

// unixClient sends every request to the socket at path, whatever the URL names.
func unixClient(path string) *http.Client {
	return &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", path)
		},
	}}
}

// A daemon given a socket answers its health there and refuses the page, with the socket
// closed to every account but its own and the directory's group, and listens on no loopback
// port for its page and local API. A second daemon given the same socket leaves it to the
// first.
func TestADaemonGivenASocketServesThereAndNotOnLoopback(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary and runs the daemon")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the socket is refused on Windows")
	}
	t.Parallel()
	dir := t.TempDir()
	bin := buildVersion(t, dir, "0.0.1")
	// A socket's path is limited to about 104 bytes, which a test's temporary directory can
	// pass, so the socket's directory is a short one of its own.
	sockDir, err := os.MkdirTemp("", "cgs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(sockDir) })
	if err := os.Chmod(sockDir, 0o750); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(sockDir, "daemon.sock")
	hooks := freeAddr(t)
	env := append(os.Environ(),
		"COGMER_HOME="+filepath.Join(dir, "home"), "COGMER_SOCKET="+sock,
		"COGMER_ADDR="+hooks, "COGMER_PEER_ADDR="+freeAddr(t),
		"COGMER_TAILCAT=off", "COGMER_PREFLIGHT=off", "COGMER_PEERS=")

	daemon := exec.Command(bin, "daemon")
	daemon.Env = env
	if err := daemon.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = daemon.Process.Kill(); _ = daemon.Wait() }()

	c := unixClient(sock)
	deadline := time.Now().Add(20 * time.Second)
	for {
		resp, err := c.Get("http://alice.hosted.example/healthz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("/healthz on the socket answered %d", resp.StatusCode)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no daemon answered on %s within 20s: %v", sock, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	resp, err := c.Get("http://alice.hosted.example/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("the page on the socket answered %d, want %d until the page reaches the daemon end to end",
			resp.StatusCode, http.StatusServiceUnavailable)
	}

	if conn, err := net.DialTimeout("tcp", hooks, time.Second); err == nil {
		conn.Close()
		t.Errorf("something listens on %s, the loopback address for hooks and the page, while the socket is on", hooks)
	}

	fi, err := os.Stat(sock)
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got&0o007 != 0 {
		t.Errorf("the socket has mode %04o, open to other accounts", got)
	}
	di, err := os.Stat(sockDir)
	if err != nil {
		t.Fatal(err)
	}
	if got := di.Mode().Perm(); got != 0o750 {
		t.Errorf("the socket's directory has mode %04o after the daemon started, want 0750", got)
	}

	second := exec.Command(bin, "daemon")
	second.Env = env
	out, err := second.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "already serving "+sock) {
		t.Errorf("a second daemon on the same socket should leave it to the first: %v\n%s", err, out)
	}
}

// A daemon refuses to serve in a directory every account can enter, and serves nothing.
func TestADaemonRefusesASocketDirectoryOtherAccountsCanEnter(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary and runs the daemon")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the socket is refused on Windows")
	}
	t.Parallel()
	dir := t.TempDir()
	bin := buildVersion(t, dir, "0.0.1")
	sockDir, err := os.MkdirTemp("", "cgs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(sockDir) })
	if err := os.Chmod(sockDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(sockDir, "daemon.sock")
	daemon := exec.Command(bin, "daemon")
	daemon.Env = append(os.Environ(),
		"COGMER_HOME="+filepath.Join(dir, "home"), "COGMER_SOCKET="+sock,
		"COGMER_ADDR="+freeAddr(t), "COGMER_PEER_ADDR="+freeAddr(t),
		"COGMER_TAILCAT=off", "COGMER_PREFLIGHT=off", "COGMER_PEERS=")
	type result struct {
		out []byte
		err error
	}
	done := make(chan result, 1)
	go func() { out, err := daemon.CombinedOutput(); done <- result{out, err} }()
	select {
	case r := <-done:
		if !strings.Contains(string(r.out), "lets every account on the machine reach the daemon") {
			t.Errorf("the daemon did not say why it refused the directory (%v):\n%s", r.err, r.out)
		}
	case <-time.After(20 * time.Second):
		_ = daemon.Process.Kill()
		t.Fatal("the daemon kept running with its socket in a directory every account can enter")
	}
	if _, err := os.Lstat(sock); err == nil {
		t.Error("the daemon made its socket in a directory every account can enter")
	}
}

// The command socket gives a connection the user's own authority, so only the user's account
// may enter the directory it is in (D-327): not the proxy's group, and no other account.
func TestTheCommandSocketDirectoryAdmitsOnlyItsAccount(t *testing.T) {
	const self, other = 1001, 1002
	for _, tc := range []struct {
		perm os.FileMode
		uid  int
		ok   bool
	}{
		{0o700, self, true},
		{0o750, self, false},
		{0o710, self, false},
		{0o701, self, false},
		{0o755, self, false},
		{0o700, other, false},
		{0o700, 0, false},
	} {
		err := accountDirModeError("/var/lib/cogmer/alice", tc.perm, tc.uid, self)
		if (err == nil) != tc.ok {
			t.Errorf("mode %04o owned by %d: error %v, want ok=%v", tc.perm, tc.uid, err, tc.ok)
		}
	}
}

// A hosted daemon listens on no loopback port, so a command run on its server as the user's
// account reaches it through the command socket in the state directory (D-327), which serves
// the user's routes where the proxy's socket serves none. A command reaches only that socket
// while the state directory holds it, even after the daemon stops, and never whatever answers
// on the loopback address of a server many accounts share.
func TestACommandReachesAHostedDaemonThroughItsAccountsSocket(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary and runs the daemon")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the socket is refused on Windows")
	}
	t.Parallel()
	dir := t.TempDir()
	bin := buildVersion(t, dir, "0.0.1")
	short := func(prefix string, perm os.FileMode) string {
		d, err := os.MkdirTemp("", prefix)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(d) })
		if err := os.Chmod(d, perm); err != nil {
			t.Fatal(err)
		}
		return d
	}
	sock := filepath.Join(short("cgs", 0o750), "daemon.sock")
	home := short("cgh", 0o700)
	commands := filepath.Join(home, commandSocketName)

	// Something else answers as a daemon on the loopback address a command would otherwise
	// try, as another account's daemon could on a shared server.
	decoy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer decoy.Close()
	go func() {
		_ = http.Serve(decoy, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]any{"ok": true, "peerId": "someone-else", "version": "9.9.9"})
		}))
	}()
	hooks := decoy.Addr().String()
	env := append(os.Environ(),
		"COGMER_HOME="+home, "COGMER_SOCKET="+sock,
		"COGMER_ADDR="+hooks, "COGMER_PEER_ADDR="+freeAddr(t),
		"COGMER_TAILCAT=off", "COGMER_PREFLIGHT=off", "COGMER_PEERS=")

	daemon := exec.Command(bin, "daemon")
	daemon.Env = env
	if err := daemon.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = daemon.Process.Kill(); _ = daemon.Wait() }()

	c := unixClient(commands)
	deadline := time.Now().Add(20 * time.Second)
	for {
		resp, err := c.Get("http://" + hooks + "/healthz")
		if err == nil {
			resp.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no daemon answered on %s within 20s: %v", commands, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	fi, err := os.Stat(commands)
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got&0o077 != 0 {
		t.Errorf("the command socket has mode %04o, open to other accounts", got)
	}
	// The user's routes are served here, with the loopback listener's guard: the Host a
	// command sends passes, and a write without the header is refused.
	resp, err := c.Get("http://" + hooks + "/peers")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("/peers on the command socket answered %d", resp.StatusCode)
	}
	resp, err = c.Post("http://"+hooks+"/verify/confirm", "text/plain", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("a write with no X-Cogmer on the command socket answered %d, want %d", resp.StatusCode, http.StatusForbidden)
	}

	health := func() string {
		cmd := exec.Command(bin, "health")
		cmd.Env = append(env, "COGMER_HOST=claude")
		out, _ := cmd.CombinedOutput()
		return string(out)
	}
	if out := health(); !strings.Contains(out, "daemon  0.0.1") {
		t.Errorf("a command did not reach the hosted daemon through the command socket:\n%s", out)
	}

	if err := daemon.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	_ = daemon.Wait()
	if _, err := os.Lstat(commands); err != nil {
		t.Fatalf("the daemon removed its command socket when it stopped: %v", err)
	}
	if out := health(); !strings.Contains(out, "daemon  not running") {
		t.Errorf("with the hosted daemon stopped, a command reached something else:\n%s", out)
	}
}
