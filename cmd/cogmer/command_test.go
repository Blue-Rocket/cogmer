package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestATypedCommandIsReadFromTheFirstLineOfThePrompt(t *testing.T) {
	for _, c := range []struct {
		prompt string
		name   string
		args   string
		ok     bool
	}{
		{"/cogmer:room-create --show-only", "room-create", "--show-only", true},
		{"  /cogmer:self-status  ", "self-status", "", true},
		{"/cogmer:room-join  a-room   --show-only", "room-join", "a-room --show-only", true},
		{"/cogmer:peer-pair abc\nand then this second line", "peer-pair", "abc", true},
		{"/cogmer:", "", "", false},
		{"/cogmer: room-create", "room-create", "", true}, // the first word after the prefix
		{"please run /cogmer:room-create", "", "", false},
		{"/other:thing", "", "", false},
		{"hello", "", "", false},
		{"", "", "", false},
	} {
		got, ok := parseTypedCommand(c.prompt, "/cogmer:")
		if ok != c.ok || got.name != c.name || strings.Join(got.args, " ") != c.args {
			t.Errorf("%q read as %q %q %v, want %q %q %v", c.prompt, got.name, strings.Join(got.args, " "), ok, c.name, c.args, c.ok)
		}
	}
	if _, ok := parseTypedCommand("/cogmer:room-create", ""); ok {
		t.Error("a host with no prefix had a prompt read as a command")
	}
	if got, ok := parseTypedCommand("$cogmer room-join a-room", "$cogmer "); !ok || got.name != "room-join" || strings.Join(got.args, " ") != "a-room" {
		t.Errorf("a Codex command read as %v %v", got, ok)
	}
	for _, not := range []string{"$cogmerx room-join", "$cogmer", "tell $cogmer room-join"} {
		if _, ok := parseTypedCommand(not, "$cogmer "); ok {
			t.Errorf("%q was read as a Codex command", not)
		}
	}
}

// A host that runs its own commands has the prompt of one held back from the room and
// nothing run by the daemon, and the model's account of it is not stored (D-209).
func TestACommandTypedInAnotherHostIsHeldBackFromTheRoomAndNotRun(t *testing.T) {
	for _, c := range []struct {
		host, session, prompt, ordinary string
	}{
		{"", "claude", "/cogmer:room-create", "an ordinary prompt"},
		{"codex", "codex:cx", "$cogmer room-create", "an ordinary prompt"},
	} {
		t.Run(c.session, func(t *testing.T) {
			m := testMembership(t)
			id := testMachine(t)
			room, _ := createTestRoom(m, id.Peer(), false)
			if err := m.BindSession(c.session, room.RoomID); err != nil {
				t.Fatal(err)
			}
			d := &Daemon{id: id, members: m}
			d.versions.lookup = func(Host) string { return "1.0" }
			t.Cleanup(d.closeStores)
			raw := strings.TrimPrefix(c.session, "codex:")
			post := func(endpoint string, payload any) map[string]any {
				t.Helper()
				b, _ := json.Marshal(payload)
				r := httptest.NewRequest(http.MethodPost, endpoint, bytes.NewReader(b))
				r.Header.Set(localGuardHeader, localGuardValue)
				proveTestRequest(r)
				w := httptest.NewRecorder()
				d.LocalRoutes().ServeHTTP(w, r)
				if w.Code != http.StatusOK {
					t.Fatalf("%s: %d %s", endpoint, w.Code, w.Body.String())
				}
				var out map[string]any
				_ = json.Unmarshal(w.Body.Bytes(), &out)
				return out
			}
			turn := func(prompt, id string) promptReq {
				return promptReq{Host: c.host, SessionID: raw, PromptID: id, TurnID: id, Prompt: prompt}
			}
			out := post("/hook/prompt", turn(c.prompt, "cmd-1"))
			if ctx, _ := out["context"].(string); ctx != "" {
				t.Errorf("a command typed in %s was answered by the daemon: %q", c.session, ctx)
			}
			post("/hook/stop", stopReq{Host: c.host, SessionID: raw, PromptID: "cmd-1", TurnID: "cmd-1",
				LastAssistantMessage: "Here is your invitation: SECRET-INVITE", TranscriptPath: "/nonexistent"})
			store, _ := d.storeFor(room.RoomID)
			if events, _ := store.ListRoom(room.RoomID); len(events) != 0 {
				t.Errorf("a command or the account of one became %d turn(s) of the room: %q", len(events), events[0].Content)
			}
			post("/hook/prompt", turn(c.ordinary, "p-2"))
			if events, _ := store.ListRoom(room.RoomID); len(events) != 1 || events[0].Content != c.ordinary {
				t.Errorf("an ordinary prompt was not captured as before: %v", events)
			}
		})
	}
}

