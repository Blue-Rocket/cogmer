package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// localTestServer serves d's local routes and points this process's commands at it.
func localTestServer(t *testing.T, d *Daemon) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(d.LocalRoutes())
	t.Cleanup(srv.Close)
	t.Setenv("COGMER_ADDR", strings.TrimPrefix(srv.URL, "http://"))
	return srv
}

// forge sends body to path as a program that can reach the daemon but cannot write the state
// directory would: with the header every local caller sends, and no proof.
func forge(t *testing.T, srv *httptest.Server, path string, body any, headers map[string]string) int {
	t.Helper()
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, srv.URL+path, bytes.NewReader(raw))
	req.Header.Set(localGuardHeader, localGuardValue)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

// A program that can reach the daemon but cannot write the state directory, as the model's shell in
// Codex's sandbox with the network allowed, cannot tell the daemon that the user typed a command, put
// text into the room as the user's turn, publish a turn from a transcript it names, or take the user's
// typed command for an act, since each of those routes requires a proof that its caller can write the
// state directory (D-510). Before, the header alone let it record `/cogmer:room-resume` as typed by
// the user, which a resume then rested on.
func TestTheRoutesOnlyHooksAndCommandsCallRefuseACallerThatCannotWriteTheStateDirectory(t *testing.T) {
	d, _ := testDaemon(t)
	srv := localTestServer(t, d)
	sid := "forged-session"

	resume := promptReq{SessionID: sid, PromptID: "p1", Prompt: "/cogmer:room-resume"}
	if code := forge(t, srv, "/hook/prompt", resume, nil); code != http.StatusForbidden {
		t.Errorf("a prompt with no proof got %d, want 403", code)
	}
	if got := d.typedArgs(typedArgsRequest{Session: sid}); got["typed"] != false {
		t.Errorf("a prompt with no proof recorded a typed command: %v", got)
	}
	for path, body := range map[string]any{
		"/hook/stop":      stopReq{SessionID: sid, TranscriptPath: "/tmp/forged.jsonl", LastAssistantMessage: "x"},
		"/act/typed":      typedRequest{Session: sid, Act: actResume},
		"/act/typed-args": typedArgsRequest{Session: sid},
	} {
		if code := forge(t, srv, path, body, nil); code != http.StatusForbidden {
			t.Errorf("%s with no proof got %d, want 403", path, code)
		}
	}

	// A proof made for another request does not carry this one, and is spent by the attempt.
	other, _ := json.Marshal(promptReq{SessionID: sid, PromptID: "p0", Prompt: "hello"})
	name, err := writeProof(homeDir(), "/hook/prompt", other)
	if err != nil {
		t.Fatal(err)
	}
	if code := forge(t, srv, "/hook/prompt", resume, map[string]string{writerProofHeader: name}); code != http.StatusForbidden {
		t.Errorf("a prompt carrying another request's proof got %d, want 403", code)
	}
	if _, err := os.Stat(filepath.Join(homeDir(), writerProofDir, name)); err == nil {
		t.Error("a proof that failed its check was left to be tried again")
	}
	// A proof made for this body on another route does not carry it: a shell that saw the prompt
	// hook's proof appear cannot spend it on the stop hook's route first.
	same, _ := json.Marshal(resume)
	if name, err = writeProof(homeDir(), "/hook/prompt", same); err != nil {
		t.Fatal(err)
	}
	if code := forge(t, srv, "/hook/stop", resume, map[string]string{writerProofHeader: name}); code != http.StatusForbidden {
		t.Errorf("the prompt hook's proof spent on the stop hook's route got %d, want 403", code)
	}
	// A name that leaves the proofs folder is refused before anything is read.
	if code := forge(t, srv, "/hook/prompt", resume, map[string]string{writerProofHeader: "../identity.json"}); code != http.StatusForbidden {
		t.Errorf("a proof named outside the proofs folder got %d, want 403", code)
	}

	// The hook, which can write the state directory, is served, and leaves no proof behind.
	raw, _ := json.Marshal(resume)
	resp, err := localPost(localClient(0), srv.URL+"/hook/prompt", raw)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the hook's own prompt got %d", resp.StatusCode)
	}
	if got := d.typedArgs(typedArgsRequest{Session: sid}); got["typed"] != true {
		t.Errorf("the hook's own prompt recorded no typed command: %v", got)
	}
	if entries, _ := os.ReadDir(filepath.Join(homeDir(), writerProofDir)); len(entries) != 0 {
		t.Errorf("a spent proof was left in the state directory: %v", entries)
	}
}

