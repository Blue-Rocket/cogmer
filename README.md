# cogmer

cogmer is public so that it can be tested. It is not ready for general use. [`SECURITY.md`](SECURITY.md) says
how to report a vulnerability privately, and which security limitations are known.

cogmer puts people working separately, on their own machines and their own Claude Code or Codex subscriptions, in one conversation. Your turns and theirs replicate directly between
your machines. No server holds the conversation, and no account exists anywhere.

Your session keeps working when your colleague's is offline. Their turns reach your
session at your next prompt, never before it, so nothing they do makes your session
take a turn.

On Windows, Claude Code and Codex run cogmer's hooks and commands through `bash`, which Git for
Windows provides, so install Git for Windows first. Without it the hooks do not run and cogmer
does nothing, and Claude Code shows, at the start of each session and at each prompt, a hook error
that says `bash` is not recognized (seen in Claude Code 2.1.312). Codex runs hooks through the Windows command prompt, so for Codex the `bin` folder
of Git for Windows, which holds `bash.exe`, has to be on your PATH, and Git's installer puts only
its `cmd` folder there in the choice it recommends. Recent versions of Claude Code find Git Bash
themselves. A Claude Cowork session in the cloud runs on Linux in its sandbox, so none of this applies to it.

## Install in Claude Code

The start page, https://cogmer.ai/start, says how to install cogmer in each place it runs, and
the steps below are the same for Claude Code.

Run these two commands inside a Claude Code session, one at a time. Pasted together,
they arrive as a single command, and the first one fails.

```
/plugin marketplace add Blue-Rocket/cogmer-plugin
```

```
/plugin install cogmer@blue-rocket
```

Then, in the same session or a new one in the folder you work in, run `/cogmer:room-create`. It opens
a page in your browser where your passkey makes your identity, or adds this computer to the one you
have, and once your identity exists, the room is made for that session and the page shows the steps to working with
a colleague: inviting them and letting them in. To set up without making a room, run `/cogmer:start`
instead.

In Claude's desktop app, with no `claude` command in a terminal, press "Install cogmer in Claude" in
the start page's section for the desktop app, https://cogmer.ai/start#claude-desktop. It opens a new
session in the app's Code tab with a prompt, unsent, that asks Claude to run one command. The command
downloads the newest release from GitHub into `~/.cogmer-plugin`, with no git, installs cogmer from
that folder with Claude Code's own plugin commands, and opens a second new session. Send the prompt,
and type `/cogmer:room-create` in the second session, which opens the same page. Your browser may ask
whether to open Claude, and Claude may stop the command and ask whether to let it run: allow both. Claude Code loads cogmer
from that folder, so leave it where it is.

The plugin carries cogmer's program for each platform it runs on, compressed, which is about
36MB in all. The first session that starts, or the first `/cogmer:` command you run, unpacks the
one for your machine, about 18MB, into `~/.cogmer/bin` in under a second and starts a daemon on
your machine, so the session you installed from needs no restart and no command is typed twice.
Installing changes nothing about how Claude Code starts, edits no shell profile, downloads
nothing, and registers no service with the operating system.

`/cogmer:self-status` says whether a connection from outside reached your machine through the
relay, which is how you know colleagues can reach you, and if it prints a reason instead, the
reason says what is wrong.

The plugin also carries the SHA-256 of each compressed program and of each program unpacked
from it, and the program is checked against both before it is put in place. A copy that does not
match is deleted without being run.

## Install in Codex

With Codex's `codex` command in a terminal, add the repository marketplace:

```sh
codex plugin marketplace add Blue-Rocket/cogmer-plugin
codex plugin add cogmer@blue-rocket
```

Then choose whether to turn on Codex's feature for asking, with
`codex features enable request_permissions_tool`. It lets a cogmer command ask you for the network
alone, with Codex's sandbox kept for everything else. Without it, Codex's default mode, "Ask for
approval", gives a cogmer command no way to ask, and cogmer's commands run only in a chat you switch
to "Approve for me" or "Full Access" with `/permissions`. It costs something: while it is on, Codex
calls the feature under development and shows a small warning marker at the start of every session,
with its full text on F2, which `suppress_unstable_features_warning = true` in Codex's `config.toml` hides, for every feature
under development.

