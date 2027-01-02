package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// What leaves the machine is told to users in plugin/README.md ("What leaves your
// machine"), and D-342 (a machine is reached through its domain's relay) and D-115 (a
// centralized component must trace to a disclosed tradeoff that benefits the users it
// affects) rest on it. A new way
// out is a change to what a user is told, so each test here fails when one appears,
// and the failure says to update the README and decide the new path before adding
// it to a list below.
//
// Several of these properties were true only because nothing had been written that
// would break them. They are held here by tests instead.

type site struct {
	file, what string
}

// outboundCalls lists, per file, how many times the code names each construct that
// opens a connection or starts a program. Every entry says where it goes.
var outboundCalls = map[site]struct {
	count int
	goes  string
}{
	{"browser.go", "exec.Command"}:                      {3, "opens the pairing page the daemon serves on loopback"},
	{"health.go", "exec.Command"}:                       {1, "starts this binary's doctor subcommand, detached, when the user asks for the whole check"},
	{"daemonstart.go", "exec.Command"}:                  {1, "starts a daemon of this binary, detached, as the plugin's shell function does"},
	{"cloudtask.go", "exec.Command"}:                    {1, "runs this binary's own create or join for a cloud task's session once its user approves the task"},
	{"codex_probe.go", "exec.Command"}:                  {2, "asks the user's own codex, on PATH or the one an app carries, for its version"},
	{"codex_probe.go", "exec.CommandContext"}:           {3, "runs the user's own codex on a fixed behavior probe, and runs fixed checks in its sandbox against the probe's own rollout and a folder of the state directory made for the probe"},
	{"codex_mcpprobe.go", "exec.CommandContext"}:        {1, "runs the user's own codex, in a Codex home made for the probe, to install a probe plugin from a folder and read how it holds the plugin's MCP server; nothing leaves the machine"},
	{"codexmcp.go", "exec.CommandContext"}:              {1, "runs the plugin's Codex command script for a call of cogmer's tool, with the call's arguments, for the session Codex named; nothing leaves the machine"},
	{"hostloop.go", "exec.CommandContext"}:              {1, "runs the plugin's command script, with the words a command file gives it, for a command typed in a local Cowork session, on the computer where its hooks run; nothing leaves the machine"},
	{"codex_skillprobe.go", "exec.CommandContext"}:      {2, "runs the user's own codex to add a probe plugin to a Codex home made for the probe and to ask its app server for the skills it offers"},
	{"doctor.go", "exec.Command"}:                       {1, "asks the user's own claude for its version"},
	{"probe.go", "exec.Command"}:                        {7, "runs the user's own claude and this binary on fixed test prompts, launchctl, and git and claude's plugin commands on a marketplace in the probe's own folder"},
	{"stop_unix.go", "exec.Command"}:                    {2, "lsof and ps, which read this machine's processes"},
	{"stop_windows.go", "exec.Command"}:                 {2, "netstat and tasklist, which read this machine's processes"},
	{"main.go", "http.Get"}:                             {0, ""},
	{"hostedpage.go", "http.NewRequest"}:                {2, "a request made in memory to run one of the daemon's own routes for a hosted page's session, a read or an action, which sends nothing"},
	{"transport.go", "http.Client"}:                     {2, "a peer, over TLS pinned to its key, through the relay or at its public name"},
	{"sync.go", "http.Client"}:                          {3, "the peer client it is handed, which is the one above, passed on to each page of a poll"},
	{"peerconns.go", "http.Client"}:                     {2, "the peer client above, kept from one poll of an address to the next (D-303)"},
	{"nudge.go", "http.NewRequestWithContext"}:          {1, "a nudge to a machine this machine polls, on the peer client above, carrying a room's identifier and this machine's signature (D-306, a machine nudges the machines it shares a room with when it writes an event)"},
	{"localguard.go", "http.Client"}:                    {1, "the daemon on loopback, with the guard header attached in one place"},
	{"typedstart.go", "http.Client"}:                    {1, "the daemon on loopback, the client a typed command's prompt hook hands the command with once the daemon it started listens (D-522, a typed command that finds no daemon starts one and waits for it to hear the command)"},
	{"localguard.go", "http.NewRequest"}:                {1, "the same request"},
	{"transport.go", "http.Transport"}:                  {1, "the same client"},
	{"relay.go", "net.Dialer"}:                          {2, "a machine's public name, which a hosted machine's record carries, before its key through the relay (D-338), or the proxy the environment names for it (D-401), and the relay or the proxy that reaches it, for the relay client below, with a deadline on the dial (D-416, a daemon bounds the opening of each WebSocket to its relay at 20 seconds, shared among the relay name's addresses)"},
	{"relay.go", "net.Resolver"}:                        {1, "the resolver of the relay's name for that dial, the system's unless a test sets one"},
	{"operatorlist.go", "http.Client"}:                  {1, "cogmer's list of revoked operators, at id.<domain> of the user's domain, fetched once a day with no data of the user's (D-358, the root signs a numbered list of revoked operator keys, which every daemon fetches daily and takes only when newer)"},
	{"operatorlist.go", "http.NewRequestWithContext"}:   {1, "the same fetch"},
	{"hostingoffer.go", "http.Client"}:                  {1, "whether the user's domain offers hosted machines, at id.<domain>, fetched with the revocation list with no data of the user's (D-439, a user with an identity gets a hosted machine through the account service)"},
	{"hostingoffer.go", "http.NewRequestWithContext"}:   {1, "the same fetch"},
	{"releasecheck.go", "http.Client"}:                  {1, "the newest release's version, at id.<domain>/release.json of the user's domain, fetched by every daemon every six hours with no data of the user's (D-455, every daemon reads the newest release's version from its domain, and a cloud session or a user's own computer says when its plugin is older)"},
	{"releasecheck.go", "http.NewRequestWithContext"}:   {1, "the same fetch"},
	{"chaindirectory.go", "http.Client"}:                {1, "the copy of the user's chain at id.<domain> of the user's domain: a filing of the user's public chain, passkey credential, hosted machines' certificates and this machine's own certificate and custody record whenever a key is certified or this machine's records change (D-402, every machine's certificate and custody record is filed with the domain's copy of chains), and a lookup by the passkey's credential when the user recovers (D-309, a user's master key is a passkey for their domain's site)"},
	{"chaindirectory.go", "http.NewRequestWithContext"}: {2, "the same filing and lookup"},
	{"domaincert.go", "http.NewRequestWithContext"}:     {1, "the same fetch"},
	{"stamp.go", "http.NewRequestWithContext"}:          {1, "the same request"},
	{"wake.go", "http.NewRequestWithContext"}:           {2, "the same ping, and the same ping sent to this daemon's own relay for a machine on another domain (D-408)"},
	{"wake.go", "http.Client"}:                          {1, "the client a ping is sent with, the wake client or the relay's client"},
	{"relayserver.go", "http.Client"}:                   {3, "the relay on a server: the client it forwards a dial or a wake request with to another domain's relay, and its wake host, and the one it fetches another domain's operator certificate with (D-408)"},
	{"relayforward.go", "http.Transport"}:               {1, "the relay on a server fetching another domain's operator certificate, at no private address (D-408)"},
	{"relayforward.go", "net.Dialer"}:                   {1, "the same fetch"},
	{"domaincert.go", "http.Client"}:                    {1, "the fetch of the root's certificate of a domain, over the client its caller gives"},
	{"relayforward.go", "websocket.Dial"}:               {1, "the relay on a server forwarding a dial to the relay of a domain the root certifies (D-408)"},
	{"relayforward.go", "http.DefaultClient"}:           {1, "the relay on a server posting a wake request when no client is configured (D-408)"},
	{"relayforward.go", "http.Client"}:                  {3, "the relay on a server fetching the root's revocation list from its own domain, and another domain's operator certificate (D-408)"},
	{"relayforward.go", "http.NewRequestWithContext"}:   {1, "the relay on a server passing a wake request to another domain's relay or its own wake host (D-408)"},
	{"egress.go", "http.Client"}:                        {2, "every fetch from the user's domain at id.<domain>, the stamp route there, and a wake host: the copy of chains, the root's certificate, the revocation list, the release version, a stamp request, a wake ping and the root's certificate of the domain, fetched when a user is made, through the proxy the environment names, which records the hosts the proxy refuses (D-401, a daemon reaches its user's domain only at names under it; D-370; D-350)"},
	{"egress.go", "http.Transport"}:                     {2, "the same client"},
	{"relay.go", "http.Client"}:                         {2, "the relay of the user's domain, or the relay of another domain an address names when the user's relay does not forward the dial, through the proxy the environment names (D-338, D-340)"},
	{"relay.go", "http.Transport"}:                      {1, "the same client"},
	{"readelsewhere.go", "websocket.Dial"}:              {1, "the relay this machine registers with, for its own page's dial of another machine of the user's, whose sealed messages it carries (D-375)"},
	{"relay.go", "websocket.Dial"}:                      {3, "the relay, on the same client: the machine's registration, a dial of a machine's key, and this machine's side of a dial the relay announces"},
	{"rekey.go", "net.DialTimeout"}:                     {2, "the daemon's own socket or its loopback addresses on this machine, connected to and closed at once, to refuse a re-key while a daemon answers there (D-367)"},
	{"localsocket.go", "net.DialTimeout"}:               {1, "the daemon's own socket on this machine, to find whether a daemon answers there before taking it (D-325)"},
	{"localsocket.go", "http.Client"}:                   {2, "the daemon on loopback, or on the command socket in the state directory when it holds one (D-327), for the hooks, the commands, the Cowork bridge's relay of a hook's call, and a health probe of one address"},
	{"localsocket.go", "http.Transport"}:                {2, "the same client"},
	{"localsocket.go", "net.Dialer"}:                    {1, "the command socket in the state directory, in place of the daemon's loopback address (D-327)"},
}

