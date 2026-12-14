# Open

Actions not yet taken and decisions not yet made. Nothing here is durable: every item
either becomes a decision, a change to the specification, or code — and is then
**deleted**, not marked done. The record of why lives in `docs/decisions/` and the
record of what the system is lives in the specification, so an item that has earned a
permanent home does not need one here too. Nothing here records status.

Items are grouped by milestone: a set of related functionality, named in the sentence
that opens its section. A milestone's section is deleted with its last item, and
nothing records it afterwards. The sections are in the order the work is done, and those after "Somebody else uses it" wait for what that colleague does.

Being scratch is the point. Be untidy in it.

## Installing and the first commands

A new user installs the plugin, and the first commands they run answer instead of failing.

**The start page every README and page links to is served by the hosting side, and no run has opened it.** D-405 (wherever a user is told how to start, they are sent to the start page of their domain) has `README.md`, `plugin/README.md`, the cloud task's page and the link's page link to `https://cogmer.ai/start`, which hosting H-060 serves. As of 2026-12-02 nothing in this repository checks that it answers or that what it says matches the plugin's install steps.

**The one-line install is offered by `README.md` only, and no release has been published with its script.** `scripts/publish.sh` publishes `packaging/install.sh` (D-425, the install script runs only the hosts' own commands) as `install.sh` at the root of the distribution repository (D-427, the install script is published at the root of the distribution repository with each release), and `README.md` gives `curl -fsSL https://raw.githubusercontent.com/Blue-Rocket/cogmer-plugin/main/install.sh | sh`. No release published before 2026-12-09 holds it, so the address serves nothing until the next release is published, and the start page does not name the line.

- The start page, which the hosting side serves, gives the line beside the host commands it runs, once a release holds the script.
- Whether it works on a new machine with the released plugin, on macOS, on Linux and on Windows in Git Bash. On 2026-12-07 `Blue-Rocket/cogmer-plugin` had no branch, and `claude plugin marketplace add` failed against it with "Marketplace file not found". A copy of the script naming `Blue-Rocket/cogmer-staging` (0.11.8) ran twice in a throwaway home on Linux, with Claude Code 2.1.328 and Codex 0.163.0: both runs installed in both hosts and exited 0, and the session's start started the daemon before `claude -p` stopped at "Not logged in". No run has had a logged-in Claude Code go on to open the identity page through the script.
- What Windows needs. Codex there runs hooks only with Git's `bin` folder on the PATH (D-277, Claude Code and Codex on Windows run cogmer through Git for Windows), and the script neither checks nor says so.
- A user with only Codex has no daemon until a session runs `$cogmer start`. Whether the script could run `$cogmer start` through `codex exec`, inside Codex's sandbox, is not known.

**Whether Codex and a Claude account's plugin sync follow a distribution repository whose one commit is replaced is not known.** B37 (a marketplace whose one commit is replaced by an unrelated commit updates to it) checks Claude Code, which followed it on 2026-12-02 at 2.1.328. A Codex marketplace or an account sync that refused to update across the replacement would leave its users on the release they installed, with nothing saying so. Publishing two releases to the staging repository and updating from it in Codex and on a Claude account would answer it.

**Whether a Claude account takes a plugin that carries compressed programs is not known.** The run that showed a 47 MB plugin arriving intact in cloud sessions carried random bytes (D-392's limits), and Claude Desktop refused an uploaded plugin with a `bin/` folder because executables there reach `PATH` unreviewed (`9c88af4:docs/work/host-probe-cloud-sessions-20261118T180600Z.txt`). Installing the staged 0.11 plugin on a Claude account and running `/cogmer:self-status` in a Cowork cloud task would show it.

**The suite fails in a pre-push hook run from a git worktree, because a test's git commands inherit the hook's `GIT_DIR`.** On 2026-11-24 on the droplet, `scripts/stage.sh` pushed from a worktree made with `git worktree add`, and `.githooks/pre-push` ran the suite and refused the push on `TestGitSkipsTheStateDirectoryInABulkAddAndRefusesAnExplicitOne` (`cmd/cogmer/stategitignore_test.go`, "a bulk add staged" the repository's own files). The test passes with `GIT_DIR` unset and fails with it set to the worktree's absolute git directory, which is what git gives a hook run in a worktree, in runs on the droplet (`docs/work/staged-0.11.0-run-20261124T222000Z.txt`). In a normal clone the hook's `GIT_DIR` is `.git`, relative, so the test's own `git init` in a temporary directory takes it for its own. Any test that runs `git` has the same exposure. A helper that runs git for tests could clear every `GIT_*` variable, which costs a change to the helpers and a test that sets `GIT_DIR` and expects the same result. `scripts/stage.sh` can be run from a normal clone meanwhile.

## Before a wider audience

People the maintainer has never met install cogmer, on machines, networks and settings the
maintainer has not seen, and none of them is worse off for it.

**Another account on the same machine can read and drive a user's daemon, because the daemon's local
address is open to every account.** On 2026-10-28, on a droplet (Ubuntu 24.04) with two accounts,
the `codex` account fetched the transcript of a room belonging to the `claude` account, with no
credential, from `/export?room=<name>` and `/events?room=<name>` on the daemon's loopback address,
and `/healthz` and the identity page answered 200 as well. The room held fabricated turns in a
throwaway home. The daemon leaves those reads unguarded because only a web page was considered, and
a cross-origin page cannot read their answers (the comment before `LocalRoutes` returns,
`cmd/cogmer/daemon.go`, read on 2026-10-28). The routes that change something check a method, an
Origin and a header whose value is a constant, so any account that sends it passes (D-087, the local
API requires a header that a web page cannot send, read from `cmd/cogmer/localguard.go`; not tried
across accounts). A second account's cogmer also treats the first's daemon as its own: with the
default addresses, its daemon logged "a cogmer daemon is already serving 127.0.0.1:4782; leaving it
to it" and exited 0, its commands then reached the other account's daemon, and `cogmer stop` as the
second account said nothing was listening, since it cannot see another account's process. This
affects any machine with more than one account, such as a shared workstation or a build server. A
secret in a file of mode 0600 in the state directory, which hooks and commands send and which the
page receives in the address `cogmer machines` opens, as Jupyter does, closes the reading and the
driving, at the cost of a token in an address and a read of the file by each caller. A Unix socket
for commands and hooks, with the TCP listener serving only the page, costs a second listener and
does not exist on Windows. A port chosen from the account stops the sharing and not the reading.
Which to choose is a decision, and D-087 does not cover it.

**A release that has to break the interface an older plugin uses has no way to tell a lagging host's
session.** One program in `~/.cogmer/bin` serves every host, so a host whose plugin has not updated
runs its older hook lines, handler scripts and command files against a newer program (D-269, the
program serves the plugin of each of the last three releases). A test now runs the program through
each of the last three plugins and fails when a release renames a subcommand they call or changes
something their scripts read, but a release that must break one has nowhere to say so. The lagging
host's hooks then fail open, its sessions show no error, and they silently stop capturing and
receiving turns until its plugin updates. Raising the plugin's version, which the host reads when it
syncs, and a line in the session-start note that tells the model its plugin is older than the
program's, would say it, at the cost of a check of the plugin's version against the program's in the
hook that runs at every session start.

**NAT to NAT, with a real colleague on a real home router.** The last unknown in the
transport, and not testable alone.

**Say when your own address changes.** Every pairing string and invitation already
handed out is then stale, and only the daemon can know.

**Nothing independent of the repositories vouches for a release.** On 2026-10-27 the GitHub API
showed `main` without branch protection and secret scanning and push protection disabled. The
plugin carries the programs every user runs, and whoever can push to the distribution repository
can change them and the hook scripts together, and a plugin runs with the user's privileges and
updates without a review of what changed (Anthropic's plugin security page, and the
cc-plugin-audit project that hashes plugin directories for that reason). The distribution
repository's `main` is force-pushed at each release (D-393, a release is published as the one
commit of a distribution repository), so branch protection there can only limit who pushes.
Two-factor on every account that can push, and secret scanning with push protection, cost nothing
on a public repository. Signing `checksums.txt` with a key kept off both repositories and checked
by the hook that unpacks costs a key to keep, a verifier to ship and a signing step in
`release.sh`. Anybody can rebuild a release's programs from its source commit, which the
distribution repository's README names, with `scripts/build-program.sh` under the toolchain
`go.mod` pins, and compare the hashes, since a build in another directory makes the same bytes
(D-421, a release is built only with the Go toolchain go.mod pins). A matching rebuild shows that
a program was built from its commit, and not that the commit is one the maintainer wrote, since whoever can push to the
source repository can change the source and publish a program built from it. The programs of 0.11.0
and earlier were built without `build-program.sh` and hold the path of the directory they were built
in, so a rebuild elsewhere does not match their hashes.

**There is no way to report a vulnerability privately.** The repository has no `SECURITY.md` and no
`.github` directory, checked on 2026-10-27, and whether GitHub's private vulnerability reporting is on
was not checked. Somebody who finds a fault would open a public issue. A `SECURITY.md` naming a
channel, with private reporting enabled, fixes it at the cost of a channel the maintainer reads.

**A colleague's pairing string reaches a shell command line, and Claude Code's permission check is
the only thing in the way.** `/cogmer:peer-pair` takes a string a colleague sent, and Claude Code
substitutes it into the line `"${CLAUDE_PLUGIN_ROOT}/cli.sh" pair $ARGUMENTS` before bash runs it.
The name after `#` can hold `;`, `$` and backticks, because `sanitizeName` strips only `#`, `@`, control
and unprintable characters. A throwaway plugin of the same shape, run on Claude Code 2.1.312 in
default permission mode on 2026-10-27, had both `x;touch <file>` and `x$(touch <file>)` refused by the
permission check and no file created. Not tried: a user who has allowed other commands, a mode that
skips the check, other Claude Code versions, and the Codex skill. `cli.sh` cannot check the string,
since the substitution happens before it runs. Two things can limit it. Cogmer can limit the characters
in the name its own pairing string carries, which costs names with other characters and stops no
attacker. The prompt hook the daemon already runs on every prompt sees a command as typed (B33, a
project or plugin command reaches UserPromptSubmit with the text as typed) and could exit 2 for a
`/cogmer:` command whose text holds a character outside an alphabet. On 2026-10-28 on a Mac, such a hook
blocked `x;touch <file>` before the command file's shell line ran, showed its message as the result, and
no file was created (`4b70323`). That check would also protect a user who has allowed other commands,
while the hook runs. It costs an entry in `behaviors.go` with a negative test, a block the user sees,
and no protection where the hook is disabled or fails open because the daemon is down. Not tried: an
interactive session, Windows, Codex and Cowork. Running the same test with an allowed command, and
with the Codex skill, would show how much the permission check covers.

**The four users of a release before the general release cannot run the general release until each has backed up and installed cogmer fresh.** The general release refuses a state directory from before passkey identities, whether its identity was made from a recovery phrase or a release before user identities such as 0.10.5 wrote it, and changes nothing in it (D-372, a state directory from a release before passkey identities is never run by the general release), as `TestContainerAnEarlierStateIsLeftUntouchedAndToldToBackUpAndStartFresh` shows for both kinds with `main` at 0.10.5. The four users are the maintainer and three others, and each runs `scripts/fresh-start-backup.sh` and installs as a new user does (D-434, a user of a release before passkey identities backs up their state directory with a script and installs cogmer fresh). On 2026-12-09 the script ran only on a state directory made up for the run, on Linux, so a run on a Mac with a copy of a state directory of each kind would show whether it reads every room store an earlier release wrote. A release would:

1. Set the general release's version and run `scripts/release.sh`, run the container tests on that commit with `go test -tags docker -run Container ./cmd/cogmer`, through `sg docker -c` on this droplet, and run `scripts/stage.sh`.
2. Follow `README.md` alone on a Mac with cogmer's state saved and every other trace removed, through Claude Code and then a Cowork cloud task, with `Blue-Rocket/cogmer-staging` in place of the distribution repository. In the task, `/cogmer:room-join` reaching the room shows that a command's repeated lines ran in the sandbox and bound that session (D-291, a command gives the model its shell lines to run when the host did not run them), which no run has shown, and whether the task asked permission before the model ran `cli.sh` says what stands between a model and the script (D-291's limits). A Claude Code session on the Mac shows whether the account's copy of cogmer loads beside the one its command line installed.
3. Push the release commit to `main` and run `scripts/publish.sh` on it, and on the Mac replace the staging marketplace with the distribution repository, in Claude Code and on the Claude account.
4. Send each of the four users `scripts/fresh-start-backup.sh`, and tell each to run it on every computer that ran cogmer, then install the general plugin as a new user, in every host on every computer, as `README.md` says, and check `/cogmer:self-status` and a turn in a room.

**Codex's shell tool cannot start on Ubuntu 24.04 with its default kernel settings, so `doctor`
reports B28 failed and a Codex user's commands fail there.** On 2026-10-28, on a droplet with Ubuntu
24.04 and codex-cli 0.160.0, `kernel.apparmor_restrict_unprivileged_userns` is 1, and a shell tool
run with `-s workspace-write` answered `bwrap: loopback: Failed RTM_NEWADDR: Operation not
permitted` and did not run. `cogmer doctor --host codex` there passed B25, B26, B27 and B36 and
failed B28 with `CODEX_THREAD_ID ""`, because the probe's tool wrote no file. Run with the sandbox
off, the same Codex exported `CODEX_THREAD_ID` to the tool, equal to the thread it reported at the
start of the turn, and the shipped `codex-cli.sh` accepted the session and ran `whoami` and `rooms`
with the Linux binary, so the failure is the sandbox and no change in what Codex exports. A Codex
user on such a machine gets capture and delivery from the hooks, which run outside the tool (B25 and
B27 passed), and no `$cogmer` command until the tool can run, which Codex's own shell use needs as
well. Not tried: a command in a session of the installed plugin, and the probe with network allowed
(`-c sandbox_workspace_write.network_access=true`), whose one attempt ran no tool. The message for
B28 could name this cause when the tool wrote nothing, at the cost of a sentence and a test, and the
README could tell a Codex user on such a machine that the sandbox needs that setting changed or
turned off, which is their own decision.

**No Codex session has run on the `user-identity` branch.** The container tests and the
cloud run drive Claude Code, and the Codex hooks and commands are covered by
tests that call the daemon directly. A Codex session making an identity,
pairing with a colleague, joining a room, renaming the colleague and removing a machine would show
what the tests do not. The removal of a machine is the least likely to have been seen, since it ends
the daemon that a host's hook starts again.

**A machine with no browser cannot make a user identity, and whether a Codex command can open the
page is not known.** The identity page is where the user's passkey is asked for, and every pairing and
room command stops at it until an identity exists (D-230, a user identity is made in the daemon's
page the first time the user needs one). `openInBrowser` runs in the command's own process
(`cmd/cogmer/selfcommands.go:77` and `main.go:2144`, read on 2026-10-27), which for Codex is a `bash
codex-cli.sh` run in its shell tool, where a sandbox may refuse a window, and a Codex user on a
machine with no browser has no other route, since pairing's terminal fallback sits behind the same
gate. Printing
the page's address for the user to open themselves, which holds no secret, costs the user opening
it, and having the daemon open it costs a route on the daemon and the window of a daemon with a
display (B23, a detached daemon can open a window). The item on details left undecided under "Cloud
sessions in a room" already names a machine with no browser for adding a machine.

On the droplet on 2026-10-28, `cogmer machines` on a machine with no screen printed "could not open
a browser (exit status 3). Open this address in a browser on this machine", though `xdg-open` is
installed, and the address is of no use from another computer. An SSH tunnel from the user's
computer reached the page only when its local port was the daemon's own: a tunnel on the same port
answered 200 to the page and to a guarded POST, and a tunnel on another local port answered 403,
"this address is not served here", to both, because the Host check names the daemon's own port
(`isOwnHost`, `cmd/cogmer/localguard.go`). A user whose own computer already runs a daemon on that
port cannot use the same one. Telling the user to forward the daemon's own port, in the message,
costs a sentence. Accepting any loopback port in the Host check and the Origin check would make a
page of any local web server acceptable to the daemon, so it is not offered here; an explicit
setting that names the one port a tunnel uses, read at the daemon's start, would not.

**A machine that was removed and erased starts again as a new unconnected machine when any host next
starts a daemon.** D-252 (a removed machine the user holds is asked to erase its key when it next answers)
erases the keys and ends the daemon, and the next Claude Code session or Codex hook
starts one that makes a fresh machine key and no user (read from `retire.go` and the start code, not
run). The user then meets the identity page again on that machine, which suits a machine given away
and may surprise a user who only removed it from their list. Whether the machine should keep a mark that it was
retired is not decided.

**One colleague's machine goes unreachable about 45 times a day, and the cause is probably that
their computer sleeps and wakes.** The maintainer's `~/.cogmer/daemon.log` on 2026-10-28 holds 216
outages of the peer `drizzle-ravine` between 2026-10-22 and 2026-10-27, a median of 17.6 minutes
between the starts of two (10th percentile 9.7, 90th 52.1), each lasting a median of 10 minutes and
at most 150 (D-210, the daemon discards a connection to a peer that is stuck, logs the outage). Fifty-five requests from the same peer were refused for a timestamp
20 to 48 minutes from now, against a tolerance of two minutes, which is what a request signed before
a computer slept and sent after it woke would carry. That fits a laptop that wakes for a few minutes
at a time, and does not fit a fault in the relay or in the address, which would not delay a signed
request by half an hour. Nothing from the colleague's side has been read. Asking the colleague
whether the machine sleeps, and reading their power log for wake times, would settle it. If it does,
no change is needed in the code, and a user who sees the status change on that rhythm is told by the
room status how long the colleague has been out of reach (D-194, a colleague this machine cannot
reach is named, with how long, in the room status and the view).

**A sandbox whose allowlist cannot be edited reaches no relay, cogmer's included.** A daemon in a cloud session or a Cowork sandbox reaches a colleague only through a relay (D-338, a dialer reaches a machine through the relay by its key), and only where the sandbox may reach the relay's host. A hosted colleague is dialed first at its public name on port 443 (D-338, a dialer reaches a machine through the relay by its key, and first at a public name when it knows one), so a sandbox reaches one directly only where its allowlist names the hosted machines' domain, and otherwise through the relay. Whether a Pro or Max user can add domains to the allowlist for a Cowork cloud session has not been tried: Anthropic's page on Cowork network access describes an account's allowed domains beside an organization's (as cited by the sandbox-outbound-network report at https://github.com/Blue-Rocket/agent-plugin-probes/blob/52c09e6/probes/sandbox-outbound-network/reports/2026-12-02-claude-desktop-7.37095.0-cowork-and-claude-code-web.md), and the message a task gives a Pro or Max user names that setting (D-401, a daemon reaches its user's domain only at names under it, so `*.<domain>` is the one entry a sandbox's allowed domains need). Running cogmer in a Cowork cloud session on a Pro account with `*.cogmer.ai` added would answer it. In a Team organization's Cowork cloud tasks on 2026-11-26 a wildcard entry reached names one label under its domain and not the domain itself, and an entry for the domain reached it and no name under it (`5d4e2ea:docs/work/first-run-spike-C-20261126T1533Z.txt`); a name two labels under the domain was not tried.

**Whether Go's client sees a sandbox proxy's refusal as the 403 to a `CONNECT` that cogmer records is not known.** A daemon records each host the environment's proxy refuses with 403 to a `CONNECT`, and `/cogmer:self-status` and the task's page then give the user a message naming `*.<domain>` (D-401, a daemon reaches its user's domain only at names under it), tested against a proxy of the test's own (`TestARefusedHostGivesAMessageNamingTheOneEntry`, 2026-12-02). Python's and curl's requests through a Cowork task's proxy were refused that way on 2026-12-02 (the sandbox-outbound-network report at https://github.com/Blue-Rocket/agent-plugin-probes/blob/52c09e6/probes/sandbox-outbound-network/reports/2026-12-02-claude-desktop-7.37095.0-cowork-and-claude-code-web.md), and no daemon has run in a sandbox that refuses `*.cogmer.ai`. A run in a Cowork task with the entry left out would show whether the message appears; a proxy that refuses some other way leaves the user told only that the relay cannot be reached.

**The proxy in front of hosted machines' public names runs on no server.** It is built with the hosting's control plane, and what is missing is its deployment. A dialer dials a hosted machine's public name on port 443 before the relay, and its peer TLS names the public name as the server name (D-338, a dialer reaches a machine through the relay by its key, and first at a public name when it knows one), and that is the path on which a poll of a stopped machine reaches something that can read its file of what it owes (D-351, a hosted machine keeps a file that says whether any machine lacks what it holds). The proxy routes each connection on port 443 by that server name and passes its TLS, pinned to the machine's key (D-101, peer connections are TLS pinned to a key this machine has recorded), through to the machine without ending it. It has to start a stopped machine that owes something for a connection, and refuse at once a connection to a stopped machine that owes nothing, so that the dialer falls back to the relay at once rather than after a second. A hosted user's page is served at the same name with its TLS ended at the proxy (D-346, a hosted user's page is at `<id>` under its operator's domain, a name that tells nothing of the user, under one wildcard certificate), and the wake ping takes the page's host name to be its machine's public name (D-347, a hosted page that only watches never wakes its machine, and a request the user makes sends a wake ping first). The proxy reads the TLS handshake's first message without ending TLS and routes by its ALPN protocols: a connection that offers `cogmer-peer/1`, which every peer connection offers, passes through to the machine, and any other has its TLS ended for the page (D-338). At each page's name it also serves `GET /.well-known/cogmer-machine`, answered from the host agent's record of the machine at that name, which is how the page learns its machine's key (D-362, a hosted page asks its own server for its machine's key, and no link carries it).

**On a hosted machine the daemon's log is mixed with other users' logs in the journal.** The daemon's log goes to its standard error, which the unit in `packaging/systemd/` leaves to the journal (read on 2026-11-28). An administrator of the server reads every user's log there together, and a user's own machine keeps its log in the state directory. The unit could append the log to a file in the state directory, which the daemon's bounding of its log (D-261, the daemon bounds its log by copying it aside and emptying it) would then need to handle when systemd holds the file open.

**A hosted user who scrolls past the turns their machine keeps can read the earlier ones only on a colleague's page.** D-364 (a daemon keeps of each room only the newest history its operator's configuration file allows) has the page say that earlier turns are not kept on the machine and which colleagues' machines hold them, and fetches nothing. The page could instead fetch the earlier turns through the user's machine from a colleague's machine that holds them, a page at a time as it asks for earlier turns (D-308, the static page is sent a page of a room's turns and asks for the earlier ones), and show them without storing them. Its costs: a request that reaches a colleague's machine through the user's, which a colleague's machine answers only for a guest of the room; a check of each borrowed turn by its signature and its author's verification, as a stored turn has; the page saying when no machine that holds the turns is reachable; and the user's machine relaying turns it does not keep, which costs the operator transfer for each scroll.

**Three decisions read a machine's own operator's certificate or custody record, or the custody records of its user's other machines, to choose what the machine does, which D-365 (a daemon's behavior never depends on whether it is hosted) leaves as they are.** D-351 (a hosted machine keeps a file that says whether any machine lacks what it holds) keeps the `owed` file and each poll's state only on a machine whose chain carries the certificate (`keepsOwed` in `cmd/cogmer/owed.go`, read on 2026-11-29), and D-345 (a hosted page gets its authority from its session with the machine and a passkey sign-in) takes a sign-in only for the page at the public name the certificate names (`hostedpage.go`, read on 2026-11-29), and D-439 (a user with an identity gets a hosted machine through the account service) offers no hosted machine on a machine whose own chain carries the certificate or whose own custody record says `hosted`, or while a verified custody record of another of the user's machines, one not suspended, removed or disowned, says `hosted` (`userHasHosted` in `cmd/cogmer/identitypage.go`, read on 2026-12-11). Under D-365 the first would be a setting the operator gives, such as a line in the operator's configuration file, the second reads the certificate as the source of the machine's public name, which may count as reporting it rather than as a mode, and the third reads the user's records as well as the machine's own, since it offers none while any of the user's machines is hosted. Each change is the maintainer's to decide.

**Several of the hosted machines' sandbox settings have never run.** Each hosted daemon runs under an account of its own in a systemd sandbox (D-363, a hosted user's daemon runs under an account of its own in a systemd sandbox on an ordinary virtual machine). On 2026-11-28 the unit's settings were run under the user's own systemd manager (`e3af134`), which may not drop capabilities, so `CapabilityBoundingSet=`, `PrivateDevices`, `ProtectClock`, `ProtectHostname`, `ProtectKernelModules` and `ProtectKernelLogs` were left out, and `ProtectHome` ran as `read-only` rather than `yes`. `systemd-analyze verify` accepts the unit, which says nothing about whether the daemon runs under it. Starting `cogmer@<account>.service` from `packaging/systemd/` under the system manager, on a server made for the test, with the overlay on and a fresh state directory, would answer it.