// A command file runs cli.sh through bash, so a plugin copied without the execute bit
// still works, and each shell line is allowed by a pattern naming that exact subcommand.
// A line that does not start with the pattern's prefix is not allowed, and a pattern
// wider than its line allows more than the command runs.
func TestCommandFilesRunCliThroughBashAndAllowOnlyTheirOwnSubcommands(t *testing.T) {
	files, _ := filepath.Glob("../../plugin/commands/*.md")
	if len(files) < 10 {
		t.Skip("plugin commands not readable")
	}
	const prefix = `bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" `
	line := regexp.MustCompile("(?m)^!`(.*)`$")
	for _, f := range files {
		src, _ := os.ReadFile(f)
		front, body, ok := splitFrontmatter(string(src))
		if !ok {
			t.Errorf("%s has no frontmatter", f)
			continue
		}
		allowed := map[string]bool{}
		for _, l := range strings.Split(front, "\n") {
			rest, found := strings.CutPrefix(l, "allowed-tools: ")
			if !found {
				continue
			}
			for _, p := range strings.Split(rest, ", ") {
				allowed[p] = true
			}
		}
		lines := line.FindAllStringSubmatch(body, -1)
		if len(lines) == 0 {
			t.Errorf("%s runs no shell line", f)
		}
		used := map[string]bool{}
		for _, m := range lines {
			cmd, ok := strings.CutPrefix(m[1], prefix)
			if !ok {
				t.Errorf("%s runs %q, which does not run cli.sh through bash", f, m[1])
				continue
			}
			sub, _, _ := strings.Cut(cmd, " ")
			pat := "Bash(" + prefix + sub + ":*)"
			used[pat] = true
			if !allowed[pat] {
				t.Errorf("%s runs %q and does not allow %s", f, m[1], pat)
			}
		}
		for p := range allowed {
			if !used[p] {
				t.Errorf("%s allows %s, which none of its lines runs", f, p)
			}
		}
	}
}

// A host that does not run a command's shell lines, such as a Cowork session, shows a
// note in their place, so each command file also gives the model its lines, in order,
// to run with the Bash tool when the output is missing (D-291). The section comes before
// the task, so the model reads it before it reports anything.
func TestEachCommandGivesItsShellLinesToRunWhenTheHostDidNot(t *testing.T) {
	files, _ := filepath.Glob("../../plugin/commands/*.md")
	if len(files) < 10 {
		t.Skip("plugin commands not readable")
	}
	const heading = "## If the output above is missing\n"
	line := regexp.MustCompile("(?m)^!`(.*)`$")
	fenced := regexp.MustCompile("(?m)^```\n(.*)\n```$")
	for _, f := range files {
		src, _ := os.ReadFile(f)
		body := string(src)
		start := strings.Index(body, heading)
		task := strings.Index(body, "## Your task")
		if start < 0 || task < start {
			t.Errorf("%s has no %q section before its task", f, strings.TrimSpace(heading))
			continue
		}
		var want, got []string
		for _, m := range line.FindAllStringSubmatch(body[:start], -1) {
			want = append(want, m[1])
		}
		for _, m := range fenced.FindAllStringSubmatch(body[start:task], -1) {
			got = append(got, m[1])
		}
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("%s gives %q to run when the host did not run %q", f, got, want)
		}
		if line.MatchString(body[start:]) {
			t.Errorf("%s has a shell line after its fallback section", f)
		}
	}
}

// splitFrontmatter splits a command file into its frontmatter and its body.
func splitFrontmatter(s string) (front, body string, ok bool) {
	if !strings.HasPrefix(s, "---\n") {
		return "", "", false
	}
	rest := s[4:]
	i := strings.Index(rest, "\n---\n")
	if i < 0 {
		return "", "", false
	}
	return rest[:i], strings.TrimLeft(rest[i+5:], "\n"), true
}