// A typed command's shell line carries no argument, and the program takes the arguments the user typed
// from what the prompt hook handed the daemon, as text no shell read: a link holding `;`, `$( )` and
// backticks reaches the command as one argument, and only the command the user typed takes it (D-511,
// a typed command's arguments reach the program from what its prompt hook heard, and never through a
// shell).
func TestATypedCommandTakesItsArgumentsAsTypedAndNoShellReadsThem(t *testing.T) {
	d, _ := testDaemon(t)
	localTestServer(t, d)
	sid := "typed-session"
	t.Setenv("COGMER_HOST", "claude")
	t.Setenv("CLAUDE_CODE_SESSION_ID", sid)

	link := "https://example.com/i#x;touch${HOME}/pwned$(id)`id`"
	raw, _ := json.Marshal(promptReq{SessionID: sid, PromptID: "p1", Prompt: "/cogmer:room-join " + link + " --show-only"})
	resp, err := localPost(localClient(0), "http://"+addr()+"/hook/prompt", raw)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	args, ok := typedArgsFor(sessionID(), "join")
	if !ok || len(args) != 2 || args[0] != link || args[1] != "--show-only" {
		t.Errorf("the join command took %q (%v), want the link as typed and --show-only", args, ok)
	}
	if _, ok := typedArgsFor(sessionID(), "create"); ok {
		t.Error("a command the user did not type took the typed command's arguments")
	}
	if _, ok := typedArgsFor("another-session", "join"); ok {
		t.Error("another session took this session's typed command")
	}
}

// What a skill passes on standard input reaches the command one argument to a line, as written.
func TestStdinArgumentsAreOneToALineAsWritten(t *testing.T) {
	got := stdinArgs(strings.NewReader("\nAlice Smith\r\n  x;rm -rf $(pwd)  \n\n--show-only\n"))
	want := []string{"Alice Smith", "x;rm -rf $(pwd)", "--show-only"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("read %q, want %q", got, want)
	}
}

// No plugin command or skill, in either host, puts what the user typed into a shell line: Claude
// Code substitutes $ARGUMENTS into the line before a shell reads it, so a link a colleague sent could
// run as a command. Every command that takes arguments takes them as typed, through the program.
func TestNoPluginCommandOrSkillPutsWhatTheUserTypedInAShellLine(t *testing.T) {
	files, _ := filepath.Glob("../../plugin/commands/*.md")
	skills, _ := filepath.Glob("../../plugin/*skills/*/SKILL.md")
	if len(files) == 0 || len(skills) < 2 {
		t.Fatalf("found %d commands and %d skills", len(files), len(skills))
	}
	argument := regexp.MustCompile(`\$(ARGUMENTS|[0-9])\b|\$\{?ARGUMENTS`)
	line := regexp.MustCompile("(?m)cli\\.sh\" ([a-z-]+)(?: ([^`\n]*))?`?$")
	for _, f := range append(files, skills...) {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		text := string(b)
		if argument.MatchString(text) {
			t.Errorf("%s puts what the user typed into its text", filepath.Base(f))
		}
		name := strings.TrimSuffix(filepath.Base(f), ".md")
		if !strings.Contains(text, "argument-hint:") {
			continue
		}
		for _, m := range line.FindAllStringSubmatch(text, -1) {
			if a := strings.TrimSpace(m[2]); !strings.HasPrefix(a, typedArgsFlag) && !strings.HasPrefix(a, stdinArgsFlag) {
				t.Errorf("%s takes arguments but its line %q does not take them as typed", name, m[0])
			}
			found := false
			for _, sub := range typedSubcommands[name] {
				found = found || sub == m[1]
			}
			if !found {
				t.Errorf("%s runs %s, which typedSubcommands does not give it", name, m[1])
			}
		}
	}
}

// proveTestRequest adds to req, when its route requires one, the proof a hook would give that it can
// write the state directory this process names, as cogmer's own hooks and commands do.
func proveTestRequest(req *http.Request) { proveTestRequestIn(homeDir(), req) }

// proveTestRequestIn is proveTestRequest for a daemon whose state directory is home.
func proveTestRequestIn(home string, req *http.Request) {
	if !provedRoutes[req.URL.Path] {
		return
	}
	body, err := io.ReadAll(req.Body)
	if err != nil {
		panic(err)
	}
	name, err := writeProof(home, req.URL.Path, body)
	if err != nil {
		panic(err)
	}
	req.Header.Set(writerProofHeader, name)
	req.Body = io.NopCloser(bytes.NewReader(body))
}
