package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"time"
)

// --- the commands' side of the user identity ---

// identityPageURL is the address of the identity page, at a section of it.
func identityPageURL(section string) string {
	u := "http://" + addr() + "/identity"
	if section != "" {
		u += "#" + section
	}
	return u
}

// needsUserIdentity is the gate a command that needs the user identity passes first,
// such as creating or joining a room. Until the identity exists the command says that
// it is made in the daemon's page, opens the page, and does nothing else, because the phrase is
// shown and typed only there and a person is there only once they have acted (D-230, a
// user identity is made in the daemon's page the first time the user needs one). It
// reports whether the command must stop, and the command then exits 0, as every
// command that cannot proceed does.
func needsUserIdentity(id *Identity) bool {
	return needsUserIdentityFor(id, taskIntent{Op: "start"})
}

// needsUserIdentityFor is needsUserIdentity for a command that a cloud task completes once its
// user approves the task: such a task's command prints the link where the user's passkey approves
// it, and the daemon runs the command once it has (D-388, a command in a cloud task with no
// identity runs once the user approves the task on the link it prints).
func needsUserIdentityFor(id *Identity, in taskIntent) bool {
	if id.HasUser() {
		return false
	}
	if inCloudContainer() {
		askTaskApproval(os.Stdout, in)
		return true
	}
	writeIdentityNeededFor(os.Stdout, in)
	return true
}

func writeIdentityNeeded(w io.Writer) {
	fmt.Fprintln(w, "Nothing was done yet: this needs your cogmer identity, which you make once, with a")
	fmt.Fprintln(w, "passkey, in a page in your browser rather than here.")
	fmt.Fprintln(w)
	openPage(w, "")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "The page asks for your passkey, and makes one if you have none. When it is")
	fmt.Fprintln(w, "done, run this command again.")
}

// commandOpener is how a command opens a page itself; a test sets its own.
var commandOpener = openInBrowser

// openPage opens a section of the daemon's identity page in the browser, or says why it could not.
// When its own attempt fails it asks the daemon to open the page, and gives the address only when the
// daemon could not either. The address holds nothing secret, so it is printed either way.
func openPage(w io.Writer, section string) {
	url := identityPageURL(section)
	if !daemonAlreadyServing(addr()) {
		fmt.Fprint(w, commandText("The cogmer daemon is not running, and the page needs it. It starts with an agent\n"+
			"session, and /cogmer:self-restart starts it without one.\n"))
		return
	}
	err := commandOpener(url)
	if err != nil && askDaemonToOpen(section) {
		err = nil
	}
	if err != nil {
		writePageAddress(w, err, url)
		return
	}
	fmt.Fprintf(w, "Opened the page in your browser:\n  %s\n", url)
}

// runMachines opens the page where the user's machines are added, renamed and
// removed, and where the user recovers (D-231, a user's machines are managed from one
// command that opens the view). A machine with no user identity is shown the page's
// first question instead.
func runMachines() {
	id, err := LoadIdentity()
	if err != nil {
		fmt.Printf("identity: %v\n", err)
		return
	}
	if !id.HasUser() {
		writeIdentityNeeded(os.Stdout)
		return
	}
	fmt.Println("Your machines are managed in a page in your browser, where your passkey adds one")
	fmt.Println("and nothing passes through this session.")
	fmt.Println()
	openPage(os.Stdout, "machines")
}

// writeOwnMachines lists the user's machines for self-status, with whether each can be
// reached from this machine (D-231). Reach comes from the daemon; without one the
// machines are listed from this machine's records with reach unknown.
func writeOwnMachines(w io.Writer, m *Membership, id *Identity) {
	if !id.HasUser() {
		return
	}
	var st identityState
	if err := postLocal("/identity/state", struct{}{}, &st); err != nil || !st.HasUser {
		st.Machines = nil
		for k, c := range m.countingMachines(id.User) {
			st.Machines = append(st.Machines, machineView{Machine: k, Name: c.Name, Self: k == id.PeerID})
		}
		sortMachineViews(st.Machines)
	}
	if len(st.Machines) == 0 {
		return
	}
	fmt.Fprintln(w, "\nYour machines:")
	for _, mv := range st.Machines {
		fmt.Fprintf(w, "  %-20s %s\n", mv.Name, machineReachText(mv))
	}
	fmt.Fprint(w, commandText("Add, rename or remove one with /cogmer:self-machines.\n"))
}