Then review cogmer's hooks and trust them, with `/hooks` in the Codex CLI or under Settings, then
Hooks, in the ChatGPT or Codex app, start a new session, and send `$cogmer room-create` there. Installing a plugin does not trust its hooks, and until you trust
them nothing in a session is captured or shared. Codex asks you to trust them again after each update of
cogmer, and `$cogmer self-status` and your computer's cogmer page say so until you do. `$cogmer room-create` opens the same page as
`/cogmer:room-create` in Claude Code. Each cogmer command asks Codex for network access, or to run it
outside its sandbox, since it talks to cogmer's program on your computer: allow it when Codex asks.

With the ChatGPT or Codex app and no `codex` command, install from a terminal with the line in the
next section. It finds the Codex the app carries, downloads the newest release from GitHub into
`~/.cogmer-plugin`, with no git, and installs cogmer from that folder with that Codex. A chat the
app opens cannot install cogmer: it runs commands in a sandbox that refuses the install and refuses
to ask to leave it. Then use a Codex chat on this computer, which you reach by switching the app to
Codex: a ChatGPT chat runs its tools in OpenAI's cloud, where cogmer cannot run.

Use the cogmer skill in your session, such as `$cogmer room-create` or
`$cogmer self-status`. In the desktop app, select the cogmer skill from the skill
picker and give it the same command. Room names and links work across
Claude Code and Codex, and both hosts can share the same daemon on one machine.

When testing an unpublished build, run `go build -o bin/cogmer ./cmd/cogmer`, set
`COGMER_BIN` to that binary's absolute path before launching Codex, and add this
checkout with `codex plugin marketplace add .`. A checkout's plugin carries no programs, which
`scripts/release.sh` builds, so without `COGMER_BIN` it has nothing to run.

## Or install from a terminal

On a computer with Claude Code's `claude` or Codex's `codex` command on your PATH, this line takes
the steps above in each of them, starts cogmer with one Claude Code session, which opens the page
where your passkey makes your identity, and tells you how to trust cogmer's hooks in Codex. Where
Codex is installed, it first asks whether to turn on Codex's feature for asking, stating the warning marker
Codex then shows in every session, and turns it on only if you say yes. It keeps a no, so that
running it again does not ask again, and tells you how to turn the feature on later. It ends
by naming `/cogmer:room-create`, to send in a session in the folder you work in. With neither command and the ChatGPT or Codex app, it installs
cogmer in the Codex the app carries. On Windows, run it in Git Bash.

```sh
curl -fsSL https://raw.githubusercontent.com/Blue-Rocket/cogmer-plugin/main/install.sh | sh
```

To answer that question in advance, as when Claude Code or Codex runs the line for you after asking
you, end the line with `sh -s -- --codex-feature=yes` or `sh -s -- --codex-feature=no`. Run with
nobody at a terminal and no answer, it leaves the feature off and says how to turn it on.

The script is published with each release beside the plugin it installs. It installs cogmer only
through the hosts' own commands, fetches no program of its own and trusts no hooks for you, and
the one host setting it can change is that Codex feature, with Codex's own command, on your yes.
You can read it at that address before running it.

## Use it from Claude Cowork

A Cowork session loads cogmer from your Claude account, whether it runs in the cloud or Claude Desktop
runs it only on your computer.

A Cowork session that Claude Desktop runs only on your computer takes part as that computer, as a
Claude Code session there does: cogmer runs on the computer, the session joins and shares through it,
and a command you send in the session, such as `/cogmer:room-join` or `/cogmer:start`, is carried out
on the computer. The session's own shell runs in a sandbox apart from the computer, so its Claude
cannot run cogmer's commands for you: send each command as a message of its own.

