package main

import (
	"crypto/sha256"
	"encoding/hex"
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
	// Typed is whether the prompt hook heard the session's user type this command, which alone the
	// tap that makes the identity may approve (D-479).
	Typed bool `json:"typed,omitempty"`
	// Finished is when the command ran or failed, after which the identity page shows what it did
	// only for pendingShownAfter, so that a later visit to the page does not show it as news.
	Finished time.Time `json:"finished,omitempty"`
}

// pendingShownAfter is how long the identity page goes on showing what a kept command did once it ran:
// long enough for the user who made the identity to read it on the page they made it from.
const pendingShownAfter = 10 * time.Minute

// digest names the kept command as the page shows it and the tap approves it.
func (p *pendingCommand) digest() string {
	h := sha256.Sum256([]byte(strings.Join(append([]string{p.Asked.UTC().Format(time.RFC3339Nano), p.Intent.Op, p.Intent.Host, p.Intent.Session}, p.Intent.Args...), "\x00")))
	return hex.EncodeToString(h[:16])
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
	kept := pendingCommand{Intent: in, Asked: time.Now().UTC(), Typed: d.sessionTyped(in)}
	if err := d.savePendingCommand(kept); err != nil {
		writeJSON(w, taskIntentResponse{Error: err.Error()})
		return
	}
	d.notify()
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
	// A join sent with an invitation link is not run: the tap that signed for the identity accepted the
	// invitation, and the session that sent it joins the room once the colleague lets the user in
	// (D-466, a session whose user sent the join with an invitation before being let in joins the room once let in), which running it now would put before the reply.
	// A machine added to an identity that exists made no first run, so nothing accepted the
	// invitation: the page links to the invitation's page, where the passkey accepts it.
	if l, frag, ok := p.invitation(); ok {
		if firstRunAccepted(d.id, frag) {
			_ = os.Remove(d.pendingCommandPath())
			log.Printf("identity: the join typed with an invitation link before the identity existed waits for the let-in rather than running now")
		} else {
			_, _, claimed := parsePairing(l.Peer)
			from := firstNonEmpty(claimed, "your colleague")
			p.Intent.Done = fmt.Sprintf("Accept the invitation to %s from %s on its page, with your passkey. It gives you the reply to send back to %s, and once %s lets you in, the session where you sent the command joins %s at your next message there.",
				l.RoomName, from, from, from, l.RoomName)
			p.Finished = time.Now().UTC()
			if err := d.savePendingCommand(*p); err != nil {
				log.Printf("identity: what the join typed with an invitation link waits for was not kept for the page: %v", err)
			}
		}
		d.notify()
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
	p.Finished = time.Now().UTC()
	if err := d.savePendingCommand(*p); err != nil {
		log.Printf("identity: what the %s printed was not kept for the page: %v", in.Op, err)
	}
	d.notify()
}

// invitation is the invitation link a kept join was sent with, read, with its fragment, when the
// join holds one.
func (p *pendingCommand) invitation() (linkPayload, string, bool) {
	if p == nil || p.Intent.Op != "join" || len(p.Intent.Args) == 0 || !isLinkArg(p.Intent.Args[0], linkKindInvitation) {
		return linkPayload{}, "", false
	}
	l, frag, err := parseLink(p.Intent.Args[0])
	if err != nil || l.Kind != linkKindInvitation {
		return linkPayload{}, "", false
	}
	return l, frag, true
}

// keptInvitation is the fragment of the invitation link a join kept for the identity was sent with,
// which the page that makes the identity carries to the signing page so that the tap that signs for the
// identity accepts it,
// or "" when no such join is kept or it waited too long.
func (d *Daemon) keptInvitation() string {
	p := d.loadPendingCommand()
	if p == nil || time.Since(p.Asked) > pendingCommandLife {
		return ""
	}
	_, frag, _ := p.invitation()
	return frag
}

// pendingCommandView is the kept command as the identity page shows it. From and Room name the
// invitation a join was sent with, which the page says it carries.
type pendingCommandView struct {
	Command string `json:"command"`
	Done    string `json:"done,omitempty"`
	Failed  string `json:"failed,omitempty"`
	From    string `json:"from,omitempty"`
	Room    string `json:"room,omitempty"`
	// Host is the one line that says where the inviting user's machine runs, from the records the
	// invitation carries, which this machine verifies, and which the page says before the tap that
	// accepts it (D-469, an invitation link says when the inviting user's machine is hosted, and the
	// colleague is told before accepting).
	Host string `json:"host,omitempty"`
	// Link is the invitation's page, for a machine added to an identity that exists, where the
	// passkey accepts the invitation, since no first run did.
	Link string `json:"link,omitempty"`
	// Act is what the tap that makes the identity also approves, in words, which the page says before
	// the tap, since that tap is what lets the command run (D-479).
	Act string `json:"act,omitempty"`
	// Digest names the kept command as shown, which the page sends back when the user makes the passkey.
	Digest string `json:"digest,omitempty"`
}

// pendingView is the kept command for the page, or nil when there is none or it waited too long.
func (d *Daemon) pendingView() *pendingCommandView {
	p := d.loadPendingCommand()
	if p == nil || time.Since(p.Asked) > pendingCommandLife+10*time.Minute || (!p.Finished.IsZero() && time.Since(p.Finished) > pendingShownAfter) {
		return nil
	}
	name := map[string]string{"create": "room-create", "join": "room-join"}[p.Intent.Op]
	// The command is named in the form of the host whose session sent it, not the daemon's, which a
	// session of another host may have started.
	command := "/cogmer:" + name
	if h, ok := hostByName(p.Intent.Host); ok && p.Intent.Host != "" {
		command = h.CommandText(command)
	} else if d.codexLast() {
		command = "$cogmer " + name
	}
	v := &pendingCommandView{Command: strings.TrimSpace(command), Done: p.Intent.Done, Failed: p.Intent.Failed}
	if req, ok := keptAct(p.Intent); ok && p.Typed && !d.id.HasUser() {
		v.Digest = p.digest()
		switch req.Act {
		case actCreate:
			v.Act = "make a new room and put the session where you typed " + v.Command + " in that room"
		case actJoin:
			v.Act = "put the session where you typed " + v.Command + " in the room " + quotedName(req.Operand)
		}
	}
	if l, _, ok := p.invitation(); ok {
		inviter, _, claimed := parsePairing(l.Peer)
		v.From, v.Room = firstNonEmpty(claimed, "your colleague"), l.RoomName
		v.Host, _, _ = d.members.hostLine(inviter, l.Runs, time.Now())
		if page, err := linkPageOpenedBy(d.domain(), p.Intent.Args[0], d.id.PeerID); err == nil && v.Done != "" {
			v.Link = page
		}
	}
	return v
}

// firstRunAccepted reports whether the first run that made id's identity on this machine also accepted
// the invitation whose link's fragment is frag, rather than another one.
func firstRunAccepted(id *Identity, frag string) bool {
	c := id.Chain
	if c == nil || c.Custody == nil || c.Custody.Assertion == nil || c.Custody.Assertion.FirstRun == nil {
		return false
	}
	want := newLinkConfirm(linkKindInvitation, frag, "")
	return c.Custody.Assertion.FirstRun.Accepts == HashString(want.Hash())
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

// keptWords is what the gate says of a command the daemon kept for the identity. A user a colleague
// invited joins with the invitation's join command, whose session joins by itself once they are let in
// (D-466, a session whose user sent the join with an invitation before being let in joins the room once
// let in), so a create's words send such a user there. A create is not run when the tap that signs for
// the identity also accepts a colleague's invitation, since the user came to join that colleague's room
// (dropKeptCreate), so the words say so before the create is dropped, which is the only time this
// session is told anything.
func keptWords(op string) string {
	s := "The page asks for your passkey, and makes one if you have none. Once your identity\n" +
		"is made, this command runs by itself for this session, and the page shows what it did.\n" +
		"Nothing more is typed here.\n"
	if op == "create" {
		s += "\nIf a colleague invited you, you are joining their room rather than making one: paste the\n" +
			"join command from their invitation's page, /cogmer:room-join with the invitation link, into\n" +
			"the session you want in the room. That session joins once they let you in.\n" +
			"If your passkey accepts a colleague's invitation while it makes your identity, this command\n" +
			"makes no room, and the page says how to bring Claude into their room instead.\n"
	}
	return commandText(s)
}

// keptJoinWords is what the gate says of a join sent with an invitation link that the daemon kept for
// the identity: the tap that signs for the identity accepts the invitation, the page then gives the reply,
// and this session joins once the colleague lets the user in (D-466).
func keptJoinWords(in taskIntent) string {
	from := "your colleague"
	if l, _, err := parseLink(in.Args[0]); err == nil {
		// The name a link carries is whatever its maker wrote (D-475, a name in cogmer's own words to
		// a model is written as a quotation).
		_, _, claimed := parsePairing(l.Peer)
		from = nameOrColleague(claimed)
	}
	room := firstNonEmpty(in.RoomName, "the room")
	return commandText(fmt.Sprintf("The page asks for your passkey, and makes one if you have none. The tap that signs for\n"+
		"your identity also accepts the invitation to %s from %s, and the page then gives you the\n"+
		"reply to send back to %s.\n"+
		"When %s lets you in, this session joins %s at your next message here, and your other\n"+
		"sessions stay out of it. Nothing more is typed here. If you close this session before\n"+
		"then, nothing joins: send /cogmer:room-join %s in the session you want.\n", room, from, from, from, room, room))
}

// startWords is what /cogmer:start says on a computer with no identity, after the page opens. start
// sets up without a room, and the page shows each step after the identity (D-432, every way in to
// cogmer on a computer names the room command first). A user a colleague invited makes no room of
// their own: when a session here sent the join command with an invitation, the words name that
// invitation and say the session joins once let in (D-466, a session whose user sent the join with an invitation before being let in joins the room once let in), and
// otherwise they tell an invited user to send nothing here before they name the room command, which a
// session here can send for a user nobody invited.
func startWords(now time.Time) string {
	if waits := waitingJoinsIn(homeDir(), now); len(waits) > 0 {
		var w waitingJoin
		for _, x := range waits {
			if x.Asked.After(w.Asked) {
				w = x
			}
		}
		return commandText(fmt.Sprintf("The page asks for your passkey, and makes one if you have none. The tap that signs for\n"+
			"your identity also accepts the invitation to %s you sent the join command with, and the page\n"+
			"then gives you the reply to send back. Make no room here: the session where you sent the join command joins %s\n"+
			"once you are let in.\n", w.RoomName, w.RoomName))
	}
	return commandText("The page asks for your passkey, and makes one if you have none. It then shows each next step.\n" +
		"If a colleague invited you, make no room here: paste the join command from their invitation's\n" +
		"page into the session you want in the room. Otherwise the first step is making a room, which you\n" +
		"can do in this session: once your identity is made, send /cogmer:room-create here.\n")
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
		if len(in.Args) > 0 && isLinkArg(in.Args[0], linkKindInvitation) {
			fmt.Fprint(w, keptJoinWords(in))
			return
		}
		fmt.Fprint(w, keptWords(in.Op))
		return
	}
	if in.Op == "start" {
		fmt.Fprint(w, startWords(time.Now()))
		return
	}
	fmt.Fprintln(w, "The page asks for your passkey, and makes one if you have none. When it is")
	fmt.Fprintln(w, "done, run this command again.")
}

// keptAct is the act a kept command carries out, as its command asks for it when it runs again for
// the session that typed it.
func keptAct(in taskIntent) (actRequest, bool) {
	h, ok := hostByName(firstNonEmpty(in.Host, "claude"))
	if !ok || in.Session == "" {
		return actRequest{}, false
	}
	req := actRequest{Session: h.SessionID(in.Session)}
	var names []string
	for _, a := range in.Args {
		if a != "--show-only" {
			names = append(names, a)
		}
	}
	switch {
	case in.Op == "create":
		req.Act = actCreate
	// A join names one room, as the command takes it; a link is opened on its own page, which takes
	// the passkey's confirmation itself, and is approved here for nothing.
	case in.Op == "join" && len(names) == 1 && !strings.ContainsAny(names[0], "/@#"):
		req.Act, req.Operand = actJoin, names[0]
	default:
		return actRequest{}, false
	}
	req.clean()
	return req, true
}

// authorizeKeptCommand approves, once and for its session, the command kept for the identity, when it
// is the command the identity page named before the tap that made the identity, since that tap is the
// user's passkey approving it (D-479, an act that starts or widens the user's own sharing, or changes a
// name they give, completes only when their own message in its turn names it). A command kept after the
// page sent the user to the passkey, or changed since, is not approved, and waits as any other.
func (d *Daemon) authorizeKeptCommand(shown *pendingCommand) *actRequest {
	cur := d.loadPendingCommand()
	if shown == nil || cur == nil || !cur.Asked.Equal(shown.Asked) || cur.Intent.Op != shown.Intent.Op ||
		cur.digest() != shown.digest() || !cur.Typed {
		return nil
	}
	req, ok := keptAct(cur.Intent)
	if !ok {
		return nil
	}
	d.putApprovedAct(req)
	return &req
}

// sessionTyped reports whether the prompt hook just heard the session in typing the command kept,
// without taking it.
func (d *Daemon) sessionTyped(in taskIntent) bool {
	h, ok := hostByName(firstNonEmpty(in.Host, "claude"))
	if !ok || in.Session == "" {
		return false
	}
	want := map[string]string{"create": "room-create", "join": "room-join"}[in.Op]
	d.typedMu.Lock()
	defer d.typedMu.Unlock()
	t, ok := d.typed[h.SessionID(in.Session)]
	return ok && want != "" && t.Command == want && time.Since(t.At) <= typedTTL
}

// dropApprovedAct removes an approval whatever became of the run it was made for, so that it
// outlives that run in no case.
func (d *Daemon) dropApprovedAct(req actRequest) {
	d.acts.mu.Lock()
	defer d.acts.mu.Unlock()
	for _, a := range d.acts.acts {
		if !a.Approved.IsZero() && a.Req.key() == req.key() {
			d.acts.drop(a.ID)
			return
		}
	}
}
