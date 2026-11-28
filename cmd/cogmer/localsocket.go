package main

import (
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
// must not read the user's rooms or act as the user: a hosted page's authority is to
// come only from a session the page makes with the daemon itself, end to end through
// the proxy, to the machine's own key and then the user's sign-in. Until that session
// exists the socket answers /healthz, with nothing in it about the user, and refuses
// every other request. It serves none of the routes of LocalRoutes.
//
// Who may connect at all is decided by the directory the socket is in, not by the
// daemon reading the caller's credentials. The kernel checks search permission on the
// directory at connect(), on Linux and on macOS alike, before the daemon sees
// anything, and the daemon needs to know nothing about the proxy's account. The
// operator's packaging makes the directory, owned by the user's account, with the
// proxy's group, mode 0750. The daemon refuses to serve in a directory any other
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
		return fmt.Errorf("the directory for the socket: %w; it is made by the hosting's packaging, owned by this account with the proxy's group and mode 0750", err)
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
	// The group needs write permission on the socket to connect on Linux, and the
	// directory already keeps every other account out.
	if err := os.Chmod(path, 0o660); err != nil {
		l.Close()
		return nil, false, err
	}
	return l, false, nil
}

// socketUnavailable is what the socket answers to every request but /healthz.
const socketUnavailable = "this machine's page is not available here until it reaches the machine end to end"

// SocketHandler is what the socket serves: whether the daemon is up and its version, for
// whatever runs the hosted machines, and a refusal for everything else. A connection to
// the socket has proved nothing, so it is given nothing of the user's.
func (d *Daemon) SocketHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, map[string]any{"ok": true, "version": version})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, socketUnavailable, http.StatusServiceUnavailable)
	})
	return mux
}