**A cloud session sometimes reads a machine's refusal as silence, so a session can be told late, or twice, during one run of refusals.** Under TLS 1.3 a machine refuses the session's certificate only after the session's side of the handshake has finished, so the session's `/self/fetch` request can fail with "broken pipe" or "connection reset by peer" before the session reads the machine's alert. `fetchListsFrom` in `cmd/cogmer/cloud.go` counts a failure as a refusal only when it is a `net.OpError` whose `Op` is "remote error", the alert itself (read on 2026-11-28). A round that meets the broken write therefore counts as a machine that did not answer, which clears the mark that every machine refused, and the next refused round sets the mark again and tells every session once more (D-253, a cloud session says its turns are not being shared when every machine it asks refuses it). When the misread round is the first of the run, the mark is not set until the next round, which `cloudListsRetry` puts 15 seconds later, so the session is not told for that long. In the refusal test on 2026-11-28 a round read the refusal as silence in 4 runs of 180, and 3 runs of 320 met the broken write (`6b10147`). It affects only a cloud session that all of its user's machines refuse, and that session's user sees the notice late or sees it again.

The options, each with its cost:

- Read the alert the machine sent after a write fails, and count the failure as a refusal when one is there. That needs the connection's TLS layer in cogmer's hands, and every peer connection goes through it: `clientFor` in `cmd/cogmer/transport.go` lets `http.Transport` do TLS, and `cloud.go` and `peerconns.go` read the machine's certificate from `resp.TLS`.
- Count a broken pipe or a reset right after a completed handshake as a refusal. That is a change to `fetchListsFrom` alone, and it calls a real network drop at that moment a refusal, which tells the user that every machine refused the session when one only lost its connection.

## Somebody else uses it

A colleague who did not write cogmer installs it, pairs, joins a room and works in it.

**Somebody who did not write cogmer uses it.** The
plugin is published from a public repository that carries the marketplace manifest beside it
and the programs inside it (D-393, a release is published as the one commit of a distribution
repository). What it needs is a colleague installing, pairing,
joining, working, and saying what they hit in the order they hit it. It is the only
remaining work that can fail in a way nothing else detects, and the failure looks like
somebody quietly not using it again.

Two things to watch for, because both have been argued about without evidence:
whether the two-word comparison is performed or skipped, and whether the browser view
is consulted or forgotten.

**What a person actually notices in the view.** D-090 left this open: the display
name and the derived name are separate elements but carry similar weight, and
nothing has been measured about whether a reader distinguishes them.

**Whether arrival wants announcing.** D-039 (the browser view is the settled
avenue) left this open. Do not build a notification on speculation — it has a
different answer for close pairing than for long solo stretches. D-148 (arrival would
be announced by an operating-system notification) is the decision that would build one
on a computer, and a cloud session's daemon has no desktop to show it on.

## Reaching a peer on another network

Two peers on different networks, each behind its own router, reach each other with nothing configured.

**No relay that runs forwards a dial or a wake request to another domain, so a colleague on another domain is not reached until the hosting side deploys the new relay.** D-408 (a daemon reaches a machine on another domain through its own domain's relay, which forwards to that domain's relay) is built and tested in-process, with two relays on two domains, a root of the test's own and a proxy that refuses every host but the own relay (`TestADaemonReachesAColleagueOnAnotherDomainContactingOnlyItsOwnDomain`, 2026-12-03). A daemon of this release dials a colleague on another domain at its own relay with `via=<domain>`, and a relay of an earlier release ignores `via` and answers 404, so the relays have to run this release before any daemon does. On cogmer-1 and staging, the hosting side has to:

- run `cogmer relay-certify -operator-key /etc/cogmer-issuer/operator.key -operator-cert <the root's certificate of the domain, as id.<domain>/operator.json serves it> -key <relay key file> -out <credentials file>` once, and again before each certificate's 90 days end, since a relay whose certificate has ended forwards nothing; the relay presents a renewed certificate within a minute, with no restart (D-409, a relay reads its key and certificate again every minute and forwards only while one it holds counts). The command reads the key as the issuer keeps it, an Ed25519 seed in base64url, and has to run as an account that may read it, writing a relay key the relay's own account can read;
- add `-domain ${DOMAIN} -key <relay key file> -cert <credentials file>` to the relay's unit, so that it knows which dials stay, wakes a name under its domain at `https://wake.${DOMAIN}`, fetches the revocation list from `https://id.${DOMAIN}/operator-revocations.json`, and proves its operator to other domains' relays;
- serve `POST /wake` on the relay's public name and pass it to the relay, as `/dial` is, give the relay a `-wake-url` at the wake host that only the relay reaches, where the wake host counts each request against the sender `Cogmer-Wake-For` names (D-410, a relay tells its own domain's wake host whom each wake request is for), and let the relay reach that address, `https://id.<other domain>/operator.json` and `wss://relay.<other domain>` outbound;
- choose the peer limits, which default to 4,096 connections, 100 new connections a second and bursts of 400 for each other domain's relay, from what staging's relay sees.

The container tests run a relay for each of three test domains, each certified by its domain's operator under the test root and forwarding to the others, and every machine reaches its domain's relay at `wss://relay.<domain>` through an edge container (`TestContainerAColleagueOnAnotherDomainReachesAHostedMachineThroughTheRelays`). What no test shows is the hosting side's relay behind its edge proxy at a real domain. A run on staging with a second certified domain, a machine on each and a sandbox that allows only one of them would show the route end to end.

**Several relays answering at one name would leave a machine unreachable to a colleague whose dial reaches another of them, because no relay finds which relay holds a key.** The daemon's side is built: a daemon spreads the opening of each WebSocket to its relay over the addresses `relay.<domain>` resolves to, within 20 seconds, and registers again within a minute when its relay goes (D-416, a daemon bounds the opening of each WebSocket to its relay at 20 seconds, shared among the relay name's addresses; D-415, a daemon pings its relay every 30 seconds and registers again when an answer does not come within 15 seconds). The relay's side is not: a dial is joined only by the relay that holds the machine's registration, so D-335 (a machine's relay address is its machine key, and cogmer's relay serves it unless the address names another) keeps cogmer's relay network at one server until a network of several finds which server holds a key. The hosting proposal `docs/work/several-servers.md`, on the `build-h` branch, plans a table the relays share of which relay holds each key. Until a relay reads such a table, one relay answers at each name, and a relay that restarts loses its machines for under a minute.

## First contact without a paste

A host can admit somebody who asks to join, without a pairing string being sent first.