var outboundSelectors = map[string]map[string]bool{
	"http": {"Get": true, "Post": true, "PostForm": true, "Head": true, "NewRequest": true,
		"NewRequestWithContext": true, "DefaultClient": true, "Client": true, "Transport": true},
	"net": {"Dial": true, "DialTimeout": true, "Dialer": true, "DialTCP": true, "DialUDP": true,
		"ListenPacket": true, "ListenUDP": true, "LookupHost": true, "LookupIP": true, "LookupAddr": true,
		"LookupTXT": true, "Resolver": true},
	"tls":       {"Dial": true, "DialWithDialer": true, "Dialer": true},
	"exec":      {"Command": true, "CommandContext": true},
	"websocket": {"Dial": true},
}

func parseSources(t *testing.T) map[string]*ast.File {
	t.Helper()
	out := map[string]*ast.File{}
	matches, _ := filepath.Glob("*.go")
	for _, m := range matches {
		if strings.HasSuffix(m, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), m, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		out[m] = f
	}
	return out
}

func TestEveryWayOutOfTheCodeIsAccountedFor(t *testing.T) {
	found := map[site]int{}
	for name, f := range parseSources(t) {
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok || !outboundSelectors[pkg.Name][sel.Sel.Name] {
				return true
			}
			found[site{name, pkg.Name + "." + sel.Sel.Name}]++
			return true
		})
	}
	for s, n := range found {
		want, ok := outboundCalls[s]
		if !ok || want.count != n {
			t.Errorf("%s names %s %d times and the list says %d. This is a way for data to leave the machine or to start a program. Decide where it goes, say so in plugin/README.md under \"What leaves your machine\" if a user's data is involved, and then change the list", s.file, s.what, n, want.count)
		}
	}
	for s, want := range outboundCalls {
		if want.count > 0 && found[s] == 0 {
			t.Errorf("the list expects %s in %s and the code does not hold it; remove the entry", s.what, s.file)
		}
	}
}

