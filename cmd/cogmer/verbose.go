package main

// The verbose log, which `cogmer relay -verbose` and a daemon whose environment sets
// COGMER_VERBOSE write on a staging domain, and which both refuse for cogmer.ai (D-407, the relay
// and the daemon log verbosely only when told to, and never for cogmer.ai).
//
// A nil *verboseLog logs nothing, so the code that writes a line never checks whether the log is
// on. What a line may carry is decided where it is written: a route and never a query, a header
// or a body, a machine key and never a private key, a signature or a token. printf adds two guards
// of its own, for an error's text, which can quote what its writer never chose: every query in a
// line is replaced by "?<query>", and every email address by a hash of it with its domain.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

// verboseVar turns a daemon's verbose log on when it holds 1, on or true.
const verboseVar = "COGMER_VERBOSE"

// verboseRefused is the domain whose relay and daemons never log verbosely.
const verboseRefused = defaultDomain

// errVerboseRefused is the refusal of the verbose log for cogmer.ai.
var errVerboseRefused = errors.New("the verbose log is for a staging domain, and is refused for " + verboseRefused)

type verboseLog struct {
	component string
	// out receives each line; log.Print when nil.
	out func(line string)
}

// openVerbose returns component's verbose log when on is set, and nil, which logs nothing, when it
// is not. It refuses cogmer.ai, and a domain it is not told, which could be cogmer.ai.
func openVerbose(on bool, component, domain string) (*verboseLog, error) {
	if !on {
		return nil, nil
	}
	switch d := strings.ToLower(strings.Trim(strings.TrimSpace(domain), ".")); {
	case d == "":
		return nil, errors.New("the verbose log needs the domain it logs for, so that it can refuse " + verboseRefused)
	case d == verboseRefused:
		return nil, errVerboseRefused
	}
	return &verboseLog{component: component}, nil
}

// verboseWanted reports whether the environment asks for a daemon's verbose log.
func verboseWanted() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(verboseVar))) {
	case "1", "on", "true", "yes":
		return true
	}
	return false
}

// vlog is the daemon's verbose log, nil unless runDaemon opened it.
var vlog *verboseLog

func (l *verboseLog) printf(format string, args ...any) {
	if l == nil {
		return
	}
	line := "verbose " + l.component + ": " + scrubVerbose(fmt.Sprintf(format, args...))
	if l.out != nil {
		l.out(line)
		return
	}
	log.Print(line)
}

var (
	verboseQuery = regexp.MustCompile(`\?[^\s"'<>]+`)
	verboseEmail = regexp.MustCompile(`[A-Za-z0-9.!#$%&'*+=?^_{|}~-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+`)
)

// scrubVerbose replaces each query in s with "?<query>" and each email address with
// verboseEmailForm's form of it. A user's identifier and a relay address have an address's form
// and are left, since each names a public key at a host.
func scrubVerbose(s string) string {
	s = verboseQuery.ReplaceAllString(s, "?<query>")
	var b strings.Builder
	last := 0
	for _, m := range verboseEmail.FindAllStringIndex(s, -1) {
		b.WriteString(s[last:m[0]])
		last = m[1]
		if strings.HasSuffix(s[:m[0]], p256Prefix) || strings.HasSuffix(s[:m[0]], schemeRelay+"://") {
			b.WriteString(s[m[0]:m[1]])
			continue
		}
		b.WriteString(verboseEmailForm(s[m[0]:m[1]]))
	}
	b.WriteString(s[last:])
	return b.String()
}

// verboseEmailForm is what a line says of an email address: a short hash of it, which tells two
// addresses apart and names neither, and its domain.
func verboseEmailForm(addr string) string {
	addr = strings.ToLower(strings.TrimSpace(addr))
	sum := sha256.Sum256([]byte(addr))
	h := "email:sha256:" + hex.EncodeToString(sum[:6])
	if at := strings.LastIndexByte(addr, '@'); at >= 0 {
		return h + "@" + addr[at+1:]
	}
	return h
}

// verboseErr is an error's whole text for a line, or "none".
func verboseErr(err error) string {
	if err == nil {
		return "none"
	}
	return err.Error()
}

// verboseShortKey is the start of a machine key in base64url, enough to follow one machine
// through the log.
func verboseShortKey(key string) string {
	if len(key) > 12 {
		return key[:12]
	}
	return key
}

type verboseRecorder struct {
	http.ResponseWriter
	status int
}

func (r *verboseRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *verboseRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

// Flush and Unwrap keep a stream flushing, and let a WebSocket upgrade reach the writer beneath.
func (r *verboseRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (r *verboseRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// requests wraps next so that each request it serves is logged with the route it matched, the
// host it named, the address it came from, its status and its time. The route is the pattern the
// server's mux matched, or the path's first segment when none did, because a path below a prefix
// such as /pair/ can carry what a line must not. extra, when set, adds what a component's request
// may name, such as the machine key a relay request names.
func (l *verboseLog) requests(on string, next http.Handler, extra func(*http.Request) string) http.Handler {
	if l == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		began := time.Now()
		rec := &verboseRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		route := r.Pattern
		if route == "" {
			first, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
			route = r.Method + " /" + first
			if strings.Count(r.URL.Path, "/") > 1 {
				route += "/…"
			}
		}
		status := "none"
		if rec.status != 0 {
			status = fmt.Sprint(rec.status)
		}
		more := ""
		if extra != nil {
			if s := extra(r); s != "" {
				more = " " + s
			}
		}
		l.printf("request %s on=%s host=%s from=%s status=%s took=%s%s", route, on, r.Host, r.RemoteAddr,
			status, time.Since(began).Round(time.Millisecond), more)
	})
}

// connState is an http.Server's ConnState that logs each connection's open and close with its
// remote address, and nil when l is off.
func (l *verboseLog) connState(on string) func(net.Conn, http.ConnState) {
	if l == nil {
		return nil
	}
	return func(c net.Conn, s http.ConnState) {
		from := "a local socket"
		if a := c.RemoteAddr(); a != nil && a.String() != "" && a.String() != "@" {
			from = a.String()
		}
		switch s {
		case http.StateNew:
			l.printf("connection open on=%s from=%s", on, from)
		case http.StateClosed:
			l.printf("connection closed on=%s from=%s", on, from)
		case http.StateHijacked:
			l.printf("connection on=%s from=%s taken over by a WebSocket", on, from)
		}
	}
}