func machineReachText(mv machineView) string {
	switch {
	case mv.Self:
		return "this machine"
	case mv.Reach == "not reachable" && mv.Trying != "":
		return "not reachable from here (tried for " + mv.Trying + ")"
	case mv.Reach == "":
		return "reach not known; the daemon did not answer"
	case mv.Reach == "not tried":
		return "not tried yet; no address for it here"
	case mv.Reach == reachUnknown:
		return "being checked"
	}
	return mv.Reach
}

// sortMachineViews puts this machine first and the rest by name.
func sortMachineViews(v []machineView) {
	sort.Slice(v, func(i, j int) bool {
		if v[i].Self != v[j].Self {
			return v[i].Self
		}
		if v[i].Name != v[j].Name {
			return v[i].Name < v[j].Name
		}
		return v[i].Machine < v[j].Machine
	})
}

// joinFromList records a room named on the user's room list and not yet joined by a
// session here, so a session on another of the user's machines joins it by name (D-228). A
// room the default keeps is joined in the same way, which makes the session's choice of
// show-only (D-200, each machine joins a room show-only or not, and its choice never changes).
// It reports whether the list held the room.
func joinFromList(m *Membership, id *Identity, name string, showOnly bool) (bool, error) {
	if !id.HasUser() {
		return false, nil
	}
	if r, err := m.FindRoom(name); !errors.Is(err, errNoSuchRoom) && (err != nil || !r.kept()) {
		return false, nil
	}
	roomID, v, ok := m.RoomOnList(id.User, name)
	if !ok {
		return false, nil
	}
	// A task's join by name joins only the room its passkey's record names (D-403).
	if want := os.Getenv(taskRoomVar); want != "" && want != roomID {
		return false, fmt.Errorf("your room named %s is not the one you approved this session for (%s); run the join again", name, want)
	}
	return true, m.JoinFromList(id, roomID, v, showOnly)
}

// askTaskApproval is a cloud task's command with no identity: it starts the
// task's daemon when none answers, gives the daemon the command to complete, and prints the link
// where the user's passkey approves the task, and for a create or a join the room as well
// (D-388, a command in a cloud task runs once the user approves it). It never waits for the user.
func askTaskApproval(w io.Writer, in taskIntent) {
	if h, err := currentHost(); err == nil && h != nil {
		in.Host = h.Name()
		if env := h.SessionEnv(); env != "" {
			in.Session = os.Getenv(env)
		}
	}
	in.Back = claudeTaskAddress(os.Getenv)
	if !daemonAlreadyServing(addr()) {
		_ = startTaskDaemon()
	}
	var res taskIntentResponse
	deadline := time.Now().Add(taskAskWait)
	for {
		// Each request ends at the deadline, so a daemon that accepts and stalls holds the command
		// no longer than one that does not answer.
		err := errors.New("the deadline passed")
		if left := time.Until(deadline); left > 0 {
			err = postLocalWithin("/task/intent", taskIntentRequest{Intent: in}, &res, left)
		}
		if err == nil && res.URL != "" {
			break
		}
		if !time.Now().Before(deadline) {
			why := res.Error
			if err != nil {
				why = "the daemon did not answer"
			}
			fmt.Fprintf(w, "Nothing was done yet: this cloud session shares nothing until you approve it with your passkey, and the\n")
			fmt.Fprintf(w, "link for that could not be made yet (%s). Run the same command again in a moment.\n", why)
			writeEgressNotice(w)
			return
		}
		res = taskIntentResponse{}
		time.Sleep(min(500*time.Millisecond, time.Until(deadline)))
	}
	fmt.Fprintln(w, "This cloud session shares nothing until you approve it. Open this link in your browser and approve it")
	fmt.Fprintln(w, "with your passkey; if you have no cogmer passkey yet, the page sets one up first:")
	fmt.Fprintln(w)
	fmt.Fprintf(w, "  %s\n", res.URL)
	fmt.Fprintln(w)
	switch {
	case in.Op == "create":
		fmt.Fprintln(w, "Once you approve it, a new room is created and this session is in it, with nothing more to do here.")
	case in.Op == "link":
		fmt.Fprintln(w, "Once you approve it, this session sends the link to one of your machines, which records it, and the")
		fmt.Fprintln(w, "page then shows what it did, with the reply to send back for an invitation.")
	case in.Op == "join" && in.Room != "":
		fmt.Fprintf(w, "Once you approve it, this session joins %s, with nothing more to do here.\n", firstNonEmpty(in.RoomName, "the room"))
	case in.Op == "join":
		fmt.Fprintf(w, "Once you approve it, this session joins %s as soon as one of your machines sends this session your\n", firstNonEmpty(in.RoomName, "the room"))
		fmt.Fprintln(w, "rooms. If your browser has signed for one of your machines and it is on, the page finds the room")
		fmt.Fprintln(w, "there and one approval covers it; otherwise the page asks you to approve the room as well.")
	default:
		fmt.Fprint(w, commandText("Once you approve it, this session speaks for you, and /cogmer:room-create or /cogmer:room-join works here.\n"))
	}
	fmt.Fprintln(w, "The page shows this session's rooms only once your passkey signs you in there, so the link alone reads")
	fmt.Fprintln(w, "nothing. Someone who opened it before you approved the session could approve it as theirs, so keep it to yourself.")
}

