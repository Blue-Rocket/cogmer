package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Claude Code loads plugin/commands/*.md identically to skills/<name>/SKILL.md,
// so a command is a model-invocable skill unless its frontmatter says otherwise. The
// model reaches every command through the one cogmer skill instead (D-477, the model may
// run any cogmer command, and cogmer decides whether each act happens), and a command
// file it could invoke would put its name and description in every session's context,
// which §3.1 (first, do no harm) counts as harm by itself. Neither failure is visible
// from inside this repository, because the loading happens in somebody else's program.
//
// The defect this guards is not the files that exist now. It is the command added
// later by somebody who does not know the frontmatter matters, which nothing else would
// catch.
func TestNoCommandIsModelInvocable(t *testing.T) {
	dir := "../../plugin/commands"
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Skipf("plugin commands not readable: %v", err)
	}

	var seen int
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		seen++
		src, rerr := os.ReadFile(filepath.Join(dir, e.Name()))
		if rerr != nil {
			t.Fatalf("%s: %v", e.Name(), rerr)
		}
		front, ok := frontmatter(string(src))
		if !ok {
			t.Errorf("%s has no frontmatter, so it cannot carry disable-model-invocation", e.Name())
			continue
		}
		if !strings.Contains(front, "disable-model-invocation: true") {
			t.Errorf("%s is model-invocable: Claude can run it without anybody asking, and its "+
				"description costs every session context budget. Add "+
				"disable-model-invocation: true to its frontmatter", e.Name())
		}
	}
	if seen == 0 {
		t.Fatal("no command files found; this test would pass no matter what the frontmatter said")
	}
}

// frontmatter returns the text between the opening and closing --- fences.
func frontmatter(src string) (string, bool) {
	if !strings.HasPrefix(src, "---\n") {
		return "", false
	}
	rest := src[len("---\n"):]
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return "", false
	}
	return rest[:end], true
}

// The model reaches every command through one skill in each host, and the command files stay out of
// its reach (D-477, the model may run any cogmer command, and cogmer decides whether each act
// happens): Claude Code loads the one skill in plugin/skills/, whose short description is all a
// session holds of cogmer until the skill is used, and Codex loads the one the Codex manifest names,
// which Codex may use without the user naming it. A second skill would cost every session context
// for nothing, and nothing else would notice one added later, since the loading happens in somebody
// else's program.
func TestEachHostHasOneSkillForCogmer(t *testing.T) {
	root := "../../plugin"
	var skills []string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() == "SKILL.md" {
			skills = append(skills, filepath.ToSlash(p))
		}
		return nil
	})
	want := []string{root + "/codex-skills/cogmer/SKILL.md", root + "/skills/cogmer/SKILL.md"}
	if strings.Join(skills, " ") != strings.Join(want, " ") {
		t.Errorf("the plugin's skills are %v, want %v", skills, want)
	}
	for _, p := range want {
		src, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		front, ok := frontmatter(string(src))
		if !ok || !strings.Contains(front, "name: cogmer") {
			t.Errorf("%s has no frontmatter naming the cogmer skill", p)
			continue
		}
		var desc string
		for _, l := range strings.Split(front, "\n") {
			if strings.HasPrefix(l, "description: ") {
				desc = strings.TrimPrefix(l, "description: ")
			}
		}
		// The description is in every session's context, so it stays one short paragraph, and it names
		// the words cogmer recognizes for acts that name nothing, so that a user can find them.
		if len(desc) == 0 || len(desc) > 400 {
			t.Errorf("%s's description is %d characters, want one short paragraph", p, len(desc))
		}
		for _, words := range []string{"create a room", "resume sharing", "leave the room"} {
			if !strings.Contains(desc, words) {
				t.Errorf("%s's description does not name %q", p, words)
			}
		}
		if strings.Contains(front, "disable-model-invocation") {
			t.Errorf("%s is kept from the model, which is what it is for", p)
		}
	}
	raw, err := os.ReadFile(filepath.Join(root, ".codex-plugin", "plugin.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Skills string `json:"skills"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m.Skills != "./codex-skills/" {
		t.Errorf("the Codex manifest names its skills at %q, want ./codex-skills/", m.Skills)
	}
	policy, err := os.ReadFile(filepath.Join(root, "codex-skills", "cogmer", "agents", "openai.yaml"))
	if err != nil || !strings.Contains(string(policy), "allow_implicit_invocation: true") {
		t.Errorf("Codex may not use the cogmer skill when the user asks in words: %s %v", policy, err)
	}
}

// Every command file is a command the message check knows, so that a user who types one asks for
// its act, and every command the check knows has its file.
func TestEveryCommandFileIsAKnownCommandName(t *testing.T) {
	entries, err := os.ReadDir("../../plugin/commands")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]bool{}
	for _, e := range entries {
		if name, ok := strings.CutSuffix(e.Name(), ".md"); ok {
			files[name] = true
			if !commandNames[name] {
				t.Errorf("the command %s has a file and is not one the message check knows", name)
			}
		}
	}
	for name := range commandNames {
		if !files[name] {
			t.Errorf("the message check knows the command %s, which has no file", name)
		}
	}
}