// Every dependency outside the standard library is code that can open connections
// of its own. A new one is a new question about what leaves.
var knownDependencies = map[string]string{
	"github.com/yuin/goldmark":               "renders text to HTML locally",
	"github.com/yuin/goldmark/ast":           "renders text to HTML locally; its packages import no network or process package",
	"github.com/yuin/goldmark/extension":     "renders text to HTML locally; its packages import no network or process package",
	"github.com/yuin/goldmark/parser":        "renders text to HTML locally; its packages import no network or process package",
	"github.com/yuin/goldmark/renderer/html": "renders text to HTML locally; its packages import no network or process package",
	"github.com/yuin/goldmark/text":          "renders text to HTML locally; its packages import no network or process package",
	"github.com/yuin/goldmark/util":          "renders text to HTML locally; its packages import no network or process package",
	"modernc.org/sqlite":                     "the local stores",
	"golang.org/x/term":                      "reads a terminal",
	"golang.org/x/net/publicsuffix":          "a table of public suffixes compiled into the program, which refuses an operator certificate for one; it imports no network package",
	"golang.org/x/net/idna":                  "maps a host in a turn as a browser does, from Unicode tables compiled into the program; it imports no network package",
	"golang.org/x/text/cases":                "folds the case of a name to compare it, from tables compiled into the program; it imports no network package",
	"golang.org/x/text/unicode/norm":         "normalizes a name to compare it, from tables compiled into the program; it imports no network or process package",
	"github.com/Blue-Rocket/cogmer/web":      "this repository's page scripts, embedded and served to the daemon's own page; it imports only embed",
	"github.com/coder/websocket":             "WebSockets to cogmer's relay from the daemon (relay.go), and the relay's own, which `cogmer relay` serves on a server (relayserver.go)",
	"golang.org/x/sys/windows":               "Windows system calls, used on Windows only to lock a file while the state directory is upgraded (upgradelock_windows.go); it opens no connection of its own",
}