// taskAskWait is how long a command waits for a task's daemon to start and reach its domain's
// relay before it says to run the command again. It sits well inside the 120 seconds Claude Code
// gives the command's line, with the unpacking of the program before it (D-392, the plugin
// carries the program for each target, compressed, and its first hook unpacks the one for the
// machine).
var taskAskWait = 15 * time.Second

// startTaskDaemon starts the task's daemon, which a test replaces.
var startTaskDaemon = startDaemon

// runStart sets cogmer up without making a room, which every way in offers beside the room command
// it names first (D-432, every way in to cogmer on a computer names the room command first). The
// start command is the one named first where a room of the user's own is not their next step:
// adding a machine to an identity that exists, a machine whose identity exists, a user a colleague
// invited, and a Codex session whose hooks have not run. A
// machine with no identity is sent to the page that makes one, a cloud task with no identity prints
// the link where the user's passkey approves it (D-388, a command in a cloud task
// with no identity runs once the user approves the task on the link it prints), and a computer whose identity exists opens the same
// page, which shows the step the user is on until a colleague has joined them (D-429, with no command
// waiting, the identity page shows the next step of making a room, inviting a colleague and letting
// them in). A cloud container has no page of its own to show steps in, so it names the commands.
func runStart() {
	withMembership(func(m *Membership, id *Identity) {
		if needsUserIdentityFor(id, taskIntent{Op: "start"}) {
			return
		}
		if inCloudContainer() {
			fmt.Print(commandText("cogmer is set up here and speaks for you. /cogmer:room-create makes a room, and /cogmer:room-join joins one.\n"))
			return
		}
		fmt.Println("cogmer is set up here and speaks for you. Your identity page shows your next step, and your")
		fmt.Println("machines once a colleague has joined you.")
		fmt.Println()
		openPage(os.Stdout, "")
	})
}

// askDaemonToOpen asks the daemon to open a section of its identity page, for a command whose own attempt
// failed, and reports whether it did. A command Codex runs in its sandbox cannot run the system's opener,
// but with the access cogmer asks for it reaches the daemon, which a hook started outside the sandbox and
// which keeps the person's screen (D-082, the daemon opens the view itself, from a detached process).
func askDaemonToOpen(section string) bool {
	var ans struct {
		Opened bool `json:"opened"`
	}
	err := postLocalWithin("/identity/open", struct {
		Section string `json:"section"`
	}{section}, &ans, 5*time.Second)
	return err == nil && ans.Opened
}

// writePageAddress says that a page could not be opened, and gives its address for the user to open.
// The address goes on a line of its own, unindented, so that a chat showing the output makes it a
// link to click. Codex's sandbox refuses the opener, and the user is told that rather than given an
// exit status (B38, Codex marks a command it runs in its sandbox in the command's environment).
func writePageAddress(w io.Writer, err error, url string) {
	why := fmt.Sprintf("%v.", err)
	if os.Getenv("CODEX_SANDBOX") != "" {
		why = "Codex's sandbox kept cogmer from opening your browser."
	}
	fmt.Fprintf(w, "%s Open this address in your own browser on this machine, by clicking it or copying it there:\n%s\n", why, url)
}
