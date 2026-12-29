package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

// A command that needs the user's identity, typed on a computer that has none, is kept by the
// daemon and run once the identity is made in the daemon's page, so that the user does not type it
// again (D-394, a command typed on a computer before the identity exists runs once the identity is
// made). A cloud task does the same once its user approves it (D-388).

// pendingCommandFile keeps the command across a restart of the daemon, which making an identity
// does not need but an update between the command and the page could cause.
const pendingCommandFile = "pending-command.json"

// pendingCommandLife is how long a kept command waits for the identity. A command older than this
// is dropped unrun, since a user who makes the identity later may no longer want what they typed.
const pendingCommandLife = time.Hour

// pendingCommand is the command kept, with when it was asked for.
type pendingCommand struct {
	Intent taskIntent `json:"intent"`
	Asked  time.Time  `json:"asked"`
}

func (d *Daemon) pendingCommandPath() string {
	return filepath.Join(d.homeDirectory(), pendingCommandFile)
}

func (d *Daemon) loadPendingCommand() *pendingCommand {
	raw, err := os.ReadFile(d.pendingCommandPath())
	if err != nil {
		return nil
	}
	var p pendingCommand
	if json.Unmarshal(raw, &p) != nil {
		return nil
	}
	return &p
}

func (d *Daemon) savePendingCommand(p pendingCommand) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	tmp := d.pendingCommandPath() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, d.pendingCommandPath())
}

// handlePendingCommand keeps the command a computer with no identity asks to run once the identity
// is made, replacing any command kept before it.
func (d *Daemon) handlePendingCommand(w http.ResponseWriter, r *http.Request) {
	var req taskIntentRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if d.isTask() || d.id.HasUser() {
		writeJSON(w, taskIntentResponse{Error: "this machine is not waiting for its identity"})
		return
	}
	in := req.Intent
	if in.Op != "create" && in.Op != "join" && in.Op != "link" {
		writeJSON(w, taskIntentResponse{Error: "only a create, a join or a link is kept"})
		return
	}
	in.Done, in.Failed, in.Founds = "", "", ""
	if len(in.Room) > maxJoinRoom || strings.IndexFunc(in.Room, unicode.IsControl) >= 0 {
		in.Room = ""
	}
	if err := d.savePendingCommand(pendingCommand{Intent: in, Asked: time.Now().UTC()}); err != nil {
		writeJSON(w, taskIntentResponse{Error: err.Error()})
		return
	}
	writeJSON(w, taskIntentResponse{URL: identityPageURL("")})
}

// completePendingCommand runs, once, the command kept for the identity this machine has just
// made, for the session that typed it, as the user's command would have run, and keeps what it
// printed for the page to show.
func (d *Daemon) completePendingCommand() {
	p := d.loadPendingCommand()
	if p == nil || p.Intent.Done != "" || p.Intent.Failed != "" {
		return
	}
	if time.Since(p.Asked) > pendingCommandLife {
		log.Printf("identity: the %s typed at %s waited more than %s for the identity and was not run", p.Intent.Op, p.Asked.Format(time.RFC3339), pendingCommandLife)
		_ = os.Remove(d.pendingCommandPath())
		return
	}
	in := p.Intent
	env := []string{"COGMER_HOST=" + firstNonEmpty(in.Host, "claude")}
	if h, ok := hostByName(in.Host); ok && h.SessionEnv() != "" && in.Session != "" {
		env = append(env, h.SessionEnv()+"="+in.Session)
	}
	out, err := runTaskCommand(in, env)
	if err != nil {
		p.Intent.Failed = strings.TrimSpace(out)
		if p.Intent.Failed == "" {
			p.Intent.Failed = err.Error()
		}
		log.Printf("identity: the %s typed before the identity existed did not complete: %v: %s", in.Op, err, strings.TrimSpace(out))
	} else {
		p.Intent.Done = strings.TrimSpace(out)
		log.Printf("identity: the %s typed before the identity existed completed", in.Op)
	}
	if err := d.savePendingCommand(*p); err != nil {
		log.Printf("identity: what the %s printed was not kept for the page: %v", in.Op, err)
	}
	d.notify()
}

// pendingCommandView is the kept command as the identity page shows it.
type pendingCommandView struct {
	Command string `json:"command"`
	Done    string `json:"done,omitempty"`
	Failed  string `json:"failed,omitempty"`
}