A Cowork session in the cloud runs in a sandbox. In a session, `/cogmer:room-create`,
`/cogmer:room-join` or `/cogmer:start` prints a link; open it and approve the session with your passkey,
once for the session and its room. If you have no cogmer passkey yet, the page leads with
a machine cogmer hosts for you, and offers a computer of your own beneath it, where your identity
lives and which renews your sessions' approval while they run; with a computer of your own, no
operator holds your rooms, and your sessions share only while that computer is on. The start page,
https://cogmer.ai/start, gives the marketplace to add on claude.ai and names in words the path to
your account's plugin settings. A session that nobody is there to approve, such as a
scheduled one, shares nothing.

In the cloud, cogmer runs inside the session's sandbox and speaks as you. A Cowork session loads plugins from your Claude
account, not from your computer, so cogmer installed in Claude Code does not reach it. On claude.ai, under Settings, Customize, Plugins, add the marketplace
`Blue-Rocket/cogmer-plugin`, then add Cogmer from it. Nothing else is uploaded:
your passkey approves each session, and no secret of yours is placed in the session. The sandbox reaches only the domains your account or organization
allows, so cogmer works in a Cowork session only once `*.cogmer.ai` is among them. That one entry covers
everything a session reaches at cogmer: the relay, `id.cogmer.ai`, which serves the list of operators
cogmer has revoked and the records from which a session you approve learns who you are and which machines
are yours, the wake host that starts a hosted machine before a request to it, and the hosted machines
themselves. On a Team or Enterprise plan an owner of your organization allows it under Organization
settings, Capabilities, as allowed domains, and that setting applies to every member. On a Pro or Max
plan you add it to your account's allowed domains in Cowork's network settings. When a session cannot
reach it, `/cogmer:self-status` and the session's page give you a message to send your owner that names
the entry. A colleague whose identity belongs to another service cogmer certifies is reached through
cogmer's relay, which passes the connection on to that service's relay, so the one entry is all a
session needs. A session you approve with your passkey can create a room, or join one from
an invitation, before any of your machines answers. A join by a room's name is approved in the same tap
when your browser has signed for one of your machines and that machine is on, and otherwise waits for
one of your machines to send the session your rooms, then asks you to approve the room. A session that none of your
machines renews for three days pauses its sharing until you approve it again on its link.

A conversation in Chat mode captures and shares nothing, since Chat mode does not run plugin hooks.
Where Chat and Cowork are merged, a conversation becomes a Cowork session at the first turn that runs a
cogmer command or asks for a shell, and nothing before that turn is shared.

## Your identity is a passkey

When you run `/cogmer:start`, or first create or join a room, cogmer makes your identity with a
passkey for the site `cogmer.ai`, which your device makes and keeps and nobody, cogmer included, can copy. The
passkey signs only on a page cogmer serves at `cogmer.ai`, which sees your network address when
you sign and supplies the script that chooses what is signed, so you trust cogmer not to have
your passkey sign for a machine of its own, as you trust an email provider not to send mail as you;
if cogmer lost that name, no
passkey made for it could sign again. cogmer.ai also keeps a copy of your signed public keys,
your passkey's credential, the certificates that name your hosted machines, and each of your
machines' keys and names, where you said each runs and which of them you removed, so that a new machine finds your machines from the
passkey alone and can go on as yours after you lose every machine, so that the passkey page can send you back to a hosted machine's page
your passkey was not made on, so that a cloud session you approve from any browser reaches your
machines, and so that a hosted machine you remove is deleted; it can withhold that copy, and cannot forge it. Your daemon also fetches from
`id.cogmer.ai` once a day the list of hosting operators cogmer has revoked, and whether cogmer
offers hosted machines, which shows cogmer your network address and nothing else. When your daemon sends a turn or a request to a colleague's
machine that an operator hosts, it first asks that operator's wake host, `wake.cogmer.ai` for
cogmer, to start the machine, which shows the operator your network address, when you did so,
and which hosted machine you reached. For a colleague on another service, your daemon asks through
cogmer's relay, which passes the request to that service's relay, so that operator is told which service's
relay passed it on, and not your address.

