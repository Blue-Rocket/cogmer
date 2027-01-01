# cogmer

A peer-to-peer daemon that replicates a conversation between Claude Code and Codex
sessions for people working separately, each on their own subscription, with no
central server.

This file holds how we work, what this project has chosen, what it must not break,
and how to run it.

## How we work

- **Use the `decisions` skill before proposing a change to how anything here works.**
  It reads `docs/decisions/index.md`, the generated list of decision titles by area, and
  opens only the entries whose titles bear on the change. The entries record why
  each choice was made, and the alternatives somebody would be likely to propose
  again, and several choices that look awkward have something depending on them. Add an
  entry only for a choice that clears the bar in `docs/writing.md` (W-47, a choice a test,
  a comment or the specification could hold takes no decision; W-43, a new decision clears
  the bar). A choice one test pins down goes in that test's name and comment, and a
  requirement the user sees goes in the spec. Write an entry in the new form, which names no mechanism (W-44). Edit an
  older entry only when a change has to, and judge it against the same bar first (W-46,
  an old-form entry a change must edit is judged against the bar first). Never
  renumber: a reversed decision becomes a tombstone, and the reason for reversing it
  goes in the replacing decision's Rejected field.
- **Read `docs/writing.md` before writing any document or commit message**, and
  follow it. It holds the rules and a template for each kind of item.
- **Run `scripts/check-docs.sh` after editing any document, and before any suite.** It
  runs only the tests that read documents, in seconds, where the whole suite reports the
  same failures minutes later.
- **Read the code before characterizing it.** A grep result shows the line that
  mentions something, not what the function does, so read the function.
- **Check `git log` before concluding something was removed.** `git log -S` across
  all commits answers "was this ever written?", which is a different question from
  "is it here now?".
- **Cite nothing you have not confirmed exists.** `TestCitationsNameThingsThatExist`
  fails for a citation that resolves to nothing, but not for one that resolves to an
  entry holding something else, so check what the entry says.
- **Never commit or push past a failing test.** A pipeline such as
  `go test ./... | tail && git commit` reports the status of its last command, so a
  failing test does not stop the commit, and the test result has to gate the command
  itself. The short suite gates each commit: stage the change and gate the commit on
  `scripts/test-and-record.sh`, which runs the suite with `-short` and records the staged
  tree as passed it. The whole suite gates each push to `staging` or `main`, and nothing
  gates a push to any other branch. `scripts/test-and-record.sh --full` runs the whole
  suite and records the tree, and `.githooks/pre-push` refuses a push to `staging` or
  `main` whose tree the whole suite has not passed on this clone, and runs the whole suite
  on that commit when no record says it passed, which covers a merge, a rebase and a
  commit that passed only the short suite. Git runs the hook
  because the project's Claude Code settings set `core.hooksPath` to `.githooks` at
  each session start, so a clone used without Claude Code needs
  `git config core.hooksPath .githooks` once.
- **Check a candidate's changed decisions against the rest once, at its merge into
  `staging`.** No test reads two decisions against each other. A push to `staging` or
  `main` that changes a decision is stopped by a hook in the project's Claude Code
  settings until the `decision-consistency` skill has read the present text of each
  decision that differs from the remote's head of that branch, in a subagent, and
  recorded it. A push to any other branch is not checked. Run the skill once for the
  candidate, at the merge into `staging`, over every decision the candidate changes. The
  merge is where one branch's decisions are first read beside another's. A decision
  edited after its check is checked again at the push, and one left unchanged never is. A
  short summary of
  its findings goes to the person. Fix the clear findings and push once a check of the
  final text leaves nothing open. Settle every other finding yourself, including one about
  what the user experiences or how the system is built, record why in the decision, and
  say so as a choice of your own; never put your own choice under "The maintainer's
  words". Leave to the person a change to `docs/values.md`, the reversal of a decision
  that records their words, and anything that cannot be undone, costs new money or weakens
  a security or privacy protection: write down the question, the options and your
  recommendation, and go on with work that does not depend on it.
- **Corrections are clean replacements.** Leave no superseded text, and do not narrate
  what the old text said.
- **Give every `§`, `D-NNN` and `B-NN` a few words**, such as "D-054 (verification
  gates synchronization)" rather than "D-054", in conversation as well as in files. In a
  file, the few words for a new-form decision, and for any decision a new-form entry
  cites, are words of its title, in its order, and `go run ./cmd/citetitles D-NNN`
  rewrites them when a title changes (W-45).
- **Use the words for people that `docs/writing.md` fixes (W-01).** Say user for
  someone using cogmer, colleague for another user in their room, and person only for
  a human as distinct from the model or a program. Never say developer, since a user
  may not write code.
- **Never describe cogmer by a number of participants**, such as a tool for two.
  Pairs are the case that exists, and nothing rules out more.