func TestEveryDependencyIsOneWeKnowTheReachOf(t *testing.T) {
	for name, f := range parseSources(t) {
		for _, im := range f.Imports {
			path, _ := strconv.Unquote(im.Path.Value)
			first := strings.SplitN(path, "/", 2)[0]
			if !strings.Contains(first, ".") {
				continue // the standard library
			}
			if _, ok := knownDependencies[path]; !ok {
				t.Errorf("%s imports %s, which nothing here says what it reaches. Find out whether it opens a connection, say so in plugin/README.md if a user's data could travel by it, and then add it to knownDependencies with the answer", name, path)
			}
		}
	}
}

// The pages the daemon serves hold no address of any other machine and load
// nothing from outside. A page that fetched a font or a script would tell that host
// every time somebody looked at their room.
func TestTheEmbeddedPagesReachOnlyTheDaemon(t *testing.T) {
	external := regexp.MustCompile(`(?i)(https?:)?//[a-z0-9.-]+\.[a-z]{2,}|@import|<link\b|\bsrc\s*=\s*["']?(https?:)?//|url\(\s*["']?(https?:)?//|\bWebSocket\b|sendBeacon|XMLHttpRequest`)
	for _, name := range []string{"ui.html"} {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if loc := external.FindString(string(b)); loc != "" {
			t.Errorf("%s holds %q, which reaches something other than the daemon that served it", name, loc)
		}
		for _, call := range regexp.MustCompile(`(?:fetch|EventSource)\(\s*([^,)]+)`).FindAllStringSubmatch(string(b), -1) {
			arg := strings.TrimSpace(call[1])
			if strings.HasPrefix(arg, "'/") || strings.HasPrefix(arg, `"/`) || arg == "path" {
				continue
			}
			t.Errorf("%s calls %s with %s, which is not a path on the daemon", name, call[0], arg)
		}
	}
}

// The plugin's scripts run outside the Go code. Each line that fetches something
// is listed, with where it goes.
var scriptFetches = map[string]struct {
	count int
	goes  string
}{
	"plugin/cli.sh":                          {1, "the daemon's health address on loopback, to see whether a restart answers"},
	"plugin/codex-cli.sh":                    {2, "the daemon's health address on loopback, to see whether one answers before a command cogmer's tool runs, and after starting one"},
	"plugin/hooks-handlers/common.sh":        {1, "the daemon's health address on loopback"},
	"plugin/hooks-handlers/session-start.sh": {1, "the daemon's health address on loopback"},
}

