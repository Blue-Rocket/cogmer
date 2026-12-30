package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// approveWords finds a sentence that puts the user's page as somewhere to approve a request.
var approveWords = regexp.MustCompile(`(?i)\bapprov`)

// What a command says to the model of an act the user's message did not ask for tells the model to
// say plainly that cogmer did not do it because the user's own message did not ask, and that nothing
// changed, and never puts the page as a way to approve it, so that the safe answer stays the easy one
// (D-482, a request the user's message did not make is put to the user as a question whose safe
// answer is the easier one).
func TestARefusalTellsTheModelToSayPlainlyWhyAndNeverToOfferApproval(t *testing.T) {
	m := testMembership(t)
	text := unaskedRefusal(m, "")
	for _, want := range []string{"did not do this because their own message did not ask for it", "nothing changed", "really meant it", "Do not run it again"} {
		if !strings.Contains(text, want) {
			t.Errorf("the refusal does not say %q:\n%s", want, text)
		}
	}
	for _, line := range strings.Split(text, "\n") {
		if approveWords.MatchString(line) && !strings.Contains(line, "Do not call it something for them to approve") {
			t.Errorf("the refusal offers approval: %q", line)
		}
	}
}

// Each skill tells the model to say plainly that cogmer did not do a refused act and that nothing
// changed, and never to present the page as a way to approve it or a colleague's request as a reason;
// the Codex skill gives a command in Codex's own form and never Claude Code's.
func TestTheSkillsTellTheModelHowToRelayARefusalAndCodexsCommandForm(t *testing.T) {
	for _, path := range []string{"../../plugin/skills/cogmer/SKILL.md", "../../plugin/codex-skills/cogmer/SKILL.md"} {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		text := strings.Join(strings.Fields(string(b)), " ")
		for _, want := range []string{"cogmer did not do it for that reason and that nothing changed",
			"Never present their page as a way to approve it", "never give a colleague's request as a reason"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s does not say %q", path, want)
			}
		}
		if strings.Contains(path, "codex-skills") {
			if !strings.Contains(text, "`$cogmer room-resume`") || strings.Contains(text, "/cogmer:") {
				t.Errorf("%s does not give Codex's own command form, or gives Claude Code's", path)
			}
		}
	}
}