- **Never call the project local-first.** It claims more than cogmer delivers, since
  rendezvous needs a relay somebody else operates, and losing a room database
  makes recovery a fetch from peers. §3.1 (first, do no harm) is the principle it was
  standing in for.

The project's values and the patterns it has selected are imported below this file's
sections, so every session reads them whole. The standard practices it also follows
are in `docs/patterns-standard.md`, which is not imported: read it when designing a
change.

**Where a thing gets written down.** Putting an answer in the wrong document is how
documents rot.

| document | answers |
|---|---|
| `Shared Claude Sessions.md` | the system as the user experiences it, the constraints on the system's boundaries, and the negative outcomes it avoids (W-84) |
| `docs/values.md` | what this project holds itself to |
| `docs/patterns.md` | general patterns selected because they suit this project, each changing what a maintainer would do by default |
| `docs/patterns-standard.md` | standard practices selected because they suit this project, read when designing a change |
| `docs/decisions/` | the choices beneath the spec, too mundane or technical for it, and necessary exceptions to it, each with why, and each new-form entry stated so that the choice outlasts the mechanism carrying it out (W-84) |
| `docs/writing.md` | how a document is written, where a thing goes, and how the documents are checked |
| a commit, cited as `<commit>:<path>` or `<commit>` (W-42 in `docs/writing.md`) | what we observed when we tried it, where no test can hold the evidence |
| `cmd/cogmer/behaviors.go` | what someone else's software does that we rely on |
| `docs/open.md` | actions not yet taken, decisions not yet made |
| `docs/work/` | material for one open item, deleted with it; nothing durable cites it |
| `docs/explanations/` | how something works, walked through for a reader who has forgotten; cites nothing, and no other writing rule applies |
| `README.md` | what somebody should know to use cogmer or work on it, before installing it (W-75) |
| `plugin/README.md` | what somebody who has installed it needs |
| `SECURITY.md` | how to report a vulnerability privately, and the security limitations a user should know before installing |

- **Evidence never goes in the spec.** Put the requirement it justifies there.
- **What someone else's software does goes in the behavior registry**, which tests
  itself, and what our own code does is a test. Neither is retold anywhere else.
- **An open item is deleted when it is done, never marked done.** `open.md` groups
  items by milestone, and nothing records a milestone once its last item is gone
  (W-53).
- **A change to what the user experiences changes the spec in the same commit**
  (W-85).
- **`docs/decisions/` holds only decisions about the system.** How documents are
  written, where a thing goes and how they are checked are rules in `docs/writing.md`
  (W-28).

## The local physics

```
cmd/cogmer/
  main.go        subcommands + hook client (fails open)
  daemon.go      localhost HTTP, §20 context formatting, §21 limits
  store.go       SQLite event store, §19 delivery state
  transcript.go  turn reassembly; read the comments before editing
  identity.go    §6 peer identity
```

State is in `~/.cogmer/`: `identity.json`, `identity.key`, `membership.db`,
`rooms/*.db`, and `bound-sessions/`, a file for each session in a room, which the hook
script checks before it calls anything. The code is pure Go throughout, with `modernc.org/sqlite` and no cgo, so
every target cross-compiles with `CGO_ENABLED=0`.

- **Build with `go build -o bin/cogmer ./cmd/cogmer`.** `bin/` is untracked, because
  the binary is 17MB and the build reproduces it.
- **A build from source refuses the real `~/.cogmer`, and so does every test (D-265, a
  development or test build never opens the account's real state directory).** Run one
  with `COGMER_HOME` set to a directory made for the run, such as `COGMER_HOME=$(mktemp
  -d)`. There is no override, and a fault in real data is looked at in a copy of it. `go
  test ./...` panics in any test that resolves the real directory.
- **Test with `go test ./...`, or faster with `go run ./cmd/suiterun [-short] <times
  file>`,** which runs the same tests in several processes at once, each with its own
  environment, and is what `scripts/test-and-record.sh` and `.githooks/pre-push` run. To drive a real session, run
  `claude -p … --settings <file>` with a throwaway `COGMER_HOME` per run, and `< /dev/null`, or it
  waits on stdin.
- **A local `go test ./...` covers what a release can break in a cloud session, except
  the session's proxy.** Every daemon reaches its relay over an ordinary WebSocket (D-338, a
  dialer reaches a machine through the relay by its key), which needs no build tag, and no
  test here runs through a cloud session's proxy, so a change to how the daemon reaches the
  relay is tried in a cloud session before a release.