func TestEveryFetchInThePluginScriptsIsAccountedFor(t *testing.T) {
	fetch := regexp.MustCompile(`\bcurl\b[^\n]*(http|\$url|\$\{?base)|\bwget\b|\bgo (install|get|build|mod download)\b`)
	found := map[string]int{}
	var scripts []string
	filepath.Walk("../../plugin", func(p string, info os.FileInfo, err error) error {
		if err == nil && strings.HasSuffix(p, ".sh") {
			scripts = append(scripts, p)
		}
		return nil
	})
	sort.Strings(scripts)
	for _, p := range scripts {
		b, _ := os.ReadFile(p)
		rel := strings.TrimPrefix(filepath.ToSlash(p), "../../")
		for _, line := range strings.Split(string(b), "\n") {
			l := strings.TrimSpace(line)
			if strings.HasPrefix(l, "#") || strings.HasPrefix(l, "say ") || strings.HasPrefix(l, "ct_say ") || strings.HasPrefix(l, "echo ") {
				continue
			}
			if fetch.MatchString(l) {
				found[rel]++
			}
		}
	}
	for p, n := range found {
		if want := scriptFetches[p]; want.count != n {
			t.Errorf("%s has %d lines that fetch something and the list says %d. Say where it goes in the list, and in plugin/README.md if a user's data could travel by it", p, n, want.count)
		}
	}
	for p, want := range scriptFetches {
		if found[p] == 0 {
			t.Errorf("the list expects %d fetches in %s and the script has none", want.count, p)
		}
	}
}

// What a peer receives is exactly these fields. The machine-level list of the peers
// this machine knows is in none of them, and was absent only because no payload
// happened to include it. A new field is a new thing a colleague's machine learns
// about this one, so it has to be looked at.
func TestWhatAPeerReceivesIsTheseFieldsAndNoOthers(t *testing.T) {
	want := map[string][]string{
		"syncRequest":  {"Protocol", "RoomID", "Have", "PeerID", "Timestamp", "Nonce", "Signature", "Endpoint", "Signer", "Chain", "Window", "Skip", "Outlines"},
		"syncResponse": {"Protocol", "RoomID", "Events", "More", "Dropped", "Outside", "Before", "HoldsNoTurns", "Sessions"},
		"wireEvent":    {"PeerID", "PeerSequence", "RoomID", "Timestamp", "UserID", "UserDisplayName", "MachineID", "OriginSessionID", "EventType", "Content", "Metadata", "Signature", "SigVersion", "Signer", "RemovalsSeen", "Chain", "Digest"},
		"offerRequest": {"Protocol", "PeerID", "RoomID", "RoomName", "Endpoint", "Timestamp", "Nonce", "Signature", "Signer", "Chain", "Enclave"},
	}
	fields := map[string][]string{}
	for _, f := range parseSources(t) {
		ast.Inspect(f, func(n ast.Node) bool {
			ts, ok := n.(*ast.TypeSpec)
			if !ok {
				return true
			}
			if _, tracked := want[ts.Name.Name]; !tracked {
				return true
			}
			if st, ok := ts.Type.(*ast.StructType); ok {
				for _, fl := range st.Fields.List {
					for _, nm := range fl.Names {
						fields[ts.Name.Name] = append(fields[ts.Name.Name], nm.Name)
					}
				}
			}
			return true
		})
	}
	for typ, names := range want {
		got := fields[typ]
		if len(got) == 0 {
			t.Errorf("%s was not found, so what it sends is not checked", typ)
			continue
		}
		if strings.Join(got, ",") != strings.Join(names, ",") {
			t.Errorf("%s carries %v and the list says %v. A peer's machine receives these fields. Say in plugin/README.md what a new one reveals if it reveals anything about this machine, and then change the list", typ, got, names)
		}
	}
}
