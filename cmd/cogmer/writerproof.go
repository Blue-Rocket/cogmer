package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// --- the routes that only cogmer's hooks and commands call ---
//
// A Codex session's model runs its shell in a sandbox that may reach the network but cannot write
// cogmer's state directory (B48). That shell can send the daemon any request a page or a command
// sends, and cogmer's own checks decide whether an act happens (D-477, the model may run any cogmer
// command, and cogmer decides whether each act happens). Three routes would let it get past those
// checks, since each takes the caller's word for something only the host knows: the prompt hook's,
// which puts text into the room as the user's own turn and records a command the user typed, the stop
// hook's, which publishes a turn read from a transcript the request names, and the one a command asks
// whether its session's user just typed it, which a command's message check rests on (D-479, an act
// that starts or widens the user's own sharing, or changes a name they give, completes only when their
// own message in its turn names it). Each therefore requires a proof that its caller can write the
// state directory, which a hook and a command running as the user can give and a sandboxed shell
// cannot (D-510, a Codex command in the sandbox is run by the daemon, and the routes only hooks and
// commands call require a proof that the caller can write the state directory).
//
// The proof is a file the caller writes in the state directory's proofs folder, named by a random
// value it sends in a header, holding the hash of the request's route and body. The daemon reads it,
// removes it, and serves the request only when the hash matches. A shell that can read the folder and
// sees a proof appear can send only the request the proof was made for, to the route it was made for,
// which the daemon then serves once.

const (
	writerProofHeader = "X-Cogmer-Writer"
	writerProofDir    = "proofs"
	// writerProofTTL is how long an unused proof is kept: its request follows it at once.
	writerProofTTL = time.Minute
	// maxProvedBody bounds the body of a request to a proved route, which may hold a long prompt.
	maxProvedBody = 64 << 20
)

// provedRoutes are the local routes that require a writer's proof.
var provedRoutes = map[string]bool{"/hook/prompt": true, "/hook/stop": true, "/act/typed": true, "/act/typed-args": true}

var writerProofName = regexp.MustCompile(`^[0-9a-f]{32}$`)

// proofHash is what a proof holds for a request to route with body.
func proofHash(route string, body []byte) string {
	h := sha256.New()
	h.Write([]byte("POST " + route + "\n"))
	h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}

// writeProof writes a proof for a request to route with body in the state directory at home and
// returns its name.
func writeProof(home, route string, body []byte) (string, error) {
	dir := filepath.Join(home, writerProofDir)
	if err := ensureDir(home); err != nil {
		return "", err
	}
	if err := ensureDir(dir); err != nil {
		return "", err
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	name := hex.EncodeToString(b[:])
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	_, werr := f.WriteString(proofHash(route, body))
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = os.Remove(filepath.Join(dir, name))
		return "", werr
	}
	return name, nil
}

// removeProof removes a proof its request never used.
func removeProof(home, name string) {
	if writerProofName.MatchString(name) {
		_ = os.Remove(filepath.Join(home, writerProofDir, name))
	}
}

var errNoWriterProof = errors.New("no proof that the caller can write cogmer's state directory")

// checkProof spends the proof named name for a request to route with body, from the state directory
// at home.
func checkProof(home, name, route string, body []byte) error {
	if !writerProofName.MatchString(name) {
		return errNoWriterProof
	}
	dir := filepath.Join(home, writerProofDir)
	path := filepath.Join(dir, name)
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || !ownedByThisAccount(fi) {
		return errNoWriterProof
	}
	got, err := os.ReadFile(path)
	_ = os.Remove(path)
	sweepProofs(dir)
	if err != nil {
		return errNoWriterProof
	}
	if strings.TrimSpace(string(got)) != proofHash(route, body) {
		return errNoWriterProof
	}
	return nil
}

// sweepProofs removes proofs older than writerProofTTL, left by requests that never arrived.
func sweepProofs(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > writerProofTTL {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// guardWriter wraps a route that only cogmer's hooks and commands call, and serves it only with a
// writer's proof for the request's body.
func (d *Daemon) guardWriter(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, maxProvedBody+1))
		if err != nil || len(body) > maxProvedBody {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if err := checkProof(d.homeDirectory(), r.Header.Get(writerProofHeader), r.URL.Path, body); err != nil {
			http.Error(w, "this route takes requests only from cogmer's own hooks and commands", http.StatusForbidden)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		next(w, r)
	}
}

// ownedByThisAccount reports whether a proof's file belongs to the account the daemon runs as. On
// Windows, where the owner cannot be read from the file's information, the state directory's own
// permissions are what keep another account from writing a proof there.
func ownedByThisAccount(fi os.FileInfo) bool {
	uid, ok := fileOwner(fi)
	if !ok {
		return runtime.GOOS == "windows"
	}
	return uid == os.Getuid()
}