**An invitation link opens nothing yet, because no domain serves the link's page at `/i` and `/r`.** D-404 (an invitation link and its reply verify two colleagues over a channel they trust, with no call) is not built, since a link's confirmation names the first shared-key certificate where D-404 has the machine's custody record, as the item on the shared key says. As of 2026-12-02, its page was tested in headless Chrome against a page served from loopback under a test domain, and `scripts/build-sign.sh` builds the page as `link.html` beside the signing page. The domain has to serve those bytes at `https://sign.cogmer.ai/i`, `https://sign.cogmer.ai/r` and `https://sign.cogmer.ai/sign/link.html` (D-411, a passkey's assertion counts only when made at `sign.` under the user's domain), with the relay at `/.cogmer/relay` as for the cloud session's page; the hosting side's edge does that. Until then no link can be confirmed at all, since the passkey's tap on that page is the only confirmation, and `/cogmer:room-join` or `/cogmer:peer-pair` given a link only opens it. No run has confirmed a link with a real passkey on a phone.

**Whether `claude://cowork/new?q=` opens a Cowork task with the command filled in is not known.** D-406 (a next step a cogmer page asks of the user opens Claude with the command filled in) gives a hosted user's page a button to it beside the one to `https://claude.ai/code/new?q=`, which was seen working on 2026-11-27 (`a48eca4`, `3e38649`). Anthropic documents the Cowork form, and nobody has opened it. One try on a Mac with Claude Desktop answers it: whether it opens a new Cowork task, whether the line arrives unsent, and whether a caution is shown. If it does not work, the page keeps the Claude Code button and the line to copy.

**The room's page shows no invitation by link while its reply is awaited, and nothing cancels one.** As of 2026-12-02 `/cogmer:room-list` and `/cogmer:room-status` list each invitation by link that awaits a reply and each invitation the user confirmed whose reply the inviting user has not opened, with the reply to send again, from the daemon's `/link/waiting`, and the daemon's `/link/cancel` cancels an invitation, but the view shows neither and no command calls the second. Draft 5 of the Cowork first-run design put "Invited Ben by link, waiting for a reply" on the room's page with a button that cancels it, and the colleague's waiting room among the view's offers (D-188, a waiting offer is shown with the rooms).

**Whether a host approves an unsolicited join request.** A person who is not on a
room's guest list cannot ask to be let in; §12a (room membership) and D-051 (stranger
pairing is not a supported case) leave open whether they should be able to, and
nothing is built for it. D-144 (a refused peer's request goes to a host who is
present) is the decision that would build it.

As section 12 describes it, any peer that can reach the host's address and name the
room could make something appear on the host's screen, and room names are guessable
on purpose. Guessing grants nothing, but a prompt people learn to dismiss is a poor
place for a decision that matters. The alternative is to accept requests only while
the host has said they are expecting someone. That is not a token and does not reopen
D-026 (no join token): arriving in such a window admits nobody, it only earns the
right to ask, and the host still approves.

**A colleague reaches a user only through a pairing string of random characters, where §6 (identity) says what a user gives a colleague reads as a name and stays the same.** A pairing string carries an identifier, an address and a name. D-142 (identities are exchanged through pairing strings, with no directory) rejected a directory because needing one before two people could work together would defeat an invitation, and because it is a central component. D-142's revisit condition is users needing to find a colleague's identity without the colleague sending it.

An email address the user has proved they receive mail at would be the handle a colleague knows already, and a Cowork user's Claude account has one. The handle would name the user's key and never be the identity: the key stays the identity, and the recovery phrase stays the only way back to it once every machine is gone (§6, identity). A user can attach more than one address and detach one that is lost or reassigned without the identity changing. A handle says where to find a key and not whose it is, so the two words are still checked at pairing (D-054, verification gates synchronization and injection, not just a marker). An address never restores an identity, because whoever controls the mailbox would then hold the identity.

Who vouches that an address belongs to a key, each with its cost:

- The organization's domain, through a file or a DNS record on the domain that lists its members' keys. No directory of cogmer's is involved. The organization's admin sets the file or record up once, and this form reaches only users whose organization has set one up.
- A one-time code that a service at cogmer.ai sends to the address, for every other user. It is a directory cogmer runs, which reverses D-142 and needs the benefit to the user that D-115 (a centralized component must trace to a disclosed tradeoff that benefits the users it affects) asks for, here reaching a colleague by an address the colleague knows. Anyone can ask it whether an address uses cogmer. Answering only an exact address and limiting how often one caller asks narrows that and does not remove it. The service holds a list of addresses.
- A name at cogmer.ai that is not an email address, for a user who wants a handle not tied to an employer. cogmer decides who may hold a name and what happens to a name given up.

Every form leaves pairing strings working, so no directory is needed before two people can work together. An address changes when its user changes jobs, and a former employer can give it to somebody else, so how long a vouching lasts and how a colleague learns it was withdrawn is not decided. How a handle relates to the display name, which is not unique, and to the label a colleague gives, is not decided either.

## Three peers

A room works with three members, including one whose turns reach another only through a third.

**Nobody has checked that a peer's events reach a third peer through a second.** A
room of three in which two members cannot reach each other directly depends on the
third relaying their events with each one's origin kept (§13, transitive
synchronization). Every run so far has had two peers. Blocking the direct path between
two of three peers, and checking that each one's events arrive attributed to their
origin, would answer it. Pairs are the case that exists, so this waits until somebody
wants a third member.

## A room's structure, the default machine and removal

Every machine of a user that is not a cloud session holds the structure of each ordinary room the user is in, one default machine holds every ordinary room's turns, and removing a machine is a notice with a mark in each room.

**Removing a machine sends every room's cutoffs to every colleague, and a removed hosted machine keeps running; the design that ends both is decided and not built.** D-441 (an event is signed over a digest of its text and metadata), D-442 (every non-cloud machine of a user holds the structure of the user's ordinary rooms, and a room's turns are held where a session joined it and on the default machine), D-443 (the user's first machine is their default machine) and D-444 (each machine of the user that finds no cutoff following from a removal notice in a room whose structure it holds posts one) are new, and D-103 (an address belongs to a machine and is stored in one place), D-152 (events are signed at origin over length-prefixed fields), D-238 (identity records are signed over length-prefixed fields and carried as JSON), D-252 (a removed machine the user holds is asked to erase its key when it next answers), D-220 (a removal is a notice, and each room's cutoff is an event the user's machines post), D-200 (each machine joins a room show-only or not), D-221 (an event whose removal notices the receiver lacks is withheld from the assistant until fetched), D-222 (a machine tells every machine it knows of each machine it adds), D-224 (a conflict between identity records goes to the higher serial, then to the lowest hash), D-225 (a machine sends each removal to every colleague it knows), D-228 (a user's colleagues, verifications, labels and rooms belong to the user), D-236 (a revocation names the last turn of each of the revoked user's machines that counts), D-239 (an event names the user, the signing key and the removals seen), D-285 (a user with no computer of their own has a machine hosted for them), D-287 (a user with a computer of their own can also have a machine hosted), D-309 (a user's master key is a passkey for their domain's site), D-330 (a record the passkey signs is a WebAuthn assertion over the hash of its fields), D-402 (every machine's custody record is filed with the domain's copy of chains), D-367 (a machine restored from a copy taken while it ran is given a new key, and its old key is retired), D-371 (a hosted user's cloud session in an enclave syncs with the machines the enclave admits), D-387 (the user's machines renew a cloud task's certificate for three days at a time), D-419 (a machine given a new key after a restore waits for its user's passkey to sign where it runs) and D-439 (a user with an identity gets a hosted machine through the account service) describe them. The code to change, read on 2026-12-12: in `cmd/cogmer/keys.go`, `signingBytes`, `signingBytesV3`, `signingBytesV4`, `eventBytes`, `Sign`, `SignV4`, `SignAs`, `Verify`, `verifyV4` and `currentSigVersion`; in `cmd/cogmer/protocol.go`, `v4Field`; the room store's `sig_version` column, a digest column and rows without text; in `cmd/cogmer/idrecords.go`, the removal schemes 1 and 3, which carry cutoffs, and every removal a shared key or a machine signs, a machine's removal of itself among them, since every notice is signed by the passkey; `Prevails` in `cmd/cogmer/idstate.go`, which lets a removal win at one level and accepts removals a machine or a shared key signs; `retirementScheme` (scheme 5) and `SignRetirement`, which retire a restored machine's old key under the shared key, where a notice the passkey signs marked as a retirement takes their place; the outline poll; the sync targets that `RoomPeers` in `cmd/cogmer/membership.go` reads from `room_machines`, which leave out the default and the user's machines that hold only structure; the default's entry in the lists and the hand-over between defaults; the cutoff events, and their push to colleagues, which wakes a hosted colleague's machine (D-350, a sender wakes a hosted machine before a request that must reach it) and counts in `owesAnything` in `owed.go` until acknowledged (D-351, a hosted machine keeps a file that says whether any machine lacks what it holds); and the machines page, the removal page, the add page's offer and an enclave's page. When D-441 is built, the frozen events under v3 in `cmd/cogmer/testdata/vectors.json` and `TestAnEventSignedUnderV3BeforeAnyEditStillVerifies` go, and the support of D-058 (a released signature scheme is current while its records are read) that relies on them is rewritten in the same commit. The hosting service's own decisions need the removal notices that the copy of chains files, the deletion of a removed hosted machine, which frees the user's one hosted machine, and the add page's box.

**A machine that a hostile signing page had the user's passkey add can designate itself the user's default, and the old default then deletes the turns of every room no session joined on it.** A custody record that a hostile script on the signing page had the passkey sign counts for a key the script holds until the user removes that machine (D-312, a record the master passkey signs counts as soon as a receiver verifies it; D-445, a machine's certificate is the custody record its user's passkey signs), and D-446 (each of the user's machines tells the user of a machine of theirs it does not know) tells the user of it. In that time the machine can record a designation of itself as an entry of the user's lists, whose counter outranks the user's last (D-443, the user's first machine is their default machine; D-228, a user's colleagues, verifications, labels and rooms belong to the user). The old default deletes the turns of every room no session joined on it once the new default says it holds them, so after the removal those rooms come back only from the user's other machines that hold them and from the room's guests, and a turn that only the old default held is lost. Removing the machine overrides its designation, since the page that removes the default has the user choose the next default and records that choice as a designation whose counter is one more than the highest it has seen (D-443, the user's first machine is their default machine), unless the machine gave its designation a counter that no counter can exceed, which the first option below addresses. Voiding every designation a removed machine made would also undo a designation the user made from a machine they later retire, and D-220 (a removal is a notice, and each room's cutoff is an event the user's machines post) rejects voiding what a removed machine signed for events. Nothing like this has been observed, and no fix is designed until a security review vets one. The options for that review, each with its cost:
- Bounding the counter a designation may carry, so that a machine cannot set one the user's next designation fails to outrank. It needs a rule every machine applies to the lists, and leaves a designation of the hostile machine counting until the user makes another.
- Requiring the user's passkey to sign each designation, so that only the user designates. It adds a prompt to the machines page and to the box on the page that adds a hosted machine (D-439, a user with an identity gets a hosted machine through the account service), and a lists entry that carries an assertion.

**Every machine of a user holds a shared key that certifies the user's machines and renews cloud tasks, where the design that drops it is decided and not built.** D-445 (a machine's certificate is the custody record its user's passkey signs, and a user has no shared key) and D-446 (each of the user's machines tells the user of a machine of theirs it does not know) are new, and D-086 (the terminal is not a user experience, and the view is the surface), D-219 (a user is a master key that certifies each of their machines), D-220 (a removal is a notice, and each room's cutoff is an event the user's machines post), D-221 (an event whose removal notices the receiver lacks is withheld from the assistant until fetched), D-222 (a machine tells every machine it knows of each machine it adds), D-224 (a conflict between identity records goes to the higher serial, then to the lowest hash), D-230 (a user identity is made in the daemon's page the first time the user needs one), D-231 (a user's machines are managed from one command that opens the view), D-239 (an event a machine signs for its user names the user, the signing key and the removals seen), D-252 (a removed machine the user holds is asked to erase its key when it next answers), D-268 (a record is owed to no removed machine and for no more than a week of failed attempts), D-309 (a user's master key is a passkey for their domain's site), D-312 (a record the master passkey signs counts as soon as a receiver verifies it), D-320 (the scan for identity records that events name reads only the events stored since its last pass), D-330 (a record the passkey signs is a WebAuthn assertion over the hash of its fields), D-360 (a new hosted machine makes its first identity only for the page that holds its claim token), D-367 (a machine restored from a copy taken while it ran is given a new key), D-370 (a passkey user counts only with a stamp from cogmer's stamp service), D-373 (the user's passkey attests where each of their machines runs), D-375 (a user's page reads each ordinary room of theirs from a machine of theirs that holds it), D-387 (the user's machines renew a cloud task's certificate for three days at a time), D-389 (a task finds its user and the user's machines from the domain's copy of chains), D-397 (a first run's records are signed by one passkey assertion over a record that names each of their hashes), D-398 (a machine is added with the user's passkey alone), D-402 (every machine's custody record is filed with the domain's copy of chains), D-404 (an invitation link and its reply verify two colleagues over a channel they trust, with no call), D-419 (a machine given a new key after a restore waits for its user's passkey to sign where it runs), D-420 (a hosted page has the passkey sign its machine's custody record), D-426 (the signing page asks whether the user is new to cogmer before it asks for a passkey), D-428 (the passkey pages put the action first), D-429 (with no command waiting, the identity page shows the next step) and D-443 (the user's first machine is their default machine) describe it. D-219, D-222, D-230, D-231, D-252, D-268, D-312, D-320, D-360, D-373, D-375, D-397, D-398, D-404, D-420, D-426 and D-428 are marked not built for it, D-312 and D-398 also wait on D-446's notice, and D-429's machines view for a machine the user does not know waits on that notice too. D-303 (a machine keeps one connection to each address it polls), D-308 (the static page is sent a page of a room's turns), D-365 (a daemon's behavior never depends on whether it is hosted), D-389 (a task finds its user and the user's machines from the domain's copy of chains) and D-394 (a command typed on a computer before the identity exists runs once the identity is made) are active, and each says the part of it that waits on this item. The code to change, read on 2026-12-13, all in `cmd/cogmer/`:

- The machine certificate under the shared key: `CertifyMachine`, `MachineCert` and its `VerifyBy` in `idrecords.go`, and `certifyMachineIn` in `identitypage.go`, which certify an added machine and a restored machine's new key under the shared key, and `Chain.MachineName` in `idrecords.go` and `Membership.machineName` in `identitypage.go`, which take a machine's name from its custody record and otherwise from that certificate.
- The first-run record moves from scheme 9 and `peer-room/first-run/v9`, with its field for the first shared-key certificate, to scheme 15 and `peer-room/first-run/v15` without it, in `firstRunScheme`, `FirstRun` and `FirstRun.signingBytes` in `firstrun.go`, the first-run record in `web/sign/record.js` and the frozen hashes of `TestTheFirstRunRecordHashesAsFrozen` in `firstrun_test.go`, which waits on the shared key going, since the first shared-key certificate is signed only through that field (D-397, a first run's records are signed by one passkey assertion over a record that names each of their hashes).
- The restore record, scheme 16, which a custody record takes in `RestoreRecord` in `firstrun.go` and `web/sign/record.js`, waits on a retirement the passkey signs, the notice marked as a retirement in the removal item above: the retirement's field, which no record here takes, the signing page building the restore record from the custody record and the retirement a restored machine's page sends, and `rekeyStateDirectory` in `rekey.go`, `serveCustody` in `restored.go` and `handleCustodySign` in `custody.go`, which have the passkey sign the new key's custody record alone (D-367, a machine restored from a copy taken while it ran is given a new key; D-419, a machine given a new key after a restore waits for its user's passkey to sign where it runs).
- The hosted claim: `machineChain` and its `SharedChain` in `hostedclaim.go`, which give the page and the account service the shared-key certificates where D-360 has the machine's custody record.
- Reading another machine's room and the user's lists: `checkRoomRead` in `readelsewhere.go` (D-375) and `trustedListChanges` in `selflists.go`, which take a signer only when the user's records certify it under the current shared key.
- The shared key's certificates: `SharedKeyCert`, `CertifySharedKey`, `NewPasskeySharedCert` and `passkeySharedScheme` (scheme 2) in `idrecords.go`; `ownSharedCert` and `signedCert` in `passkeyflow.go`; `slotShared` in `firstrun.go` and the first-run record's field for the first certificate; `firstSharedHash` in `linkinvite.go`, which a link's confirmation names where D-404 has the machine's custody record.
- Renewals: `RenewTask`, `TaskRenewal`, `verifyTask` and `takeRenewal` in `cloudtask.go`, which a machine signs with its own key under a scheme of its own, carrying its custody record.
- The shared key's storage and distribution: `sharedKeyPath`, `loadSharedKey`, `loadSharedKeyIn`, `saveSharedKey` and `saveSharedKeyIn` in `keys.go` and the file `shared.key`; the shared key in `machineDelivery`, `acceptDelivery` and `deliveryFor` in `machineadd.go`; `sharedKeyGift`, `giftFor`, `acceptGift` and `heldSharedVersion` in `removal.go`; and `rekeyStateDirectory` in `rekey.go`, which certifies the new key with the shared key.
- A new shared key on removal: `newKeyVersion`, `newKeyPreview`, `handleNewKeyPreview`, `planNewKey` and `finishNewKey` in `removal.go`.
- Chain versions and their resolution: `resolveVersions`, `resolveChain` and `disownsBefore` in `idstate.go`, the shared-key part of `Resolve` and of `UserState.Check`, and the event's `IdentityVersion`, which `protocol.go` carries and `keys.go` signs.
- Suspension: the current-version test in `UserState.Counts` and `UserState.Check` in `idstate.go`, `Suspended` in `identitypage.go`, the suspended case of `joinRefusal` in `machineadd.go`, and the notices of a new shared key in `keynotice.go`, whose `systemMessage` route D-446's notice takes over.
- Recovery: `handlePasskeyRecover`, `sharedChain` and `publishChain` in `passkeyrecover.go` and the `chain` a filing carries through `Publish` in `chaindirectory.go`, where a machine added while none of the user's machines answers takes the user's records from the copy and the copy files custody records alone; `passkeyRecoverForm` and the link for a user who lost every machine in `identity.html`, and the recovery page in `web/sign/sign.js`, where D-426 and D-428 have adding a machine alone.
- The machine list's signed entries (D-222, D-398, D-446): `UserState.List` in `idstate.go`, which gives the certificates of the machines not removed, and `selfListsPayload`, `ownMachineAddrs` and `recordMachineAddrs` in `selfsync.go`, where each entry carries the signature of the machine that put it on the list and a machine takes only the entries a machine it lists signed; `handleSelfJoin` in `machineadd.go`, which puts the new machine on the list under the adding machine's signature, and `acceptDelivery`, where the new machine takes the list whole.
- The request to erase a removed machine's key (D-252): `askToRetire`, `handleRetireAsk`, `handleSelfRetire`, `checkRetireRequest` and `retireSelf` in `retire.go`, where the request goes after the removal, is signed by the asking machine's own key and carries the removal notice, is sent until acknowledged for at most a week, and no answer changes the notice, where the user's default machine asks for a removal made on a cloud session's page, and where `retireSelf` has no shared key to erase.
- The request to erase a removed machine's key under D-268 (a record is owed to no removed machine and for no more than a week of failed attempts): `askToRetire` in `retire.go` asks once and waits `retireAskTimeout`, ten seconds, for an answer, where D-268 has the request sent at the intervals of a record and for no more than its week of failed attempts.
- The requests for records an event names (D-320, D-221): `identityLacks` and `wantsFor` in `propagation.go` and `UserState.Lacks` in `idstate.go`, which request the shared-key version an event names as a `shared:` want beside its removal notices, `settleWants` and `requestIdentity` in `propagation.go` and `checkLiveChainFor` in `usertrust.go`, which record and fetch such a want, and the comment on `identity_wants` in `propagationSchema`, where a want is the hash of a removal notice alone.
- `Prevails` in `idstate.go`, whose levels go, leaving the custody records of one machine ranked by serial and then hash.
- D-446's notice, in the view and once in each interactive Claude Code session, including a session in no room, whose prompt hook never calls the daemon.
- The identity made from a recovery phrase, whose master key is Ed25519, which no code makes and the general release never runs (D-372, a state directory from a release before passkey identities is never run by the general release): the Ed25519 cases of `CheckUserID` and `keyBody` in `passkey.go`, which read an `ed25519:` identifier as a user; the shared-key certificate under scheme 1, which an Ed25519 master signs, in `CertifySharedKey`, `SharedKeyCert.signingBytes` and `SharedKeyCert.Verify` in `idrecords.go`; the branches for a user who is not a passkey's in `rekeyStateDirectory` in `rekey.go`, `checkEventCustody` in `usertrust.go`, the hosted-machine check in `operators.go` and `fetchDomain` in `domain.go`; `guestChangeRefusal` in `phraseguard.go`, with its calls in `guestevents.go` and `offer.go`, and the recovery phrase in the message of `refuseColleagueWithoutPasskey`; and the derivation the tests use to make such a user, `Phrase`, `NewPhrase`, `Phrase.MasterKey`, `Phrase.UserID` and `masterKeyInfo` in `phrasekeys_test.go`. `isPhraseUser` and `earlierStateHere` in `phraseguard.go` remain, since they refuse a state directory such an identity wrote (D-372). Read on 2026-12-14, no record type has a reader for a scheme the code does not also sign: the readers the decisions drop, removal schemes 1 and 3, retirement scheme 5, custody scheme 6, first-run scheme 9, renewal scheme 1 and shared-key schemes 1 and 2, go with the code this item and the removal item above name.

`plugin/README.md` describes the shared key to installed users, and is rewritten when this is built.

**A rename of another machine is reported failed when that machine took the record and its answer was lost.** Under D-447 (a machine renamed from another machine's page signs its new custody record at that machine's signed request), `finishRename` in `cmd/cogmer/identitypage.go` stores nothing and says the rename failed when no answer arrives, though the renamed machine carries the new name. Renaming it again to the same name works, since D-445 (a machine's certificate is the custody record its user's passkey signs) has a machine sign again the last record it was handed, and a different name takes a second tap of the passkey. Nothing like this has been observed.

## Rooms and sessions

What a room, and the sessions in it, do as people create, leave, return and join from more than one session.

**Thanking a colleague for a turn is decided and not built.** D-378 (a user can thank a colleague for a turn, and only that colleague sees it) needs the view's action and note, delivery sealed to the thanked user's machines outside the room's events, the thanked user's view of who thanked them, and the choice to show a thank-you to the room.

**Nothing in a room yet safeguards how safe a user feels sharing their work with an assistant in front of colleagues.** A user whose turns show their colleagues how they work with an assistant can fear looking less capable, or replaceable, and hold back. Ways to look at, as examples and not commitments: a commitment never to rank people by their use of AI; in an ordinary room, a short hold before a turn leaves the machine, or a turn the user keeps to themselves; who can see each turn shown beside it; a role for the room that its guests agree and that every guest's assistant is given; and the user's own questions and corrections shown beside the model's output, so colleagues see the user's judgment as well as what the model wrote.

**A newcomer's machine asks at each poll for an enclave turn it is never sent.** A signer's turn that does not name the newcomer, after one that does, as after a revocation and an invitation again, is left out of every answer (`servingFor` in `cmd/cogmer/enclave.go`, read on 2026-12-01), and the newcomer's machine holds that signer's turns from the start only up to it, so each poll asks from there again.

**A room records only prompts and responses, so nobody sees a session join or
leave.** The specification's event model listed session-joined, session-left and
status events as a minimum, and `cmd/cogmer/store.go` defines only a user's prompt
and Claude's response (read on 2026-09-28). The specification now states the two
that exist. Whether a room shows a colleague's session joining, leaving or working
is undecided, and "Whether arrival wants announcing" under "Somebody else uses it"
is part of the same question.

**The session start hook adds cogmer's text to the context of every session, in a room
or not.** It starts the daemon, starts the binary fetch, and injects the standing policy
for room content into every session on the machine (read from
`plugin/hooks-handlers/session-start.sh` on 2026-11-16). D-284 (a session in no room
reaches cogmer only through the commands its user types) governs the prompt and stop
hooks and leaves this hook out. D-176 (the standing policy is also stated once at session
start) places the policy there so it reaches the model where room content cannot, and a
session not yet in a room may join one later in the same session.

The options, each with its cost:
- Leave it. Every session carries the policy, 106 words, whether or not it ever joins a
  room.
- State the policy when a session joins, in the command's output. It then arrives in a
  tool result, beside text the command printed, rather than in a position of its own,
  which reverses D-176.
- Drop the policy and rely on the framing inside each block. D-176's Limits record that
  the same hostile turn was refused with and without the policy.
- Stop starting the daemon at session start and start it from the commands. Every command
  that needs the daemon would have to start it and wait for it to answer, and colleagues
  could not fetch this machine's events while no session on it had started one.