Each release publishes the SHA-256 of every file of the page your passkey signs on, of the page
beside it that a cloud session's link opens, and of the page an invitation link opens, in
`plugin/sign-checksums.txt`. From a clone of this repository, `scripts/check-page.sh --sign
v<version> https://sign.cogmer.ai/sign/` rebuilds the pages from that release and compares them, what
`sign.cogmer.ai` serves at `/sign/`, and what it serves at `/i` and `/r`, with those hashes. Your
passkey's signature counts only when it is made at `sign.cogmer.ai`, so no other page of `cogmer.ai`
can have your passkey sign anything that counts.

## A hosted machine's page

If cogmer hosts a machine for you, you read and act on your rooms on a page at an address of your
own under `cogmer.ai`, which names nothing about you. cogmer serves the page's files, so it sees
your network address when you open the page and supplies the script that reads your rooms in your
browser. When you sign up for a hosted machine, cogmer sends you to your new page, which makes
your passkey and your identity there; the machine takes its identity only from the browser that
signed up. The page then sends `account.cogmer.ai` the code from your sign-up, your machine's
public keys and your passkey's identifier, so that cogmer certifies the machine as one it hosts for
you. If the page closes before cogmer has them, it offers to finish setting up your machine the next
time you open it, and sends the same keys to `account.cogmer.ai` with your passkey's signature.
If you already use cogmer on a computer of your own, its machines page offers a hosted machine, and
one tap of your passkey adds it to your identity through `account.cogmer.ai`, which learns your
identifier and your passkey's credential with your email address. A hosted machine holds no images
until you confirm that address, and stops sharing 14 days after it was made until you do.
The page signs in to
your machine with your passkey, inside a session encrypted to the
machine's own key, so neither the server in front of hosted machines nor cogmer's relay can read
your rooms or act as you; they see when your page connects and how much passes. Before a request
you make on the page, it asks `wake.cogmer.ai` to start your machine, naming your page's address.

Each release publishes the SHA-256 of every file of that page in `plugin/page-checksums.txt`. From
a clone of this repository, `scripts/check-page.sh v<version> https://<your address>` rebuilds the
page from that release and compares it, and what your address serves, with those hashes. The page
has no loader and cannot be installed, so what your address serves is the code that runs.

## Make a room and invite a colleague by link

Make a room, and in a session in the room name the colleague you want to invite:

```
/cogmer:room-create            → misty-canyon
/cogmer:room-invite Ben
```

It opens a page where one tap of your passkey makes a link to `sign.cogmer.ai/i`, which your
computer's cogmer page and the room's page also make, with the same one tap, from the name you type
there. The link shows where you asked for it: on the page where you pressed the button, or, for the
command, on the page where you tap. The link carries that tap's approval of the room, so Ben's reply can only add Ben to that
room. Send it to Ben yourself, in a chat or email you already
share, where you know it is Ben. When Ben opens it, they confirm it with their passkey, and the
page gives them a reply link to send back the same way. Giving the link to `/cogmer:room-join`
opens the same page, or prints its address in a cloud session, and confirms nothing by itself. When
you open the reply, or give it to `/cogmer:peer-pair`, and confirm with your passkey that it came
from Ben, Ben is verified and admitted, and the room is offered to Ben's machines. Someone new to
cogmer starts from the same link: the page sets up their identity first, and the passkey's second
tap, which signs for the new identity, also accepts the invitation.

This is how you and a colleague verify each other, once: it shows the key each of you received
is the other's, and not one substituted on the way. Your passkey confirms each link on its page,
never the model, since a link the model confirmed for you would prove nothing. Nothing is
exchanged with a colleague until both links are confirmed, and a room whose other member is
unverified looks quiet rather than broken.

Neither link is a secret or admits anybody. They trust the chat or email to show who sent each,
so a channel that could swap both links would not be noticed. A link never takes a new key for a
colleague you already have: to take a new key, forget the old one with `/cogmer:peer-forget` and
invite them again. An invitation can be answered for 30 days. Everything after the `#` in a link
stays in your browser, and the page `cogmer.ai` serves for it sees your network address when you
open it.

