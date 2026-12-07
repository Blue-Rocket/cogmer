package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// --- the socket a hosted machine is reached on (D-325) ---
//
// A hosted server runs a daemon for each of many users, each under an account of its
// own, and every account on a server reaches every loopback port on it. So a hosted
// daemon listens on a Unix socket instead, and on no loopback port for its page and its
// local API. The proxy in front of the hosted machines relays bytes to the socket.
//
// Reaching the socket gives a connection no authority. The proxy is not the user, and
// must not read the user's rooms or act as the user: a hosted page's authority comes
// only from the session the page makes with the daemon itself at /session, end to end
// through the proxy, to the machine's own key and then the user's sign-in (D-345,
// hostedpage.go). Besides that session the socket answers /healthz, with nothing in it
// about the user, and refuses every other request. It serves none of the routes of
// LocalRoutes.
//
// Who may connect at all is decided by the directory the socket is in, not by the
// daemon reading the caller's credentials. The kernel checks search permission on the
// directory at connect(), on Linux and on macOS alike, before the daemon sees
// anything, and the daemon needs to know nothing about the proxy's account. The
// operator's packaging makes the directory, owned by the user's account, with the
// proxy's group, mode 0750 and setgid, so that the socket takes the proxy's group. The daemon refuses to serve in a directory any other
// account could enter, or one the group could write, since a group that can write the
// directory can put a socket of its own in this one's place.
//
// Off by default: a user's own computer serves on loopback, and nothing changes there.

// socketVar names the socket that turns this on.
const socketVar = "COGMER_SOCKET"

// maxSocketPath is the longest socket path every Unix system cogmer runs on accepts.
const maxSocketPath = 103

// localSocketPath is the socket a hosted machine listens on in place of loopback, or ""
// for loopback.
func localSocketPath() string { return strings.TrimSpace(os.Getenv(socketVar)) }

// socketDirModeError says what is wrong with a directory's mode and owner for holding
// the socket, or nil when only its owner, and the group it names, can enter it. uid is
// the directory's owner, and self is this process's account.
func socketDirModeError(dir string, perm os.FileMode, uid, self int) error {
	if uid != self {
		return fmt.Errorf("%s belongs to account %d, not to this daemon's account %d, so whoever owns it decides who reaches the daemon", dir, uid, self)
	}
	if perm&0o007 != 0 {
		return fmt.Errorf("%s has mode %04o, which lets every account on the machine reach the daemon; it must be 0700 or 0750", dir, perm)
	}
	if perm&0o020 != 0 {
		return fmt.Errorf("%s has mode %04o, which lets its group replace the daemon's socket with its own; it must be 0700 or 0750", dir, perm)
	}
	return nil
}

// checkSocketDir reads the directory that holds the socket and refuses one that
// another account could enter, or that is not this account's.
func checkSocketDir(dir string) error {
	fi, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("the directory for the socket: %w; it is made by the hosting's packaging, owned by this account with the proxy's group, setgid and mode 0750", err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	uid, ok := fileOwner(fi)
	if !ok {
		return errors.New("this system cannot say who owns a directory, so a socket cannot be served safely here")
	}
	return socketDirModeError(dir, fi.Mode().Perm(), uid, os.Getuid())
}

// listenLocalSocket listens on the socket at path. served reports that a daemon is
// answering there already, which leaves it to that daemon, as the loopback port does
// (D-177, a busy daemon port is told apart).
func listenLocalSocket(path string) (l net.Listener, served bool, err error) {
	if !filepath.IsAbs(path) {
		return nil, false, fmt.Errorf("%s=%s is not an absolute path", socketVar, path)
	}
	// The kernel holds a socket's path in 108 bytes on Linux and 104 on macOS, and bind
	// says only "invalid argument" for a longer one.
	if len(path) > maxSocketPath {
		return nil, false, fmt.Errorf("%s is %d bytes long, and a socket's path can be at most %d", path, len(path), maxSocketPath)
	}
	if err := checkSocketDir(filepath.Dir(path)); err != nil {
		return nil, false, err
	}
	// The group needs write permission on the socket to connect on Linux, and the
	// directory already keeps every other account out.
	return listenSocketAt(path, 0o660)
}

// listenSocketAt listens on the socket at path, whose directory has been checked, and gives
// the socket mode perm. served reports that a daemon is answering there already.
func listenSocketAt(path string, perm os.FileMode) (l net.Listener, served bool, err error) {
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode().Type() != os.ModeSocket {
			return nil, false, fmt.Errorf("%s exists and is not a socket, so it is left alone", path)
		}
		if c, err := net.DialTimeout("unix", path, 700*time.Millisecond); err == nil {
			c.Close()
			return nil, true, nil
		}
		// A socket nothing answers on is left from a daemon that ended.
		if err := os.Remove(path); err != nil {
			return nil, false, err
		}
	}
	l, err = net.Listen("unix", path)
	if err != nil {
		return nil, false, err
	}
	if err := os.Chmod(path, perm); err != nil {
		l.Close()
		return nil, false, err
	}
	return l, false, nil
}