**A room never closes, so nothing is archived.** D-132 (a closed room's log is archived)
has a closed room kept as an archive that can be read but never rejoined, and the
specification freezes a room's sequences at that point. Membership ends per person
through `leave` and `revoke`; the room itself has no closed state.

**A notice when a second session from this machine joins a room — not thought
through.** `SessionsInRoom` already counts this machine's live sessions in a room
and `join` never consults it, so noticing is free. What to *say* is the open part.
The test it has to pass: the notice earns its place only if it is **actionable**, or
at least explains how the person got here. A bare "this machine already has a
session in misty-canyon" fails that — it is the same defect as the rejected
discriminator (D-112), one level up: it distinguishes without informing.

Three ways somebody arrives at this moment, and a good notice separates them:

- the other session exists and they forgot — another tab, another directory;
- the other session crashed, and its row survives with `left_at` null because exit
  makes a member absent rather than gone;
- they want two on purpose.

**The fact that separates them is when the other session last produced a turn.**
Two minutes ago is a live session they may have meant to go to; three days ago is a
corpse and they should proceed. That is `MAX(created_at)` over `origin_session_id`
in the *room* store, while the notice fires from *membership* — so the cheap notice
needs a cross-database read, and whether that coupling is worth a display string is
undecided.

**Making the other session findable is a separate and harder question.** The useful
answer is its working directory, which is not stored. D-015 forbids *deriving* a
room from a directory and says nothing about showing one, but storing a directory
is how somebody later keys on it. Not obviously worth it.

Probably not actionable beyond informing: letting session B end session A would be
a session acting on another session's membership, and D-016 already forbids the
move it resembles.

**Whether a peer event may cause a *separate* run.** §3.7 forbids one in an
interactive session and leaves this open. Addressing another person's Claude
would need it, and it raises its own questions — whose subscription, what tool
access, what was agreed to — none of them answered.

An item on **idempotency** was in `residual-concerns.md` and is gone: the file was
deleted on the strength of a reading from earlier in the session, and being
untracked there is no copy. `/cogmer:peer-pair` repeated on a completed pairing was
worked in D-107 and D-108, which may or may not be what it said.

## Claude Cowork as a host

A user in Claude Cowork shares a conversation with a colleague as users of Claude Code and
Codex do, from the task's sandbox.

**A test of restarting a daemon skips on Windows over ssh, and no test there checks that a file holding a key is private.** On 2026-10-30 `go test ./...` on Windows 11 ARM64 over ssh passed 716 tests, skipped 21 and failed none (`3a340e1`). Three skip on every system unless asked, such as the one that needs the public relay. Fifteen skip because Windows has no group or other mode bits or lets an ordinary account make no link: eleven read mode bits, three make a migration fail with a read-only file, and one makes a symbolic link. Three skipped because `tasklist` answers "Access denied" for every process in an ssh session, so `stop` cannot name the process that holds a port, and of those only `TestARestartReplacesARunningDaemonWithOneThatAnswers` is left. It failed there before the skip, and nobody has run it in an interactive session. What keeps `shared.key` and the databases private on Windows is the access list the account's profile folder passes down, which no test reads. Running the suite as a scheduled task in the account's interactive session would show whether it passes, and costs a task on the test machine. Naming the process with the Windows API instead of `tasklist` would make `stop` work where `tasklist` is refused, and costs code that calls the API and a change to D-123 (stop finds a daemon by the addresses it holds, and signals only cogmer), which names `tasklist`, and to the accounting of outbound code. A check of the access list could call `icacls`, and what it should require is not decided.

**A daemon in a Cowork cloud sandbox has to be started again at every session and resume.** A Cowork cloud session in no room fetches and starts nothing (D-286, a Cowork cloud session in no room fetches and starts nothing), where the released 0.10.5 plugin started a daemon with a new identity named "Someone", no shared key and no room (`9c88af4:docs/work/host-probe-cloud-sessions-20261118T180600Z.txt`). The session's environment holds `CLAUDE_CODE_ENTRYPOINT` set to `remote_cowork`, as well as `CLAUDE_CODE_REMOTE` set to `true` (`9c88af4:docs/work/host-probe-cloud-sessions-20261118T180600Z.txt`, `78477ee`), and a Claude Code cloud session also sets the second. What `CLAUDE_CODE_ENTRYPOINT` holds in a Claude Code cloud session was not read.

A Claude Code cloud container at the Full network level reached the relay on
2026-10-18 (D-217, a cloud session's daemon carries its relay connection as a WebSocket). A 0.10.5 daemon run in a Cowork cloud session's sandbox on 2026-10-31, with `CLAUDE_CODE_REMOTE`
set to `true`, could not fetch the relay's map: tailcat.dev answered Forbidden, so the daemon was reachable only at 127.0.0.1 and logged no WebSocket (`78477ee`). The organization's network policy decided that refusal. Three runs of a probe in cloud sessions on 2026-10-31 show the proxy refusing the relay's map, its four servers and a WebSocket upgrade under the policy as it stood, which was package managers only plus the organization's own extra domains, and show the proxy passing all of them, with the upgrade accepted, once all domains were allowed or only those five hosts were added (`ce962eb`). Under the policy as it stood the daemon there has no route to a colleague. Where an owner has allowed the five hosts, a daemon there has a route. A 0.10.5 daemon that a session-start hook started connected to the relay as a WebSocket, and its `whoami` reported a connection from outside through the relay, in a first session and again after a resume (`7adc75c`, `c72ef75`).

Both cloud routes have reached the relay only at a wide enough network level. A Claude Code cloud environment failed every check below the Full level on 2026-10-18 (`0139779`) and reached a daemon on another machine at the Full level (`e415f1d`), which D-217 (a cloud session's daemon carries its relay connection as a WebSocket) records. The Cowork sandbox follows the organization's setting under Organization settings > Capabilities, which the screen tags Chat and Cowork and says does not apply to web search, web fetch or MCP connectors (`ce962eb`). Only an owner of a Team or Enterprise organization can change it, and for individual plans Anthropic's article on creating and editing files describes only an on or off toggle (read on 2026-10-31). Because the setting is the organization's, allowing the relay for a Cowork sandbox allows those hosts for every member and for the other uses the setting covers, which an owner has to accept. A Claude Code environment has a network access setting of its own, which read Full for the maintainer's personal environment on 2026-10-31, and whether the organization's setting also governs Claude Code cloud sessions was not seen. Not known: whether a Pro or Max user can choose any level for either route, and whether a wildcard such as `*.ipn.dev` works.

The session's hooks give a daemon in a Cowork cloud sandbox what capture and delivery need, but not a long life. On 2026-10-31 the command hooks ran in the sandbox as root. The transcript path was readable at every event, the Stop payload carried the last assistant message, and the model repeated the `additionalContext` that SessionStart and UserPromptSubmit returned (`7adc75c`). A detached process outlived its hook and ran between prompts. A loop started in the first session wrote about ten of the hundred and twenty lines an hour would have given, which ends it near two and a half minutes after the last response, while a loop started on the resume ran through a gap of about two minutes. Files in `/tmp` survived 4h40m with the laptop off, and the resume's hook had a fresh process id (`c72ef75`). So a daemon there has to be started by the session-start hook for each session and each resume, and has to ask its colleagues for what it missed, as D-031 (peer synchronization polls) already supports for a machine that was absent. No sandbox has had an identity, so none can yet be a member of a room. Not known: how long Cowork keeps a sandbox's processes, whether a resume on another day or with the desktop app closed behaves the same, and which program starts the session's Claude Code in the sandbox.

**A Cowork cloud task runs the plugin version the account's copy of the marketplace last synced, which did not follow main by itself.** On 2026-11-20 the account's marketplace `cogmer` read synced at be0e3bb, the v0.10.4 commit, with "Sync automatically" on, a month after 357af6b put 0.10.5 on main, and it moved to 357af6b only when the user chose "Check for updates" (`db8eced`). A cloud task runs the program its plugin carries, so every cloud task of such a user runs the older release, and the older release may not read records a colleague's newer release writes. D-290 (cogmer reaches a Cowork cloud session as the marketplace plugin installed on the user's Claude account) relies on this copy. `plugin/README.md` tells the user to check for updates after a release, a step the user repeats at every release.

Whether the automatic sync runs at all, and how often, is not known; watching the synced commit for some days after 0.11.0 is published would answer it. `/cogmer:self-status` in a cloud task and the task's page say when its plugin is older than the newest release (D-395, a cloud session says when its plugin is older than the newest release, read from a document its domain publishes), once the domain serves the document the next item names. Anthropic could be asked how the automatic sync is scheduled.

**No domain serves the newest release's version, so no cloud session can say that its plugin is out of date.** A cloud session's daemon reads `https://id.<domain>/release.json`, a JSON object such as `{"version": "0.11.2"}` of at most 4 KiB (D-395), Nothing in this repository writes the document, and on 2026-12-02 `id.cogmer.dev` had no address in DNS. The hosting side has to serve the document at `id.cogmer.ai` for cogmer's users and at `id.cogmer.dev` for staging, as `application/json`, beside the domain's copy of each user's chains, and change it at each release after `scripts/publish.sh` succeeds, since nothing in `scripts/` writes it. Until it is served, each cloud session's daemon logs a failed read every six hours and says nothing to the user.

**Applying for a listing in Anthropic's plugin directory is the user's action, and nobody has applied.** A listing would let a user add cogmer from the directory in place of typing the distribution repository's name, which `cogmer.ai/start` would link to. Anthropic decides the listing. The application needs the distribution repository to exist first (the first item in "Installing and the first commands").

**A hosted machine (D-285, a user with no computer of their own has a machine hosted for them) signs its user in to its page with the passkey (D-345, a hosted page gets its authority from its session with the machine and a passkey sign-in that admits a key the page keeps), and its page does not yet send the user to the signing page for a record the master key signs, so a hosted user cannot sign a custody record or a removal there.** A user made now keeps the master key as a passkey (D-309, a user's master key is a passkey for their domain's site). The master key signs each removal, which is how a user shuts out a machine (D-219, a user is a master key that certifies each of their machines; D-220, a removal is a notice, and each room's cutoff is an event the user's machines post), so for a hosted user it is the only recourse against the operator. It is used when a machine is added, renamed or removed. The ways to hold it, each with its cost:
- A passkey whose PRF extension returns a secret that only that passkey produces, from which the page derives the Ed25519 master key, so records, verifiers and colleagues' checks stay as they are. Safari 18 with iCloud Keychain, Chrome, Firefox on macOS and Windows, and Windows Hello return the secret, and Firefox on Android does not, by sources that disagree on versions (https://developers.yubico.com/WebAuthn/Concepts/PRF_Extension/Developers_Guide_to_PRF.html and https://blog.hakhub.net/en/blog/webauthn-prf-passkeys/, read on 2026-11-18). The master key exists in the page's memory while it signs, so on a hosted machine's page it is the operator's, and a WebAuthn editor advises against a PRF secret as the only key, since losing the passkey loses the key (https://lilting.ch/en/articles/passkeys-prf-extension-encryption-risk, read on 2026-11-18).
- A passkey that signs a record's hash in place of a random challenge, as wallets that hold funds under a passkey do (https://docs.candide.dev/wallet/plugins/passkeys, read on 2026-11-18). The key never reaches the page. The prompt names the site and the account and never what is signed, and the page that asks chooses the record, so on a hosted machine a user can sign a record the operator chose. Passkeys sign with P-256, which only a new version of the records could carry.
- The operator holds the master key, and the user signs in to the operator. The user then has no recourse against the operator but cogmer revoking it, which reaches no machine the operator certified as an ordinary one.

A passkey belongs to one site for life, a site is a domain name and never an IP address, and a page may name any parent of its own name as the site (https://web.dev/articles/webauthn-rp-id, read on 2026-11-18). The daemon's page at `127.0.0.1` can therefore use no passkey. At `localhost` it could, but every page on `localhost`, whatever its port, could then ask for the same passkey, Safari failed every passkey prompt on `*.localhost` names in one project (https://github.com/znasllc-io/memql/issues/6233, read on 2026-11-18), and a hosted page could not share it. A name under the project's domain `cogmer.ai`, such as `local.cogmer.ai`, mapped to `127.0.0.1` by an entry in the hosts file that the installer asks the user's permission to write, would let the self-hosted page and a hosted page at a sibling name share one passkey under the parent domain, with no other local page able to ask for it. That page needs a certificate the browser trusts. A certificate authority made on the user's machine and trusted in the same step, limited by a name constraint to that one name, needs no service, and adds a root to the machine's trust store, which Firefox keeps separately and macOS asks the user to approve. A certificate cogmer issues for each user under a name of the user's own needs no root, and makes a cogmer service part of every self-hoster's setup and renewal, which D-115 (a centralized component must trace to a disclosed tradeoff that benefits the users it affects) would have to record. The project registered `cogmer.ai` on 2026-11-19, and releases are published from a GitHub repository (`plugin/distribution.txt`). Losing the domain, such as by letting its registration lapse, would end every passkey made under it.

A phone takes part only as the authenticator for a page on the computer, through the browser's offer to use a phone, which scans a code and checks that the two are near over Bluetooth, or not at all, when the passkey syncs to the computer through the user's Apple or Google account. Recovery on a computer outside that account, such as a Linux laptop, needs the phone's route.

A record the master key signs could count only after a delay, such as 48 hours, during which the user's cloud session and colleagues' views show it and the user can cancel it, so that a record signed by mistake is seen before it takes effect. A removal would take effect at once, since it only shuts machines out, so that a user who loses a machine cuts it off without waiting. A page at such a name on a Mac with a name-constrained local root would answer whether Safari, Chrome and Firefox return a PRF secret there, whether an iPhone answers it through the phone route, and whether each browser honors the name constraint. Not decided either: who operates the first host, and whether the hosted machine serves the room to a phone, which the item about a user on a phone asks.

**Nothing serves a domain's documents at `id.<domain>`, where every daemon fetches them.** A daemon fetches the copy of chains at `/chains/`, the root's certificate at `/operator.json`, the revocation list at `/operator-revocations.json`, the stamp route at `/.cogmer/stamp`, the release document at `/release.json` and whether the domain offers hosted machines at `/hosting` (D-439, a user with an identity gets a hosted machine through the account service) from `https://id.<domain>` (D-401, a daemon reaches its user's domain only at names under it), read from `cmd/cogmer/egress.go` on 2026-12-02 and, for `/hosting`, from `cmd/cogmer/hostingoffer.go` on 2026-12-11, and the signing page reads the copy at `https://sign.<domain>/chains/`. The hosting side's H-059 decides to serve the copy and the two root documents at `id.<domain>`; the stamp route has to be served there too, beside the bare domain's, and so does `/hosting`, and `cogmer.ai` and `cogmer.dev` need `id.` in DNS. Until then a daemon makes no passkey user, since the certificate and the stamp cannot be fetched.

**Nothing serves the root's revocation list at `https://id.cogmer.ai/operator-revocations.json`, so each daemon's daily fetch fails and is logged.** The release carries list version 1, which names no key, in `plugin/operator-revocations.json` and its copy in `cmd/cogmer/` (D-358, the root signs a numbered list of revoked operator keys, which every daemon fetches daily and takes only when newer), and a daemon holds it from its first start, so the failed fetch loses nothing until the root signs a second list.

**No machine can make a passkey user of `cogmer.ai` or `cogmer.dev`, because neither domain serves the root's certificate of its operator at `id.<domain>/operator.json`.** A daemon makes a passkey user only after fetching from `id.` and the user's domain an operator certificate the root signed for that domain, and no other, that counts now (D-368, a user's identifier names the domain their passkey belongs to), and until one is served it refuses every new passkey user, read from `cmd/cogmer/domaincert.go` on 2026-12-01. `cogmer.ai` needs cogmer's certificate in the format of D-356 (the root certifies an operator's domain and key for a period), which the root has not yet signed, served by the hosting's chains service. `cogmer.dev`, the staging domain, needs a certificate of its own that the real root signs before a staging user can be made.

**An operator certificate signed with the operator's name is refused by this release, so every certificate the root has signed has to be signed again.** D-356 (the root certifies an operator's domain and key for a period) drops the name from `peer-room/operator-cert/v1` scheme 1, which no release has carried, and a daemon reads a certificate with a field it does not know as no certificate. The hosting side's record of the operator certificate, its root signing tool's `-name` flag and its test vectors still carry the name as of 2026-12-03, and each certificate signed with it, `cogmer.dev`'s included, has to be signed again without it, with `rootsign operator -kms <key ARN> -key ed25519:... -domain <domain> -from <RFC 3339> -until <RFC 3339> [-statement <file>] -out operator.json`, before a daemon of this release reads it.

**No stamp key exists, so no stamp service can stamp a user, and no machine can make a passkey user anywhere.** A daemon makes a passkey user only with a stamp from cogmer's stamp service (D-370, a passkey user counts only with a stamp from cogmer's stamp service, which stamps only for a domain the root certifies), read from `cmd/cogmer/stamp.go` on 2026-12-01. The root's next sitting has to sign the stamp key's certificate with `rootsign stamp`, beside `cogmer.dev`'s operator certificate.

**The view and the guest list show every colleague's full identifier, domain included, where D-368 shows the domain only when it is not the viewer's own.** D-368 (a user's identifier names the domain their passkey belongs to) has the domain shown only where a person reading it can tell users apart by it. No code reads the viewer's domain when it shows a colleague (`cmd/cogmer` and `web/` searched on 2026-12-01). Users of one domain see a domain on every colleague that tells them nothing. The fix is a display function that takes the viewer's domain and a colleague's identifier, and a test for a colleague of each kind: the same domain, another domain and a recovery phrase.

**Whether a Cowork or cloud session's daemon sees `COGMER_DOMAIN` is not known.** The plugin's scripts set it from `plugin/service-domain.txt` wherever they start the program (D-368, a user's identifier names the domain their passkey belongs to), and a daemon that a session's hook starts in a sandbox may start by another path. A daemon that does not see it takes `cogmer.ai` as its domain under an operator's plugin until it holds its user's chain. One run of a staging candidate's plugin in a Cowork session, reading the domain its identity page shows, would answer it.

**A colleague's view can show an operator's statement from a certificate that has ended or been revoked.** As read from the code on 2026-12-03, a receiver keeps, for each domain, the operator certificate with the latest start it was ever sent, and the view shows that certificate's statement without checking its period or the revocation list (`cmd/cogmer/disclosure.go`), so an operator whose statement changed can go on showing the older one to colleagues who never receive the newer certificate, and one whose certificate ended shows its statement as current. D-380 (an operator's certificate carries its statement of where it departs from cogmer's commitments) is what the view reads. A fix shows the statement as ended outside the certificate's period or once the list names its key, and has the root certify a changed statement to a new key and revoke the old one, which needs no change to any record the root signs.

**A colleague is shown a guest's operator only in a room's guest list, and not before joining a room, as §6 (identity) asks.** The guest list names the operator of each guest's current hosted machine once a chain carrying the operator's certificates has reached this machine (D-357, a hosted machine is marked by a certificate from its operator's key). An invitation carries no chains of the room's guests, so the page that accepts it cannot name their operators.

D-309 (a user's master key is a passkey for their domain's site) is not built. Filing removal notices with the copy is in the item on a room's structure, and its custody records, their verification (D-330, a record the passkey signs is a WebAuthn assertion over the hash of its fields), the first-run record and recovery are in the item on the shared key, which also marks D-312 (a record the master passkey signs counts as soon as a receiver verifies it) and D-330 not built. The signing page in `web/sign/` and the daemon's round trip for making a user are written, and change where those two items say. What remains around it besides those items:
- Colleagues are not a second source of the copy of each passkey user's custody records that the user's domain keeps, so a cloud task approved from a browser that never signed for the user's computer, and a new machine whose browser remembers none of the user's machines, find none of them while that domain withholds the copy (D-402, every machine's custody record is filed with the domain's copy of chains). The hosting service operates the copy, and the daemon reaches it with `httpDirectory` in `cmd/cogmer/chaindirectory.go`, at `https://id.<the user's domain>`, and the signing page reads it at `https://sign.<the user's domain>`. A filing is a POST to `/chains/<credential>`, the credential being the passkey's credential identifier in base64url, as the signing page writes it, with a JSON body of `user` and, as the filing machine has them, `stamp`, the user's stamp, `machines`, at most 64 entries of `{"custody": <custody record>}`, which hold the filing machine's own custody record and nothing else (D-402), and `hosting`, a hosted machine's operator's certificates of itself; a filing carries no `chain` and no shared-key certificate, since a user has none (D-445, a machine's certificate is the custody record its user's passkey signs, and a user has no shared key). The copy files a custody record only when the user's passkey and the machine key it names both signed it and it says the machine runs on a computer the user controls or one the domain's operator hosts, keeps the record of each machine key with the highest serial and the newest `hosting` pair, and drops none that a filing leaves out, and the hosting service's copy has to keep them that way (D-402). `fakeDirectory` in `cmd/cogmer/passkeyrecover_test.go` models the copy, and changes with it. The copy answers with 204, or with a status of 400 or more and `{"error": <why>}`. A lookup is a GET of the same path, answered with every custody record the copy holds under the credential, or with 404 when there is none. The signing page reads the lookup to return to a hosted page by its machine's custody record (D-309, a user's master key is a passkey for their domain's site), in `hostedPageOfUser` in `web/sign/hosting.js`. Colleagues hold the custody records of the user's machines that reached them, and could answer a lookup when the domain withholds the copy; what a machine with no colleague's address would ask them is not designed.
- Serving the signing page at `https://sign.cogmer.ai/sign/`, with `https://cogmer.ai` serving no page that has the passkey sign (D-411, a passkey's assertion counts only when made at `sign.` under the user's domain), with the page of a passkey user's cloud session beside it as `scripts/build-sign.sh` builds them, and opening both there in a browser, which no run has made: the tests in `cmd/cogmer/chrome_test.go` and `cmd/cogmer/cloudjoin_chrome_test.go` run them in headless Chrome from loopback under a test domain. D-382 (a passkey user's cloud session's link opens a page on their domain that signs its joining) also waits on two steps of the domain's edge proxy: forwarding each path under `/.cogmer/relay/` to the domain's relay, and sending `frame-ancestors 'none'` in a `Content-Security-Policy` header with every file under `/sign/`, since the page's policy in a meta tag cannot carry it.

No user can make a passkey identity until three steps outside the program are taken: `sign.cogmer.ai` serves the signing page at `/sign/`, `cogmer.ai` serves its operator certificate at `/operator.json` of `id.cogmer.ai` and `sign.cogmer.ai`, and the root signs the certificate of the stamp key that cogmer's stamp service stamps with, as the list above and the items on `/operator.json` and on the stamp key say. Until then no passkey user exists, and no user reaches what the following decide, whose code is written: D-368 (a user's identifier names the domain their passkey belongs to), D-356 (the root certifies an operator's domain and key for a period), D-370 (a passkey user counts only with a stamp from cogmer's stamp service), D-381 (a passkey user's cloud session takes part in a room only with a record their passkey signs for that session and room), D-382 (a passkey user's cloud session's link opens a page on their domain that reads the room and signs the session's joining), D-380 (an operator's certificate carries its statement of where it departs from cogmer's commitments), D-374 (an enclave is a room type fixed at creation), D-376 (a newcomer to an enclave receives its turns only from their admission on) and D-377 (in an enclave, a guest's turns are held from a newcomer until the guest acknowledges them). D-312 (a record the master passkey signs counts as soon as a receiver verifies it), D-330 (a record the passkey signs is a WebAuthn assertion over the hash of its fields) and D-373 (the user's passkey attests where each of their machines runs) wait on the same step, and are not built until the item on the shared key is.

**Nothing decides how hosted machines run.** A hosted machine (D-285, a user with no computer of their own has a machine hosted for them; D-287, a user with a computer of their own can also have a machine hosted) answers for its user while every other machine of theirs is off and, while it is the user's default, keeps every turn of the user's ordinary rooms, by §6 (identity). The daemon serves one user, whose state is in one directory that `COGMER_HOME` names (`homeDir` in `cmd/cogmer/identity.go`, read on 2026-11-20). A hosted machine does not let a Cowork sandbox skip the allowlist, since the sandbox's daemon still reaches it through the relay. The listener for other machines' browsers and the remote sign-in it needs would be off on a user's own computer, whose page answers only on that computer, so that a user who runs cogmer themselves configures nothing new. The choices, each with its cost:

- One daemon process for each user, with its own state directory, or one process serving many users. One process for each user needs little new code, and a fault reaches one user's keys and turns, at the cost of each user's memory all the time. One process for many users is cheaper for each user, needs the daemon rewritten for many users, and lets one fault reach every user's keys and turns.
- What isolates one user's process from another's: a container for each user on servers cogmer runs, which share a kernel; a microVM for each user, such as Fly Machines or Firecracker on cogmer's servers, which isolates more and gives each user a volume that can be stopped and started, at the cost of a provider or more tooling; or Kubernetes, which is the most moving parts for a service this size.
- Hosted machines sleep while nothing needs them and are woken, as the user chose on 2026-11-29. A page that only watches never wakes its machine, and a request the user makes on the page sends a wake ping first (D-347, a hosted page that only watches never wakes its machine, and a request the user makes sends a wake ping first). A machine pings the wake host under the operator's domain with a hosted machine's public name before each request that must reach it and never before a poll (D-350, a sender wakes a hosted machine before a request that must reach it, and never before a poll), and a hosted machine keeps a file saying whether any machine lacks what it holds (D-351, a hosted machine keeps a file that says whether any machine lacks what it holds). While a machine is stopped, the relay refuses a dial to it at once (D-337, the relay refuses a dial to a key no machine has registered at once). What is not built is everything outside the daemon, which belongs to the hosting's private work: the wake host, which starts a stopped machine for a ping and answers a poll that the machine is asleep; what stops a machine after its minimum interval, which reads the file when the machine stops and lets a poll wake the machine while the file says it owes something; and the interval itself, set from what a start costs against an hour of running.
- Storage: each user's SQLite files on a volume of the user's own, with encrypted copies in object storage. A shared database would need the store rewritten.
- Running hosted machines in the same region as a relay cogmer runs, which shortens the path from a sandbox's daemon through the relay to the hosted machine.
- An operator other than cogmer runs the same image on servers of its own with its own certificate, so the packaging cannot depend on one provider.

No user can have a hosted machine until the hosting service runs: the choices above are made, and the proxy in front of hosted machines' public names, the wake host and the account service run. The program's side of each of the following decisions is written and waits on that step: D-325 (a hosted daemon listens on a Unix socket that gives a connection no authority), D-327 (a hosted daemon serves its user's commands on a socket only the user's account can open), D-345 (a hosted page gets its authority from its session with the machine and a passkey sign-in), D-346 (a hosted user's page is at `<id>` under its operator's domain), D-347 (a hosted page that only watches never wakes its machine), D-348 (a hosted user's page is the view built as static files), D-349 (each release publishes the hashes of a hosted user's page), D-357 (a hosted machine is marked by a certificate from its operator's key), D-362 (a hosted page asks its own server for its machine's key), D-363 (a hosted user's daemon runs under an account of its own in a systemd sandbox), D-369 (a hosted page reaches every service through its own origin) and D-440 (a machine whose operator's file says its user's address is unconfirmed holds no images, and pauses after the file's date). D-350 (a sender wakes a hosted machine before a request that must reach it) and D-351 (a hosted machine keeps a file that says whether any machine lacks what it holds) wait on it as well and are not built until the item on a room's structure is, and D-360 (a new hosted machine makes its first identity only for the page that holds its claim token) until the item on the shared key is. D-285 (a user with no computer of their own has a machine hosted for them) is not built. Its code that is written names each guest's operator in a room's guest list (`HostedBy` in `cmd/cogmer/operatorlist.go`) and judges a hosted machine by its operator's certificates (D-412, a machine whose custody record says it is hosted is judged with its operator's certificates, kept ones when its chain leaves them out). What remains:
- A colleague is shown a guest's operator only in a room's guest list, and not before joining a room, as the item on showing a guest's operator says.

**No behavior check records that a `Stop` hook with an empty reply ends the turn, and a stop reply that carried context restarted a turn eight times.** In a Cowork-mode conversation on a Mac, a probe's `Stop` hook returned the JSON form of `additionalContext`, and nine `Stop` calls followed in 25 seconds (`d306243`). The hooks reference caps consecutive continuations by stop hooks at eight and does not say that a reply's `additionalContext` continues a turn. A behavior check for an empty reply would need a probe turn, and no check should call `Stop` with context.

**Only a daemon in the sandbox has been proven to capture a Cowork cloud session, and it reaches the relay only where an organization owner allows the relay's hosts.** The cloud-session decisions put a daemon in the sandbox: D-386 (a cloud task is certified by one passkey assertion that also approves it for its first room) and D-217 (a cloud session's daemon carries its relay connection as a WebSocket). In a Cowork cloud session that daemon reached the relay as a WebSocket (`7adc75c`). It reached the relay only after an organization owner allowed the relay's five hosts (`ce962eb`). A detached process that a hook started stopped about two and a half minutes after the last response (`c72ef75`), so a daemon there would have to be started again at each session and resume. The task's key is readable by the model's shell. Since 2026-10-06 every new Cowork task on Pro, Max and Ultra runs in the cloud (https://support.claude.com/en/articles/15520349, read on 2026-11-18), and a Team organization moves to the unified experience by 2027-02-01 (https://support.claude.com/en/articles/18342806, read on 2026-11-18), in which tasks run in the cloud with no option to run them locally (https://support.claude.com/en/articles/15811196, read on 2026-11-18). We infer from these two changes, rather than from any count, that most Cowork users will be in cloud sessions. A Claude Code cloud session keeps the daemon in the sandbox either way, since its user sets the environment's network.

No hook in a Cowork cloud session reaches a server outside the sandbox that no owner allowed. On 2026-11-19, in cloud sessions of Claude Code 2.1.329-ccs on the Team plan, a plugin's `mcp_tool` hooks at `UserPromptSubmit`, `PostToolUse` and `Stop` reached neither a connector the user added in claude.ai nor a server on the user's computer through `remote-devices`, under the server names the session itself reported, while the model's own calls reached both and the same hooks reached the connector in Claude Code 2.1.328 on a droplet (`263fd33:docs/work/cowork-connector-probe-20261119T134000Z.txt`). Claude Code 2.1.328, the version found in the sandbox, runs a plugin's `mcp_tool` hooks in a cloud session only when they come from a repository's project settings, which a Cowork session has none of, and refuses a hook's call to `remote-devices` wherever `CLAUDE_CODE_REMOTE` is true, because a hook's call skips the permission check (read in the code on 2026-11-19, `263fd33:docs/work/cowork-connector-probe-20261119T134000Z.txt`). Neither an `http` hook nor a server a plugin declares by URL reached a host no owner had allowed, and the model was never offered the plugin's server. A `Stop` hook of type `agent` ran, and its model reported having Bash, Edit, NotebookEdit, Read, Write and the tool it answers with, and no MCP tool. Only the model's own tool calls leave the sandbox without an owner's allowance, so a route through a connector would have the session make a tool call that its user did not ask for at every turn.

What would serve more users, each with its cost:
- The daemon in the sandbox, which is built. It serves a Team or Enterprise organization whose owner allows the relay's five hosts, and nobody else until a Pro or Max session is shown to reach the relay.
- A request to Anthropic to run a plugin's `mcp_tool` hooks to a connector in a cloud session. A connector carries no secret into the sandbox and needs no owner, and its server would be one each user runs or one an operator runs for them (D-285, a user with no computer of their own has a machine hosted for them). It depends on Anthropic. The refusal of `remote-devices` is stated as a rule about permissions, so a request for the computer's servers is unlikely to succeed.

OpenAI's pages say plugin hooks do not run in cloud-orchestrated ChatGPT Work, which supports only MCP hooks that a workspace admin configures, and that personal accounts do not use them (https://learn.chatgpt.com/docs/hooks and https://learn.chatgpt.com/docs/plugins, read on 2026-11-18). An MCP route is therefore the only one into a ChatGPT Work cloud thread, and only for an organization.

Not known: the code of 2.1.329-ccs, which decides which hooks run and is not in the sandbox; whether an organization connector behaves as an individual one did; whether a Pro or Max cloud session can reach the relay; and which fields a ChatGPT admin's MCP hook passes.

**The first turn of a Cowork cloud session reaches UserPromptSubmit with an empty prompt.** On 2026-11-18 in the Team organization with "Chat and Cowork unified" on, a conversation stayed a chat, with no session and no hook, until a turn ran a plugin command or asked for a shell. Desktop then made a Cowork cloud session 1 to 3s after the send, and the session's hooks ran from that turn on: SessionStart had source `startup` when the command was the conversation's first message and `resume` when chat turns came before it (`ffe2f33`, `9c88af4:docs/work/host-probe-cloud-sessions-20261118T180600Z.txt`). On that first turn PreToolUse ran before UserPromptSubmit, and UserPromptSubmit carried a prompt of 0 characters, while in `ffe2f33` the first prompt the hooks saw was a 1198-character message that the model said continued the task. On 2026-11-19 the first turn's prompt was again 0 characters, every later prompt reached the hooks with its text, among them a plain chat message sent from the mobile app, and a session that started again in the same conversation after 12 idle minutes received its first prompt with 140 characters (`a6cffcc:docs/work/host-probe-phone-and-mid-conversation-20261119T051000Z.txt`).

The chat turns before a session are not a gap. Joining a room takes a command, which is itself the turn that makes the session, so those turns always come before the room, and §12a (room membership) begins a room's history at its creation and shares nothing a session did before. The session's transcript holds them all the same (`a6cffcc`), and capture leaves them there. The empty prompt loses nothing when the first turn is the room command. Not known: whether a session that starts again in a conversation stays in the room its earlier session joined, and what the 0-character prompt stands for.

**The page that reads a cloud session's room takes about 20 seconds to its first data the first time a phone opens it, almost all of it the browser compiling the module, and a blank page on an iPad is not explained.** On 2026-11-25 the page, published to `pages`, opened from the link in a cloud task's `/cogmer:room-join` on 0.11.7 and read the room through port 4784 of the task's daemon. It drew a prompt within a second, said the session was asleep after the daemon went unreachable, and recovered without a reload when a prompt woke the task (`docs/work/browser-spike-20261125.txt`). That run was in Chrome on a computer. On an iPad in Safari the page read the room of a session that was awake and drew a prompt within a second, and a copy of the page from before two fixes stayed on its asleep banner after the session was sent a message, which was not reproduced. After a long switch away the iPad showed a blank page that a reload did not clear, and it has not come back since. On 2026-11-26 on an iPhone over 5G, in what looks like Safari, a page opened while the task was asleep drew the room, including a picture attached to a prompt on 0.11.8, and showed a message that woke the task without a reload, and the rooms pane's Close button worked. On 2026-11-26 an iPhone on iOS 18.7, in a private tab on Wi-Fi, read "1.0s module fetched · 17.3s module ready · 17.3s dialing · 18.9s connected · 19.6s first data", so the 27 MB module took 16 seconds to compile and the connection 1.6 more. An earlier private tab on 5G fetched it in 0.3s, and this Mac's Chrome took 1.0s to fetch it and 6.9s to have it ready the first time and 0.2s afterwards. The same phone's second open read "0.0s module fetched · 0.1s module ready · 0.1s dialing · 1.0s connected · 1.6s first data", so the compiled module is kept and the cost is paid once. The banner says so on the first open.

A run would leave a page open through a long idle, since the page keeps one dial in flight and each failed dial lasts the module's full minute. On 2026-11-26 in Docker on this Mac, a cloud session's daemon with a 300-turn room spent 3.0% of a core on average with a client polling it as the page does for 50 minutes against 1.9% idle, with its two idle neighbours unchanged at 1.9%, and its memory rose from 49 MiB to 128 MiB in the first 40 minutes and held there. The 976 polls of each route took 36 ms on average, none failed, and the snapshots were 308 KB each, 353 MB for the 50 minutes. D-307 and D-308 cut that transfer. Nothing publishes the page as part of a release, so the protocol of a daemon's port and the page that reads it can fall out of step. The first publish took about 6.5 minutes on this Mac's connection and later ones 13 seconds, since GitHub holds the module.

## ChatGPT Work as a host

A user of ChatGPT Work on their own computer shares a conversation with colleagues through the
Codex plugin cogmer already has.

**Whether cogmer's Codex plugin captures and injects in a ChatGPT Work thread is not known.**
OpenAI's page on hooks says that "Local-only Work and Codex threads continue to support their
existing hooks", that plain text a UserPromptSubmit hook writes "is added as extra developer
context", that Stop carries `last_assistant_message`, and that a plugin's hooks are reviewed and
trusted before they run. It also says that Work Cloud without local computer access does not
run them (https://learn.chatgpt.com/docs/hooks, read on 2026-11-16). Those are the events
cogmer's Codex hooks use (D-201, Claude Code and Codex are supported hosts).

A run would install the plugin, trust its hooks in a local Work thread, and check the room
commands, capture and injection with a colleague. It would also show whether a Work thread
carries `CODEX_THREAD_ID` (B28, `CODEX_THREAD_ID` in a shell tool equals the hook session
identifier) and whether a typed `$cogmer` command reaches the hook as Codex's does. If they
work, a ChatGPT Work user is reached with no new design, and the README and §29 (the
experience we want) would name ChatGPT Work as a way in. The steps are probe 3 in
`docs/work/host-probes.md`.

## Cloud sessions in a room

A user in a Claude Code cloud session, such as one started from the iPhone app, shares a
conversation with colleagues without a daemon on their own computer being reachable.

**The hosting side does not yet read a first run's one assertion or `cogmer shared`.** Two things the hosting repository's code waits on are in this repository as of 2026-12-02. Its `internal/records` reads no record a user's first run signs, since D-397 (a first run's records are signed by one passkey assertion over a record that names each of their hashes) gives the first-run record its scheme, its fields and its JSON, which the code signs under scheme 9, `peer-room/first-run/v9`, and D-397 under scheme 15, and the frozen hashes in `TestTheFirstRunRecordHashesAsFrozen` in `cmd/cogmer/firstrun_test.go`; a hosted machine's first certificate and custody record from a claim now carry that assertion, so the account service refuses them until it ports the scheme. And the host agent can ask a machine whether it shared a room with a colleague by running `cogmer shared` in its state directory (D-400, `cogmer shared` says whether a machine shared a room with a colleague), which unblocks reclaiming (H-056) and replacing (H-057) an unused machine.

**Staging's relay and hosted machines write no verbose lines until the hosting kit turns them on.** D-407 (the relay and the daemon log verbosely only when told to, and never for cogmer.ai) gives `cogmer relay` the flags `-verbose` and `-domain`, and the daemon the variable `COGMER_VERBOSE`. As of 2026-12-02 the hosting kit's relay unit runs `cogmer relay -listen 127.0.0.1:8091 -forwarded-for` with no environment file, and the host agent writes no `COGMER_VERBOSE` into a staging machine's environment file. Adding `-domain ${DOMAIN} $VERBOSE` and an environment file to the relay's unit, and `COGMER_VERBOSE=1` to each staging machine's environment file, then a run on staging that follows one dial in the relay's and the machine's journals, would end it.

**No run has approved a cloud task with a real passkey at a real domain.** D-386 (a cloud task is certified by one passkey assertion that also approves it for its first room) is tested with a software passkey, in headless Chrome with a virtual authenticator, and in containers (`TestChromeApprovesACloudTaskAndItsRoomWithOneTap`, read on 2026-12-02). Nobody has opened a task's link from a Cowork task at `cogmer.ai`, tapped a passkey on a phone, and seen the room created. A task's daemon reaches `https://id.<domain>/chains/<credential>` for the user's copy of chains and the domain's relay, both under `*.<domain>` (D-401, a daemon reaches its user's domain only at names under it). Nobody has joined a room by name from a phone's browser that remembers the user, which finds the room on one of the user's machines before the tap (D-403, a task's page that joins a room by its name reads the room's identifier from one of the user's machines before the tap), tested in headless Chrome only (`TestChromeApprovesATaskThatJoinsARoomByItsNameWithOneTap`). A run in a Cowork task on the Team plan, with `*.cogmer.ai` allowed, would show whether the route works end to end and how long the command waits for the relay.

**No container test serves a domain's copy of chains, so none follows the path a task takes for its stamp.** A task takes its user's stamp only from the domain's copy (D-370, a passkey user counts only with a stamp from cogmer's stamp service; D-389, a task finds its user and the user's machines from the domain's copy of chains and from what the browser on the domain remembers), and the sites the container harness serves at `id.<domain>` answer 404 for `/chains/` (`startSites` in `cmd/cogmer/containers_edge_test.go`, read on 2026-12-11). Each container test with a task passes because the colleague's machine already holds the user's stamp from meeting one of the user's machines. Serving a copy there would test the real path. A task whose domain's copy cannot be read has no stamp, and a colleague's machine that never met any of the user's machines refuses it, although the lists from the user's machine carry the stamp. The maintainer said the task should take the stamp from there only under a condition: "I would only fill the gap for the stamp service being unavailable once it became a real problem and we had vetted the Fix with a security review".

**No page removes a cloud task's key or lists the tasks a user's machines renew.** A key copied out of a task is renewed for whoever asks with it for up to 30 days (D-387, the user's machines renew a cloud task's certificate for three days at a time, and a task none renews pauses its sharing), and a removal the passkey signs would end it at once (D-220, a removal is a notice, and each room's cutoff is an event the user's machines post), which receivers honor (`CountsTask` and `Check` in `cmd/cogmer/`, read on 2026-12-02). The machines page lists machines from their certificates, and a task has none, so it would need the renewals a machine gives, kept with the task's key and when it last asked.

**A cloud session knows where only one of its user's machines runs.** The session keeps the custody record of the machine its lists came from, which that machine's chain carries, and no other of its user's (`takeLists` in `cmd/cogmer/cloud.go`, read on 2026-12-02), since the lists carry no custody records. In an enclave its view then names only that machine among the user's machines that keep no copy (D-371, a hosted user's cloud session in an enclave syncs with the machines the enclave admits). Sending the user's custody records with the lists would answer it.

**A cloud session's page shows an enclave's turns to a script served by an operator the enclave may not allow.** The operator of the user's domain serves the page at `https://sign.<domain>` (D-382, a passkey user's cloud session's link opens a page on their domain that reads the room and signs the session's joining), and the session's daemon serves an enclave it holds as it serves an ordinary room. Read at `e9d458a` on 2026-12-06: `/snapshot` on the session's lines (`cmd/cogmer/viewer.go:70`) reaches `handleSnapshot` (`viewer.go:445`) once the page signs in. `handleSnapshot` finds the room with `roomFromPath` (`ui.go:472`) whatever its type, and `snapshot` (`ui.go:237`) marks an enclave and refuses nothing. `/rooms` and `/image/` do not test the type either, and only the export refuses an enclave (`ui.go:622`). D-374 (an enclave is a room type fixed at creation, which admits only machines on computers their users control or hosted by operators it allows) admits a cloud session's key because the model provider receives the session's turns anyway, and says nothing of the operator whose script the session's page runs. D-375 (a user's page reads each ordinary room of theirs from a machine of theirs that holds it, and an enclave only where the page's machine holds it) does not settle it, since D-382 says the cloud session's page is not a page of the user's view in D-375's sense. The guests of an enclave whose custodian list does not name the user's domain joined trusting that the operator of that domain would not see their turns, and a hostile or faulty script on that page reads them once the user signs in.

A decision would choose among three. Showing an enclave on the page only when its custodian list names the user's domain keeps guests' turns from that script, and leaves a user whose domain the enclave does not allow no page that shows the enclave from a cloud session. Never showing an enclave there is simpler, and leaves every user without that page. Saying in D-374 that an enclave's guests trust the operator of each cloud session's user's domain with what the page shows needs no code, and widens what guests trust. The same choice applies to the page proposed in `docs/work/computer-room-from-another-device.md`.

**No limit is known on how long a Cowork cloud sandbox keeps its files.** A Cowork sandbox kept its state directory and a room's database across about 6.5 days idle, while its processes started afresh at the next prompt, on 2026-12-01 (`4c97ef8`). No run has left a sandbox idle longer or seen one discard its files, and no run has checked a Claude Code cloud session's sandbox. A run would leave a Cowork cloud task in a room idle for weeks, then prompt it and list its state directory as that run did.

**The decisions that make the user the peer leave details undecided.** Each is needed by a
slice of the second run, and none has a choice taken yet:

- Adding a machine or pairing on a machine with no browser, which the second run leaves out,
  since every machine a user adds has had a browser.
- How a user who has lost every machine reaches colleagues, since the user could reach each
  colleague only by sending a new pairing string.
- How a cloud session's hooks load.

**How a colleague's room page marks the turns of a cloud task in a room is not shown.**

No run has had a task its user approved take part in a room with a colleague's machine and looked
at how that machine's room page marks the task's turns. The container tests check what the
colleague's assistant is given (`TestContainerATaskSpeaksAsItsUser`), not the page. A run in a
Claude Code cloud session that approves a task, joins a room shared with a paired machine and
writes a turn would show it. The network findings below are what such a run would rest on.

`docs/work/cloud-network-probe.sh` tests, from a cloud session, whether cogmer's transport
opens a tunnel through the public relay and whether SSH over port 443 reaches GitHub. It writes
each run to a dated file beside it, and the script and its runs are deleted with this item.
Below the Full network level, on 2026-10-18, every check failed (`0139779`). At the Full level
the same day, the relay map and three relay hosts answered over HTTPS, but the tunnel test
timed out dialing and `ssh.github.com:443` returned no SSH banner (`b88f417`). The session
trusts its proxy's certificate authority, so the proxy may decrypt HTTPS and pass only HTTP,
which would break both the relay's protocol upgrade and SSH. That is inferred, not shown. A
later run at the Full level reached a daemon on another machine through the relay, as a
WebSocket: both relay pings answered, in 817ms and 774ms, and path discovery found the route
through relay region 1 in 132ms, with no change to that daemon (`e415f1d`). Without WebSocket
mode the same pings got no answer in 10s, so the failure there is at the relay. The tunnel
opened and dialed inside the session as a WebSocket, and timed out without it. A later run, on
2026-10-24, opened a TCP connection through the tunnel to the maintainer's daemon in 113ms and
completed a TLS handshake with it in 132ms, with the key its pairing string names, and the
daemon refused the run's unrecorded client certificate (`1d2b505`).

A cloud session with 0.10.4 reached the relay, observed on 2026-10-18. The user's claude.ai copy of
the plugin stayed at 0.10.3 after 0.10.4 reached `main`, until the user forced a sync in Manage
marketplaces, and how long automatic sync takes is not known. In the cloud session that followed,
`/cogmer:self-status` answered with plugin, binary and daemon at 0.10.4, and its test connection from
outside reached the daemon through the nyc relay in 712ms. The daemon has a key of its own, different
from the one on the user's computer, shows the container's username as its name, and is in no room. The
same plugin at 0.10.3, in a cloud session earlier that day, had the plugin synced into
`~/.claude/plugins/synced/` and its SessionStart hook ran, and the daemon could not reach the relay. D-217
(a cloud session's daemon carries its relay connection as a WebSocket) is in 0.10.4. Not shown: how the
0.10.4 daemon's `daemon.log` says the relay connection is carried, whether UserPromptSubmit and Stop fire
in a cloud session, since neither leaves a trace outside a room, and whether such a daemon pairs with a
colleague, which no run has tried.

**Whether a daemon is a cloud session's is asked in ten files in several forms that disagree.** Read from the code on 2026-11-26: `inCloudContainer()` is true when `CLAUDE_CODE_REMOTE` is `true`, `d.cloud != nil` is true once the daemon holds a cloud task, and `selfcommands.go`, `tailcat.go` and `main.go` read the environment themselves. The hosts are `claudeHost`, `codexHost` and `coworkHost`, and `coworkHost` is Cowork on the user's computer through the bridge. A Cowork cloud task runs `claudeHost` in the sandbox, and its entry point was `remote_cowork` on 2026-11-26, which no code reads, so a Cowork cloud task and a Claude Code cloud session are not told apart. What a Claude Code cloud session on the web looks like in its sandbox is not known.

What differs about a cloud session falls in two groups. The daemon's placement decides whether it sleeps and spools prompts (D-294, a prompt that finds no daemon listening just after one was started is held for it), runs no behavior check (D-297, the behavior checks are not run in a cloud container), and speaks with a key the user's passkey certified and serves the page (D-386, a cloud task is certified by one passkey assertion that also approves it for its first room; D-301, a cloud session's daemon serves its room through the relay, in lines, with a token made from its key). An application in a placement decides where its attachments land (D-304, a cloud session's attached images are the fresh files in its uploads folder that it has not sent) and that its hooks send no transcript path (D-295, a turn with no transcript path is recorded from the Stop hook's last message). D-203 (a host is declared by its entry point and resolved per request, and the daemon holds none) puts the host with the request, and a placement belongs to the daemon, not the request.

One placement for the daemon, worked out once at start from the environment and the key and asked as questions (whether a behavior check may run, whether prompts are spooled, whether the page is served, where attachments land), would leave the three forms no way to drift apart. What an application does in a placement stays a method of its host that takes the placement. A host type for each pair, such as a Cowork cloud host beside a Cowork host, would multiply the types and mix the two groups. The hosts' names stay as they are, since stored records and session identifiers carry them, such as the `cowork:` prefix. The change touches the ten files and is covered by the container and cloud tests, and it changes nothing a user sees.

## A computer's rooms on another device

A user whose machines are all computers of their own reads their rooms on another device, such as a phone.

**A user whose machines are all computers of their own cannot read their rooms from a phone.** A computer's view is served only on loopback, and its daemon's listener for a page's dials, `ServeReads` in `cmd/cogmer/readelsewhere.go`, refuses every session that does not open with a read request another machine of the user's signed, a room lookup or a link's confirmation (read at `e9d458a` on 2026-12-06). D-301 (a cloud session's daemon serves its room through the relay, in lines, with a token made from its key) rejects "Serving these lines in every daemon" and names as its condition to revisit "a user on a computer should read their room from a phone", and no decision answers that condition. A proposal that lets such a user read their rooms from another device, with its security analysis, what the operator of the user's domain learns, the code it needs and its alternatives, is in `docs/work/computer-room-from-another-device.md`, and nothing in it is decided.

The proposal adds the passkey sign-in of D-422 (a cloud session's page reads nothing until the user's passkey signs in that browser, which admits a key the page keeps) to `ServeReads` as three more first lines. After a sign-in the session serves only reads: a room, the list of rooms, a turn's image, and a room the computer does not hold through D-375 (a user's page reads each ordinary room of theirs from a machine of theirs that holds it, and an enclave only where the page's machine holds it). A new page at `https://sign.<domain>` reaches the computer through the relay at `wss://sign.<domain>/.cogmer/relay`, with no token. The page finds the computer from what the browser at that origin remembers (D-389, a task finds its user and the user's machines from the domain's copy of chains and from what the browser on the domain remembers), from a link the computer's view gives, or from one passkey assertion and the domain's copy of chains (D-402, every machine's custody record is filed with the domain's copy of chains). The user taps once to sign each browser in to each computer, and twice when the browser remembers nothing and no link was opened.

The proposal needs a new decision, which is an exception to D-375's refusal of every other first line, to D-212 (the room page's security policy allows only the daemon's own images and requests), D-289 (every page of the view lists every room in a pane beside the room it shows) and D-077 (every room has its own address in the view) as the cloud session's page is, and to D-309 (a user's master key is a passkey for their domain's site) in that a third page at `sign.<domain>` has the passkey sign, beside the signing page and the cloud session's page. D-301's rejected entry needs deciding too: either the entry is rewritten to say that a computer holds no task's key to make a token from and its page is admitted by the passkey sign-in, with a new condition to revisit, or it stays and the new decision says why it does not apply. These questions are open, and the decision answers them:

- Whether every computer of a passkey user answers the sign-in by default, or only after the user turns it on in the computer's view. On by default needs no step before the first use. Off by default leaves a computer whose user never reads elsewhere with no sign-in that anyone who knows its key can reach, and the user has to find the setting first.
- How the page shows an enclave (D-374, an enclave is a room type fixed at creation, which admits only machines on computers their users control or hosted by operators it allows), since the operator of the user's domain serves the page's script. Showing one only when its custodian list names the user's domain leaves the user unable to read there an enclave whose list does not. Never showing one is simpler, and also hides the enclaves that allow the user's domain. Always showing one shows guests' turns to a script from an operator the guests did not admit. The cloud session's page has the same question, in its own item under "Cloud sessions in a room".
- Whether the page only reads or also takes the actions a hosted page takes, such as creating a room or changing its guests. Actions would be an exception to D-087 (the local API requires a header that a web page cannot send), and would let the script the operator serves act for the user as well as read.
- Whether the computer's view lists the browsers signed in to it, with a way to end each. Without the list, a browser on a lost phone reads the computer's rooms until its key goes unused for 30 days or a seventeenth key displaces it. With it, the view needs a route and a list to draw.
- Whether the start page of `cogmer.ai` links to the new page. With a link, a phone finds the page from the domain. Without one, the user reaches it from the link the computer's view gives or from a bookmark.

The computer has to be on, awake and running its daemon. Nothing wakes a computer that sleeps, since the relay reaches only a daemon that keeps its connection open, and nothing in the tree starts a computer's daemon at login (read on 2026-12-06), so after a restart the page reaches nothing until the user opens a session. A user who also has a hosted machine reads the computer's ordinary rooms on a phone today, on the hosted machine's page through D-375, with no new code, though an enclave held on the computer is not shown there.

## Tidying the commands

The plugin's commands sit in the layout Claude Code prefers, and each has a reason to exist.

**Move `plugin/commands/*.md` to the `skills/<name>/SKILL.md` layout.** The
documentation calls `commands/` legacy and says the two are loaded identically. D-119
deliberately did not do it in the same pass, because a directory restructure is a bad
thing to bury a §3.1 fix inside. `TestNoCommandIsModelInvocable` reads the old path
and would need to follow.

**Whether `verify` still earns its place.** `/cogmer:peer-pair <name> --again` now
does the same job, and `verify` has no slash command, so it may be a subcommand
nobody has a route to.

## Pasted images

An image a user pastes into a session is part of the conversation the user shares, so a colleague should
see the image and the colleague's model should be able to use the image.

**Pasted images are written and tested for the Claude Code terminal and desktop app and for Codex, and not yet seen between two machines.**
The daemon finds the image a prompt sent in the files its host saves, names it in the turn's signed metadata,
and serves it to colleagues, whose daemons fetch it by its hash and show it in the room view (D-213, a pasted
image is sent to peers and each receiver stores it as a file). The tests run two daemons in one process.

Two hosts were observed on 2026-10-15. The Claude Code terminal (2.1.300) saves an image the moment it is
pasted, even if the user then removes it from the prompt, and puts "[Image #N]" in the prompt text, so only an
image the text names is sent. The Claude Code desktop app (2.1.295) saves an image when the prompt is sent, in
the same second as the prompt hook, puts no placeholder in the text, and saves nothing for an image removed
before sending, so an image saved in the last 30 seconds that the session has not sent is sent. The hook's
environment names which one runs, as `CLAUDE_CODE_ENTRYPOINT` is `cli` or `claude-desktop`, and any other
value is read as the terminal. A `claude -p` stream-json image block produced neither the placeholder nor the
file, so the behavior registry, which checks each behavior with `claude -p`, cannot check any of this.

Codex 0.159.3 was observed on 2026-10-15. It puts "[Image #N]" in the prompt text a hook receives and gives
the hook no image and no path. The picture appears in the session's transcript after the hook returns, with
the path of a file named `codex-clipboard-` and random letters in the system temp folder, and nothing at
prompt time ties that file to the session. D-214 (an image a host shows after the prompt is sent in a second
event) is built for it: the daemon reads the transcript for the message whose text is the prompt, because the
turn holds other user messages, and publishes the image in a second event. It is checked against the file
Codex wrote during the paste, which gave the image and the hash of the saved file, and has not run in a live
Codex session with a colleague.

Cowork was observed twice on 2026-10-15, each time by pasting one image and sending "image test". The
hook received that text with no placeholder and no field for an attachment. A second probe found the image
saved in the sandbox at `/root/.claude/uploads/<session id>/<random name>-image.png`, there before the
prompt hook ran, with no `images` folder beside the scratchpad. The transcript at the end of the turn held
two image blocks and the text, with no placeholder. The session looks remote: its environment names a
remote session and a container, and its only mount that is not system code, `/mnt/attach/outputs`, is a
cloud file store. A marker written there reached neither `~/projects/probe`, the folder the user connected to
the session, nor the app's own folders, and the sandbox mounts no folder of the user's machine. So the image
is not on the user's machine, and a Cowork image has no route to the daemon that runs there. A turn from
Cowork reached a colleague with its text and no picture. On 2026-11-26 a picture pasted into a Cowork cloud task, whose room held a colleague's machine, was saved in the task's sandbox at `/mnt/user-data/uploads/<8 hex digits>-image.png`, a different folder from the one of 2026-10-15. The model described the picture, and the room recorded the turn's text with no `[Image #N]` placeholder and no image, so the page drew none. The file kept the time it was saved through a sleep and a wake, and the task's entry point was `remote_cowork`. D-304 (a cloud session's attached images are the fresh files in its uploads folder that it has not sent) is built for it and tested against a folder laid out as that task's was. On 0.11.8, staged to `Blue-Rocket/cogmer-staging`, a real task sent a picture attached to a prompt and the page of the same account drew it; a colleague on another machine has not seen one. In containers, a cloud session's daemon whose hooks send no transcript path sent a picture saved where Claude Code saves one to a colleague, and took one from the colleague, and the receiver's view named it by its hash and served its bytes (`b5c417a`).
The Claude Code editor extensions are not observed and are
read as the terminal.

This item is done when a colleague on another machine sees a picture sent from each host that sends one.

Two questions are left. The relay speed for large transfers has not been measured, and a fetch may take
20 seconds plus one second for each 50 KB. Image files stay with a room's database, and nothing removes
either today, so D-132 (a closed room's log is archived, which is not built) has to say what becomes of a
closed room's images.

**A colleague's pasted image never reaches the model.** Context is injected as text in a hook's output,
under a budget of 9,000 characters (D-170, injected context has a character budget for the whole block),
so an image cannot be injected as an image unless Claude Code accepts an image in some form of hook
output, which has not been looked for.

Two ways remain:
- The text of the turn can say an image was attached. The colleague's model then knows there is an image
  it cannot see, and the text costs almost nothing.
- The injected text can name the path of the file the receiver stored (D-213), so that the model reads the
  file with its own tool. That puts a colleague's bytes where the model reads them, so this option needs a
  place the model is allowed to read, cleanup, and a decision on whether the model's permission prompt for
  a file outside the project is acceptable.

**A file other than an image that a user attaches to a prompt reaches no colleague.** Read from the code at `8049359` on 2026-12-10: a Cowork cloud task's daemon reads only image files from the task's uploads folder (`uploadedImages` in `cmd/cogmer/host.go`), and the Claude Code terminal and desktop app send only the images their hosts save beside the session's scratchpad. D-435 (a file attached to a prompt is served to a colleague only by the machine it was attached on, from where it was attached) decides how such a file is shared, and is not built.

Not known: where the Claude Code terminal, its desktop app, Codex and a Cowork cloud task save an attached file that is not an image, and whether a daemon can read it there, since only pasted images have been looked for; and how large a file a colleague's daemon hands to the browser, since it checks the whole file against its hash first, and the 5 MB cap of D-213 (a pasted image is sent to peers and each receiver stores it as a file) is for images.

An image too large to send reaches no colleague either: D-213 sends an image over 5 MB as a note that gives its size, and D-267 (an image is stored and shown only when its header puts it within a pixel limit) sends one past its pixel limit as a note with no bytes. Such an image is to be offered as D-435 offers an attached file, served on request only from the machine it was attached on and offered to the colleague as a download, which needs a decision that makes the exception to D-213 and D-267 and answers D-213's reason against fetching an image only from its author, that a colleague could not see it while its author was offline.

**`TestTheViewShowsAHeldImageAndSaysWhenOneIsComing` failed once in a full run of the suite and passes when run alone.** On 2026-11-03 `go test ./...` failed in it for turns 3 and 4, which showed only `<p>x</p>` where they should have said that an image could not be read and that it is not a kind cogmer sends, while a second run of the suite passed and the test alone passed 30 runs in a row (`b6466a3`). The cause is not known. One lead is in the code: `orderBy` in `cmd/cogmer/store.go` sorts events by their timestamp as text, and its comment says the format is fixed, while the timestamps are written with `time.RFC3339Nano`, which drops trailing zeros, so an event whose fraction ends in zeros can sort after a later event that shares its leading digits. Whether that explains this failure has not been tried, and the failure showed missing notes, not turns in another order.

**`TestADaemonBlockedByAnotherCogmerSaysSoAndNamesStop` failed once in a full run of the suite and passes when run alone.** On 2026-11-16 in a Claude Code cloud session, `go test ./...` on the tree committed as `584326b` failed in it after 0.02s, the next full run passed, and the test alone passed three runs in a row at about 7s each. The failure's message was not kept, since the run's output was filtered to the lines that name a test. One lead is in the code, and has not been tried: the test runs in parallel with others, and `freeAddr` in `cmd/cogmer/testhelpers_test.go` closes the listener it opened before returning the port, so another test can take that port before this test's daemon binds it. Running the suite several times with its full output kept would show where it fails, and a helper that hands a daemon a port it still holds, or a retry when the bind fails, would end the race if that is the cause.

**`TestStopDeclinesAProcessNotNamedCogmer` failed once in a short run of the suite and passed when the suite ran again.** On 2026-12-10, `scripts/test-and-record.sh` on a change to documents only failed in it after 0.05s with `helper did not start listening: ""`, and the next run passed. The cause is not known. The empty string means the helper process ended without writing "listening", and `TestHelperListener` in `cmd/cogmer/stop_test.go` exits that way when it cannot listen on the address it is given. That address comes from `freeAddr`, which closes its listener before returning the port, so the lead in the item on `TestADaemonBlockedByAnotherCogmerSaysSoAndNamesStop` fits here too, and has not been tried. Keeping the helper's exit status in the failure message would show whether the listen failed.

## Exporting the shared transcript

A user can keep a room's conversation as a reference after the room is abandoned.

**The export may not outlast its room, and says too little to be read later without it.** D-218 (the export is
the whole room as text-only Markdown) decides its form. Nothing closes a room today, since the closing in
D-015 (rooms are scoped to sessions, not to projects) and the archive in D-132 (a closed room's log is
archived) are not built, so a room's view and export stay on the machine after every session has left, and a
test says so. Whatever builds the closing has to leave both reachable.

The text is thin for a reader who was not there. As `exportMarkdown` in `cmd/cogmer/ui.go` writes it on
2026-10-16, the header holds the room's name, the time of the export and the number of turns. Who took part
appears only on the turns. Each turn's time is the exporter's local time with no zone, and nothing gives the
room's identifier, which two rooms with one name do not share, or the first and last turn. What a reader
needs in the header has not been decided.

## Reading a long conversation

A user can read what colleagues said in a room without their own turns in the way.

**The room page shows the user's own turns, which are the ones the user already has.** The page lists every
turn of every guest in order, the user's own included, and the header offers the connection, each
colleague's status and Export, with no control that narrows the turns (read from `cmd/cogmer/ui.html` and
the specification's list of what the view does, on 2026-10-22). A user who wrote most of a long
conversation scrolls past their own prompts and their assistant's responses to reach what a colleague
wrote, though both are in the user's own session.

A control in the header, beside the colleagues' status, would let the user show or hide the turns of each
person in the room, the user included. The user's own turns are their prompts, the responses of their
assistant, and the turns from their other sessions in the room. The page does the filtering, because the
daemon builds the export, and D-218 (the export is the whole room as text-only Markdown) rejects controls
that choose what the export holds, so a filter in the daemon's stream would put the export at risk of
following it. The page has to keep the unread count and the jump button right for the turns it hides. On the static page the filter sees only the turns the page holds, since D-308 (the static page is sent a page of a room's turns and asks for the earlier ones) sends the newest page and the rest on request, so a person's turns hidden there could leave a page of nothing and a button asking for more. A
choice need not survive a reload that the user makes. The user's own turns start hidden, and the other
people's start shown.

## Beyond one conversation

What cogmer might do beyond sharing one conversation, once a room works for a pair.

**None of the capabilities the specification once listed as future is decided.** They
were: addressing another user's Claude ("@David-Claude what led you to that
conclusion?"); asking another user to investigate something; presence, showing whose
Claude is working, who is viewing the room and who has been offline and for how long;
searching history across archived rooms ("What did we discover about DLDV last
Tuesday?"); and a durable team memory of confirmed decisions, requirements,
discoveries, constraints and unresolved questions, derived from the complete
conversation rather than replacing it. Addressing another user's Claude depends on
"Whether a peer event may cause a separate run" under "Rooms and sessions".

**Whether cogmer needs a command that says what it is and lists the others.** Section 29
of the specification said there is none because the product's name was not settled, and
the name is now settled (section 37), so that reason no longer holds.

## The documents

Every document follows `docs/writing.md`.

**Nothing vets a proposed design against the documents it could conflict with.** The
only process is `CLAUDE.md`'s instruction to read the decisions that govern an area
before proposing a change, which points at a directory of about 190 files, and it names
none of the other documents. On 2026-09-25 and
2026-09-28 a session proposed moving implementation detail out of the specification,
restating decisions in it, and keeping the two-peer result because a decision said so,
and each was caught by the maintainer rather than by a process. A skill run before a
design is proposed, like `writing-review`, would take the areas the proposal touches
from the `decisions` skill's search and a search of the documents, and report what the proposal must satisfy and what it conflicts with in the
values, the specification, the decisions and their **Rejected.** fields, the behavior
registry, the patterns and `open.md`, and what records it would need. Each point would
quote its source, and a test would drop a quote that is not in the file. It would run on
any proposal that needs a decision entry or a change to the specification. It checks
consistency, not judgment: whether to proceed stays the maintainer's call.

**Nothing records which decisions and rules the maintainer ratified.** A Claude session
wrote most of `docs/decisions/` and `docs/writing.md`, and an entry the maintainer
approved reads the same as one a session made and logged by itself. Later sessions then
defend earlier sessions' choices as settled: on 2026-09-25 D-122 (the two READMEs) put
the two-peer result in `README.md`, W-75 carried the requirement over, and it was
defended twice before the maintainer removed it. A field on each decision and each rule
saying whether the maintainer ratified it would show which choices rest on a person's
judgment. What it costs is a pass over the existing entries to set the field, which
only the maintainer can do.

**No document defines the project's own terms.** W-01 fixes the words for people, and
W-08 makes a writer explain a term of our own where it appears, but room, peer, guest,
label, derived name, pairing, verification and delivery are defined nowhere once. Terms
drift as a result: on 2026-09-28 the specification used "watermark", "delivery state"
and "incorporated-event state" for one thing, and "person" for a user, a colleague and
a human. A glossary would give each term one meaning, and would need a place in
`CLAUDE.md`'s table of what each document answers and a rule in `docs/writing.md` that
every document uses the terms as defined.

**A requirement does not say how anybody would know it is met, and nothing links it to
the tests that check it.** Code comments cite § sections by habit, and tests do not do
so consistently, so a review cannot ask which tests check section 19 and get an answer.
Two options: each requirement states how it is verified, which grows the specification
and names tests in it; or each test that checks a requirement cites its § section, and
a check reports every section no test cites, which keeps the specification free of
verification detail.

**Facts about Claude Code that nothing checks are recorded only in `CLAUDE.md`.** A
constraint nobody here chose, such as what the host does and offers, differs from a
requirement or a decision, which the project chose and can revisit. What Claude Code
does that cogmer relies on is in the behavior registry, `cmd/cogmer/behaviors.go`, and
is checked. What Claude Code offers or forbids that nothing checks is in `CLAUDE.md`'s
"Facts that are not obvious from the code": that every plugin command carries the
plugin's name as a prefix, and that every extension point delivers to the model and
never to a person. `CLAUDE.md` is instructions to the model, not a record a reviewer
consults, so the facts kept there survive only because a session reads them.

The registry is the place for what someone else's software does that cogmer relies on,
but a fact about Claude Code that nothing checks, such as the command prefix or
extension points delivering only to the model, can go in the registry only if an entry
is permitted to omit the check. Permitting an entry to omit the check would put every
external reliance in one place: an entry without a check keeps its `Title` and
`Reliance`, says how a person can confirm the fact by hand, and appears in
`docs/relied-on-behaviors.md` in a group of its own, so it is never mistaken for
something `cogmer doctor` verifies. The code that relies on an entry cites it, and
something that routes a session to entries by area, as the `decisions` skill does for
decisions, would reach it when the work touches what it constrains rather than on every
turn (W-26).
