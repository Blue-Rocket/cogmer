package main

import (
	"errors"
	"fmt"
	"io"
	"os"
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

// userIdentityGateOff turns the gate below off, for a test of a command's behavior on
// a machine with no user identity, as COGMER_PREFLIGHT=off turns the behavior check
// off for CI.
func userIdentityGateOff() bool { return os.Getenv("COGMER_IDENTITY_PAGE") == "off" }

// needsUserIdentity is the gate a command that needs the user identity passes first:
// printing a first pairing string, pairing, and creating or joining a room. Until the
// identity exists the command says that it is made in the daemon's page, opens the
// page as pairing opens the view (D-088), and does nothing else, because the phrase is
// shown and typed only there and a person is there only once they have acted (D-230, a
// user identity is made in the daemon's page the first time the user needs one). It
// reports whether the command must stop, and the command then exits 0, as every
// command that cannot proceed does.
func needsUserIdentity(id *Identity) bool {
	return needsUserIdentityFor(id, taskIntent{Op: "start"})
}

// needsUserIdentityFor is needsUserIdentity for a command that a cloud task with no cloud value
// completes once its user approves the task: such a task's command prints the link where the
// user's passkey approves it, and the daemon runs the command once it has (D-388, a command in a
// cloud task with no identity and no cloud value runs once the user approves the task on the link
// it prints).
func needsUserIdentityFor(id *Identity, in taskIntent) bool {
	if id.HasUser() || userIdentityGateOff() {
		return false
	}
	if os.Getenv(cloudKeyVar) != "" || os.Getenv("CLAUDE_CODE_REMOTE") == "true" {
		found, ok := cloudValueHere()
		// A value named in the variable is always found, so a session that found none is a cloud
		// container's with no value: a task.
		if !ok {
			askTaskApproval(os.Stdout, in)
			return true
		}
		writeCloudIdentityNeeded(os.Stdout, found)
		return true
	}
	writeIdentityNeededFor(os.Stdout, in)
	return true
}

// askDaemonToTakeCloudValue asks a cloud session's daemon to look at the plugin files
// again before a command reads the identity, which the daemon writes when it takes a
// value. A cloud session in no room reaches its daemon about its value only this way,
// since its hooks end before they call (D-284, a session in no room reaches cogmer only
// through the commands its user types), and it also takes a newer value a rotation left
// (D-279). A daemon that does not answer within 3s leaves the identity as it was.
func askDaemonToTakeCloudValue() {
	if os.Getenv("CLAUDE_CODE_REMOTE") != "true" || os.Getenv(cloudKeyVar) != "" {
		return
	}
	resp, err := localPost(localClient(3*time.Second), "http://"+addr()+"/cloud/take", []byte("{}"))
	if err != nil {
		return
	}
	_ = resp.Body.Close()
}

// cloudValueFound is a cloud value a cloud session's command found: where, whether it
// reads, and why not. It holds nothing of the value.
type cloudValueFound struct {
	where string
	reads bool
	why   string
}

// cloudValueHere looks where a cloud session's daemon looks for its value: the variable,
// and where CLAUDE_CODE_REMOTE is true the plugin files (D-279, a cloud session's daemon
// reads its cloud value from the plugin files it finds, as well as from the variable). It
// reports nothing found when there is none.
func cloudValueHere() (cloudValueFound, bool) {
	if v := os.Getenv(cloudKeyVar); v != "" {
		_, err := parseCloudValue(v)
		f := cloudValueFound{where: cloudKeyVar, reads: err == nil}
		if err != nil {
			f.why = err.Error()
		}
		return f, true
	}
	if os.Getenv("CLAUDE_CODE_REMOTE") != "true" {
		return cloudValueFound{}, false
	}
	best, discarded, mixed := newestPluginValue(syncedPluginsRoot())
	switch {
	case mixed:
		return cloudValueFound{where: "a plugin's " + pluginValueFile, why: "the files name more than one user"}, true
	case best != nil:
		return cloudValueFound{where: "a plugin's " + pluginValueFile, reads: true}, true
	case discarded > 0:
		return cloudValueFound{where: "a plugin's " + pluginValueFile, why: "none of the files reads as a cloud value"}, true
	}
	return cloudValueFound{}, false
}

// writeCloudIdentityNeeded is the gate's word in a cloud session that found a cloud value, which
// takes its identity from the value its daemon reads (D-246, a cloud environment is added from the
// machines page; D-279, a cloud session's daemon reads its cloud value from the plugin files it
// finds) and has no page to make one in: whether the value reads, and what to do. A session with no
// value prints the link that approves the task instead (D-388, a command in a cloud task with no
// identity and no cloud value runs once the user approves the task on the link it prints). It never
// repeats any part of the value.
func writeCloudIdentityNeeded(w io.Writer, found cloudValueFound) {
	switch {
	case found.reads:
		fmt.Fprintf(w, "Nothing was done yet: this cloud session has no cogmer identity yet. A cloud value was found in %s\n", found.where)
		fmt.Fprintln(w, "and it reads, but the session's daemon has not taken it. The daemon takes it when it starts and")
		fmt.Fprintln(w, "when a command like this one asks, so run this again in a moment.")
	default:
		fmt.Fprintf(w, "Nothing was done yet: this cloud session has no cogmer identity, because the value in %s does\n", found.where)
		fmt.Fprintf(w, "not read (%s). Add the cloud environment again, from ", found.why)
		fmt.Fprint(w, commandText("/cogmer:self-machines on one of your own computers,\n"))
		fmt.Fprintln(w, "and use the new value.")
	}
}

func writeIdentityNeeded(w io.Writer) {
	fmt.Fprintln(w, "Nothing was done yet: this needs your cogmer identity, which you make once, with a")
	fmt.Fprintln(w, "passkey, in a page in your browser rather than here.")
	fmt.Fprintln(w)
	openPage(w, identityPageURL(""))
	fmt.Fprintln(w)
	fmt.Fprintln(w, "The page asks for your passkey, and makes one if you have none. When it is")
	fmt.Fprintln(w, "done, run this command again.")
}

// openPage opens a page of the daemon in the browser, or says why it could not. The
// address holds nothing secret, so it is printed either way.
func openPage(w io.Writer, url string) {
	if !daemonAlreadyServing(addr()) {
		fmt.Fprint(w, commandText("The cogmer daemon is not running, and the page needs it. It starts with an agent\n"+
			"session, and /cogmer:self-restart starts it without one.\n"))
		return
	}
	if err := openInBrowser(url); err != nil {
		fmt.Fprintf(w, "%v. Open this address in a browser on this machine:\n  %s\n", err, url)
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
	openPage(os.Stdout, identityPageURL("machines"))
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
		certs, current := m.displayCerts(id.User)
		st.Machines = nil
		for k, c := range certs {
			st.Machines = append(st.Machines, machineView{Machine: k, Name: c.Name, Serial: c.Serial, Self: k == id.PeerID, Current: current[k]})
		}
		sortMachineViews(st.Machines)
	}
	if len(st.Machines) == 0 {
		return
	}
	fmt.Fprintln(w, "\nYour machines:")
	for _, mv := range st.Machines {
		fmt.Fprintf(w, "  %-20s #%-3d %s\n", mv.Name, mv.Serial, machineReachText(mv))
	}
	fmt.Fprint(w, commandText("Add, rename or remove one with /cogmer:self-machines.\n"))
}

func machineReachText(mv machineView) string {
	switch {
	case mv.Self:
		return "this machine"
	case !mv.Current:
		return "suspended until it is added again"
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

func sortMachineViews(v []machineView) {
	for i := range v {
		for j := i + 1; j < len(v); j++ {
			if v[j].Serial < v[i].Serial || (v[j].Serial == v[i].Serial && v[j].Machine < v[i].Machine) {
				v[i], v[j] = v[j], v[i]
			}
		}
	}
}

// joinFromList records a room named on the user's room list and not yet here, so a
// session on another of the user's machines joins it by name (D-228). It reports
// whether the list held the room.
func joinFromList(m *Membership, id *Identity, name string, showOnly bool) (bool, error) {
	if !id.HasUser() {
		return false, nil
	}
	if _, err := m.FindRoom(name); !errors.Is(err, errNoSuchRoom) {
		return false, nil
	}
	roomID, v, ok := m.RoomOnList(id.User, name)
	if !ok {
		return false, nil
	}
	// A task's join by name joins only the room its passkey's record names (D-403).
	if want := os.Getenv(taskRoomVar); want != "" && want != roomID {
		return false, fmt.Errorf("your room named %s is not the one you approved this task for (%s); run the join again", name, want)
	}
	return true, m.JoinFromList(id, roomID, v, showOnly)
}

// askTaskApproval is a cloud task's command with no identity and no cloud value: it starts the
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
		if err == nil && res.Token != "" && res.Waking {
			fmt.Fprintf(w, "Your machines are being asked to approve this cloud task with %s, and one of them is starting. The\n", res.Token)
			fmt.Fprintln(w, "command runs once one approves it, with nobody there to approve it. /cogmer:room-status shows what it")
			fmt.Fprintln(w, "did; if it did nothing within two minutes, run the same command again for a link to approve it yourself.")
			return
		}
		if err == nil && res.Token != "" {
			fmt.Fprintf(w, "One of your machines approved this cloud task with %s, and the command runs now, with nobody there to\n", res.Token)
			fmt.Fprintln(w, "approve it. /cogmer:room-status shows what it did.")
			return
		}
		if err == nil && res.URL != "" {
			break
		}
		if !time.Now().Before(deadline) {
			why := res.Error
			if err != nil {
				why = "the daemon did not answer"
			}
			fmt.Fprintf(w, "Nothing was done yet: this cloud task shares nothing until you approve it with your passkey, and the\n")
			fmt.Fprintf(w, "link for that could not be made yet (%s). Run the same command again in a moment.\n", why)
			writeEgressNotice(w)
			return
		}
		res = taskIntentResponse{}
		time.Sleep(min(500*time.Millisecond, time.Until(deadline)))
	}
	fmt.Fprintln(w, "This cloud task shares nothing until you approve it. Open this link in your browser and approve it")
	fmt.Fprintln(w, "with your passkey; if you have no cogmer passkey yet, the page sets one up first:")
	fmt.Fprintln(w)
	fmt.Fprintf(w, "  %s\n", res.URL)
	fmt.Fprintln(w)
	switch {
	case in.Op == "create":
		fmt.Fprintln(w, "Once you approve it, a new room is created and this session is in it, with nothing more to do here.")
	case in.Op == "link":
		fmt.Fprintln(w, "Once you approve it, this task sends the link to one of your machines, which records it, and the")
		fmt.Fprintln(w, "page then shows what it did, with the reply to send back for an invitation.")
	case in.Op == "join" && in.Room != "":
		fmt.Fprintf(w, "Once you approve it, this session joins %s, with nothing more to do here.\n", firstNonEmpty(in.RoomName, "the room"))
	case in.Op == "join":
		fmt.Fprintf(w, "Once you approve it, this session joins %s as soon as one of your machines sends this task your\n", firstNonEmpty(in.RoomName, "the room"))
		fmt.Fprintln(w, "rooms. If your browser has signed for one of your machines and it is on, the page finds the room")
		fmt.Fprintln(w, "there and one approval covers it; otherwise the page asks you to approve the room as well.")
	default:
		fmt.Fprint(w, commandText("Once you approve it, this task speaks for you, and /cogmer:room-create or /cogmer:room-join works here.\n"))
	}
	fmt.Fprintln(w, "The page shows this task's rooms only once your passkey signs you in there, so the link alone reads")
	fmt.Fprintln(w, "nothing. Someone who opened it before you approved the task could approve it as theirs, so keep it to yourself.")
}

// taskAskWait is how long a command waits for a task's daemon to start and reach its domain's
// relay before it says to run the command again. It sits well inside the 120 seconds Claude Code
// gives the command's line, with the unpacking of the program before it (D-392, the plugin
// carries the program for each target, compressed, and its first hook unpacks the one for the
// machine).
var taskAskWait = 15 * time.Second

// startTaskDaemon starts the task's daemon, which a test replaces.
var startTaskDaemon = startDaemon

// runStart is the one way in (D-432, every way in to cogmer leads to /cogmer:start, which opens the
// identity page): a machine with no identity is sent to the page that makes one, a cloud task with no
// identity and no cloud value prints the link where the user's passkey approves it (D-388, a command
// in a cloud task runs once the user approves it), and a computer whose identity exists opens the same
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
		openPage(os.Stdout, identityPageURL(""))
	})
}