- **Test several machines in containers with `go test -tags docker -run Container
  ./cmd/cogmer`.** Each machine is a container
  with its own state, driven through the commands, the hooks and the requests the
  daemon's pages make, and the tests build images from the working tree and from
  `main`, whose release 0.10.5 writes a state directory for the test that shows the working
  tree leaves it untouched. The images are `FROM scratch` with static binaries, because Docker Hub may
  refuse pulls. In a cloud session `dockerd` is not running at the start, so start it
  by hand with `dockerd > <log> 2>&1 &`. Without a Docker daemon the tests skip.
- **A machine in a container is reached, and reaches its domain's services, the way a released
  daemon does, and no daemon setting changes that.** The comment at the top of `cmd/cogmer/containers_edge_test.go` says
  how. A test that needs a machine to move changes the container's network.
- **Test the hosted page's passkey sign-in in a real browser with
  `COGMER_CHROME=<chrome-headless-shell> go test -tags chrome -run Chrome ./cmd/cogmer`.**
  Chrome's own WebAuthn code and virtual authenticator make and use the passkey on the
  real pages at their real addresses, which `softPasskey` cannot check, since it shares
  any misreading with the daemon. Chrome for Testing's `chrome-headless-shell` is in
  `~/sdk/chrome-headless-shell/<version>/` on machines that have it, and without the tag
  or `COGMER_CHROME` the tests do not run.
- **Outside a host, the binary is for tests, not for users.** A user runs commands
  through the plugin, whose entry point declares the host. A test supplies one with
  `COGMER_HOST=claude` or `COGMER_HOST=codex`, or with only one of
  `CLAUDE_CODE_SESSION_ID` and `CODEX_THREAD_ID`, since a process holding both with
  nothing declared is refused. `COGMER_CODEX_BIN` names a Codex executable other than
  the one on `PATH`.
- **`cogmer doctor` checks the behaviors we rely on** in each installed host, in
  about 18s and two Claude turns for Claude Code and one turn for Codex, and
  `--host` picks one. A Cowork task is a Claude Code session in a sandbox, checked as Claude Code. `--deep` adds a Claude Code compaction, in about 40s. It runs
  by itself when a room is formed under a Claude Code version this machine has not
  checked, and `COGMER_PREFLIGHT=off` turns that off for CI.
- **`docs/relied-on-behaviors.md` is generated** by `cogmer behaviors --markdown`.
  Edit `behaviors.go` or `codex_probe.go`, never the document.

**This repository has a codegraph index, and reaching for grep instead is the default
failure.** grep is the reflex for every lookup, and wins by inertia unless the split
is stated:

- **Use codegraph for symbols, callers, callees and impact:** `codegraph_search`,
  `codegraph_callers` and `codegraph_impact`. `grep -rn "funcName"` is the wrong tool
  for a call graph, and running `codegraph_impact` before changing a signature is what
  the index is for.
- **Use grep for text:** SQL inside a string literal, a citation like `§3.1`, or
  anything in a `.md`. The graph holds the Go sources and knows nothing about prose,
  which is most of this repository.

**A stale index answers confidently.** `codegraph_search` on a function added an hour
ago returns "No results found", which reads as "that does not exist" rather than "this
index is old", a failure grep cannot have. `.codegraph/` is gitignored and belongs to
one machine. `codegraph sync` takes about 0.2s, and `codegraph status` says what the
index holds. Hooks keep it fresh, but only for edits the current session made.

**Releasing is four steps in one order, on the `staging` branch.** Feature work stays on
its own branch and merges into `staging` when it is ready for a candidate. On `staging`,
bump `plugin/VERSION`, run `scripts/release.sh <that same version>`, commit what it
rewrites, and push `staging`. Run `scripts/stage.sh` on that commit, and install from
`Blue-Rocket/cogmer-staging` as `README.md` says for the distribution repository. Once
the maintainer's test of the candidate passes, fast-forward `main` to `staging`, push
`main`, and run `scripts/publish.sh` on that commit.

- **Release to staging as often as it is useful, without asking.** Merging into `staging`,
  bumping the version, running `release.sh`, pushing `staging`, running `stage.sh`, moving
  the hosting repository's `staging` branch and servers to match, installing the candidate
  and starting the next usability run need nobody's approval, since only the maintainer
  uses staging and it publishes to a repository of its own. The gates still hold: the
  short suite gates a commit, the whole suite and the decision check gate a push to
  `staging`, `--no-verify` is never used, and no test is weakened or skipped to pass.
- **Production is the person's alone.** Pushing `main` in either repository, running
  `publish.sh` for the production repository and changing production servers wait for the
  person to say so.

- **`main` is what production runs, and `staging` is what staging runs.** The hosting
  repository has a `staging` and a `main` of its own, which move with this repository's:
  its staging servers are built from the two `staging` heads, and production from the two
  `main` heads, and its build refuses any other pair. `staging` only moves forward, so a
  failed candidate is fixed by new commits on `staging` and the next version, and `main`
  only fast-forwards to a `staging` head whose test passed.
