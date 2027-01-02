package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"
)

// version is stamped at build time with -ldflags "-X main.version=...". It is how
// the plugin decides whether the binary on disk is the one it expects, so a plugin
// update can replace a stale binary rather than silently keep using it.
var version = "dev"

// versionPad pads the version a test build is stamped with, so that a test gives a copy
// of one build any version by overwriting the stamped bytes in the file, rather than
// building the program again for each version (buildVersion in testhelpers_test.go). A
// release version never contains it, so trimming it changes nothing in a release.
const versionPad = "~"

func init() { version = strings.TrimRight(version, versionPad) }

const (
	// defaultAddr carries hooks and the local UI. Loopback, always (§25).
	defaultAddr = "127.0.0.1:4782"
	// defaultPeerAddr carries synchronization. Loopback by default so that
	// nothing is reachable until someone decides it should be.
	defaultPeerAddr = "127.0.0.1:4783"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	guardRealHome(os.Args[1])
	// Before anything that could write to the state directory (D-372, a state directory from a
	// release before passkey identities is never run by the general release).
	guardEarlierState(os.Args[1])
	guardStateDirectory(os.Args[1])
	recordCommandsCopy(os.Args[1])
	// A command file passes its arguments as the user typed them, never through its shell line.
	if len(os.Args) >= 3 && os.Args[2] == typedArgsFlag {
		os.Args = append(os.Args[:2], typedArgsOrExit(os.Args[1])...)
	}
	// A skill has the model pass the user's words on standard input, never in a shell line.
	if len(os.Args) >= 3 && os.Args[2] == stdinArgsFlag {
		os.Args = append(os.Args[:2], stdinArgs(os.Stdin)...)
	}
	// A turn in which the session ran a cogmer command is held back from the room, as a turn whose
	// prompt was a command is (D-209, a command in a session is no turn of the room).
	if commandsThatRunInASession[os.Args[1]] {
		noteCommandRan()
	}
	switch os.Args[1] {
	case "daemon":
		runDaemon()
	case "mcp":
		runCodexMCP(os.Stdin, os.Stdout)
	case "hook":
		if len(os.Args) < 3 {
			usage()
			os.Exit(2)
		}
		runHookCommand(os.Args[2:])
	case "bridge":
		runBridgeGone(os.Args[1])
	case "cowork-setup":
		runBridgeGone(os.Args[1])
	case "seed":
		runSeed()
	case "log":
		runLog()
	case "version":
		fmt.Println(version)
	case "notice":
		runNotice(os.Args[2:])
	case "stop":
		runStop(os.Args[2:])
	case "where":
		runWhere()
	case "whoami":
		runWhoami()
	case "machines":
		runMachines()
	case "name":
		runName(os.Args[2:])
	case "conflicts":
		runConflicts(os.Args[2:])
	case "peers":
		runPeers()
	case "pair":
		runPair(os.Args[2:])
	case "allow":
		runAllow(os.Args[2:])
	case "forget":
		runForget(os.Args[2:])
	case "rename":
		runRename(os.Args[2:])
	case "rooms":
		runRooms()
	case "start":
		runStart()
	case "create":
		runCreateRoom(os.Args[2:])
	case "join":
		runJoin(os.Args[2:])
	case "link":
		// An invitation or reply link, which /cogmer:room-join and /cogmer:peer-pair are given
		// and a command typed before the identity runs again as (D-404).
		if len(os.Args) < 3 {
			log.Fatal("usage: cogmer link <invitation or reply link>")
		}
		if !linkInMessage(os.Args[2]) {
			os.Exit(1)
		}
		runLinkCommand(os.Args[2])
	case "leave":
		runLeave()
	case "pause":
		runPause()
	case "resume":
		runResume()
	case "people":
		runGuests()
	case "guests":
		// The name the room status ran by before "people", which an older copy of the skill still runs.
		runGuests()
	case "invite":
		runInvite(os.Args[2:])
	case "remove":
		runRevoke(os.Args[2:])
	case "revoke":
		// The older name of "remove", which a copy of the plugin or the skill may still run.
		runRevoke(os.Args[2:])
	case "cancel-invite":
		runCancelInvite(os.Args[2:])
	case "doctor":
		runDoctorCommand(os.Args[2:])
	case "health":
		runHealth(os.Args[2:])
	case "probe-bighook":
		runProbeBigHook(os.Args[2:])
	case "codex-probe-mcp":
		if len(os.Args) == 4 {
			runCodexProbeMCP(os.Args[2], os.Args[3], os.Stdin, os.Stdout)
		}
	case "codex-probe-hook":
		switch len(os.Args) {
		case 4:
			runCodexProbeHook(os.Args[2], os.Args[3], "")
		case 5:
			runCodexProbeHook(os.Args[2], os.Args[3], os.Args[4])
		}
	case "behaviors":
		if len(os.Args) > 2 && os.Args[2] == "--markdown" {
			fmt.Print(MarkdownReport())
			return
		}
		for _, b := range AllBehaviors() {
			fmt.Printf("  %s  [%s]  %s\n", b.ID, b.Tier, b.Title)
		}
	case "relay":
		runRelay(os.Args[2:])
	case "relay-certify":
		runRelayCertify(os.Args[2:])
	case "rekey":
		runRekey(os.Args[2:])
	case "shared":
		runShared(os.Args[2:])
	case "probe-hook":
		if len(os.Args) < 4 {
			os.Exit(0)
		}
		runProbeHook(os.Args[2], os.Args[3])
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `cogmer -- a conversation shared between Claude Code and Codex sessions

  cogmer daemon          Run the local daemon on `+defaultAddr+`
  cogmer stop            Stop the cogmer daemon on this installation's addresses
  cogmer hook prompt     UserPromptSubmit hook (capture + inject)
  cogmer hook stop       Stop hook (capture assistant turn)
  cogmer seed            Insert a simulated teammate conversation
  cogmer log             Print the room transcript
  cogmer version         Print the build version
  cogmer relay           Run cogmer's relay on a server, behind a proxy that ends TLS
  cogmer relay-certify   Certify a relay's key with its operator's key, for forwarding (D-408)
  cogmer rekey           Give a stopped, restored machine a new key, retiring the old (D-367)
  cogmer shared          Print, as JSON, whether this machine shared a room with a colleague (D-400)
  cogmer where           Print the address to watch the room at
  cogmer whoami          Show this peer's identity and room
  cogmer machines        Open the page where your machines are added, renamed and recovered
  cogmer name [text]     Show or set the name other people see for you
  cogmer conflicts [room] Show quarantined events (sequence conflicts)

Peers — durable, above any room. A colleague is verified by an invitation link and its reply:
  cogmer pair <reply>    Open a colleague's reply link, to confirm it with your passkey
  cogmer peers           List peers this machine knows
  cogmer allow <id> [nm] Record a peer WITHOUT verifying (scripts, tests)
  cogmer rename <peer> <name> Change what you call a peer
  cogmer forget <id>     Discard a peer entirely

Rooms — per room, repeated as often as you like:

  cogmer rooms           List rooms
  cogmer start           Set up your identity here, or in a cloud session print the link that approves it
  cogmer create          Create a room
  cogmer join <room>     Put this session in a room, from its invitation or its name
  cogmer pause           Stop this session sending its turns to its room; it still receives
  cogmer resume          Let this session send its turns again, from the next turn
  cogmer leave           Take this session out of its room
  cogmer guests          List who may enter this session's room
  cogmer invite <peer>   Admit a known peer   (inside the room's session)
  cogmer revoke <peer>   Withdraw admission   (inside the room's session)
  cogmer doctor [--deep] [--host NAME]
                         Verify the behaviors relied on in the host this session runs in,
                         or in each installed host (claude, codex); --deep adds a compaction
                         for Claude Code
  cogmer health [extended]
                         Report the versions, the daemon and what the behavior check recorded,
                         at once; extended starts the whole check in the background
  cogmer behaviors       List those behaviors (--markdown to render docs)

Environment:
  COGMER_ADDR        hooks and UI address (loopback only, default 127.0.0.1:4782)
  COGMER_PEER_ADDR   peer sync address (default 127.0.0.1:4783)
  COGMER_SOCKET      listen on this Unix socket, for a hosted machine's proxy, and
                     not on COGMER_ADDR (off by default); commands then reach the
                     daemon on commands.sock in COGMER_HOME
  COGMER_PREFLIGHT   set to "off" to skip behavior checks on new rooms
  COGMER_PEERS       comma-separated peer addresses to synchronize with
  COGMER_SYNC_MS     poll interval in milliseconds (default 1000)
  COGMER_MAX_EVENTS       turns per injected block (default 40)
  COGMER_MAX_EVENT_CHARS  characters per turn (default 5000)
  COGMER_MAX_BLOCK_CHARS  characters a prompt is given, notices and turns together (default 9000)
`)
}

func addr() string {
	if a := os.Getenv("COGMER_ADDR"); a != "" {
		return a
	}
	return defaultAddr
}

func peerAddr() string {
	if a := os.Getenv("COGMER_PEER_ADDR"); a != "" {
		return a
	}
	return defaultPeerAddr
}

// isLoopback reports whether an address is unreachable from another machine.
func isLoopback(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func syncInterval() time.Duration {
	if v := os.Getenv("COGMER_SYNC_MS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return time.Duration(n) * time.Millisecond
		}
	}
	return time.Second
}

// Room-scoped commands resolve one way, and only one way: the room the invoking
// session is in.
//
// There is nowhere else to look, by design. Every room-scoped command exists to
// fulfill a slash command, and a slash command always runs inside a session — so a
// terminal that wants one emulates a session, which is what every test here already
// does. The machine-level pointer that used to answer this is gone (D-080): it had
// no user left once the browser view took per-room URLs, and while it existed it
// answered three times with the wrong room.

// roomToChange is for a command that alters who can see what. §3.6 puts membership
// in a session, so a terminal has no room to admit anybody to (D-079).
func roomToChange(m *Membership) Room {
	sid := sessionID()
	if sid == "" {
		log.Fatal("this changes who can read a room, and only a session that is in one can do it.\n" +
			"Run the matching slash command inside the agent session that is in the room." + noSessionNote())
	}
	r, ok := m.RoomForSession(sid)
	if !ok {
		log.Fatal(commandText("this session is not in a room. /cogmer:room-create makes one, /cogmer:room-join enters one"))
	}
	return r
}

// sessionRoom is for a command that only shows something. Same rule, without the
// standing: showing you a room is not an exercise of membership.
func sessionRoom(m *Membership) Room {
	sid := sessionID()
	if sid == "" {
		log.Fatal("no session, so no room. Run the matching command inside an agent\n" +
			"session." + noSessionNote())
	}
	r, ok := m.RoomForSession(sid)
	if !ok {
		log.Fatal(commandText("this session is not in a room. /cogmer:room-create makes one, /cogmer:room-join enters one"))
	}
	return r
}

// sessionID is the agent session a command was invoked from, empty at a
// terminal. Claude Code exports it into every tool call's environment and it is
// the same id the hooks report (B21), so a slash command that shells out needs to
// pass nothing -- which is what lets `create` and `join` put THIS session in a room
// rather than leaving a machine-level setting for some later session to adopt.

// bindInvokingSession puts the calling session in a room, and says what happened.
// Run at a terminal there is no session to bind, which is not a failure: the room
// exists and command-line commands will act on it.
// watchLine tells a person where to watch the room.
//
// The daemon logs this address once, at startup, into a file — which was fine
// while a person started the daemon themselves and read its output. Since the
// session-start hook began starting it detached, nobody sees that line, so the
// view existed and was unfindable. It is said here instead: at the moments a room
// begins, which is when there is something to watch.
// watchLine names the room when there is one. "This room" is true where a room was
// just created or joined and false where the command stands alone: `where` said
// "watch this room" on a machine with no rooms at all, which is an invented fact in
// the one line whose job is to send somebody somewhere.
func watchLine(room string) string {
	if inCloudContainer() {
		return cloudWatchLine(room)
	}
	if room == "" {
		return fmt.Sprintf("the room view is at http://%s — it will list rooms once you create or join one", addr())
	}
	// The room's own URL, so what is handed over is a stable link to THAT room
	// rather than a window whose contents can change identity (D-077).
	return fmt.Sprintf("watch %s at http://%s/room/%s", room, addr(), room)
}

// runWhere prints where to watch, naming the room this session is in if it is in
// one. Like whoami, it must answer in no room at all, so it does not use
// sessionRoom, which exits.
func runWhere() {
	m, err := OpenMembership()
	if err != nil {
		fmt.Println(watchLine(""))
		return
	}
	defer m.Close()

	// Inside a session, the only room that means anything is the one that session
	// is in. Falling back to some other room here would tell a session with no
	// room to go and watch somebody else's, which is the conflation D-064 exists
	// to prevent (D-080).
	if sid := sessionID(); sid != "" {
		if r, ok := m.RoomForSession(sid); ok {
			fmt.Println(watchLine(r.RoomName))
			return
		}
		fmt.Printf("%s", commandText("this session is not in a room. /cogmer:room-create or /cogmer:room-join puts it in one.\n"))
		fmt.Printf("%s\n", watchLine(""))
		return
	}

	// At a terminal there is no session and so no room. The index lists them.
	fmt.Println(watchLine(""))
}

func bindInvokingSession(m *Membership, r Room) {
	sid := sessionID()
	if sid == "" {
		fmt.Printf(commandText("no agent session to put in %s — run /cogmer:room-create or /cogmer:room-join\n"), r.RoomName)
		fmt.Println("inside a session to put that session in a room. `cogmer` commands")
		fmt.Printf("typed here will act on %s.\n", r.RoomName)
		if note := noSessionNote(); note != "" {
			fmt.Println(strings.TrimPrefix(note, "\n"))
		}
		return
	}
	if err := m.BindSession(sid, r.RoomID); err != nil {
		// Explained rather than merely refused. A person meeting this has done
		// nothing wrong, cannot undo what happened, and needs the way forward more
		// than they need the rule (D-072).
		var bound *BoundElsewhereError
		if errors.As(err, &bound) {
			fmt.Printf("This session cannot join %s.\n\n", bound.Wanted.RoomName)
			fmt.Printf("It has been in %s, and it still holds that room's conversation in its\n", bound.Was.RoomName)
			fmt.Println("context. Joining a second room would carry the first room's conversation into")
			fmt.Println("it — not by copying anything, but by way of what this session says next,")
			fmt.Println("which may be shaped by everything it has read. That would be invisible to")
			fmt.Println("both rooms' members and impossible to take back, because a context window")
			fmt.Println("cannot be un-read. Refusing now is the only moment that prevents it.")
			fmt.Printf("\nTo work in %s, start a second agent session and join from there.\n", bound.Wanted.RoomName)
			fmt.Printf("This session can still rejoin %s.\n", bound.Was.RoomName)
			os.Exit(1)
		}
		log.Fatalf("%v", err)
	}
	fmt.Printf("this session is now in %s. From the next message on, its turns are shared with the room.\n", r.RoomName)
	// The daemon polls the room's colleagues at once, so that the session's first message is given a
	// turn written just before the join. A daemon that is not running has nothing to poll, so a
	// failure changes nothing here.
	_ = postLocalWithin("/room/joined", map[string]string{"room": r.RoomID}, &struct{}{}, time.Second)
	if h, err := currentHost(); err == nil && h != nil {
		h.Preflight(r.RoomName)
	}
}

// openLocal opens the room a person is working in, which since D-046 is a room in
// `membership.db` rather than a name in `config.json`. It read the old config for
// longer than that was true, so `log` reported an empty room called "default"
// while a live room held seven events -- and an empty room reads as a quiet one,
// which is why the staleness went unnoticed until the partition run of 2026-09-18.
func openLocal() (*Store, *Identity, Room) {
	id, err := LoadIdentity()
	if err != nil {
		log.Fatalf("identity: %v", err)
	}
	m, err := OpenMembership()
	if err != nil {
		log.Fatalf("membership: %v", err)
	}
	defer m.Close()

	room := sessionRoom(m)
	store, err := OpenStore(room.RoomID)
	if err != nil {
		log.Fatalf("store: %v", err)
	}
	return store, id, room
}