// socketUnavailable is what the socket answers to every request but /healthz and /session.
const socketUnavailable = "this machine's page is reached only through its session with the machine"

// SocketHandler is what the socket serves: whether the daemon is up and its version, for
// whatever runs the hosted machines, the page's session, and a refusal for everything
// else. A connection to the socket has proved nothing, so it is given nothing of the
// user's until it signs in inside the session.
func (d *Daemon) SocketHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, map[string]any{"ok": true, "version": version})
	})
	mux.HandleFunc("/session", d.handleHostedSession)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, socketUnavailable, http.StatusServiceUnavailable)
	})
	return mux
}

// --- the socket a hosted machine's commands reach it on (D-327) ---
//
// A command on a hosted server, such as an operator's `cogmer status` run as the user's
// account, has no daemon to reach at the loopback address, since a hosted daemon listens
// on none (D-325). So the daemon also listens on commandSocketName in its state directory,
// which only the user's account can enter, and serves there what it serves on loopback on
// a user's own computer. The authority comes from the account: the kernel refuses every
// other account at connect(), as it does for the proxy's socket, and a connection that
// gets through is the account's own, as one to loopback is on a computer of one user.
//
// A command and the hook client dial the socket in place of the loopback address whenever
// the state directory holds one. The daemon leaves the file when it stops, so that a
// command run while it is down finds nothing answering, never whatever else listens on the
// loopback address of a server many accounts share.

// commandSocketName is the socket's name in the state directory.
const commandSocketName = "commands.sock"

// accountDirModeError says what is wrong with a directory's mode and owner for holding the
// command socket, or nil when only its owner can enter it.
func accountDirModeError(dir string, perm os.FileMode, uid, self int) error {
	if uid != self {
		return fmt.Errorf("%s belongs to account %d, not to this daemon's account %d", dir, uid, self)
	}
	if perm&0o077 != 0 {
		return fmt.Errorf("%s has mode %04o, which lets other accounts reach the daemon as its user; it must be 0700", dir, perm)
	}
	return nil
}

// listenCommandSocket listens on the command socket in the state directory, which it
// refuses unless only this account can enter it.
func listenCommandSocket() (net.Listener, error) {
	if err := ensureStateDir(); err != nil {
		return nil, err
	}
	dir := homeDir()
	path := filepath.Join(dir, commandSocketName)
	if len(path) > maxSocketPath {
		return nil, fmt.Errorf("%s is %d bytes long, and a socket's path can be at most %d", path, len(path), maxSocketPath)
	}
	fi, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	uid, ok := fileOwner(fi)
	if !ok {
		return nil, errors.New("this system cannot say who owns a directory, so a socket cannot be served safely here")
	}
	if err := accountDirModeError(dir, fi.Mode().Perm(), uid, os.Getuid()); err != nil {
		return nil, err
	}
	l, served, err := listenSocketAt(path, 0o600)
	if err != nil {
		return nil, err
	}
	if served {
		return nil, fmt.Errorf("another daemon answers on %s", path)
	}
	// Left in place when the daemon stops, so that commands keep reaching for this socket
	// and never fall back to the loopback address.
	if ul, ok := l.(*net.UnixListener); ok {
		ul.SetUnlinkOnClose(false)
	}
	return l, nil
}

// commandSocket is the command socket in the state directory, and whether there is one.
// It never resolves a state directory this build refuses, since a command's request goes
// through it before the command has reached anything that would say why.
func commandSocket() (string, bool) {
	dir := resolvedHomeDir()
	if refusedHome(dir) != nil {
		return "", false
	}
	path := filepath.Join(dir, commandSocketName)
	fi, err := os.Lstat(path)
	return path, err == nil && fi.Mode().Type() == os.ModeSocket
}

// localTransport carries this program's requests to its own daemon. A request to the
// daemon's loopback address goes to the command socket instead when the state directory
// holds one, so that the address in the request, and the Host the daemon checks (D-087),
// are the same either way.
var localTransport http.RoundTripper = newLocalTransport()

func newLocalTransport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	tcp := t.DialContext
	t.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address == addr() {
			if path, ok := commandSocket(); ok {
				return (&net.Dialer{}).DialContext(ctx, "unix", path)
			}
		}
		return tcp(ctx, network, address)
	}
	return t
}

// localClient is an HTTP client for this program's own daemon.
func localClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: localTransport}
}