// pendingView is the kept command for the page, or nil when there is none or it waited too long.
func (d *Daemon) pendingView() *pendingCommandView {
	p := d.loadPendingCommand()
	if p == nil || time.Since(p.Asked) > pendingCommandLife+10*time.Minute {
		return nil
	}
	name := map[string]string{"create": "room-create", "join": "room-join"}[p.Intent.Op]
	return &pendingCommandView{Command: strings.TrimSpace(commandText("/cogmer:" + name)), Done: p.Intent.Done, Failed: p.Intent.Failed}
}

// keepCommandForIdentity is the command's side: it asks the daemon to keep in, with the session
// that typed it, and reports whether the daemon did.
func keepCommandForIdentity(in taskIntent) bool {
	if h, err := currentHost(); err == nil && h != nil {
		in.Host = h.Name()
		if env := h.SessionEnv(); env != "" {
			in.Session = os.Getenv(env)
		}
	}
	if in.Session == "" {
		return false
	}
	var res taskIntentResponse
	if err := postLocalWithin("/identity/pending", taskIntentRequest{Intent: in}, &res, 3*time.Second); err != nil || res.Error != "" {
		return false
	}
	return true
}

// keptWords is what the gate says of a command the daemon kept for the identity. A create is not run
// when the tap that makes the identity also accepts a colleague's invitation, since the user came to
// join that colleague's room (dropKeptCreate), so the words say so before the create is dropped, which is the
// only time this session is told anything.
func keptWords(op string) string {
	s := "The page asks for your passkey, and makes one if you have none. Once your identity\n" +
		"is made, this command runs by itself for this session, and the page shows what it did.\n" +
		"Nothing more is typed here.\n"
	if op == "create" {
		s += "\nIf the tap that makes your identity also accepts a colleague's invitation, no room is\n" +
			"made, since you are joining their room: send them the reply the invitation's page\n" +
			"gives you, and once they let you in, send /cogmer:room-join with their room's name.\n"
	}
	return commandText(s)
}

// dropKeptCreate removes a create kept for the identity, unrun, when the first run that makes the
// identity also accepts a colleague's invitation: the user came to join that colleague's room, and a
// room of their own would put the identity page past the step that shows the reply to send and the
// wait to be let in (D-432, every way in to cogmer on a computer names the room command first). That
// entry makes this an exception to D-394 (a command typed on a computer before the identity exists
// runs once the identity is made), and D-464 (accepting an invitation by link is a pending join) says
// what the user is shown instead. A kept join runs as it would.
func (d *Daemon) dropKeptCreate() {
	p := d.loadPendingCommand()
	if p == nil || p.Intent.Op != "create" || p.Intent.Done != "" || p.Intent.Failed != "" {
		return
	}
	if err := os.Remove(d.pendingCommandPath()); err != nil {
		log.Printf("identity: the create typed before the identity existed was not dropped: %v", err)
		return
	}
	log.Printf("identity: the create typed before the identity existed was not run, since the first run accepted an invitation")
}

// writeIdentityNeededFor is the gate's word on a computer with no identity: the page that makes
// it, and whether the command runs by itself once it is made.
func writeIdentityNeededFor(w io.Writer, in taskIntent) {
	kept := (in.Op == "create" || in.Op == "join" || in.Op == "link") && daemonAlreadyServing(addr()) && keepCommandForIdentity(in)
	if in.Op == "start" {
		// start sets up without a room, so nothing it was asked for is left undone: its words say where setup
		// goes next rather than that nothing was done, which read as a failure beside the page opening.
		fmt.Fprintln(w, "Setup goes on in a page in your browser, where you make your cogmer identity, once,")
		fmt.Fprintln(w, "with a passkey.")
	} else {
		fmt.Fprintln(w, "Nothing was done yet: this needs your cogmer identity, which you make once, with a")
		fmt.Fprintln(w, "passkey, in a page in your browser rather than here.")
	}
	fmt.Fprintln(w)
	openPage(w, "")
	fmt.Fprintln(w)
	if kept {
		fmt.Fprint(w, keptWords(in.Op))
		return
	}
	if in.Op == "start" {
		// start sets up without a room, and the page shows each step after the identity (D-432). The first of
		// them, making a room, is a command a session sends, and this session is one that can, so the
		// words agree with the page's first step rather than say nothing more is typed here.
		fmt.Fprintln(w, "The page asks for your passkey, and makes one if you have none. It then shows")
		fmt.Fprint(w, commandText("each next step. The first is making a room, which you can do in this session: once your\n"+
			"identity is made, send /cogmer:room-create here.\n"))
		return
	}
	fmt.Fprintln(w, "The page asks for your passkey, and makes one if you have none. When it is")
	fmt.Fprintln(w, "done, run this command again.")
}