## Work in one room

Once you have verified each other, either of you makes a room and invites the other by name,
with no link:

```
/cogmer:room-create            → misty-canyon
/cogmer:room-invite David
```

The other accepts it by name:

```
/cogmer:room-join misty-canyon
```

In Codex, use `$cogmer room-create`, `$cogmer room-invite David`, and
`$cogmer room-join misty-canyon` for the same steps.

Then work as you normally would. Only what your session does once it is in the room
is shared, and nothing it did before. A session that has been in one room can never
join a second, so start a new session to join a different room.

Your rooms are also a page in your browser, at `http://127.0.0.1:4782`. A pane beside the
room lists every room you are in, the most recently active first, with how many of your
colleagues' turns are new since you last looked, and the page updates as turns arrive. It
shows who said what, and when. Each colleague is labeled with a name
derived from their key as well as the name they chose, so two people who choose the
same name still read as two. The page is served by the binary and makes no requests
to anywhere else.

[`plugin/README.md`](plugin/README.md) is the reference for every command.

## What it does not do

It does not find anybody on your local network. Inviting a colleague needs a link sent
by some other means, because nothing a stranger could obtain admits them to a room.

It does not let somebody you have not invited ask to join a room.

It does not summarize. A colleague's turns are stored and injected as the text that
was actually written, attributed to them, never presented as your own and never
compressed.

## Working on it

```sh
go build -o bin/cogmer ./cmd/cogmer
bin/cogmer daemon                  # hooks and UI on :4782, peer sync on :4783
go test ./...
```

A plugin install puts the binary in `~/.cogmer/bin`, which is not on `PATH`, so
`cogmer` at a shell finds only a binary you built and installed yourself. Every
command the binary prints for you to type carries its full path.

`COGMER_ADDR` sets the local address, `COGMER_PEER_ADDR` the peer address, and
`COGMER_PEERS` extra peer addresses. `COGMER_PREFLIGHT=off` skips the behavior checks
when a room is formed. `COGMER_MAX_EVENTS`, `COGMER_MAX_EVENT_CHARS` and
`COGMER_MAX_BLOCK_CHARS` bound the context injected into a session (§21, context
window management).

The code is Go, with a SQLite library written in Go, so every target builds from one
machine with `CGO_ENABLED=0` and needs nothing else at run time. A colleague may have no Node installed, so cogmer requires no JavaScript runtime.

### Where to read

| | |
|---|---|
| [Specification](Shared%20Claude%20Sessions.md) | the specification: the system as a user experiences it |
| [`docs/decisions/`](docs/decisions/) | the detail beneath the specification, and why; read it before proposing a simplification, because some awkward-looking choices are there for a reason |
| [`docs/writing.md`](docs/writing.md) | how every document here is written |
| [`docs/open.md`](docs/open.md) | actions not yet taken, and decisions not yet made |
| [`docs/relied-on-behaviors.md`](docs/relied-on-behaviors.md) | what the supported hosts do that cogmer depends on, generated from the registry |

### Behavior checks

cogmer checks the host behaviors it depends on: how hooks identify a turn, what the
transcript contains, and whether injected context reaches the model. Claude Code
checks also cover compaction and whether a background daemon can open a window.
Host behavior can change, and several failures are silent: the room keeps accepting events while it
records the wrong thing.

```sh
bin/cogmer doctor          # each installed host: two Claude turns (about 18s), one Codex turn
bin/cogmer doctor --host claude   # one host only; --host codex likewise
bin/cogmer doctor --deep   # also drives a real Claude compaction, about 40s
```

The session checks run by themselves the first time a room is formed under a host
version this machine has not checked, and the result is kept for that version,
so forming another room costs nothing. A failed check never blocks the room. It names
the behavior that changed, and each behavior's `Reliance` says what breaks as a
result.

Apache-2.0. Copyright 2026 Blue Rocket, Inc.
