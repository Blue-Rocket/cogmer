package main

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// --- the page and the local API on a Unix socket, for a hosted machine (D-325) ---
//
// A hosted server runs a daemon for each of many users, each under an account of its
// own, and every account on a server reaches every loopback port on it. So a hosted
// daemon serves its page and its local API on a Unix socket instead, and listens on
// no loopback port for them. The proxy in front of the hosted machines reaches the
// socket, and no other account can.
//
// Who may connect is decided by the directory the socket is in, not by the daemon
// reading the caller's credentials. The kernel checks search permission on the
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

// localSocketPath is the socket the page and the local API are served on, or "" for
// loopback.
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

// SocketHandler is LocalRoutes as the socket serves them.
//
// The Host check of the loopback listener (D-087) does not apply: a request reaches
// this socket only through the proxy, which chose the socket by the name the request
// was sent to, so a page on another name never reaches it. What a page in the user's
// browser could still do is send a request to the hosted page's name from another
// origin, and the browser then names that origin. So a request whose Origin is not the
// name it was sent to is refused, and one whose Origin is that name is passed on as a
// request with no Origin, which is what guardLocal expects of our own callers.
// guardLocal still requires POST and the header a page from another origin cannot send.
func (d *Daemon) SocketHandler() http.Handler { return originIsHost(d.LocalRoutes()) }

// originIsHost refuses a request whose Origin names another host than the one the
// request was sent to.
func originIsHost(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); origin != "" {
			u, err := url.Parse(origin)
			if err != nil || u.Host == "" || r.Host == "" || !strings.EqualFold(u.Host, r.Host) {
				http.Error(w, "cross-origin request refused", http.StatusForbidden)
				return
			}
			r.Header.Del("Origin")
		}
		next.ServeHTTP(w, r)
	})
}