// replaceDaemon stops a daemon of another version holding this installation's
// addresses, and returns the hooks listener once this binary holds it (D-158). It
// returns nil when the address could not be taken, and says why in the log.
//
// Several sessions can start replacements at once. Each stops whatever is still
// in the way, one binds, and the rest find a daemon of their own version serving,
// which they leave alone.
func replaceDaemon(running string) net.Listener {
	log.Printf("the daemon serving %s runs %s and this is %s; replacing it",
		addr(), firstNonEmpty(running, "a version from before daemons reported one"), version)
	outcomes, err := stopDaemonsAt([]string{addr(), peerAddr()})
	for _, o := range outcomes {
		switch {
		case o.Stopped:
			log.Printf("  stopped pid %d", o.PID)
		case o.Err != nil:
			log.Printf("  could not stop pid %d: %v", o.PID, o.Err)
		default:
			log.Printf("  left %s, pid %d, alone: it is not a cogmer daemon", firstNonEmpty(o.Name, "an unnamed process"), o.PID)
		}
	}
	if err != nil {
		log.Printf("  could not replace it (%v); it keeps serving", err)
		return nil
	}
	stopped := false
	for _, o := range outcomes {
		stopped = stopped || o.Stopped
	}
	if !stopped {
		log.Printf("  nothing was stopped, so it keeps serving")
		return nil
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		l, lerr := net.Listen("tcp", addr())
		if lerr == nil {
			return l
		}
		if v, ok := daemonVersionAt(addr()); ok && !shouldReplace(v, version) {
			log.Printf("  a daemon of this version is serving %s now; leaving it to it", addr())
			return nil
		}
		if time.Now().After(deadline) {
			reportDaemonBlocked("hooks and the local view", addr(), lerr)
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// listenWithin listens on an address, retrying until the wait is over.
func listenWithin(address string, wait time.Duration) (net.Listener, error) {
	deadline := time.Now().Add(wait)
	for {
		l, err := net.Listen("tcp", address)
		if err == nil || time.Now().After(deadline) {
			return l, err
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// listenLoopback listens on the loopback address that hooks and the local view are
// served on. It returns false when another daemon is left to serve it or the address is
// blocked, which it has said in the log.
func listenLoopback() (net.Listener, bool) {
	if !isLoopback(addr()) {
		log.Fatalf("refusing to serve hooks on %s: the hook API publishes into the room "+
			"and reads the conversation back, so it must stay on loopback (§25)", addr())
	}
	local, err := net.Listen("tcp", addr())
	if err != nil {
		// A busy port means one of two very different things, and dying with the
		// same message for both is what made this failure invisible. Several
		// sessions routinely start at once and race to start a daemon: exactly one
		// wins and the rest find the port taken. That is the ORDINARY outcome, not
		// an error (§29). Anything else holding the port is a real fault -- and one
		// nobody would otherwise see, because a hook starts this detached into a log
		// that is not read.
		running, ok := daemonVersionAt(addr())
		if !ok {
			reportDaemonBlocked("hooks and the local view", addr(), err)
			return nil, false
		}
		if !shouldReplace(running, version) {
			clearDaemonState()
			log.Printf("a cogmer daemon is already serving %s; leaving it to it", addr())
			return nil, false
		}
		if local = replaceDaemon(running); local == nil {
			return nil, false
		}
	}
	return local, true
}

func runDaemon() {
	keepDaemonLogBounded(daemonLogPath(), daemonLogMax, daemonLogCheckEvery)
	id, err := LoadIdentity()
	if err != nil {
		log.Fatalf("identity: %v", err)
	}
	members, err := OpenMembership()
	if err != nil {
		log.Fatalf("membership: %v", err)
	}

	d := &Daemon{id: id, members: members}
	defer d.closeStores()
	// Where the host keeps the record of each session's messages, as the host that started this daemon
	// says, for the commands' message check (D-479).
	recordHostDirs(homeDir(), os.Getenv)
	// A staging machine's environment sets COGMER_VERBOSE, and the log is refused for a machine
	// whose services are cogmer.ai's (D-407, the relay and the daemon log verbosely only when
	// told to, and never for cogmer.ai). A refusal costs the log and nothing else.
	if v, err := openVerbose(verboseWanted(), "daemon", d.domain()); err != nil {
		log.Printf("%s: %v; logging as usual", verboseVar, err)
	} else if v != nil {
		vlog = v
		log.Printf("logging verbosely for %s", d.domain())
	}
	// The copy of the user's chain at the user's domain, which each certificate is filed with
	// and a recovery reads (D-309, a user's master key is a passkey for their domain's site).
	d.directory = newHTTPDirectory(chainsURL(d.domain()))
	// A cloud session's daemon is a task's, whose own key the user's passkey certifies on the
	// link a command prints (D-386, a cloud task is certified by one passkey assertion that also
	// approves it for its first room).
	if inCloudContainer() {
		d.startTask()
	}
	// The machine's own chain is kept with the user's records, so that its own state
	// and the removals its events name include its own custody record, whatever wrote
	// identity.json (D-219, a user is a master key that certifies each of their machines).
	d.storeOwnChain()
	// A machine that holds no designation of the user's default takes itself (D-443, the user's
	// first machine is their default machine until the user designates another).
	d.settleDefault()
	// The newest revocation list of operators this release carries, and then cogmer's,
	// fetched now and once a day (D-358, the root signs a numbered list of revoked operator
	// keys, which every daemon fetches daily and takes only when newer).
	d.holdReleasedRevocations()
	go d.RunRevocations(context.Background(), revocationsURL(d.domain()), revocationsEvery)
	// A cloud session runs the plugin its user's account last synced, and a computer's plugin
	// installed from a folder moves only when the folder is downloaded again, so the daemon reads the
	// newest release's version from its domain, now and every few hours (D-455, every daemon reads the newest release's version from its domain, and a cloud session or a user's own computer says when its plugin is older).
	go d.RunReleaseCheck(context.Background(), releaseDocURL(d.domain()), releaseCheckEvery)
	// A hosted machine listens on a socket only the proxy in front of it can reach, and on
	// nothing on loopback, which every account on its server reaches (D-325).
	var local, commands net.Listener
	var localHandler http.Handler
	if path := localSocketPath(); path != "" {
		l, served, err := listenLocalSocket(path)
		if err != nil {
			log.Fatalf("refusing to listen on %s: %v", path, err)
		}
		if served {
			clearDaemonState()
			log.Printf("a cogmer daemon is already serving %s; leaving it to it", path)
			return
		}
		// The user's page signs in over a session to the machine key's X25519 form, at
		// /session on this socket or through the relay (D-345).
		d.pageStatic = x25519FromEd25519(d.id.private)
		local, localHandler = l, d.SocketHandler()
		// Commands run as the user's account reach the daemon on a socket only that account
		// can open (D-327). Without it the daemon still serves its user's colleagues, so a
		// failure costs the commands and nothing else.
		if c, err := listenCommandSocket(); err != nil {
			log.Printf("  commands cannot reach this daemon: %v", err)
		} else {
			commands = c
		}
	} else {
		l, ok := listenLoopback()
		if !ok {
			return
		}
		local, localHandler = l, d.LocalHandler()
	}
	// The peer address can lag the hooks address by a moment while a replaced
	// daemon exits, so it is tried for a few seconds before it counts as blocked.
	peer, err := listenWithin(peerAddr(), 5*time.Second)
	if err != nil {
		local.Close()
		reportDaemonBlocked("peer sync", peerAddr(), err)
		return
	}
	// Serving, so anything recorded about a previous failure to serve is stale.
	clearDaemonState()

	// A second way in, for peers on other networks, through the relay of the user's domain at this
	// machine's key, which every daemon advertises (D-342, a machine is reached through its
	// domain's relay or at a hosted machine's certified public name).
	base := relayBaseURL(d.domain())
	// Every machine answers a page's dial, since a page of its user's served by another machine
	// reads a room this one holds (D-375, a user's page reads each ordinary room of theirs from a
	// machine of theirs that holds it).
	rl := listenRelay(base, d.id.private, true)
	// A machine whose relay is on another domain is dialed through this one, which forwards the
	// dial (D-408, a daemon reaches a machine on another domain through its own domain's relay,
	// which forwards to that domain's relay).
	theRelayDialer().setOwn(base, d.domain())
	defer rl.Close()
	log.Printf("  relay         registering this machine's key with %s", relayHostOf(base))
	advertised := relayEndpoint(d.id.private.Public().(ed25519.PublicKey), d.domain())
	d.selfCheck = relaySelfCheck(rl)
	d.relayNow = rl.Registered
	switch v := rl.View(); {
	case d.pageStatic != nil:
		go d.ServeHostedView(v)
		log.Printf("  hosted page   through the relay, for a page that signs in as this machine's user")
	case d.servesView():
		d.viewKey = rl.key
		go d.ServeView(v)
		log.Printf("  browser view  through the relay, for a page that holds the link's token")
	default:
		go d.ServeReads(v)
	}
	// Recorded so that `whoami` and `invite` -- separate processes -- publish the
	// endpoint this daemon is actually listening on rather than the one it binds.
	if err := recordEndpoint(advertised); err != nil {
		log.Printf("  could not record the endpoint (%v); invitations may carry the wrong one", err)
	}

	// Both peer listeners, including the relay's:
	// uniform TLS means confidentiality never depends on which path a dial took.
	serverTLS, terr := d.serverConfig()
	if terr != nil {
		log.Fatalf("peer tls: %v", terr)
	}
	peer = peerListener(peer, serverTLS)
	relayL := peerListener(rl, serverTLS)

	rooms, _ := members.Rooms()
	log.Printf("cogmer daemon  peer=%s (%s)  serving %d room(s)",
		d.id.UserDisplayName, d.id.PeerName, len(rooms))
	if len(rooms) > 0 {
		for _, r := range rooms {
			g, _ := members.Guests(r.RoomID)
			log.Printf("  room          %s (%d guest(s), %d session(s))",
				r.RoomName, len(g), members.SessionsInRoom(r.RoomID))
		}
	} else {
		log.Printf("%s", commandText("  rooms         none yet — /cogmer:room-create in a session makes one"))
	}
	if path := localSocketPath(); path != "" {
		log.Printf("  socket        unix:%s  (health, and the page's session; no loopback port)", path)
		if commands != nil {
			log.Printf("  commands      unix:%s  (this account only)", commands.Addr())
		}
	} else {
		log.Printf("  hooks and UI  http://%s  (loopback)", addr())
	}
	log.Printf("  peer sync     https://%s  (TLS, pinned to known peers)", peerAddr())
	log.Printf("  reachable at  %s", shortEndpoint(advertised))
	if !isLoopback(peerAddr()) {
		log.Printf("  NOTE: the peer API is bound where other machines can reach it. Every")
		log.Printf("        connection is TLS pinned to a key this machine already knows, so")
		log.Printf("        a stranger completes no handshake — but anything reachable is")
		log.Printf("        worth knowing about.")
	}

	// A hosted machine says at once whether it owes anything, and from then on whenever
	// the answer changes (D-351, a hosted machine keeps a file that says whether any machine
	// lacks what it holds).
	d.owedChanged()
	// A hosted machine is dialed at the public name its operator's certificate gives it
	// before the relay (D-338, a dialer reaches a machine through the relay by its key,
	// and first at a public name when it knows one).
	if rd, ok := dialers[schemeRelay].(*relayDialer); ok {
		rd.setNameOf(d.directNameOf)
	}
	// The operator's retention is read before the first poll, so that no poll asks for the
	// turns it would delete (D-364).
	d.retainPass()
	go d.RunRetention(retentionEvery)
	go d.RunSync(peerList(), syncInterval())
	go d.replaySpool()
	go d.RunImages(2 * time.Second)
	go d.RunIdentity(5 * time.Second)
	go d.RunSelfLists(10 * time.Second)
	if d.cloud != nil {
		d.ensureCloudLoop()
	}
	// One set of routes over both listeners. Every check a request passes is the
	// same whichever carried it, which is the point of the listener interface
	// rather than a happy accident.
	routes := d.PeerRoutes()
	go func() {
		if err := peerServer(routes).Serve(relayL); err != nil && !errors.Is(err, net.ErrClosed) {
			log.Printf("relay server stopped: %v", err)
		}
	}()
	// SIGTERM is how `stop` and a replacing daemon end this one (D-123). Closing the
	// listeners ends the servers, and returning runs the deferred closes of the
	// relay registration and the stores.
	var stopping atomic.Bool
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, os.Interrupt)
	stopWatch := make(chan struct{})
	go d.RunSelfWatch(stopWatch)
	go func() {
		s := <-signals
		close(stopWatch)
		stopping.Store(true)
		log.Printf("stopping on %v", s)
		peer.Close()
		relayL.Close()
		// With no poll coming in, and before the local listener's close ends the daemon.
		d.writeOwedAtStop()
		local.Close()
		if commands != nil {
			commands.Close()
		}
	}()
	if commands != nil {
		go func() {
			if err := http.Serve(commands, vlog.requests("commands", d.LocalHandler(), nil)); err != nil && !stopping.Load() {
				log.Printf("command socket stopped: %v", err)
			}
		}()
	}
	go func() {
		if err := peerServer(routes).Serve(peer); err != nil && !stopping.Load() {
			log.Fatalf("peer server: %v", err)
		}
	}()
	localSrv := &http.Server{Handler: vlog.requests("local", localHandler, nil), ConnState: vlog.connState("local")}
	if err := localSrv.Serve(local); err != nil && !stopping.Load() {
		log.Fatal(err)
	}
}

// runHookCommand reads `hook [--host NAME] prompt|stop`. A hook line written for a
// host says which host it is for, and one that does not is Claude Code's.
func runHookCommand(args []string) {
	args, hostName := takeValue(args, "--host")
	if len(args) != 1 {
		os.Exit(0) // a hook never disturbs the host, whatever it is given
	}
	host, ok := hostByName(hostName)
	if !ok {
		fmt.Fprintf(os.Stderr, "cogmer: a hook was declared for host %q, which cogmer does not support; continuing without collaboration\n", hostName)
		os.Exit(0)
	}
	runHook(args[0], host)
}

// takeValue removes `flag value` from args and returns the value.
func takeValue(args []string, flag string) ([]string, string) {
	out := args[:0:0]
	value := ""
	for i := 0; i < len(args); i++ {
		if args[i] == flag && i+1 < len(args) {
			value = args[i+1]
			i++
			continue
		}
		out = append(out, args[i])
	}
	return out, value
}

// addEntrypoint puts into a hook's payload what the host calls the program running the session.
// Claude Code names it in the environment of its hooks, and the images of a prompt are found
// differently for the terminal and the desktop app.
func addEntrypoint(payload map[string]any, getenv func(string) string) {
	if v := getenv("CLAUDE_CODE_ENTRYPOINT"); v != "" {
		payload["entrypoint"] = v
	}
}

// runHook implements both hook entry points for one host.
//
// Invariant from §3.1: the host must keep working when the daemon is down.
// Every failure path here exits 0 with empty stdout, so a dead daemon degrades
// to "no collaboration" rather than a broken session.
func runHook(kind string, host Host) {
	raw, err := io.ReadAll(os.Stdin)
	if err != nil || len(bytes.TrimSpace(raw)) == 0 {
		os.Exit(0)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		os.Exit(0)
	}

	var endpoint string
	switch kind {
	case "prompt":
		endpoint = "/hook/prompt"
	case "stop":
		endpoint = "/hook/stop"
	default:
		os.Exit(0)
	}
	payload["host"] = host.Name()
	addEntrypoint(payload, os.Getenv)

	// The first install that has finished is announced by the first hook that runs after it,
	// whether or not the daemon answers (D-282).
	notice := ""
	if kind == "prompt" {
		notice = noticeFor(host)
	}
	body, _ := json.Marshal(payload)
	client := localClient(3 * time.Second)
	resp, err := localPost(client, "http://"+addr()+endpoint, body)
	text, _ := payload["prompt"].(string)
	typed, isCommand := parseTypedCommand(text, host.CommandPrefix())
	// A command the user typed while no daemon listens starts one and is handed to it once it
	// listens, since the command's own line, which the host runs after this hook, takes what the
	// user typed from the daemon (D-522, a typed command that finds no daemon starts one and waits
	// for it to hear the command).
	// The command that stops cogmer starts nothing.
	if err != nil && kind == "prompt" && isCommand && typed.name != "self-stop" && isDialError(err) {
		resp, err = postOnceStarted(client, "http://"+addr()+endpoint, body, typedStartWait(), time.Now)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "cogmer: daemon unreachable (%v); continuing without collaboration\n", err)
		// A prompt of a session in a room that found nothing listening starts a daemon unless one
		// is being started, and is kept for it (D-294). Only a request that found nothing listening
		// is kept, since one that timed out may have been handled, and never a command, whose text
		// can hold an invitation link or an invitation that should not sit on disk (D-209). The
		// session is told that colleagues' turns may not have arrived yet, so that its assistant does
		// not say nothing new came (D-523, a prompt answered before the daemon has caught up with
		// the room says so).
		context := ""
		if kind == "prompt" && !isCommand && isDialError(err) {
			context = keptPromptContext(payload, body, host, time.Now)
		}
		if kind == "prompt" && isCommand {
			context += hostLoopCommand(payload, host, typed.name)
		}
		_, _ = os.Stdout.Write(promptHookOutput(host, notice, context))
		os.Exit(0)
	}
	defer resp.Body.Close()

	var out struct {
		Context string `json:"context"`
		// Notice is a line the daemon has for the person, such as a newcomer to an enclave
		// (D-377, in an enclave a guest's turns are held from a newcomer until the guest acknowledges
		// them), shown after a first install's line when there are both.
		Notice string `json:"notice"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		_, _ = os.Stdout.Write(promptHookOutput(host, notice, ""))
		os.Exit(0)
	}
	if out.Notice != "" {
		if notice != "" {
			notice += "\n"
		}
		notice += out.Notice
	}
	if kind == "prompt" && isCommand {
		out.Context += hostLoopCommand(payload, host, typed.name)
	}
	// What a prompt hook writes to stdout is appended to the pending turn's
	// context, in the form the host reads (verified against Claude Code 2.1.273 and
	// Codex 0.159.3).
	_, _ = os.Stdout.Write(promptHookOutput(host, notice, out.Context))
	os.Exit(0)
}

// runDoctorCommand reads `doctor [--deep] [--host NAME]` and checks each host it
// names, or the host this session runs in, or at a terminal every host installed.
func runDoctorCommand(args []string) {
	deep, explicit := false, ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--deep":
			deep = true
		case "--host":
			if i+1 >= len(args) {
				log.Fatal("--host needs the name of a host")
			}
			i++
			explicit = args[i]
		default:
			log.Fatalf("unknown doctor option %q", args[i])
		}
	}
	current, err := currentHost()
	if err != nil {
		log.Fatalf("doctor: %v", err)
	}
	targets, err := doctorTargets(explicit, current, func(h Host) bool { return h.Installed() })
	if err != nil {
		log.Fatalf("doctor: %v", err)
	}
	allPassed := true
	for i, h := range targets {
		if i > 0 {
			fmt.Println()
		}
		ok, err := h.Doctor(deep)
		if errors.Is(err, errDeepUnsupported) {
			if len(targets) == 1 {
				log.Fatalf("doctor: %v; run it without --deep", err)
			}
			fmt.Printf("%s: %v, so its session checks run without --deep.\n\n", h.Name(), err)
			ok, err = h.Doctor(false)
		}
		if err != nil {
			log.Fatalf("doctor: %v", err)
		}
		allPassed = allPassed && ok
	}
	if os.Getenv(extendedRunVar) == "1" {
		fmt.Println(extendedDone)
	}
	if !allPassed {
		os.Exit(1)
	}
}

// runSeed inserts a simulated teammate exchange so cross-session
// injection can be exercised on one machine, before any networking exists.
func runSeed() {
	store, _, room := openLocal()
	defer store.Close()

	alice := &Identity{
		PeerID:          "peer-simulated-alice",
		UserID:          "alice",
		UserDisplayName: "Alice",
		MachineID:       "alices-thinkpad",
	}
	const aliceSession = "simulated-alice-session"
	turns := []struct{ kind, text string }{
		{EventUserPrompt, "Could idle pool expiration explain the SessionLambda timeout?"},
		{EventAssistantMessage, "Yes. The OkHttp connection pool holds idle sockets for 300s, but the upstream load balancer silently drops them at 60s. SessionLambda then reuses a dead socket and blocks until the read timeout fires."},
	}
	// A simulated peer, so its sequence is simulated too: there is no membership
	// record to reserve from, and none should be invented for a fixture.
	for i, t := range turns {
		if _, err := store.Append(int64(i+1), alice, room.RoomID, aliceSession, t.kind, t.text, nil); err != nil {
			log.Fatalf("seed: %v", err)
		}
	}
	fmt.Printf("seeded %d simulated teammate events into %s\n", len(turns), room.RoomName)
}

func runLog() {
	store, _, room := openLocal()
	defer store.Close()
	m, err := OpenMembership()
	if err != nil {
		log.Fatalf("membership: %v", err)
	}
	defer m.Close()

	evs, err := store.ListRoom(room.RoomID)
	if err != nil {
		log.Fatalf("log: %v", err)
	}
	// Judged as the view judges them, from this machine's records.
	list, _ := m.CachedGuestList(room.RoomID)
	judge := &standings{members: m, room: room.RoomID, list: list, states: map[string]*UserState{}}
	fmt.Print(formatRoomLog(room, evs, judge.of, randomID()))
}

// runConflicts surfaces quarantined events. A conflict means a peer's sequence
// counter went backwards -- lost local state, or a forged event. It is never
// routine, and it is invisible unless asked for.
// resolvePeer accepts an identifier or a name this machine already knows, so a
// person need not paste a key to refer to a colleague they have met.
// resolvePeer turns what a person typed into a key.
//
// It refuses an ambiguous name rather than choosing, unless a page shows one colleague by it (D-174).
// Two of the user's machines can name different keys alike before their lists reach each other
// (D-315), and picking between them would admit a peer nobody named.
// explainNameTaken says what a name collision means, because it is the one place a
// key change can surface and it looks like a naming mistake.
func explainNameTaken(err error) {
	var taken *NameTakenError
	if !errors.As(err, &taken) {
		return
	}
	if !taken.ExistingVerified {
		// The holder was never verified, so nothing has passed between the user and
		// it, and forgetting it loses nothing (D-074).
		fmt.Printf("\nYou already call a different key %q, and you never verified it:\n\n", taken.Name)
		fmt.Printf("  already known:  %s (not verified)\n", taken.Existing)
		fmt.Printf("  offered now:    %s\n\n", taken.Offered)
		fmt.Println("Nothing has passed between you and an unverified key. If you do not recognize")
		fmt.Printf(commandText("it, forget it with /cogmer:peer-forget %s and try again, or pick another name.\n\n"), taken.Existing)
		return
	}
	fmt.Printf("\nYou already know a different key as %q.\n\n", taken.Name)
	fmt.Printf("  already known:  %s\n", taken.Existing)
	fmt.Printf("  offered now:    %s\n\n", taken.Offered)
	fmt.Println("If you expected these to be the same person, their key has changed — and a")
	fmt.Println("changed key is indistinguishable from somebody else's key sent in their name.")
	fmt.Println("That is what an interception looks like after the fact, so check with them on")
	fmt.Println("a call before recording it.")
	fmt.Print(commandText("\nIf they really do have a new key, /cogmer:peer-forget the old one first.\n"))
	fmt.Println("Forgetting takes nobody out of a room, so invite the new key to")
	fmt.Println("their rooms on purpose; the old key stays on the lists it was on.")
	fmt.Println("A colleague who made a user identity in cogmer does not come here: their machine")
	fmt.Println("proves the new identity with the key you verified, and keeps the name you gave them.")
	fmt.Println()
}

// resolvePeer finds a colleague by the name the user gives them, by their key, by the
// name they are shown by, or by a name followed by the end of their key, as a colleague
// whose name another key holds is shown (D-315, a name the user gave more than one key is
// shown with the end of each key; D-316, a colleague the user has not named is shown by
// their claim). A name derived from a key is a fingerprint shown beside a colleague,
// never something a user types, so it resolves nothing (D-317, a derived name is a
// fingerprint that nobody types).
func resolvePeer(m *Membership, arg string) (string, error) {
	pid, err := resolvePeerAs(m, arg)
	// A name a command printed is a quotation in which a character a person cannot see is an escape
	// (D-475, a name in cogmer's own words to a model is written as a quotation), and a shell passes
	// the escape on as typed, so a name that names nobody is read again with its escapes decoded.
	var none *noPeerCalledError
	if errors.As(err, &none) && strings.Contains(arg, `\`) {
		var decoded string
		if json.Unmarshal([]byte(`"`+arg+`"`), &decoded) == nil && decoded != arg {
			if p, derr := resolvePeerAs(m, decoded); derr == nil {
				return p, nil
			}
		}
	}
	return pid, err
}

// resolveForCommand is resolvePeer for a command run in a session, which, when the session is in a room,
// also reaches a guest of that room by every name the room shows them by (resolveInRoom), so that a name a
// page or the colleague list shows reaches its colleague from every command.
func resolveForCommand(m *Membership, self, session, arg string) (string, error) {
	if session != "" {
		if r, ok := m.RoomForSession(session); ok {
			return resolveInRoom(m, r.RoomID, self, arg)
		}
	}
	return resolvePeer(m, arg)
}

// resolvePeerAs is resolvePeer for arg as typed.
func resolvePeerAs(m *Membership, arg string) (string, error) {
	if err := CheckUserID(arg); err == nil {
		return arg, nil
	}
	known, err := m.KnownPeers()
	if err != nil {
		return "", err
	}
	// The names this machine shows its colleagues by, which the view shows too, so that a
	// command finds whom the user sees (D-316).
	names := m.names()
	// A name typed as the view shows one colleague, compared as the view compares names, reaches that
	// colleague before any reading of it as a name with the end of a key, so that every name shown can
	// be typed (D-316).
	if k, ok := names.shownAlone(arg); ok {
		return k, nil
	}
	var matches []string
	for _, p := range known {
		if p.Name != "" && sameName(p.Name, arg) {
			matches = append(matches, p.PeerID)
		}
	}
	standIn, given := false, len(matches) > 1
	if len(matches) == 0 {
		// A colleague the user has not named is shown by their claim without the end of their key
		// when no other colleague is shown by a name that looks like it, and that name reaches them;
		// a form that reads both as such a claim and as a name with the end of a key names nobody
		// (D-316).
		matches = names.resolveStandIn(arg)
		for _, k := range names.resolveAlone(arg) {
			if !slices.Contains(matches, k) {
				matches = append(matches, k)
			}
		}
		standIn = len(matches) > 1
	} else {
		// A name the user gave may hold a full stop, a space or characters a key is written in, with
		// which a name with the end of a key may also be typed, so a form that reads both ways names
		// nobody (D-316).
		for _, k := range names.resolveStandIn(arg) {
			if !slices.Contains(matches, k) {
				matches, standIn = append(matches, k), true
			}
		}
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return "", &noPeerCalledError{arg}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%q names %d different keys, so it names nobody. Say which:", arg, len(matches))
	for _, k := range matches {
		state := "not verified"
		if m.IsVerified(k) {
			state = "verified"
		}
		fmt.Fprintf(&b, "\n  %s, %s (%s)", m.calledText(k), k, state)
	}
	if given {
		// A name the user gave more than one key is never settled for them; each key
		// is reached by its name with the end of its key (D-315).
		b.WriteString(commandText("\n\nYou gave this name to more than one key. Use the name shown with the end of the key,\nor the key, and rename all but one with /cogmer:peer-rename <name shown or key> <new name>."))
		b.WriteString("\nTwo keys under one name is also what a substituted key looks like, so if you did")
		b.WriteString("\nnot knowingly name both, ask the person which is theirs over a channel you can")
		b.WriteString(commandText("\nrecognize them on, and /cogmer:peer-forget the other."))
		return "", errors.New(b.String())
	}
	if standIn && strings.Contains(arg, ".") {
		b.WriteString("\n\nThis reads as a name you gave and as a name with the end of a key. Type the")
		b.WriteString("\nmark as " + standInMark + " to mean the end of a key, or use the whole key.")
		return "", errors.New(b.String())
	}
	if standIn {
		// The end of a key can be made to be any characters, so two keys that end
		// alike are told apart by the whole key (D-315).
		b.WriteString("\n\nThese keys end in the same characters. Use more of the end of the key, or the")
		b.WriteString("\nwhole key, to say which.")
		return "", errors.New(b.String())
	}
	b.WriteString("\n\nTwo keys under one name is what a substituted key looks like once it has been")
	b.WriteString("\nrecorded. If you did not knowingly record both, ask the person which is theirs")
	b.WriteString(commandText("\nover a channel you can recognize them on, and /cogmer:peer-forget the other."))
	return "", errors.New(b.String())
}

func withMembership(fn func(*Membership, *Identity)) {
	id, err := LoadIdentity()
	if err != nil {
		log.Fatalf("identity: %v", err)
	}
	m, err := OpenMembership()
	if err != nil {
		log.Fatalf("membership: %v", err)
	}
	defer m.Close()
	fn(m, id)
}

func runPeers() {
	withMembership(func(m *Membership, id *Identity) {
		known, err := m.KnownPeers()
		if err != nil {
			log.Fatalf("peers: %v", err)
		}
		// The guests of the user's rooms this machine does not know are listed after the colleagues
		// it knows, so that the list holds everyone a room's page names.
		unknown := unknownGuestsText(m, id.Peer())
		defer fmt.Print(unknown)
		if len(known) == 0 && unknown == "" {
			// The first thing a new user sees, so it points at the ordinary path, an
			// invitation by link (D-404), and never at `allow`, which D-165 reserves for
			// scripts and tests.
			fmt.Println("No colleagues yet. A colleague is added by inviting them to a room, from")
			fmt.Println("the session that is in it:")
			fmt.Println()
			fmt.Println(commandText("  /cogmer:room-invite <what you call them>"))
			fmt.Println()
			fmt.Println("That gives you a link to send them, and you confirm their reply with your passkey.")
			return
		}
		var unfinished []string
		ids := make([]string, len(known))
		for i, p := range known {
			ids[i] = p.PeerID
		}
		reported, shown := reportedNames(ids), m.ShownNames()
		for _, p := range known {
			if p.VerifiedAt == "" {
				unfinished = append(unfinished, p.PeerID)
			}
			fmt.Print(formatPeer(p, reported[p.PeerID], shown[p.PeerID]))
		}
		// A name the user gave more than one key is shown with the end of each key, and
		// the list says so beside them (D-315).
		for _, c := range m.NameClashes() {
			fmt.Printf("\n%s\n", clashNotice(m, c))
		}
		// Named, not counted. A tally of withheld rooms gives the user nothing to act on;
		// which colleague it is and what to type do (D-188).
		for _, who := range unfinished {
			fmt.Print(unverifiedAdvice(m, who))
		}
	})
}

// unknownGuestsText lists, for each room the user's turns here are in, the guests this machine does
// not know, such as one a colleague let in, by the name the room's status shows them by, with their
// key and the way to remove one, or is empty when there are none.
func unknownGuestsText(m *Membership, self string) string {
	rooms, err := m.Rooms()
	if err != nil {
		return ""
	}
	var b strings.Builder
	for _, r := range rooms {
		g, err := m.Guests(r.RoomID)
		if err != nil {
			continue
		}
		var unknown []string
		for _, p := range g {
			if p != self && !m.Knows(p) {
				unknown = append(unknown, p)
			}
		}
		if len(unknown) == 0 {
			continue
		}
		// Each is named as the room's page names them, by the name a colleague who vouched for them gave
		// them where there is one (D-471), with the name they give themselves beside it when it differs.
		name := m.roomNamer(m.RoomTrust(r.RoomID, self), g)
		claims := reportedNames(unknown)
		fmt.Fprintf(&b, "\nIn %s, a colleague let in these guests, whom this machine does not know:\n", r.RoomName)
		for _, p := range unknown {
			shown := name(p)
			line := peerNameText(p, shown)
			if c := claims[p]; c != "" && !sameName(c, shown) && !strings.HasPrefix(shown, c+standInMark) {
				line += " (calls themselves " + quotedName(c) + ")"
			}
			// The name derived from their key is said to be that, and the name shown to be the one their
			// turns and the room's page carry, so that the derived name is not taken for what they are
			// shown by.
			if shown != PeerName(p) {
				line += ", as their turns and the room's page name them; name derived from their key: " + PeerName(p) + ";"
			}
			fmt.Fprintf(&b, "  %s  %s\n", line, p)
		}
	}
	if b.Len() == 0 {
		return ""
	}
	b.WriteString(commandText("\nTo remove one of them from a room, send /cogmer:room-remove <name shown or key> in a session in that room.\n"))
	return b.String()
}

func runAllow(args []string) {
	if len(args) == 0 {
		log.Fatal("usage: cogmer allow <identifier> [name]")
	}
	name := ""
	if len(args) > 1 {
		name = sanitizeName(strings.Join(args[1:], " "))
	}
	withMembership(func(m *Membership, id *Identity) {
		if err := CheckUserID(args[0]); err != nil {
			log.Fatalf("allow: %v", err)
		}
		// Only a passkey user is recorded as a colleague to pair with (D-370, a passkey user
		// counts only with a stamp from cogmer's stamp service).
		if err := refuseColleagueWithoutPasskey(args[0]); err != nil {
			log.Fatalf("allow: %v", err)
		}
		// A colleague already known keeps the name the user gave them: renaming waits on the user's
		// message (D-479), and a name changed here would let a card for a passkey act name the wrong
		// person (D-482, a request the user's message did not make is put to the user as a question
		// whose safe answer is the easier one).
		if m.Knows(args[0]) {
			log.Fatalf("allow: %s is known already; rename a colleague with /cogmer:peer-rename", m.calledText(args[0]))
		}
		// A colleague has a name only when the user gives one (D-313); given none, they
		// are recorded unnamed and shown by their claim
		// (D-316).
		if err := m.Record(args[0], name, "the allow command"); err != nil {
			explainNameTaken(err)
			log.Fatalf("allow: %v", err)
		}
		if err := m.RecordColleague(id, args[0]); err != nil {
			fmt.Printf("recorded here, but your other machines were not told: %v\n", err)
		}
		called := m.calledText(args[0])
		fmt.Printf("recorded %s — UNVERIFIED.\n", called)
		fmt.Println("nothing yet says this key is theirs rather than someone who intercepted it.")
		fmt.Print(unverifiedAdvice(m, args[0]))
	})
}

// unverifiedAdvice says how a colleague recorded but not verified, peer, becomes verified: an
// invitation link and its reply verify a colleague (D-404), and /cogmer:room-invite makes one
// only for a name no colleague of the user's has, so the recorded one is forgotten first. The
// commands name the colleague in a form a shell passes on as it is (typedName).
func unverifiedAdvice(m *Membership, peer string) string {
	return fmt.Sprintf(commandText("\nNothing passes between you and %[1]s until they are verified, which an\n"+
		"invitation link and its reply do. Forget them with /cogmer:peer-forget %[2]s, then\n"+
		"invite them with /cogmer:room-invite %[3]s from the session that is in your room,\n"+
		"which gives you a link to send them.\n"), m.calledText(peer), m.typedName(peer), m.inviteName(peer))
}

func runRename(args []string) {
	if len(args) < 2 {
		log.Fatal(commandText("usage: /cogmer:peer-rename <peer> <new name>"))
	}
	withMembership(func(m *Membership, id *Identity) {
		pid, err := resolveForCommand(m, id.Peer(), sessionID(), args[0])
		if err != nil {
			log.Fatal(err)
		}
		if gateWords(m, actRequest{Act: actRename, Peer: pid, Operand2: joinedArgs(args[1:])}, args[0], joinedArgs(args[1:])) == refused {
			os.Exit(1)
		}
		text, err := renamePeer(m, id, args[0], strings.Join(args[1:], " "))
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(text)
	})
}

// renamePeer changes the name this user gives a colleague and nothing else: whether
// they are verified, and every room, stay as they were (D-257, a user renames a
// colleague with a command that changes the label and nothing else). The change goes
// to the user's other machines as a label does (D-228). It returns what to tell the
// user.
func renamePeer(m *Membership, id *Identity, who, name string) (string, error) {
	pid, err := resolveForCommand(m, id.Peer(), sessionID(), who)
	if err != nil {
		return "", err
	}
	if !m.Knows(pid) {
		return "", fmt.Errorf(commandText("no peer you call %q; run /cogmer:peer-list"), who)
	}
	newName := sanitizeName(name)
	if newName == "" {
		return "", errors.New(commandText("usage: /cogmer:peer-rename <peer> <new name>"))
	}
	old := m.calledText(pid)
	if newName == m.Label(pid) {
		return fmt.Sprintf("%s is already called %s.", old, quotedName(newName)), nil
	}
	if err := m.Allow(pid, newName); err != nil {
		var taken *NameTakenError
		if errors.As(err, &taken) {
			if !taken.ExistingVerified {
				return "", fmt.Errorf("%v. %s is unchanged", taken, old)
			}
			return "", fmt.Errorf(commandText("you already call a different peer %q, so %s is unchanged. Pick another name, or /cogmer:peer-forget the other one first."),
				taken.Name, old)
		}
		var derived *DerivedNameError
		if errors.As(err, &derived) {
			return "", fmt.Errorf("%v. %s is unchanged", derived, old)
		}
		return "", fmt.Errorf("rename: %w", err)
	}
	out := fmt.Sprintf("renamed %s to %s.", old, quotedName(newName))
	if newName != strings.TrimSpace(name) {
		out += fmt.Sprintf(" (The name was shortened to what a label can hold: %q.)", newName)
	}
	if err := m.RecordColleague(id, pid); err != nil {
		out += fmt.Sprintf("\nRenamed here, but your other machines were not told: %v", err)
	}
	return out, nil
}

func runForget(args []string) {
	if len(args) == 0 {
		log.Fatal(commandText("usage: /cogmer:peer-forget <peer>"))
	}
	withMembership(func(m *Membership, id *Identity) {
		// A name with a space reaches the command as more than one argument.
		who := joinedArgs(args)
		pid, err := resolveForCommand(m, id.Peer(), sessionID(), who)
		if err != nil {
			log.Fatal(err)
		}
		if !m.Knows(pid) {
			log.Fatalf(commandText("this machine does not know %s, so there is nobody to forget; /cogmer:room-remove takes a guest out of a room"), quotedName(who))
		}
		// Forgetting a colleague completes only on the user's passkey, on their page, where the daemon
		// forgets them on every machine of the user (D-478; D-228; D-073, forgetting a peer changes no
		// room's guest list).
		if !gatePasskey(m, id, actRequest{Act: actForget, Peer: pid}, who) {
			os.Exit(1)
		}
	})
}

func runRooms() {
	withMembership(func(m *Membership, id *Identity) {
		var waiting struct {
			Made      []linkWaiting `json:"made"`
			Confirmed []linkWaiting `json:"confirmed"`
		}
		_ = postLocal("/link/waiting", struct{}{}, &waiting)
		cur, _ := m.RoomForSession(sessionID())
		list, err := roomListText(m, id, cur.RoomID, waiting.Confirmed)
		if err != nil {
			log.Fatalf("rooms: %v", err)
		}
		if list == "" {
			fmt.Println(commandText("no rooms. /cogmer:room-create in an agent session makes one."))
			return
		}
		fmt.Print(commandText(list))
		// Invitations by link this machine made, until the reply is confirmed (D-404). They are not
		// rooms of the user's, so they follow the list, as the room page shows them apart from it.
		if len(waiting.Made) > 0 {
			fmt.Println("\ninvited by link, open until you confirm a reply or cancel the invitation:")
			for _, w := range waiting.Made {
				// One made from a session whose passkey's answer never came back here may or may not
				// have been confirmed on the signing page; this machine cannot tell, so it says so.
				note := ""
				if w.Unconfirmed {
					note = "  (made from a session; if the passkey confirmed it, its link exists)"
				}
				fmt.Printf("  %-24s %s%s\n", w.RoomName, w.For, note)
			}
			fmt.Println(commandText("To cancel one, send /cogmer:room-cancel-invite <name> in the room's session, or use its Cancel button on the room's page."))
		}
	})
}

// roomListText is the one list of rooms that /cogmer:room-list prints, or "" when there are none:
// the rooms a session on this machine joined, marked "joined" and the one whose identifier is cur
// with an asterisk, then, by name, each room a colleague let the user in to, each the user is
// joining by an invitation accepted here (confirmed), and each on the user's room list that no
// session here joined, each marked in the words the room list on the user's pages uses (D-188, a
// waiting offer is shown with the rooms). A room a colleague let the user in to holds no turns
// here until a session joins it, so it is not a joined room.
func roomListText(m *Membership, id *Identity, cur string, confirmed []linkWaiting) (string, error) {
	// A room the default keeps with no session here is listed as not joined on this machine, as it
	// is on the user's other machines (D-443, the user's first machine is their default machine
	// until the user designates another).
	rooms, err := m.SessionRooms()
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, r := range rooms {
		g, _ := m.Guests(r.RoomID)
		mark := " "
		if cur != "" && r.RoomID == cur {
			mark = "*"
		}
		note := ""
		if r.ShowOnly {
			note = "  show-only"
		}
		fmt.Fprintf(&b, "%s %-24s joined  %d in the room  %d session(s)%s\n",
			mark, r.RoomName, len(g), m.SessionsInRoom(r.RoomID), note)
	}
	type row struct{ name, says, note string }
	var rest []row
	for _, o := range m.Offers() {
		// Where the colleague's machine runs is said before any session of the user's takes part (D-506).
		rest = append(rest, row{o.RoomName, firstNonEmpty(m.shownText(o.Host), "Your colleague") + " let you in. Their machine: " +
			offerHostLine(m, o, time.Now()) + ". To bring Claude in, send /cogmer:room-join " + o.RoomName + " in a session.",
			m.offerEnclaveNote(id.User, o.Enclave)})
	}
	for _, w := range confirmed {
		says := "joining, waiting for " + nameOrColleague(w.From) + " to let you in."
		if w.Reply != "" {
			says += " The reply to send them: " + w.Reply
		}
		rest = append(rest, row{w.RoomName, says, ""})
	}
	if id.HasUser() {
		for _, r := range m.RoomsToJoin(id.User) {
			rest = append(rest, row{r.Name, "not joined on this machine. To bring Claude in, send /cogmer:room-join " + r.Name + " in a session.", ""})
		}
	}
	sort.SliceStable(rest, func(i, k int) bool { return rest[i].name < rest[k].name })
	for _, r := range rest {
		fmt.Fprintf(&b, "  %-24s %s\n", r.name, r.says)
		if r.note != "" {
			fmt.Fprintf(&b, "    %s\n", r.note)
		}
	}
	return b.String(), nil
}

func runCreateRoom(args []string) {
	original := args
	rest, showOnly := takeFlag(args, "--show-only")
	rest, another := takeFlag(rest, "--another")
	rest, enclave := takeFlag(rest, "--enclave")
	rest, listCustodians := takeFlag(rest, "--custodians")
	var allow []string
	for {
		var v string
		if rest, v = takeValue(rest, "--allow"); v == "" {
			break
		}
		allow = append(allow, v)
	}
	if len(rest) > 0 {
		log.Fatalf("create takes no argument but --show-only, --another, --enclave, --custodians and --allow <domain>, and was given %q", strings.Join(rest, " "))
	}
	if len(allow) > 0 && !enclave {
		log.Fatal("create: --allow names a domain whose operators may hold an enclave's machines, so it goes with --enclave")
	}
	if listCustodians {
		printCustodians()
		return
	}
	refuseWhenTheHostIsUnclear()
	withMembership(func(m *Membership, id *Identity) {
		// A cloud task's create founds, once its user approves the task, the room the approval
		// names; an enclave is named by its custodians as well, so its create is run again then.
		in := taskIntent{Op: "create", Args: original}
		if enclave {
			in = taskIntent{Op: "start"}
		}
		if needsUserIdentityFor(id, in) {
			return
		}
		if !another {
			if note := createRefusal(m, sessionID()); note != "" {
				fmt.Print(note)
				os.Exit(1)
			}
		}
		if gateWords(m, actRequest{Act: actCreate}) == refused {
			os.Exit(1)
		}
		r, err := createRoom(showOnly, enclave, allow)
		if err != nil {
			log.Fatalf("create: %v", err)
		}
		if enclave {
			fmt.Printf("created the enclave %s\n  %s\n", r.RoomName, r.RoomID)
			fmt.Print(enclaveNote)
			fmt.Printf("Machines on computers the people in the room control are always allowed. Hosted machines allowed: %s.\n", allowedText(allow))
		} else {
			fmt.Printf("created %s\n  %s\n", r.RoomName, r.RoomID)
		}
		if r.ShowOnly {
			fmt.Print(showOnlyNote(r))
		}
		bindInvokingSession(m, r)
		fmt.Printf("%s\n", watchLine(r.RoomName))
		// The session is told from the moment it is in the room how to keep its turns to itself and
		// how to leave, as a session that joins is, since a user asks their assistant (D-462, pausing
		// makes a session's turns private while the session goes on receiving its room).
		fmt.Print(sharingChoices())
		fmt.Print(commandText(stopForTheDay(r.RoomName, id.HasUser() && m.defaultMachine(id.User) == id.PeerID)))
		fmt.Println("\ninvite a colleague, by the name you call them:")
		fmt.Println(commandText("  /cogmer:room-invite <name>"))
	})
}

// printCustodians prints the domains this machine can offer as an enclave's custodians, none of
// which an enclave allows unless the user chooses it (D-374).
func printCustodians() {
	var res guestChangeResponse
	if err := postLocal("/room/guests", guestChangeRequest{Op: "custodians"}, &res); err != nil {
		log.Fatalf("the daemon did not answer: %v", err)
	}
	fmt.Println("Machines on computers the people in the room control are always allowed.")
	if len(res.Custodians) == 0 {
		fmt.Println("No operator's certificate is held here, so an enclave can allow no hosted machine.")
		return
	}
	fmt.Println("An enclave can also allow machines hosted by the operator of any of these domains, none by default:")
	for _, c := range res.Custodians {
		fmt.Printf("  %s\n", c)
	}
}

// allowedText names the custodians an enclave allows.
func allowedText(cs []string) string {
	if len(cs) == 0 {
		return "none"
	}
	return "the operators of " + strings.Join(cs, ", ")
}

// createRefusal says why a session that already has a room should not make another, and
// is empty for a session with none. A second room is a new room each time, and the
// session cannot be put in it, so a repeated command is refused unless the user asks for
// another with --another.
func createRefusal(m *Membership, sid string) string {
	if sid == "" {
		return ""
	}
	room, left, bound := m.SessionBinding(sid)
	if !bound {
		return ""
	}
	if left {
		return fmt.Sprintf("This session left %s and cannot be put in a different room, so a room made now would have no one of yours in it.\n"+
			"Nothing was created. To make another room from here anyway, run the command again with --another.\n", room.RoomName)
	}
	return fmt.Sprintf("This session is already in %s. Nothing was created.\n"+
		"A session cannot be moved to a second room, so a room made now could be entered only from another session. To make another room anyway, run the command again with --another.\n", room.RoomName)
}

// createRoom has the daemon found a room, since its first event is the user's invitation
// of themselves and every write to a room's database is the daemon's (D-240, a room's
// identifier is the hash of its creator and a random value).
func createRoom(showOnly, enclave bool, custodians []string) (Room, error) {
	var res guestChangeResponse
	if err := postLocal("/room/guests", guestChangeRequest{Op: "found", ShowOnly: showOnly, Enclave: enclave, Custodians: custodians,
		Founds: os.Getenv(taskNonceVar)}, &res); err != nil {
		return Room{}, fmt.Errorf("the daemon did not answer, so no room was created: %w", err)
	}
	if res.Error != "" || res.Room == nil {
		return Room{}, errors.New(firstNonEmpty(res.Error, "the daemon created no room"))
	}
	return *res.Room, nil
}

// refuseWhenTheHostIsUnclear stops a command that is about to write a room, a peer
// or an admission when the host it runs in cannot be told. Such a command binds the
// session that ran it, and with no way to name that session the room would be left
// with nobody in it. A terminal has no host and no error, and goes on as it always
// has (D-203).
func refuseWhenTheHostIsUnclear() {
	if _, err := currentHost(); err != nil {
		fmt.Printf("%v\nNothing was created or recorded.\n", err)
		os.Exit(1)
	}
}

// showOnlyNote says what a show-only room means on this machine, and what it does
// not. The setting is this person's own: it stops this machine's sessions receiving
// the room, and it cannot stop a colleague's machine doing so.
func showOnlyNote(r Room) string {
	return "\nThis room is show-only on this machine. Its conversation appears in the room view, and none of it\n" +
		"is given to your agent. Your own turns are still shared with the room's other members, and their\n" +
		"sessions receive them unless they chose show-only too. This is fixed for this room.\n"
}

func runJoin(args []string) {
	original := args
	args, showOnlyFlag := takeFlag(args, "--show-only")
	if len(args) == 0 {
		log.Fatal(commandText("usage: /cogmer:room-join <room or invitation link> [--show-only]"))
	}
	if isLinkArg(args[0], linkKindInvitation) {
		if !linkInMessage(args[0]) {
			os.Exit(1)
		}
		runJoinByLink(args[0])
		return
	}
	// A room is joined by its name, from the rooms on the user's list or offered to them, or by an
	// invitation link, which verifies the colleague who sent it (D-404, an invitation link and its reply
	// verify two colleagues over a channel they trust, with no call).
	if len(args) > 1 || strings.ContainsAny(args[0], "/@#") {
		fmt.Println("That is neither the name of a room on your list or offered to you, nor an invitation link.")
		fmt.Println("A colleague invites you to a room they made with a link, which you open to join it.")
		os.Exit(1)
	}
	joinNamed(args[0], showOnlyFlag, original, true)
}

// joinNamed puts the calling session in the room named name: one offered to the user, one on the
// user's room list, or one recorded here. gate is false only for a join the user's earlier act
// already allowed, such as opening the invitation link whose room it is.
func joinNamed(name string, showOnlyFlag bool, original []string, gate bool) {
	refuseWhenTheHostIsUnclear()
	withMembership(func(m *Membership, id *Identity) {
		if !id.HasUser() {
			// A join is run again once the user approves a cloud task or makes the identity on a
			// computer (D-388, a command in a cloud task runs once the user approves it; D-394, a
			// command typed on a computer before the identity exists runs once the identity is made).
			if needsUserIdentityFor(id, taskIntent{Op: "join", Args: original, RoomName: name}) {
				return
			}
		}
		if needsUserIdentity(id) {
			return
		}
		if gate && gateWords(m, actRequest{Act: actJoin, Operand: name}, name) == refused {
			os.Exit(1)
		}
		full := false
		var roomID, endpoint, host string
		var founding *EnclaveFounding
		// A name on its own may be an offer already delivered over the channel (D-105), which carries
		// the room, its identifier, the inviting machine's address and the inviting user.
		if o, ok := offerToJoin(m, name); ok {
			name, roomID, endpoint, host, full = o.RoomName, o.RoomID, o.Endpoint, o.Host, true
			founding = o.Enclave
			defer func() { _ = m.DropOffer(o.RoomID) }()
		}
		// A room is taken only from a passkey user, since no other carries a stamp (D-370, a
		// passkey user counts only with a stamp from cogmer's stamp service).
		if full && host != "" {
			if err := refuseColleagueWithoutPasskey(host); err != nil {
				fmt.Printf("This invitation was not taken: %v.\n", err)
				os.Exit(1)
			}
		}
		// The setting is the person's own and is fixed when a room is first recorded
		// here (D-200). A room already recorded keeps its setting, and a request for
		// the other one is refused before anything is written, so a refused join
		// admits nobody and records no address.
		showOnly := showOnlyFlag
		if full {
			if existing, ok := m.RoomByID(roomID); ok && !showOnlyFlag {
				showOnly = existing.ShowOnly
			}
			if err := m.CheckShowOnly(roomID, showOnly); err != nil {
				fmt.Printf("%v\n", err)
				os.Exit(1)
			}
		}
		if full {
			// A room learned from an offer: the guest did not create it, so its identity comes from
			// the offer rather than being invented.
			if err := m.promoteRoom(id.PeerID, roomID, name, showOnly); err != nil {
				log.Fatalf("join: %v", err)
			}
			if err := m.RecordEnclaveFounding(roomID, founding); err != nil {
				log.Fatalf("join: %v", err)
			}
			// Admit whoever offered the room. Synchronization is a pull in both directions, so a
			// guest that records the room and not its host can read that room and never be read.
			//
			// The address is recorded against the host and after the host is known, because
			// SetPeerEndpoint is an UPDATE: run before the row exists it matches nothing and the
			// only address anybody had is lost (D-103).
			if host != "" && m.Knows(host) {
				if err := m.SetPeerEndpoint(host, endpoint); err != nil {
					log.Fatalf("join: %v", err)
				}
				if err := m.Invite(roomID, host); err != nil {
					log.Fatalf("join: %v", err)
				}
				// The inviting machine has joined the room, and is where this machine first asks for
				// it, recorded under the identifier its address was recorded under until its own sync
				// request names the machine (D-103, an address belongs to a machine and is stored in one place).
				if err := m.RecordRoomMachine(roomID, host, host); err != nil {
					log.Fatalf("join: %v", err)
				}
			}
		}
		// A room on the user's room list, created or joined from another of the user's
		// machines or offered to the user there, is joined here by its name (D-228).
		if !full {
			if _, err := joinFromList(m, id, name, showOnlyFlag); err != nil {
				log.Fatalf("join: %v", err)
			}
		}
		r, err := m.FindRoom(name)
		if errors.Is(err, errNoSuchRoom) {
			// A room whose invitation the user accepted here, and whose inviting user has not let them
			// in yet, is one the user is joining, and the join works once that user opens the reply
			// (D-464, accepting an invitation by link is a pending join).
			if w, ok := pendingJoinNamed(m, name, time.Now()); ok {
				// This session joins by itself when it sent the join command with the invitation's link
				// (D-466, a session whose user sent the join with an invitation before being let in joins the room once let in).
				for _, wj := range waitingFor(homeDir(), sessionID(), time.Now()) {
					if wj.Room == w.Room {
						fmt.Printf("You are waiting for %s to let you in to %s. This session sent the join command with\n", nameOrColleague(w.From), w.RoomName)
						fmt.Println("the invitation, so it joins at your next message here, once they have.")
						return
					}
				}
				fmt.Print(commandText(pendingJoinText(w)))
				return
			}
			if offers := m.Offers(); len(offers) > 0 {
				fmt.Printf("No room named %q. Waiting for you:\n", name)
				for _, o := range offers {
					fmt.Printf("  %-20s from %s\n", o.RoomName,
						m.shownText(o.Host))
					if note := m.offerEnclaveNote(id.User, o.Enclave); note != "" {
						fmt.Printf("    %s\n", note)
					}
				}
				return
			}
			log.Fatalf("no room named %q. A colleague who has it invites you with a link.", name)
		}
		if err != nil {
			log.Fatal(err)
		}
		// A room the default keeps with no session here, which the user's room list did not
		// name, is joined with this session's choice of show-only, as one from the list is
		// (D-200, each machine joins a room show-only or not, and its choice never changes).
		if r.kept() {
			if err := m.promoteRoom(id.PeerID, r.RoomID, r.RoomName, showOnlyFlag); err != nil {
				log.Fatalf("join: %v", err)
			}
			if r, err = m.FindRoom(r.RoomID); err != nil {
				log.Fatal(err)
			}
		}
		if !full {
			// A room named on its own is one already recorded here, and the setting it
			// was recorded with stands (D-200).
			if err := m.CheckShowOnly(r.RoomID, showOnlyFlag || r.ShowOnly); err != nil {
				fmt.Printf("%v\n", err)
				os.Exit(1)
			}
		}
		// The session is bound BEFORE anything claims success. A session already
		// in another room cannot be moved (§12a), and printing "joined" and then
		// refusing reads as a half-completed join rather than a refused one.
		bindInvokingSession(m, r)
		// A session here has joined the room, so this machine is one of its machines.
		if err := m.RecordRoomMachine(r.RoomID, id.PeerID, id.Peer()); err != nil {
			log.Fatalf("join: %v", err)
		}
		// The room and this machine's joining it go on the user's room list, so the
		// user's other machines can join it by name and sync it with this one (D-228). A
		// machine an enclave does not admit holds none of it, so it stays off the list and
		// the offer stays there, from which the user's cloud sessions learn the machine that
		// invited them (D-371, a hosted user's cloud session in an enclave syncs with the
		// machines the enclave admits).
		if why := enclaveJoinRefusal(m, id, r.RoomID); why != "" {
			fmt.Printf("%s\n", why)
		} else if err := m.RecordRoomOnList(id, r.RoomID, r.RoomName, withMachine(id.PeerID)); err != nil {
			fmt.Printf("joined here, but your other machines were not told: %v\n", err)
		}
		fmt.Printf("joined %s. %s\n", r.RoomName, watchLine(r.RoomName))
		if r.ShowOnly {
			fmt.Print(showOnlyNote(r))
		}
		// The colleague who let the user in is named with where their machine runs, the line a user is
		// shown before taking part in a room a colleague let them in to (D-506, a colleague is shown where
		// a newcomer's machine runs before admitting them). A room joined from the user's list names
		// that colleague by the room's own record of who let the user in.
		if host == "" {
			host = roomInviterOf(m, id, r)
		}
		if host != "" {
			fmt.Printf("you share %s with %s, who invited you. Their machine: %s.\n", r.RoomName, m.calledText(host), offerHostLine(m, Offer{RoomID: r.RoomID, Host: host}, time.Now()))
			if !m.IsVerified(host) {
				fmt.Printf("their key is UNVERIFIED, so nothing will sync yet.\n")
				fmt.Print(unverifiedAdvice(m, host))
			}
		}
		fmt.Println("Only this session joined: your other sessions stay out of the room unless you join them too.")
		fmt.Print(sharingChoices())
		fmt.Print(commandText(stopForTheDay(r.RoomName, id.HasUser() && m.defaultMachine(id.User) == id.PeerID)))
	})
}

// runLeave takes THIS session out of its room. Membership is held by a session
// (§3.6), so leaving is per-session: a peer with three sessions in a room leaves
// three times, and that follows from where membership lives rather than being a
// quirk.
//
// It leaves the room's history alone, so the browser view keeps the accumulated
// transcript at the moment a person stops adding to it (D-071). A machine whose last
// session leaves keeps the room's turns and stays named on the user's room list as one
// that joined it (D-449, a machine whose last session leaves a room keeps its turns and
// its place on the user's room list).
func runLeave() {
	sid := sessionID()
	if sid == "" {
		fmt.Println(commandText("no agent session to take out of a room — run /cogmer:room-leave inside"))
		fmt.Println("the session you want to remove. Membership is held by a session, so")
		fmt.Println("there is nothing at a terminal to leave.")
		return
	}
	withMembership(func(m *Membership, _ *Identity) {
		// Leaving waits on the user's message, as every act on the user's own sharing does (D-479). A
		// session in no room has nothing to leave, and is told so without spending a message.
		if r, ok := m.RoomForSession(sid); ok {
			if gateWords(m, actRequest{Act: actLeave, RoomID: r.RoomID}, r.RoomName) == refused {
				os.Exit(1)
			}
		}
		room, err := m.LeaveSession(sid)
		if err != nil {
			// A session waiting to join a room once its user is let in is taken out of that wait,
			// since its user has asked for it to be in no room (D-466, a session whose user sent the join with an invitation before being let in joins the room once let in).
			if _, ok := m.RoomForSession(sid); !ok {
				if rooms := dropWaitingFor(homeDir(), sid, time.Now()); len(rooms) > 0 {
					fmt.Printf("This session will not join %s once you are let in. It was in no room yet.\n", strings.Join(rooms, " or "))
					return
				}
			}
			fmt.Printf("%v\n", err)
			return
		}
		// The room records that this session left, so that colleagues' pages and sessions tell it from a
		// quiet session (D-521, a session leaving its room is recorded in the room for every colleague).
		// A daemon that does not answer leaves the room unwritten, and the leave stands.
		told := postLocal("/room/session/left", sessionLeftRequest{Session: sid}, &map[string]bool{}) == nil
		fmt.Printf("this session has left %s. It stops sending its turns and stops receiving colleagues'.\n", room.RoomName)
		if told {
			fmt.Println("Your colleagues' pages show that a session of yours left the room, and their sessions are told.")
		}
		fmt.Printf(commandText("To keep its turns to itself and still receive colleagues', rejoin with /cogmer:room-join %s\n"), room.RoomName)
		fmt.Print(commandText("and run /cogmer:room-pause; /cogmer:room-resume shares its turns again.\n\n"))
		fmt.Println("Nothing is hidden or undone: the room's history is unchanged, still readable")
		fmt.Printf(commandText("with /cogmer:room-log, and still shown at http://%s.\n"), addr())
		fmt.Println("What you already published stays in the room; leaving does not un-say it.")
		fmt.Printf("\nThis session may rejoin %s. It may not join a different one — what it has\n", room.RoomName)
		fmt.Println("been told cannot be withdrawn from its context.")

	})
}

func runGuests() {
	withMembership(func(m *Membership, id *Identity) {
		r := sessionRoom(m)
		g, err := m.Guests(r.RoomID)
		if err != nil {
			log.Fatalf("guests: %v", err)
		}
		reach, self, up, refusing := fetchPeers(r.RoomID)
		var rows []guestRow
		names := m.shownAs(g)
		trust := m.RoomTrust(r.RoomID, id.Peer())
		vouchName, _ := m.vouchNames(trust)
		founders := roomFounders(m, id, r)
		for _, p := range g {
			row := guestRow{Name: names[p], ID: p, Self: p == id.Peer(), Founder: founders[p]}
			row.Trust, row.Name = guestTrust(m, trust, p, row.Name, vouchName)
			if !row.Self {
				row.Host = m.colleagueHostLine(p, time.Now())
			}
			rows = append(rows, row)
		}
		// A user removed from the room is no longer on its list, and is told so here,
		// by whom and from which turns on (D-241).
		removal, removed := localRemoval(m, id, r)
		if removed && !slices.Contains(g, id.Peer()) {
			for i := range rows {
				rows[i].Removed = true
			}
			rows = append([]guestRow{{Name: "you", ID: id.Peer(), Self: true}}, rows...)
		}
		renderGuests(os.Stdout, r.RoomName, rows, reach, self, up)
		renderRemovedColleagues(os.Stdout, roomRemovals(m, id, r, g))
		renderRemoval(os.Stdout, removal, removed, refusing)
		// The invitations by link to the room that wait for a reply are listed with who is in it, so
		// that a session asked which invitations are open answers from them.
		var waiting struct {
			Made []linkWaiting `json:"made"`
		}
		if up && postLocal("/link/waiting", struct{}{}, &waiting) == nil {
			renderOpenInvitations(os.Stdout, r, waiting.Made)
		}
		// Removing a guest is asked for in a session, where the question is shared with the room, so
		// the status names the page's way first (D-235, a room's one guest list, changed by any guest).
		if !removed {
			fmt.Print("\n" + commandText("To remove a colleague from the room for everyone, use the Remove button beside them on the room's page, or\n"+
				"send /cogmer:room-remove <name> in a session in the room. To let a removed colleague you know back in,\n"+
				"press Invite a colleague by link on the room's page and type their name: one passkey tap adds them at once,\n"+
				"with no link, as /cogmer:room-invite <name> does. Someone you do not know, such as someone reached through\n"+
				"a colleague who was removed, gets an invitation link from the same field, which their reply completes.\n"))
		}
		if removed {
			fmt.Println("\nThis session's turns stay on this machine while you are removed from the room. This session stays in it, and shares again once a colleague lets you back in, with no need to join.")
		} else {
			fmt.Print("\n" + sharingStatus(m, sessionID()))
		}
	})
}

// renderOpenInvitations lists the invitations by link to r, made on this machine, that no reply has
// answered and nobody cancelled, with the command that cancels one.
func renderOpenInvitations(w io.Writer, r Room, made []linkWaiting) {
	var open []string
	for _, l := range made {
		if l.Room == r.RoomID {
			open = append(open, quotedName(l.For))
		}
	}
	sort.Strings(open)
	fmt.Fprintln(w)
	if len(open) == 0 {
		fmt.Fprintf(w, "No invitation by link to %s made on this machine is open.\n", r.RoomName)
		return
	}
	fmt.Fprintf(w, "Open invitations by link to %s, made on this machine and waiting for a reply: %s.\n", r.RoomName, strings.Join(open, ", "))
	fmt.Fprint(w, commandText("To cancel one, send /cogmer:room-cancel-invite <name> in a session in the room, or use Cancel the invitation on the room's page.\n"))
}

// roomFounders is the users whose own invitation of themselves founded the room, as its events hold
// them, so that the room status says who made the room.
func roomFounders(m *Membership, id *Identity, r Room) map[string]bool {
	out := map[string]bool{}
	if !m.EventListed(r.RoomID) {
		return out
	}
	d := &Daemon{id: id, members: m}
	defer d.closeStores()
	store, err := d.storeFor(r.RoomID)
	if err != nil {
		return out
	}
	g, _, err := d.resolveRoomGuests(store, r.RoomID)
	if err != nil {
		return out
	}
	for _, c := range g.Changes {
		if c.Kind == GuestInvite && c.Author == c.Subject {
			out[c.Subject] = true
		}
	}
	return out
}

// offerHostLine is inviterHostLine for a command, which reads the invitations accepted on this machine
// from the state directory.
func offerHostLine(m *Membership, o Offer, now time.Time) string {
	for _, a := range linkAwaitingIn(homeDir(), now) {
		if a.Room == o.RoomID && a.Inviter == o.Host && a.Runs != nil {
			line, _, _ := m.hostLine(o.Host, a.Runs, now)
			return line
		}
	}
	return m.colleagueHostLine(o.Host, now)
}

// offerToJoin is the offer a join by name takes its room from. An offer of a room this machine
// already holds for its turns is dropped and not taken, since its sender may not be the colleague who
// let the user in: a colleague's machine offers each room it shares with the user once the two
// verify each other (D-105, an invitation is delivered to a paired guest as an offer over the paired
// channel), and the room's own events say who let the user in.
func offerToJoin(m *Membership, name string) (Offer, bool) {
	o, ok := m.FindOffer(name)
	if !ok {
		return Offer{}, false
	}
	if _, held := m.RoomByID(o.RoomID); held {
		_ = m.DropOffer(o.RoomID)
		return Offer{}, false
	}
	return o, true
}

// roomInviterOf is the colleague whose latest counted invitation of the user the room's events hold,
// or "" when they hold none from a colleague.
func roomInviterOf(m *Membership, id *Identity, r Room) string {
	if !m.EventListed(r.RoomID) {
		return ""
	}
	d := &Daemon{id: id, members: m}
	defer d.closeStores()
	store, err := d.storeFor(r.RoomID)
	if err != nil {
		return ""
	}
	// Only an invitation the room's list counts let the user in, and the latest one is the colleague
	// who let them in last, after a removal as at the start.
	list, _, err := d.resolveRoomGuests(store, r.RoomID)
	if err != nil {
		return ""
	}
	self, by := id.Peer(), ""
	for _, c := range list.Changes {
		if c.Kind == GuestInvite && c.Subject == self && c.Author != self {
			by = c.Author
		}
	}
	return by
}

// removedColleague is a colleague removed from a room and not let in again, with each guest who removed
// them, as the room status names them, and when the latest removal says it was made.
type removedColleague struct {
	Name string
	By   []string
	At   string
}

// roomRemovals is each colleague the room's events say was removed, other than the user, whom the room's
// list does not admit now, with who removed them, so that a session asked who removed whom reads it
// rather than guessing (D-520, a session is told at its next prompt who removed a colleague from its room).
// Each name a person chose is a quotation, since the room status is read by a model (D-475, a name in
// cogmer's own words to a model is written as a quotation).
func roomRemovals(m *Membership, id *Identity, r Room, admitted []string) []removedColleague {
	if !m.EventListed(r.RoomID) {
		return nil
	}
	d := &Daemon{id: id, members: m}
	defer d.closeStores()
	store, err := d.storeFor(r.RoomID)
	if err != nil {
		return nil
	}
	return removalsIn(store, m, id.Peer(), r.RoomID, admitted)
}

// removalsIn is roomRemovals from the room's store, for the user self.
func removalsIn(store *Store, m *Membership, self, roomID string, admitted []string) []removedColleague {
	evs, err := store.GuestEventsOfKind(roomID, GuestRevoke)
	if err != nil {
		return nil
	}
	// Only a standing removal, one no counted let-back-in lifted, is named, so a colleague let back in
	// and removed again is named with who removed them this time alone.
	standing := map[string]bool{}
	if list, _, err := (&Daemon{members: m}).resolveRoomGuests(store, roomID); err == nil {
		for u := range list.Admitted {
			for _, r := range list.Standing(u) {
				standing[r.EventID] = true
			}
		}
	}
	in := map[string]bool{}
	for _, u := range admitted {
		in[u] = true
	}
	var users []string
	for _, e := range evs {
		if g, ok := guestEventFrom(e); ok {
			users = append(users, g.Subject, e.PeerID)
		}
	}
	shown := m.shownAs(users)
	name := func(u string) string {
		if u == self {
			return "you"
		}
		return peerNameText(u, shown[u])
	}
	byUser := map[string]*removedColleague{}
	var order []string
	now := time.Now()
	for _, e := range evs {
		g, ok := guestEventFrom(e)
		if !ok || g.Subject == self || in[g.Subject] || !standing[e.ID()] {
			continue
		}
		c, ok := byUser[g.Subject]
		if !ok {
			c = &removedColleague{Name: name(g.Subject)}
			byUser[g.Subject] = c
			order = append(order, g.Subject)
		}
		if by := name(e.PeerID); !slices.Contains(c.By, by) {
			c.By = append(c.By, by)
		}
		if t, err := time.Parse(time.RFC3339Nano, e.Timestamp); err == nil {
			c.At = turnTime(t, now)
		}
	}
	out := make([]removedColleague, 0, len(order))
	for _, u := range order {
		out = append(out, *byUser[u])
	}
	return out
}

// renderRemovedColleagues lists the colleagues removed from the room, by whom and when.
func renderRemovedColleagues(w io.Writer, rs []removedColleague) {
	if len(rs) == 0 {
		return
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Removed from the room, and not let in again:")
	for _, c := range rs {
		at := ""
		if c.At != "" {
			at = " at " + c.At
		}
		fmt.Fprintf(w, "  %s, removed by %s%s\n", c.Name, strings.Join(c.By, " and "), at)
	}
}

// localRemoval reads this machine's record of its user's removal from a room, which is
// in the room's own events, so the room status says it whether or not a daemon runs.
func localRemoval(m *Membership, id *Identity, r Room) (removalSummary, bool) {
	d := &Daemon{id: id, members: m}
	defer d.closeStores()
	return d.removalFrom(r.RoomID)
}

// renderRemoval says that the user was removed from the room, by whom and from which
// of their turns on, and that their sessions keep their turns; or, when this machine
// holds no revocation and the room's guests refuse it, that they are refusing it and
// what that usually means, and no more (D-241).
func renderRemoval(w io.Writer, s removalSummary, removed, refusing bool) {
	switch {
	case removed:
		fmt.Fprintln(w)
		fmt.Fprintln(w, "YOU WERE REMOVED FROM THIS ROOM. "+s.sentence())
		fmt.Fprintln(w, "The room up to then stays readable here.")
		fmt.Fprintln(w, stayOnMachine)
		if s.Resuming {
			fmt.Fprintln(w, s.resumingLine())
		}
	case refusing:
		fmt.Fprintln(w)
		fmt.Fprintln(w, "The people in the room are refusing this machine, which usually means you were removed from the room.")
	}
}

// fetchPeers asks the running daemon whom it can reach for one room: its colleagues,
// one line each, the user's own machines that joined it, one line each, and whether
// its guests are refusing this machine (D-194; D-241). The answer lives in the daemon,
// which is the process that tries, so a command that is a separate process has to ask
// it. The third result is false when no daemon answered.
func fetchPeers(roomID string) (peers []uiPeer, self *uiSelf, up, refusing bool) {
	c := localClient(2 * time.Second)
	resp, err := c.Get("http://" + addr() + "/peers?room=" + url.QueryEscape(roomID))
	if err != nil {
		return nil, nil, false, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, false, false
	}
	var body struct {
		Peers    []uiPeer `json:"peers"`
		Self     *uiSelf  `json:"self"`
		Refusing bool     `json:"refusing"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return nil, nil, false, false
	}
	return body.Peers, body.Self, true, body.Refusing
}

type guestRow struct {
	Name string
	ID   string
	Self bool
	// Founder says the guest made the room.
	Founder bool
	// Trust says whether the user verified the guest, accepts them through a colleague's vouch, or
	// holds their turns back (D-470, a room accepts the people its verified members verified).
	Trust string
	// Removed says the user was removed from the room, so that nothing is said of the guest's turns
	// reaching the user or of reaching their machine, since no turn passes either way.
	Removed bool
	// Host is where a colleague's machine runs, in the one line the pages show of it (D-506, a
	// colleague is shown where a newcomer's machine runs before admitting them), so that an assistant
	// asked says what the room's page says.
	Host string
}

// removedRowLine is what the room status says of each colleague to a user removed from the room.
const removedRowLine = "no turn passes between you and them, since you were removed from the room"

// guestTrust is how the room status describes whether the user accepts a guest's turns, and the
// name to show them by: the user's own name for them, or for a guest accepted through a vouch whom
// the user has not named, the name the colleague who vouched for them gave them (D-471, a guest
// accepted through a chain is shown by the name the guest who verified them gave them). Each name a
// person chose is a quotation, since the room status is read by a model (D-475, a name in cogmer's
// own words to a model is written as a quotation).
func guestTrust(m *Membership, t *roomTrust, peer, shown string, vouchName map[string]string) (string, string) {
	// byText is a guest before peer in the chain, as the user knows them.
	byText := func(u string) string {
		if u == t.self {
			return "you"
		}
		if n := vouchName[u]; n != "" {
			return peerNameText(u, n)
		}
		return m.calledText(u)
	}
	if peer == t.self {
		return "", peerNameText(peer, shown)
	}
	if m.IsVerified(peer) {
		return "verified by you", peerNameText(peer, shown)
	}
	if v, ok := t.vouchFor(peer); ok {
		name := shown
		if vouchName[peer] != "" && m.Label(peer) == "" {
			name = vouchName[peer]
		}
		by := byText(v.By)
		return vouchText(v, by) + ": verified by " + by + ", not by you, and their turns reach you", peerNameText(peer, name)
	}
	if through, ok := t.keptFrom(peer); ok {
		return brokenChainText(byText(through)) + ": their turns from before then reach you, and " + noLongerPass + " until an invitation link between them and you, or between them and someone in the room you verified, puts it right", peerNameText(peer, shown)
	}
	return "UNVERIFIED: you have not verified them and no colleague you verified vouched for them, so their turns are held back", peerNameText(peer, shown)
}

// noLongerPass is what the room status says of a colleague a broken link cut off, which also decides
// how it says whether this machine reaches theirs.
const noLongerPass = "new turns no longer pass between you and them"

// renderGuests lists who may enter a room and, for each colleague, whether this
// machine can reach them. A colleague this machine cannot reach looks the same as a
// quiet room, so it is said in words beside their name and not left to a log.
func renderGuests(w io.Writer, room string, rows []guestRow, reach []uiPeer, self *uiSelf, daemonUp bool) {
	fmt.Fprintf(w, "%s\n", room)
	if self != nil && self.Failing {
		// Said before the colleagues, because it is the cause of the others: a machine
		// nobody can reach does not hand its turns to anybody, since peers pull.
		fmt.Fprintf(w, "  THIS MACHINE CANNOT BE REACHED through its relay%s, so colleagues do not receive\n", selfFailingFor(self))
		fmt.Fprintf(w, "%s", commandText("  your turns. /cogmer:self-restart restarts the daemon.\n"))
	}
	byID := map[string]*uiPeer{}
	for i := range reach {
		if reach[i].PeerID != "" {
			byID[reach[i].PeerID] = &reach[i]
		}
	}
	unreachable := false
	for _, g := range rows {
		mine := ""
		if g.Self {
			mine = "  (you)"
		}
		if g.Founder {
			mine += "  (made the room)"
		}
		fmt.Fprintf(w, "  %-22s %s%s\n", g.Name, g.ID[:32]+"…", mine)
		if g.Self {
			// The user's own machines that joined the room, one by one, since the user
			// acts on each (D-194).
			for _, p := range reach {
				if p.Own {
					fmt.Fprintf(w, "    your machine %s: %s\n", p.Name, ownReachLine(p, daemonUp))
				}
			}
			continue
		}
		if g.Removed {
			fmt.Fprintf(w, "    %s\n", removedRowLine)
			continue
		}
		if g.Trust != "" {
			fmt.Fprintf(w, "    %s\n", g.Trust)
		}
		if g.Host != "" {
			fmt.Fprintf(w, "    Host: %s\n", g.Host)
		}
		line := reachLine(byID[g.ID], daemonUp)
		if line == "reachable" && strings.Contains(g.Trust, noLongerPass) {
			// Reaching their machine moves no turn while the link is broken, so the line says both.
			line = "this machine reaches theirs, but no new turn passes until that is put right"
		} else if line == "reachable" && byID[g.ID].Presence != "" {
			// What their machines report of their sessions in the room, in the words the room's page
			// shows beside them, worked out once by the daemon for both (presenceOf).
			line = "reachable, and " + byID[g.ID].Presence
		}
		fmt.Fprintf(w, "    %s\n", line)
		if strings.HasPrefix(line, "NOT REACHABLE") {
			unreachable = true
		}
	}
	if unreachable {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "Nothing passes between you and a colleague this machine cannot reach, so their turns")
		fmt.Fprintln(w, commandText("do not arrive here, and the room looks quiet. They can run /cogmer:self-status to see"))
		fmt.Fprintln(w, "whether this machine can be reached from theirs, and whether their daemon is running.")
	}
}

// ownReachLine says whether this machine can reach one of the user's own machines.
func ownReachLine(p uiPeer, daemonUp bool) string {
	if daemonUp && p.NoAddress {
		return "no address is recorded for it here, so nothing here tries to reach it"
	}
	return reachLine(&p, daemonUp)
}

// selfFailingFor says for how long this daemon has been unreachable, in a few words.
func selfFailingFor(s *uiSelf) string {
	switch {
	case s.Detached != "":
		return " (not attached to a relay for " + s.Detached + ")"
	case s.FailingFor != "":
		return " (for " + s.FailingFor + ", " + shortReason(s.Error) + ")"
	}
	return ""
}

// reachLine says in a few words whether this machine can reach one colleague.
func reachLine(p *uiPeer, daemonUp bool) string {
	switch {
	case !daemonUp:
		return "can this machine reach them: unknown, because the daemon is not running"
	case p == nil:
		return "no address is recorded for them, so nothing here tries to reach them"
	case p.Online:
		return "reachable"
	case p.Through:
		return "reached through other machines: this machine cannot reach theirs, and their latest turns came through a colleague's machine"
	case p.Trying != "" && p.Since == reachUnknown:
		return fmt.Sprintf("NOT REACHABLE: this machine has tried for %s and not got through (%s). %s", p.Trying, shortReason(p.Error), heardClause(p))
	case p.Trying != "":
		return fmt.Sprintf("NOT REACHABLE for %s, last reached %s (%s). %s", p.Trying, p.Since, shortReason(p.Error), heardClause(p))
	case p.Since == reachUnknown:
		return "checking whether they can be reached"
	default:
		return "last reached " + p.Since
	}
}

// heardClause says when the colleague last made a request of this machine. One who
// reached this machine a minute ago has a daemon that is running, so the fault is in
// reaching it, which is a different search from a daemon that was never started.
func heardClause(p *uiPeer) string {
	if p.HeardFrom == "" {
		return "They have not contacted this machine in that time either."
	}
	return "They last reached this machine " + p.HeardFrom + " ago."
}

// shortReason trims an error to the part a person can use: a timeout says the
// colleague did not answer, and the rest is a path through the code.
func shortReason(e string) string {
	switch {
	case e == "":
		return "no reason recorded"
	case strings.Contains(e, "deadline exceeded"):
		return "no answer"
	case strings.Contains(e, "refused"):
		return "refused"
	}
	if r := []rune(e); len(r) > 80 {
		return string(r[:80]) + "…"
	}
	return e
}

// noPeerCalledError is a name no colleague of the user's has.
type noPeerCalledError struct{ name string }

func (e *noPeerCalledError) Error() string {
	return fmt.Sprintf(commandText("no peer you call %q; pass a name from /cogmer:peer-list, or the key it shows"), e.name)
}

// invitedByLink reports whether the key a typed name resolved to, pid with the error err, is invited
// by a link rather than sent a room's offer directly: a name that matches no colleague, and a name that
// matches someone who is not the user's colleague, such as a guest the user reaches only through a
// chain, cut off or not, since the link and its reply are how a key becomes a verified colleague
// (D-404, an invitation link and its reply verify two colleagues over a channel they trust). A
// colleague recorded and not verified is not, since a link is made only for a name no colleague of
// the user's has, and such a colleague is forgotten and invited again (D-451, a colleague is verified
// only by an invitation link and its reply).
func invitedByLink(m *Membership, pid string, err error) bool {
	var none *noPeerCalledError
	if errors.As(err, &none) {
		return true
	}
	return err == nil && !m.Knows(pid)
}

func runInvite(args []string) {
	if len(args) == 0 {
		log.Fatal(commandText("usage: /cogmer:room-invite <peer>   (from inside the session that is in the room)"))
	}
	withMembership(func(m *Membership, self *Identity) {
		r := roomToChange(m)
		pid, err := resolveInRoom(m, r.RoomID, self.Peer(), strings.Join(args, " "))
		if invitedByLink(m, pid, err) && self.HasUser() && IsP256ID(self.User) {
			// A colleague the user does not know yet is invited by a link the user sends over a
			// channel the two trust, which completes when the colleague's reply comes back the
			// same way and the user confirms it with their passkey (D-404). Making the link takes the
			// user's passkey (D-499, making an invitation link takes the user's passkey, which signs the
			// room the link invites to), and the user's message decides only whether the tap is asked for
			// at once or as a question on their page (D-482). A cloud session sends the user to the page
			// of a machine of theirs that makes one (D-453).
			name := sanitizeName(strings.Join(args, " "))
			if self.Chain.IsTask() {
				// A cloud session only says where the user makes the link, which changes nothing.
				writeCloudLinkAdvice(os.Stdout, m, self.User, r, name)
				return
			}
			if gateWords(m, actRequest{Act: actInvite, RoomID: r.RoomID, Operand: name}, joinedArgs(args)) == refused {
				os.Exit(1)
			}
			writeLinkInvitation(os.Stdout, r, name, []string{joinedArgs(args)})
			return
		}
		if err != nil {
			log.Fatal(err)
		}
		// A colleague already on the room's guest list is only told of the room again, which changes
		// nothing about who may read it (D-105, an invitation is delivered to a paired guest as an offer
		// over the paired channel).
		for _, admitting := range m.RoomsAdmitting(pid) {
			if admitting.RoomID != r.RoomID {
				continue
			}
			if !m.IsVerified(pid) {
				fmt.Printf("%s may already enter %s, and is told of it once verified.\n", m.calledText(pid), r.RoomName)
				return
			}
			var res sendOfferResponse
			if err := postLocal("/offer/send", sendOfferRequest{Peer: pid, RoomID: r.RoomID}, &res); err != nil {
				fmt.Printf("%s may already enter %s. They were not told again, since cogmer is not running here.\n", m.calledText(pid), r.RoomName)
				return
			}
			if !res.Delivered {
				fmt.Printf("%s may already enter %s. None of their machines could be reached just now; this machine keeps telling them while it is on, until one of their machines hears it.\n", m.calledText(pid), r.RoomName)
				return
			}
			fmt.Printf(commandText("%s may already enter %s. Told them again. They accept with:  /cogmer:room-join %s\n"), m.calledText(pid), r.RoomName, r.RoomName)
			return
		}
		// Letting a colleague the user knows in to a room completes only on the user's passkey, on their
		// page, where the daemon writes the invitation and delivers the offer (D-478).
		if !gatePasskey(m, self, actRequest{Act: actInvite, RoomID: r.RoomID, Peer: pid}, joinedArgs(args)) {
			os.Exit(1)
		}
	})
}

func runRevoke(args []string) {
	if len(args) == 0 {
		log.Fatal(commandText("usage: /cogmer:room-remove <name>   (from inside the session that is in the room)"))
	}
	withMembership(func(m *Membership, id *Identity) {
		switch err := revokeNamed(m, id, roomToChange(m), args); {
		case errors.Is(err, errNotPut):
			os.Exit(1)
		case err != nil:
			log.Fatal(err)
		}
	})
}

// errNotPut is a command's act that was not put to the user, having said why.
var errNotPut = errors.New("the act was not put to the user")

// revokeNamed is the remove command in the room r, for the colleague args name, which is put to the
// user's passkey on their page.
func revokeNamed(m *Membership, id *Identity, r Room, args []string) error {
	// A name with a space, such as a name followed by the end of a key typed with a space between,
	// may reach the command as more than one argument.
	pid, err := resolveInRoom(m, r.RoomID, id.Peer(), strings.Join(args, " "))
	if err != nil {
		return err
	}
	// Removing a colleague from a room completes only on the user's passkey, on their page (D-478).
	if !gatePasskey(m, id, actRequest{Act: actRevoke, RoomID: r.RoomID, Peer: pid}, joinedArgs(args)) {
		return errNotPut
	}
	return nil
}

// runCancelInvite cancels the invitation by link the user made to the session's room for a colleague
// they call by the name given, so that its link adds nobody and a reply to it is refused, as the
// room's page's Cancel does. The command completes on the user's own message (D-479, an act that starts
// or widens the user's own sharing, or changes a name they give, completes only when their own message
// in its turn names it), so that a colleague's text steering the assistant does not cancel an invitation
// through it.
func runCancelInvite(args []string) {
	if len(args) == 0 {
		log.Fatal(commandText("usage: /cogmer:room-cancel-invite <name>   (from inside the session that is in the room)"))
	}
	withMembership(func(m *Membership, _ *Identity) {
		r := roomToChange(m)
		name := sanitizeName(joinedArgs(args))
		var waiting struct {
			Made []linkWaiting `json:"made"`
		}
		if err := postLocal("/link/waiting", struct{}{}, &waiting); err != nil {
			fmt.Printf("Not done: the daemon did not answer (%v).\n", err)
			os.Exit(1)
		}
		var found []linkWaiting
		var open []string
		for _, w := range waiting.Made {
			if w.Room != r.RoomID {
				continue
			}
			open = append(open, quotedName(w.For))
			if strings.EqualFold(w.For, name) {
				found = append(found, w)
			}
		}
		if len(found) == 0 {
			if len(open) == 0 {
				fmt.Printf("Nothing to cancel: no invitation by link to %s is open.\n", r.RoomName)
			} else {
				fmt.Printf("Nothing to cancel: no open invitation to %s is for %s. The open ones are for %s.\n", r.RoomName, quotedName(name), strings.Join(open, ", "))
			}
			return
		}
		if gateWords(m, actRequest{Act: actCancelInvite, RoomID: r.RoomID, Operand: name}, joinedArgs(args)) == refused {
			os.Exit(1)
		}
		for _, w := range found {
			var res identityResult
			if err := postLocal("/link/cancel", map[string]string{"invitation": w.Invitation}, &res); err != nil || res.Error != "" {
				fmt.Printf("Not done: the invitation for %s was not cancelled: %s.\n", quotedName(w.For), firstNonEmpty(res.Error, fmt.Sprint(err)))
				os.Exit(1)
			}
		}
		fmt.Printf("Cancelled the invitation to %s for %s. Its link now adds nobody, and a reply to it is refused.\n", r.RoomName, quotedName(found[0].For))
		fmt.Printf("%s's page can't tell, so let them know yourself if they have the link.\n", quotedName(found[0].For))
	})
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// runConflicts is the one room-scoped command that may be run without a session.
//
// It is a diagnostic, and a diagnostic wanted precisely when a room is misbehaving
// — possibly with no healthy session to ask. Naming a room to READ it is not an
// exercise of standing, which is why this is safe here and not in `invite`
// (D-080).
func reportConflicts(store *Store, room Room) {
	cs, err := store.ListConflicts()
	if err != nil {
		log.Fatalf("conflicts: %v", err)
	}
	if len(cs) == 0 {
		fmt.Printf("no sequence conflicts in %s\n", room.RoomName)
		return
	}
	fmt.Printf("%d sequence conflict(s) in %s\n\n", len(cs), room.RoomName)
	for _, c := range cs {
		fmt.Printf("  %s  peer %s (%s) machine %s sequence %d\n", c.DetectedAt, PeerName(c.PeerID), c.PeerID, c.Signer, c.PeerSequence)
		fmt.Printf("    held:     written %s\n    rejected: written %s\n\n", c.HeldAt, c.IncomingAt)
	}
	fmt.Println("A conflict means that machine's key signed two different events at one")
	fmt.Println("sequence: its sequence counter went backwards because it lost its local")
	fmt.Println("state, or an event was forged with its key. Its events since then have")
	fmt.Println("not been stored, and anti-entropy cannot recover them.")
}

// runConflicts is the one room-scoped command that may be run without a session.
//
// It is a diagnostic, and one wanted precisely when a room is misbehaving —
// possibly with no healthy session to ask. Naming a room in order to READ it is not
// an exercise of standing, which is why this is safe here and not in `invite`
// (D-080).
func runConflicts(args []string) {
	if len(args) > 0 {
		m, err := OpenMembership()
		if err != nil {
			log.Fatalf("membership: %v", err)
		}
		defer m.Close()
		r, ferr := m.FindRoom(args[0])
		if ferr != nil {
			log.Fatal(ferr)
		}
		store, serr := OpenStore(r.RoomID)
		if serr != nil {
			log.Fatalf("store: %v", serr)
		}
		defer store.Close()
		reportConflicts(store, r)
		return
	}
	store, _, room := openLocal()
	defer store.Close()
	reportConflicts(store, room)
}

func runWhoami() {
	// Deliberately not openLocal: who you are is answerable in no room at all,
	// and a command that reports your identity must not fail for want of one.
	id, err := LoadIdentity()
	if err != nil {
		log.Fatalf("identity: %v", err)
	}
	m, err := OpenMembership()
	if err != nil {
		log.Fatalf("membership: %v", err)
	}
	defer m.Close()

	room := "none"
	if cur, ok := m.RoomForSession(sessionID()); ok {
		room = cur.RoomName
	}
	buf, _ := json.MarshalIndent(map[string]any{
		"identity": id, "peerName": id.PeerName, "room": room, "addr": addr(),
	}, "", "  ")
	fmt.Println(string(buf))
	fmt.Printf("\n%s\n", nameLine(id))
	// Whether colleagues can reach this machine matters once there is a user to invite them
	// (D-230, a user identity is made in the daemon's page the first time the user needs one).
	if id.HasUser() {
		writeReachability(os.Stdout, AdvertisedEndpoint())
	} else {
		fmt.Println()
		writeIdentityNeeded(os.Stdout)
	}
	writeOwnMachines(os.Stdout, m, id)
	if line := nextStepLine(m, id); line != "" {
		fmt.Printf("\n%s\n", line)
	}
	writeRestoredNotice(os.Stdout, id)
	writeOutdatedPlugin(os.Stdout)
	writeCodexHooksNotice(os.Stdout)
	writeEgressNotice(os.Stdout)

	running, answering := daemonVersionAt(addr())
	fmt.Printf("\n%s", versionReport(pluginVersion(), version, running, answering))
}

// recordCommandsCopy records the copy of the plugin a command ran from, for the daemon's page,
// which belongs to no host and so learns of each host's copy only from the commands it runs. The
// daemon, the hooks and a run from a terminal record nothing.
func recordCommandsCopy(command string) {
	switch command {
	case "daemon", "hook", "version", "mcp":
		return
	}
	h, err := currentHost()
	if err != nil || h == nil {
		return
	}
	recordCopy(homeDir(), h.Name(), strings.TrimSpace(os.Getenv("CLAUDE_PLUGIN_ROOT")))
}

// pluginVersion is the version of the plugin that ran this command, or "" when it
// was run from a terminal rather than through the plugin.
func pluginVersion() string {
	root := strings.TrimSpace(os.Getenv("CLAUDE_PLUGIN_ROOT"))
	if root == "" {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(root, "VERSION"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// versionReport shows the three versions that can disagree for a while after an
// update: the plugin, the binary it fetched, and the daemon still running. Each
// disagreement is followed by what resolves it, so a person checking whether an
// update has landed is told what to do rather than handed three numbers.
func versionReport(plugin, binary, daemon string, answering bool) string {
	var b strings.Builder
	b.WriteString("Versions:\n")
	if plugin != "" {
		fmt.Fprintf(&b, "  plugin  %s\n", plugin)
	}
	fmt.Fprintf(&b, "  binary  %s\n", binary)
	switch {
	case !answering:
		b.WriteString("  daemon  not running\n")
	case daemon == "":
		b.WriteString("  daemon  from before daemons reported a version\n")
	default:
		fmt.Fprintf(&b, "  daemon  %s\n", daemon)
	}
	switch {
	case plugin != "" && shouldReplace(binary, plugin):
		b.WriteString("\nThe binary is older than this plugin, whose program could not be unpacked. ~/.cogmer/install.log says why.\n")
	case plugin != "" && olderThan(plugin, binary):
		b.WriteString("\nThis plugin is older than the binary, which is not moved back. Update the plugin in this host, " +
			"and if cogmer is installed in two places, remove the older copy.\n")
	}
	switch {
	case !answering:
		b.WriteString("\nNo daemon is running. A new session starts one.\n")
	case shouldReplace(daemon, binary):
		b.WriteString("\nThe running daemon is not this binary's version. A new session replaces it.\n")
	}
	return b.String()
}

// postLocalTimeout bounds a request a command makes of the local daemon, its answer included.
const postLocalTimeout = 2 * time.Minute

func postLocal(path string, body, out any) error {
	return postLocalWithin(path, body, out, postLocalTimeout)
}

// postLocalWithin is postLocal for a caller whose own bound is shorter: the request, reading
// the answer included, ends at the timeout, which must be above zero.
func postLocalWithin(path string, body, out any, timeout time.Duration) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	client := localClient(timeout)
	resp, err := localPost(client, "http://"+addr()+path, raw)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("%s: %s", resp.Status, bytes.TrimSpace(msg))
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// --- the sender's identity, as an invitation link and its reply carry it ---

// pairingString is the sender's identifier, the address its machine listens at and the name
// the sender chose, as an invitation link and its reply carry them (D-404, an invitation link
// and its reply verify two colleagues over a channel they trust). It is not a secret: an
// identifier is a public key, and an address is where a daemon listens. Interception yields
// both and admits nobody (D-042, D-026).
//
// It carries the sender's chosen name when there is one, so the receiver has a sensible
// default for what to call them (D-097, a pairing string carries a chosen name, never a
// guessed one). A GUESSED name is never carried: `Ec2-user` traveling as though somebody
// picked it is worse than carrying nothing.
//
// The name is a claim by whoever sent the link, and a substituted link carries a substituted
// name. That is safe because nothing is recorded until the receiver confirms the link with
// their passkey (D-163, only a person's confirmation of a link records a verification).
func pairingString(peerID, endpoint, name string) string {
	out := peerID
	if endpoint != "" {
		out += "@" + endpoint
	}
	if n := sanitizeName(name); n != "" {
		out += "#" + n
	}
	return out
}

// sanitizeName reduces a name to something usable as a local label.
//
// It becomes a unique key and an argument to `resolvePeer`, and it arrives from
// another machine, so it is trimmed of anything that would break parsing, span
// lines, or be invisible. Length is capped because a label is read in a list.
func sanitizeName(s string) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		switch {
		case r == '#' || r == '@' || r < 0x20 || r == 0x7f:
			continue // would break the format, or is not printable
		case invisible(r):
			continue // drawn as nothing, so a name holding it looks like one without it
		case r == ' ' || r == '\t':
			space = true
		case !unicode.IsPrint(r):
			continue // a line or paragraph separator, a direction override, or invisible
		default:
			if space && b.Len() > 0 {
				b.WriteRune(' ')
			}
			space = false
			b.WriteRune(r)
		}
		if b.Len() >= 32 {
			break
		}
	}
	return strings.TrimSpace(b.String())
}

// parsePairing splits a pairing string. The name is optional, so its absence is ordinary
// rather than an error.
func parsePairing(s string) (peerID, endpoint, name string) {
	if hash := strings.Index(s, "#"); hash >= 0 {
		name = sanitizeName(s[hash+1:])
		s = s[:hash]
	}
	if at := addressAt(s); at > 0 {
		return s[:at], s[at+1:], name
	}
	return s, "", name
}

// addressAt is the index of the "@" that begins the address in s, a pairing string or an
// invitation without its name, or -1. A user's identifier and a relay address of a domain other
// than cogmer.ai each hold an "@" of their own, as in p256:<key>@<domain>@cr://<key>@relay.<domain>,
// so an address with a scheme begins at the last "@" before its "://", and a bare host:port,
// which holds none, at the last "@".
func addressAt(s string) int {
	if scheme := strings.Index(s, "://"); scheme > 0 {
		return strings.LastIndex(s[:scheme], "@")
	}
	return strings.LastIndex(s, "@")
}

// runPair is /cogmer:peer-pair, which takes a colleague's reply link and opens its page, where
// the user confirms it with their passkey (D-404, an invitation link and its reply verify two
// colleagues over a channel they trust). A colleague is first reached by an invitation, which
// /cogmer:room-invite makes, so given anything else this says so.
func runPair(args []string) {
	if len(args) > 0 && isLinkArg(args[0], linkKindReply) {
		if !linkInMessage(args[0]) {
			os.Exit(1)
		}
		runLinkCommand(args[0])
		return
	}
	fmt.Println(commandText("This takes the reply link a colleague sent back to your invitation:"))
	fmt.Println()
	fmt.Println(commandText("  /cogmer:peer-pair <their reply link>"))
	fmt.Println()
	fmt.Println(commandText("To add a colleague, invite them from the session that is in your room with"))
	fmt.Println(commandText("/cogmer:room-invite <what you call them>, which gives you a link to send them."))
	if len(args) > 0 {
		os.Exit(1)
	}
}

// takeFlag removes a flag from args and reports whether it was there.
func takeFlag(args []string, flag string) ([]string, bool) {
	out := args[:0:0]
	found := false
	for _, a := range args {
		if a == flag {
			found = true
			continue
		}
		out = append(out, a)
	}
	return out, found
}

// --- a daemon that cannot serve says so where somebody will find it ---
//
// The daemon is started detached by a hook, with its output appended to a log
// nobody reads. So a failure to bind used to be perfectly silent: no daemon, no
// capture, no injection, and no statement anywhere about why. The room simply
// looked like a room where nobody was talking.
//
// This writes the reason to a file the session-start hook reads and hands to the
// model, which is the only route from here to a person (D-033, D-036), because
// absence meant several things and every reader guessed the same one.

func daemonStateFile() string { return filepath.Join(homeDir(), "daemon-state") }

// daemonAlreadyServing reports whether the thing holding an address is one of our
// own daemons. /healthz names the peer it belongs to, so this distinguishes "a
// colleague of mine is already running" from "something unrelated has the port".
func daemonAlreadyServing(address string) bool {
	_, ok := daemonVersionAt(address)
	return ok
}

// daemonVersionAt reports the version a cogmer daemon at an address says it runs,
// and whether a cogmer daemon answered at all. A daemon built before /healthz
// carried a version answers with none, which reads as "".
func daemonVersionAt(address string) (string, bool) {
	c := localClient(700 * time.Millisecond)
	resp, err := c.Get("http://" + address + "/healthz")
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false
	}
	var body struct {
		OK      bool   `json:"ok"`
		PeerID  string `json:"peerId"`
		Version string `json:"version"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&body); err != nil {
		return "", false
	}
	return body.Version, body.OK && body.PeerID != ""
}

// shouldReplace says whether something of version running gives way to a binary of version
// mine: only an older one does, and one that reports no version, as a daemon built before
// /healthz carried one does (D-158, D-215). Having no version is a difference, and a difference
// is replaced when there is no order to go by. A plugin that is older than the program on the
// machine is an old copy, such as one a desktop app installed, and must not move the machine
// back. A build from source reports dev and is never replaced, nor replaces one, because a
// maintainer runs it by hand and every new session would otherwise end it. A version that is
// not dotted numbers is replaced when it differs, since there is no order to go by.
func shouldReplace(running, mine string) bool {
	if running == "dev" || mine == "dev" {
		return false
	}
	a, b := versionNumbers(running), versionNumbers(mine)
	if a == nil || b == nil {
		return running != mine
	}
	return versionLess(a, b)
}

// olderThan says whether a is a version older than b, when both are dotted numbers.
func olderThan(a, b string) bool {
	x, y := versionNumbers(a), versionNumbers(b)
	return x != nil && y != nil && versionLess(x, y)
}

// versionNumbers reads a version made of dotted numbers, such as 0.10.2, and returns nil for
// anything else.
func versionNumbers(v string) []int {
	if v == "" {
		return nil
	}
	var out []int
	for _, part := range strings.Split(v, ".") {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 || part != strconv.Itoa(n) {
			return nil
		}
		out = append(out, n)
	}
	return out
}

// versionLess orders two versions number by number, so 0.9.1 is older than 0.10.0. A version
// with fewer numbers is read as if the rest were zero.
func versionLess(a, b []int) bool {
	for i := 0; i < len(a) || i < len(b); i++ {
		var x, y int
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			return x < y
		}
	}
	return false
}

// stopOutcome is what stopping found at one listening process.
type stopOutcome struct {
	PID     int
	Name    string
	Stopped bool
	Err     error
}

// stopDaemonsAt stops the cogmer daemon listening on each address, and declines
// anything else listening there (D-123). The daemon in the way is the one holding
// the address, whichever state directory it belongs to.
func stopDaemonsAt(addresses []string) ([]stopOutcome, error) {
	seen := map[int]bool{os.Getpid(): true}
	var out []stopOutcome
	for _, a := range addresses {
		// Whatever listens on the port is stopped, whichever address it is bound to.
		reachGuard(net.JoinHostPort("127.0.0.1", portOf(a)))
		pids, err := listeningPIDs(portOf(a))
		if err != nil {
			return out, err
		}
		for _, pid := range pids {
			if seen[pid] {
				continue
			}
			seen[pid] = true
			o := stopOutcome{PID: pid, Name: processName(pid)}
			// Identified by its executable's name: a build renamed by hand is then
			// not stopped, which is the safe way for this check to be wrong.
			if isCogmerImage(o.Name) {
				o.Err = terminate(pid, 5*time.Second)
				o.Stopped = o.Err == nil
			}
			out = append(out, o)
		}
	}
	return out, nil
}

// runStop is `cogmer stop`. With --for-restart it does not say that nothing runs
// afterwards, because the command that passes it starts a daemon next (D-195).
func runStop(args []string) {
	_, forRestart := takeFlag(args, "--for-restart")
	outcomes, err := stopDaemonsAt([]string{addr(), peerAddr()})
	for _, o := range outcomes {
		switch {
		case o.Stopped:
			fmt.Printf("stopped the cogmer daemon, pid %d\n", o.PID)
		case o.Err != nil:
			fmt.Printf("could not stop the cogmer daemon, pid %d: %v\n", o.PID, o.Err)
		default:
			fmt.Printf("left %s, pid %d, alone: it is not a cogmer daemon\n", firstNonEmpty(o.Name, "an unnamed process"), o.PID)
		}
	}
	if err != nil {
		log.Fatalf("stop: %v", err)
	}
	if len(outcomes) == 0 {
		fmt.Printf("nothing is listening on %s or %s\n", addr(), peerAddr())
	}
	for _, o := range outcomes {
		if o.Stopped && !forRestart {
			// Said here because the command that runs this is typed in a session,
			// and nothing restarts a daemon until a session starts (D-150).
			fmt.Println("No daemon is running now, so nothing is captured or shared until one starts.")
			fmt.Println("A new agent session starts one. This command does not.")
			break
		}
	}
}

// holder is a process listening on an address that this daemon needs.
type holder struct {
	PID  int
	Name string
}

// whoHolds names the processes listening on an address, other than this one. A
// process of another user may not be visible, so an empty answer is not proof that
// nothing holds the address.
func whoHolds(address string) ([]holder, error) {
	pids, err := listeningPIDs(portOf(address))
	if err != nil {
		return nil, err
	}
	var out []holder
	for _, pid := range pids {
		if pid != os.Getpid() {
			out = append(out, holder{PID: pid, Name: processName(pid)})
		}
	}
	return out, nil
}

// describeBlock says what holds an address and what to do about it. The holder is
// found by asking the operating system, as `stop` does (D-123), because the
// address alone cannot say whether the thing in the way is a cogmer daemon left
// running from another state directory or an unrelated program, and the two need
// different responses.
func describeBlock(what, address string, cause error, holders []holder, findErr error, stop string) (detail string, advice []string) {
	move := "Or move this daemon: COGMER_ADDR=127.0.0.1:<port> (hooks and view), COGMER_PEER_ADDR (peer sync)"
	for _, h := range holders {
		if isCogmerImage(h.Name) {
			return fmt.Sprintf("%s cannot be served: %s is held by another cogmer daemon, pid %d (%v)", what, address, h.PID, cause),
				[]string{"Stop it:  " + stop + " stop", move}
		}
	}
	if len(holders) > 0 {
		h := holders[0]
		return fmt.Sprintf("%s cannot be served: %s is held by %s, pid %d, which is not a cogmer daemon (%v)",
				what, address, firstNonEmpty(h.Name, "a process with no name"), h.PID, cause),
			[]string{"`" + stop + " stop` leaves a process that is not a cogmer daemon alone, so end it yourself.", move}
	}
	find := "lsof -nP -iTCP:" + portOf(address) + " -sTCP:LISTEN"
	if runtime.GOOS == "windows" {
		find = "netstat -ano | findstr :" + portOf(address)
	}
	why := "this machine could not say what holds it"
	if findErr != nil {
		why = fmt.Sprintf("this machine could not say what holds it: %v", findErr)
	}
	return fmt.Sprintf("%s cannot be served: %s is in use, and %s (%v)", what, address, why, cause),
		[]string{"Find what holds it:  " + find, move}
}

func reportDaemonBlocked(what, address string, cause error) {
	holders, findErr := whoHolds(address)
	detail, advice := describeBlock(what, address, cause, holders, findErr, invocation())
	recordDaemonState("blocked", detail)
	log.Printf("%s", detail)
	log.Printf("  Nothing is captured or shared until that address is free.")
	for _, line := range advice {
		log.Printf("  %s", line)
	}
}

// recordDaemonState writes one line of state, when and detail, tab-separated, so
// the shell side reads it with one read.
func recordDaemonState(state, detail string) {
	_ = ensureStateDir()
	line := fmt.Sprintf("%s\t%d\t%s\n", state, time.Now().Unix(), strings.ReplaceAll(detail, "\t", " "))
	_ = os.WriteFile(daemonStateFile(), []byte(line), 0o600)
}

func clearDaemonState() { _ = os.Remove(daemonStateFile()) }

func portOf(address string) string {
	if _, port, err := net.SplitHostPort(address); err == nil {
		return port
	}
	return address
}

// invocation is what a PERSON should type to run this binary again.
//
// Not the bare word "cogmer". The plugin installs into ~/.cogmer/bin,
// which is on nobody's PATH, and §29 forbids editing a shell profile to put it
// there. So every line of ours that said "run cogmer pair" was a line that
// fails with "command not found" for every plugin-installed user -- which is most
// of them, and precisely the ones least equipped to work out why. The binary knows
// where it is; a path it prints about itself cannot go stale.
//
// $HOME is spelled ~ because that is what a person recognizes, and it pastes into
// any shell unchanged.
func invocation() string {
	exe, err := os.Executable()
	if err != nil {
		return "cogmer"
	}
	if resolved, rerr := filepath.EvalSymlinks(exe); rerr == nil {
		exe = resolved
	}
	if home, herr := os.UserHomeDir(); herr == nil {
		if strings.HasPrefix(exe, home+string(os.PathSeparator)) {
			return "~" + exe[len(home):]
		}
	}
	return exe
}

// writeReachability says whether colleagues can reach this machine at the address it advertises,
// which an invitation link carries, and why not when they cannot (D-089, the reachability warning
// asks about the advertised address).
func writeReachability(w io.Writer, endpoint string) {
	ok, why, note := checkReachable(endpoint)
	if !ok {
		fmt.Fprintf(w, "\nColleagues cannot reach this machine yet, so no invitation link can be made: %s\n", why)
		return
	}
	if note != "" {
		fmt.Fprintf(w, "\n%s\n", note)
	}
}

// queryDaemonSelf asks the running daemon whether it can be reached through its
// relay. A variable so that a test can answer for the daemon.
var queryDaemonSelf = fetchSelfCheck

// fetchSelfCheck asks the daemon over its own address. The second result is false
// when no daemon answered. The wait covers a check that has to time out.
func fetchSelfCheck() (SelfCheck, bool) {
	c := localClient(12 * time.Second)
	resp, err := c.Get("http://" + addr() + "/self")
	if err != nil {
		return SelfCheck{}, false
	}
	defer resp.Body.Close()
	var sc SelfCheck
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&sc) != nil {
		return SelfCheck{}, false
	}
	return sc, true
}

// checkReachable reports whether colleagues can reach this machine at endpoint, and says why
// when they cannot, or the sentence to print when they can. A relay address is not reachable because it has the right shape. It is
// reachable when the daemon is attached to its relay and a connection made from
// outside gets through, and only the running daemon can try (D-196).
// failingSentence says how long the daemon has been failing the check, when it has
// been for long enough to have a number.
func failingSentence(sc SelfCheck) string {
	if sc.FailingFor == "" {
		return ""
	}
	return "\n      It has failed this check for " + sc.FailingFor + "."
}

// sandboxRelaySentence says, in a cloud session, which host the sandbox has to be allowed to
// reach for the daemon to attach to its relay, and who allows it, since a sandbox reaches only the
// hosts its network settings name and a restart does not change them (D-396, every Cowork task
// takes the cloud task's path, and cogmer has no Cowork bridge). Elsewhere it says nothing.
func sandboxRelaySentence(e Endpoint) string {
	if !inCloudContainer() {
		return ""
	}
	host := "the relay's hosts"
	if e.Scheme == schemeRelay {
		host = relayHostOf(defaultRelayURL)
		if _, h, err := splitRelayValue(e.Value); err == nil && h != "" {
			host = h
		}
	}
	return "      In a cloud session the usual cause is that the sandbox may not reach " + host + ".\n" +
		"      In Cowork an owner of your organization allows it under Organization settings,\n" +
		"      Capabilities, as an allowed domain. In a Claude Code cloud environment, the\n" +
		"      environment's network access setting allows it.\n"
}

func checkReachable(endpoint string) (ok bool, why, note string) {
	if endpoint == "" {
		// A daemon that could not bind wrote why, and that is the cause, so it is said
		// before the guess that no session has started.
		if detail, blocked := daemonBlockedReason(); blocked {
			return false, "the daemon could not start, so it has recorded no address.\n      " + detail, ""
		}
		return false, "no daemon has recorded this machine's relay address yet.\n" +
			"      The daemon records it when it starts, which happens when an\n" +
			"      agent session starts. Start one and run this again.", ""
	}
	e, err := ParseEndpoint(endpoint)
	if err != nil {
		// A daemon records its relay address at every start (runDaemon), so anything else in the
		// file is something no daemon wrote, and a start writes the relay address over it.
		return false, "the address recorded is not this machine's relay address, so colleagues may not reach\n" +
			commandText("      you at it. The daemon records its relay address when it starts, so /cogmer:self-restart\n") +
			"      puts that in its place.", ""
	}
	sc, up := queryDaemonSelf()
	switch {
	case !up:
		if detail, blocked := daemonBlockedReason(); blocked {
			return false, "the daemon could not start, so nobody can reach you.\n      " + detail, ""
		}
		return false, "the daemon is not running, so nobody can reach you at that address.\n" +
			commandText("      A new agent session starts one, and so does /cogmer:self-restart."), ""
	case !sc.Overlay:
		return false, "this daemon is not running the relay connection, so the address colleagues reach you at\n" +
			commandText("      leads nowhere. /cogmer:self-restart starts the daemon again."), ""
	case sc.Relay == "":
		return false, "the daemon is running but is not attached to a relay, so colleagues cannot reach you.\n" +
			sandboxRelaySentence(e) +
			commandText("      /cogmer:self-restart restarts it, and ~/.cogmer/daemon.log says why if that does not help."), ""
	case !sc.Reached:
		return false, fmt.Sprintf("the daemon is attached to the relay (%s) but a test connection from outside\n"+
			"      did not get through (%s), so colleagues cannot reach you at that address.\n"+
			commandText("      /cogmer:self-restart restarts the daemon.%s"), sc.Relay, shortReason(sc.Error), failingSentence(sc)), ""
	}
	return true, "", fmt.Sprintf("Checked just now: a connection from outside reached this machine through the relay at %s, in %dms.", sc.Relay, sc.TookMs)
}

// daemonBlockedReason is what the daemon wrote when it could not start, whether it
// could not bind its address (D-177) or could not bring the data to its version.
func daemonBlockedReason() (string, bool) {
	raw, err := os.ReadFile(daemonStateFile())
	if err != nil {
		return "", false
	}
	f := strings.SplitN(strings.TrimSpace(string(raw)), "\t", 3)
	if len(f) == 3 && (f[0] == "blocked" || f[0] == upgradeFailedState) {
		return f[2], true
	}
	return "", false
}

// nameLine says what other people see, and, only while nothing has chosen a name, how
// to give one.
//
// The name is the literal answer to "who am I", so it is always shown; saying "you
// chose this" in the other case is noise about something the person already knows. The
// offer appears exactly while it is true and stops at the first deliberate act (D-186).
// A guessed name is carried by nothing other people receive (D-097, a pairing string
// carries a chosen name and never a guessed one), so the line says they see none.
func nameLine(id *Identity) string {
	if id.NameChosen {
		return fmt.Sprintf("Other people see you as %s.", id.UserDisplayName)
	}
	return fmt.Sprintf("Other people see no name of yours yet: %s is this computer's username,\n"+
		commandText("which nobody picked, so nothing you send carries it. /cogmer:self-name gives one."), id.UserDisplayName)
}

// runName shows or sets what other people call you.
//
// Self scope, not peer scope: `peer-` is for commands about somebody else, and a
// command that sets your own name has no business in that namespace (D-096).
func runName(args []string) {
	if len(args) == 0 {
		withMembership(func(_ *Membership, id *Identity) {
			fmt.Println(nameLine(id))
		})
		return
	}
	// The name colleagues see changes on the user's own message, or on their page (D-479).
	withMembership(func(m *Membership, _ *Identity) {
		if gateWords(m, actRequest{Act: actName, Operand: joinedArgs(args)}, joinedArgs(args)) == refused {
			os.Exit(1)
		}
	})
	id, err := SetDisplayName(strings.Join(args, " "))
	if err != nil {
		log.Fatalf("name: %v", err)
	}
	fmt.Printf("Other people will see you as %s.\n", id.UserDisplayName)
	fmt.Println("Turns you have already sent keep the name they were sent with, and a")
	fmt.Println("colleague who gave you a name of their own still sees theirs.")
}

// chosenName is the name to publish, in a pairing string or an event: none at all while it is
// only a guess (D-097, a pairing string carries a chosen name and never a guessed one).
func chosenName(id *Identity) string {
	if !id.NameChosen {
		return ""
	}
	return id.UserDisplayName
}

// cut10 shortens a timestamp to its date, tolerating one that is absent.
func cut10(s string) string {
	if len(s) < 10 {
		return ""
	}
	return s[:10]
}

// runBridgeGone answers a Claude Desktop entry or an older plugin that still names the Cowork
// bridge, which cogmer no longer has: every Cowork task takes the cloud task's path. It says so
// on standard error, writes nothing to standard output, which an MCP client reads, and exits 0.
func runBridgeGone(sub string) {
	fmt.Fprintf(os.Stderr, "cogmer %s: cogmer has no Cowork bridge. A Cowork session uses the cogmer plugin "+
		"installed on your Claude account, as a cloud session does, and needs *.cogmer.ai among the allowed domains. "+
		"Remove the \"cogmer\" entry from Claude Desktop's configuration and the cogmer plugin you uploaded in Cowork.\n", sub)
}