- **`stage.sh` pushes only the head of origin's `staging`, and `publish.sh` only the head
  of origin's `main`.** Each reads the head with `git ls-remote`, so a local branch that
  was never pushed, or is behind, cannot pass, and a commit made on any other branch is
  refused. `TestAReleaseIsPublishedOnlyFromTheHeadOfOriginsBranch` checks both refusals.
- **`release.sh` builds five targets, compresses each into `dist/builds/`, and
  rewrites every file that names the version:** `plugin/checksums.txt`, computed from
  the bytes it just built, `plugin/VERSION`, and the `version` in both manifests. The
  plugin's first hook checks a build against `checksums.txt` before and after it
  unpacks it, so never edit the file by hand: a hash typed rather than computed names
  something nobody has seen.
- **`release.sh` builds only with the Go toolchain that `go.mod` pins, and `publish.sh`
  refuses a build that toolchain did not make.** The committed checksums authorize each
  build, so a build must be reproducible from the commit, which needs the same compiler (D-421,
  a release is built only with the Go toolchain go.mod pins).
  `TestTheReleaseScriptBuildsOnlyWithThePinnedToolchain` and
  `TestThePublishedPluginIsTheCommitsPluginWithItsBuildsAndStagingChangesOnlyWhatNamesItsRepositoryAndDomain` check both.
- **Change how a release program is built only in `scripts/build-program.sh`.** It holds every flag
  and variable besides the toolchain that enters the bytes, and `TestAReleaseProgramBuiltInTwoDirectoriesHasTheSameBytes`
  fails when a build in another directory makes other bytes.
- **The manifest `version` is what pins an installed plugin.** A user receives
  a new plugin, and with it the new program, only when that string moves. A test fails
  if it and `plugin/VERSION` disagree.
- **Publishing without rerunning `release.sh` is refused by `publish.sh`**, because the
  builds in `dist/` do not match the commit's hashes. That is the correct failure, not a
  bug to work around.
- **Move the `toolchain` line in `go.mod` to each Go security release before the next
  release.** `TestNoKnownVulnerabilityIsInCodeThisModuleCalls` runs govulncheck in the
  whole suite and fails on a known vulnerability in code cogmer calls, but it skips when
  the vulnerability database cannot be reached, and nothing checks a release built then.
- **`publish.sh` publishes the plugin tree as the one commit of the repository
  `plugin/distribution.txt` names, replacing the commit there** (D-393, a release is
  published as the one commit of a distribution repository). It reads the plugin, the
  manifests and the hashes from the commit it is given, takes the builds from
  `dist/builds/`, and fetches what it pushed back to check every build.
- **`stage.sh` runs `publish.sh` against the staging repository**, with
  `plugin/distribution.txt` and `plugin/service-domain.txt` changed in the tree it
  publishes and nothing else (D-292, a release is tested from a staging repository
  first). A candidate rebuilt after a failed test takes the next version, or it never
  reaches a machine that installed the first.
- **Never edit the distribution repository by hand.** Each release replaces its commit,
  so a change made there is lost at the next release and differs from the source until
  then.

## Facts that are not obvious from the code

- **Claude Code prefixes every plugin command with the plugin manifest's `name`, and
  offers no unprefixed form.** A user types `/cogmer:room-create`, so changing
  the manifest name renames every command at once.
- **A hook can show a person a line through its `systemMessage` or by failing.**
  Interactive Claude Code printed a `systemMessage` as "<hook> says: ..." and never gave
  it to the model, and printed a "hook error" block with the error text for a hook that
  failed to run, at session start and at every prompt (`11b1294`, Claude Code 2.1.312 and
  2.1.316). A hook form that fails on some machines is therefore loud on them. A hook's
  standard output and MCP reach only the model, and MCP as a display channel was tested
  exhaustively and surfaces nowhere anybody looks, so do not try it again.
- **Whether injected context survives a compaction is the summarizer's judgment**,
  not a format guarantee, so no assertion can cover it. Re-run Test B from
  `84a0751:docs/phase0a-findings.md` when the model or the Claude Code version
  changes.
- **The Claude Code behaviors this project relies on are undocumented, and several
  fail silently:** the room keeps accepting events while recording the wrong thing. If
  you find a new reliance, add it to `behaviors.go` with a negative test, because a
  check that cannot fail reads as protection. Write its `Reliance` for someone
  debugging at 2am: what breaks, not what the behavior is.
- **Assistant records carry no `promptId`** (B09), which is why turns are segmented by
  position rather than by key. B04 and B09 would report improvements as well as
  breakage, so watch for those, since they would let us simplify.
- **Nothing cryptographic depends on the product name.** Signing uses the
  `protocolNamespace` constant, which is arbitrary on purpose and never changes.

@docs/values.md

@docs/patterns.md
