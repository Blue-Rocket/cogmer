package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// The person is shown one line when the first install has finished (D-282, the person is shown
// one line when the install finishes and when cogmer needs repair). The installer writes its
// mark, the file install-notice holding the version, and the first hook that runs afterwards
// shows the line and removes the mark, so that it is shown once.

func installNoticePath() string { return filepath.Join(homeDir(), "install-notice") }

// installNoticeText is the line that says a first install has finished and what to run next (D-432).
// On a machine with no identity that is /cogmer:room-create, the first command a new user is told,
// which opens the page where the passkey makes the identity and makes the room for this session once
// the identity exists (D-394, a command typed on a computer before the identity exists runs once the
// identity is made), with /cogmer:start for setting up without a room. On one whose identity exists,
// as when the install script's page made it, /cogmer:start opens the page at the step the user is on.
func installNoticeText(version string, hasUser bool) string {
	name := "cogmer"
	if version != "" {
		name += " " + version
	}
	if hasUser {
		return name + " is installed and set up here. Run /cogmer:start to see your next step."
	}
	return name + " is installed. Run /cogmer:room-create to share this session: it opens a page where your " +
		"passkey makes your identity, and makes the room once it exists. To set up without a room, run /cogmer:start."
}

// userOnFile is whether identity.json names this machine's user and the chain that ties the machine
// to them, as Identity.HasUser does, read without making a key or opening a database, so that a hook
// that runs it changes nothing in the state directory.
func userOnFile() bool {
	raw, err := os.ReadFile(filepath.Join(homeDir(), "identity.json"))
	if err != nil {
		return false
	}
	var id struct {
		User  string          `json:"user"`
		Chain json.RawMessage `json:"chain"`
	}
	return json.Unmarshal(raw, &id) == nil && id.User != "" && len(id.Chain) > 0 && string(id.Chain) != "null"
}

// keepInstallNoticeVar is set by the install script for the `claude -p` session it runs, which
// shows the person no hook's line, so that the mark is left for the first session that does
// (D-425, the install script installs cogmer only through a host's own commands).
const keepInstallNoticeVar = "COGMER_KEEP_INSTALL_NOTICE"

// takeInstallNotice returns the line for a first install that has finished and has not been
// announced, and removes the mark, or "" when there is none or the environment sets
// keepInstallNoticeVar.
func takeInstallNotice() string {
	if os.Getenv(keepInstallNoticeVar) != "" {
		return ""
	}
	raw, err := os.ReadFile(installNoticePath())
	if err != nil {
		return ""
	}
	_ = os.Remove(installNoticePath())
	version := strings.TrimSpace(strings.SplitN(string(raw), "\n", 2)[0])
	return installNoticeText(version, userOnFile())
}

// runNotice is `cogmer notice`, which the session-start hook runs when the installer left its
// mark: it prints the line, once. `cogmer notice --restored`, which the hook runs when `cogmer
// rekey` left its mark, prints the line for a restored machine that waits for its user's passkey,
// at every Claude Code session until the passkey signs. `cogmer notice --plugin`, which the hook runs
// when its plugin is older than the oldest plugin served, prints the line that says so (D-504). The hook shows the line to the person
// alone, waits a second at most for it, and leaves the state directory's migration to the daemon
// and the commands, as a hook does (guardStateDirectory).
func runNotice(args []string) {
	if len(args) == 1 && args[0] == "--plugin" {
		if line := pluginTooOldNotice(); line != "" {
			fmt.Println(line)
		}
		return
	}
	if len(args) == 1 && args[0] == "--restored" {
		if line := restoredNotice(); line != "" {
			fmt.Println(line)
		}
		return
	}
	if line := takeInstallNotice(); line != "" {
		fmt.Println(line)
	}
}

// noticeShower is a host that shows the person a line from a hook, as Claude Code shows a hook's
// systemMessage on the screen (D-282). A host that is not one gets the note for the model alone.
type noticeShower interface {
	// NoticeHookOutput is what a prompt hook writes to its standard output so that the host
	// shows the person notice and gives the model context, when there is any.
	NoticeHookOutput(notice, context string) []byte
}

// NoticeHookOutput is the JSON Claude Code reads a hook's message and context from.
func (claudeHost) NoticeHookOutput(notice, context string) []byte {
	out := map[string]any{"systemMessage": notice}
	if context != "" {
		out["hookSpecificOutput"] = map[string]string{"hookEventName": "UserPromptSubmit", "additionalContext": context}
	}
	b, _ := json.Marshal(out)
	return append(b, '\n')
}

// noticeFor takes the line for a first install that has finished, for a host that shows one,
// and leaves the mark alone for one that does not, so that a later host that does is told.
func noticeFor(host Host) string {
	if _, ok := host.(noticeShower); !ok {
		return ""
	}
	return takeInstallNotice()
}

// promptHookOutput is what a prompt hook writes: the notice and the context in the form the
// host shows and reads when it has a notice to show, and otherwise the context alone.
func promptHookOutput(host Host, notice, context string) []byte {
	if s, ok := host.(noticeShower); ok && notice != "" {
		return s.NoticeHookOutput(notice, context)
	}
	if context != "" {
		return host.PromptHookOutput(context)
	}
	return nil
}
