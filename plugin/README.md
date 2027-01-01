# cogmer

This is the reference for the cogmer plugin once it is installed. What cogmer is,
and how to install it, are in the repository's `README.md`. To install it on another
machine, run `/plugin install cogmer --marketplace Blue-Rocket/cogmer-plugin`, or follow the
start page, https://cogmer.ai/start, which covers Claude Code, Codex and Cowork.

Right after installing, run `/cogmer:room-create` in the Claude Code session you want to share. In
Codex, trust cogmer's hooks, with `/hooks` in the Codex CLI or under Settings, then Hooks, in the
ChatGPT or Codex app, start a new session and send `$cogmer room-create`. Either opens the page where
your passkey makes your identity or adds this machine, and the room is made for that session once
your identity exists. To set up without making a room, run `/cogmer:start`, or `$cogmer start` in Codex, instead:
the page then shows each next step. In the app, the session is a Codex chat on this computer,
reached by switching the app to Codex: a ChatGPT chat runs its tools in OpenAI's cloud, where cogmer
cannot run.

## What it adds to a session

The plugin adds three hooks and the commands below. It changes nothing about how
Claude Code or Codex starts, and it replaces or wraps nothing.

| hook | what it does |
|---|---|
| `SessionStart` | unpacks the program the plugin carries when this machine has none of the plugin's version or newer, starts the daemon if it is not running, and replaces a running daemon of an older version; while this machine has no identity, it tells the model that setup is unfinished and that the room command comes next; in Claude Code it also shows one line when the program could not be unpacked, or the daemon or an upgrade needs repair |
| `UserPromptSubmit` | captures your prompt, and injects the colleagues' turns this session has not seen; in Claude Code, when a first install has just finished, it also shows one line that says so; in Codex, it and `Stop` mark the session, so that a command in a session whose hooks have not run says so |
| `Stop` | captures the completed response |

## The first room under a new version

The first time you form a room under a Claude Code version this machine has not checked, cogmer
runs two isolated Claude turns, about 13 seconds, to check the behaviors it relies on. That happens
once for each version, and `COGMER_PREFLIGHT=off` skips it. If the check cannot run, cogmer says so
and tries again after an hour. A cloud session never runs it.

## Commands in Codex

Invoke the cogmer skill with a command name and its arguments: `$cogmer self-status`,
`$cogmer room-invite David`, or `$cogmer room-create`. In the desktop app,
select the cogmer skill from the skill picker. The names and arguments in the table
below apply to both hosts; Codex uses the skill in place of the `/cogmer:` prefix.

Codex also uses the skill when you ask in your own words, such as "add David to this room",
without naming a command, and the same checks apply as in Claude Code (see "Asking your
assistant" below). It obtains this session's identity from the tool
process environment, so running a command from a terminal cannot choose a session
on your behalf. Review the hooks when Codex says they need trust; until trusted,
no prompts or responses are captured and no colleague's turns reach the model, and each
command says so in one line before its output. Codex asks you to trust the hooks again after each update
of cogmer, and `$cogmer self-status` and this computer's cogmer page say so until a session runs
them.

Each command first asks Codex for access to the network, and asks to run outside the sandbox only if
that request is unavailable or refused, because a command reaches cogmer's program on this computer
over the network, which the sandbox does not allow. A command never asks to write `~/.cogmer`:
cogmer's program carries out a command from the sandbox itself. Allow the request when Codex asks;
depending on the chat's permissions, Codex may approve it itself. The Codex command line offers the request for
access only with its `request_permissions_tool` feature on, which Codex leaves off, and its default
mode, "Ask for approval", refuses the request to run outside the sandbox without showing it to you.
The feature lets a command ask for the network alone, with the sandbox kept, and it has a cost:
Codex calls it under development and shows a small warning marker at the start of every session, with
its full text on F2, which
`suppress_unstable_features_warning = true` in Codex's `config.toml` hides, for every feature under
development. The install script asks whether to turn it on, turns it on only on your yes, and keeps
a no, so that running it again does not ask again; `--codex-feature=yes` still turns it on. Without it, switch a
chat to "Approve for me" or "Full Access" with `/permissions` to run cogmer's commands there, or run
`codex features enable request_permissions_tool` and start a new session. A command
Codex runs inside the sandbox without the network does nothing and says so. `$cogmer self-stop` and
`$cogmer self-restart` run only outside the sandbox. Open each Codex chat in a project's folder,
never your home folder, since a chat lets its model write everything under its folder.

The first room command on a Codex version runs one isolated behavior-check turn.
Run `cogmer doctor --host codex` to repeat it. This checks the local Codex runtime, not
another machine's installation. Set `COGMER_CODEX_BIN` to an absolute executable
path to check a different runtime, such as the desktop app's bundled Codex binary.
Codex compaction checks are not available.

## Asking your assistant

You do not have to type the commands. Ask your assistant in your own words, such as "who's in the
room?", "create a room for this", "join misty-canyon", "stop sharing for a bit" or "add David to
misty-canyon", and it runs the command through cogmer's skill. cogmer, not the assistant, decides
whether anything changes:

- Reading the room and its colleagues, pausing, and stopping or restarting cogmer happen whenever you ask.
- Creating a room, joining one, resuming sharing, leaving, renaming a colleague and changing your own
  name happen only when the message you sent names what changes. For the ones that name nothing,
  say "create a room", "resume sharing" or "leave the room". Each message makes one such change.
  A link is opened only when you paste it into your message.
- Inviting a colleague you know, removing one from a room and forgetting one wait until you approve
  them with your passkey on your own cogmer page, even when you asked.

When your assistant asks for something your message did not, because something in the room, a file
or a web page steered it, nothing happens. Your cogmer page asks you, with a large No, whether you
really meant it. Answer No unless you did.

A turn in which your assistant ran a cogmer command is not shared with the room, though the message
that started it is. Start a message with "off the record:" to keep that message and its answer out of
the room, with no pause to undo.

## Command reference

In Claude Code, invoke a command with `/cogmer:` before its name. In Codex, invoke
the cogmer skill with `$cogmer` followed by the name and arguments.

Claude Code puts a plugin's name in front of every command the plugin provides, so
its commands start with `cogmer:`. In both hosts, `room-` commands act on one room,
`peer-` commands act on this machine's relationships with other peers, which outlast
every room, and `self-` commands act on you.

A `<peer>` is the name you call a colleague, or their key. A colleague shown with the end
of their key, such as `Sam·3f9A`, because you have not named them or gave their name to
another colleague too, is reached by that form, with the dot typed as shown or as a full
stop.

| command | what it does |
|---|---|
| `room-create [--show-only] [--another]` | create a room and put this session in it; a session that already has a room is refused, and `--another` makes a second room anyway, which this session cannot enter; with `--show-only` none of it is given to your agent, and that cannot change for the room |
| `room-join <room or invitation link> [--show-only]` | join a room on your list or offered to you, by its name, optionally show-only; given an invitation link, open its page, where your passkey confirms it and gives the reply to send back, or, with no identity yet, the page that makes it, whose tap that signs for your new identity also accepts the invitation; on a computer, the page asks that computer first, and the session you sent it in then joins the room by itself at your next message there once your colleague lets you in, and no other session does; if you accept on another of your machines, the session is told at its first message after you are let in what to send to join |
| `room-pause` | stop sending this session's turns to its room while colleagues' turns still arrive; what it does while paused is never sent, even after `room-resume` |
| `room-resume` | send this session's turns to its room again, from the next turn |
| `room-leave` | take this session out of its room, so that it neither sends nor receives; it may rejoin the same room later |
| `room-invite <peer>` | admit a colleague you know to this room, once you approve it with your passkey on your cogmer page, which the command opens; given a name no colleague of yours has, open the page where one tap of your passkey makes an invitation link for them and shows it, which the room's page also makes with Invite a colleague by link and the same tap; in a cloud session, which makes no link, give this room's address on your hosted machine's page, where you make it |
| `room-cancel-invite <name>` | cancel an invitation link you made for this room, as its Cancel button on the room's page does, so that the link adds nobody and a reply to it is refused |
| `room-remove <name>` | remove a colleague from this room for everyone in it, as the Remove button beside them on the room's page does, once you approve it with your passkey on your cogmer page; `room-revoke` is an older name for it |
| `room-status` | the room this session is in, and who is in it |
| `room-log` | the room's conversation so far |
| `room-conflicts` | events set aside because a peer's sequence counter went backwards |
| `room-list` | your rooms as one list, each marked joined, let in, joining or not joined on this machine, then the invitations by link you made that wait for a reply |
| `peer-list` | the peers this machine knows, and whether each is verified, and which were verified by link |
| `peer-rename <peer> <new name>` | change what you call a colleague, on all your machines; whether they are verified, and their place in rooms, are unchanged |
| `peer-forget <peer>` | stop recognizing a colleague on all your machines, once you approve it with your passkey on your cogmer page; their place in rooms is unchanged |
| `peer-pair <reply link>` | open the page of the reply a colleague sent to your invitation link, where your passkey confirms it |
| `start` | open the page where your passkey makes your identity or adds this machine, which then shows each next step until a colleague has joined you; in a cloud session with no identity, print the link where your passkey approves the session |
| `self-status` | who you are, whether colleagues can reach you, your machines, and which versions are running |
| `self-machines` | open the page where you rename and remove your machines |
| `self-name [what people should call you]` | show or set the name other people see for you |
| `self-stop` | stop the daemon on this machine; nothing is captured or shared until a new session starts one |
| `self-restart` | stop the daemon and start it again, without a new session |
| `self-doctor [extended]` | check the versions, the daemon and what cogmer's behavior check recorded, at once and with no turn spent; `extended` runs the whole check in the background, which drives real turns, and the command again shows what it found |

## Your identity and your machines

The first time you run `/cogmer:start`, or create or join a room, cogmer opens a page in
your browser to make your identity, and, if you are new to cogmer, asks for the name colleagues
will see. Your identity is a passkey for the
site `cogmer.ai`, the domain this plugin names in `service-domain.txt`, which your device makes and keeps, as it keeps the passkeys of other sites,
and syncs through your Apple or Google account. The page sends you to `cogmer.ai`, where you tap
your passkey twice: once to make it, and once to sign where this machine
runs, on a computer you control, which your colleagues' machines require your passkey to have signed, and,
if you came from a cloud session's page, that session as well; again
for each machine you add, to sign where it runs; again to make each invitation link, which signs the room it invites to; and again to rename or remove a machine; that page shows what you are signing before your device asks. A machine brought back from a copy under a new key with `cogmer rekey` is refused by your colleagues' machines until your passkey signs where it runs, and keeps everything it holds until then: `/cogmer:self-status` and a line on your screen at the start of each Claude Code session on it say so, and `/cogmer:self-machines` opens its page, where you sign. The model in your session is not given that line. For a hosted machine its operator emails you a link to its page, `https://<id>.cogmer.ai/#custody`, where one tap of your passkey signs. This plugin
does not run what an earlier cogmer left on a machine, either an identity made before passkeys from
a recovery phrase of 18 words or the data of a cogmer from before identities, such as 0.10.5: it
leaves your identity and your rooms as they are, shares nothing, and `/cogmer:self-status` and the
start of each session say so. Run the backup script you were sent, which moves that data into a
`cogmer-backup-<time>` folder in your home folder, writes each room's prompts and answers there as
a Markdown file, and removes this plugin; then install cogmer again, as a new user, with a new
passkey identity and no rooms. A second machine is added with your passkey: on the new machine, the
page asks for it, your passkey signs where that machine runs, and one of your machines that is on adds it. If none
of your machines answers, as after you lose every one, the page offers to go on without them: the
new machine asks again for the name colleagues will see, finds your other machines in the copy
`id.cogmer.ai` keeps, and takes your colleagues and rooms from the first of them that answers later. Colleagues who
verified you once see your turns from every one of your machines, each with the machine's name.

## Sessions in the cloud

A session in the cloud, such as Claude Code on the web or a Cowork session, speaks as you once you
approve it with your passkey. There, `/cogmer:start`, `/cogmer:room-create` or `/cogmer:room-join`
prints a link; open it and approve the session with one tap, once for the session and the room its
command creates or joins. Nothing is pasted or uploaded into the session, and no secret of yours is
placed there.

The session's daemon makes a key of its own, which your passkey certifies for three days, and
fetches your colleagues, rooms and machines from one of your machines every few minutes, which
renew the approval while it runs, for up to 30 days. A session none of them renews for three days
pauses its sharing until one does or you approve it again. The room view says how old the lists the
session holds are, and the session never makes an identity of its own.

## Invitations by link

An invitation link and its reply are how you and a colleague verify each other: each of you
confirms the link the other sent, in a chat or email you share. One tap of your passkey makes each invitation link,
and the page of your colleague's reply adds them only to the room that tap named. On the page a link
opens at `cogmer.ai`, your passkey signs the link and a challenge from one of your machines this
browser has signed for, which the page reaches through the relay, sealed to that machine's key;
the machine says what to ask before you tap. Your tap on that page is the only thing that
confirms a link. `room-join` given an invitation link, and `peer-pair` given a reply link, open
the link's page at your own domain in your browser, or print its address in a cloud session, and
confirm nothing. On a computer, `room-join` given an invitation link also records that the session
you sent it in asks to join that room, which it does at your first message there after your
colleague lets you in; a session you close first joins nothing, and one that has been in another
room joins none. Each machine keeps the invitations it made for 30 days,
and a reply is confirmed on the machine that made its invitation. Your passkey confirms each
link on its page, never the model, because the model reads room content from peers that may not
be verified. `peer-list` says which colleagues links verified, so that if a chat account of yours
is ever taken over you can find them, forget them, and invite them again over a channel you
trust. A link never takes a new key for a colleague you have: forget the old one with
`peer-forget` and invite them again.

## Nothing is exchanged with a peer nobody you trust verified

Admitting a peer to a room says that its key may enter. Verifying the peer, by an
invitation link and its reply, says that the key is your colleague's. A key substituted in
transit passes every check except that confirmation, so a room exchanges turns only with
colleagues you verified, and with colleagues joined to someone you verified by a chain of
people in the room who verified each other. Such a colleague is shown by the name the colleague
who verified them gave them, with how they came in, such as "Ben, let in by Tara". A colleague
nobody you trust verified is held back: the room's page names them, and `room-status` marks them as
unverified with their turns held back.

## Where the hooks look for the binary

The plugin carries the program for each platform, compressed, in its `builds/` folder, and the
session-start hook and the commands unpack the one for this machine into `~/.cogmer/bin/cogmer`
(under `$COGMER_HOME` instead, if that is set) when the program there is older than the plugin,
or missing. `~/.cogmer/install.log` records each unpacking, and why one failed.

The hooks run a `cogmer` binary, and look for it in this order: `$COGMER_BIN`, then
`~/.cogmer/bin/cogmer`, then the plugin's own `bin/`, then `PATH`. While `$COGMER_BIN` names a
program, nothing is unpacked. If none is found, the prompt and response hooks exit without
output, and the session carries on as if the plugin were not installed: you lose collaboration,
and nothing else. The session-start hook shows you, and tells the model, why the program could
not be unpacked, so that a session asked why a command does not work answers from the reason.

## What leaves your machine

- Your conversation goes to the colleagues in a room. Each turn reaches their machines and
  their agent sessions, and so their model provider under their account. Their turns reach your
  provider, under yours.
- An image you paste into a prompt goes to the colleagues in the room, with whatever it shows. An image
  over 5 MB is not sent, and a colleague's view says so. Each colleague's machine keeps a copy as a file in
  `~/.cogmer`, and cogmer gives their model the turn's text and not the image.
  A picture attached in a Cowork session is sent with its turn.
- A machine whose operator's configuration file, `/etc/cogmer/config.json`, sets a `retention`
  keeps only that many bytes of each room's newest turns, counting the images they name. It tells the colleagues' machines it
  syncs with how much it keeps, and, for each machine whose turns it deleted, the last turn it
  deleted. With no file, as on a
  computer of your own, your machine keeps every turn and says nothing of it.
- A machine of yours on which no session has joined a room asks only your other machines for the
  room, and asks them for who is in it and an outline of each turn, without the turn's text, so
  that they learn it holds the room only that way. It never asks a colleague's machine for such
  a room, and answers a colleague's machine that asks for it with no turn and a statement that it
  holds none of the room's turns, so that the colleague's machine stops asking it. When it marks
  where a removed machine's turns stop counting in a room none of your machines keeps the turns
  of, it sends that mark to the room's colleagues, and nothing else of the room.
- When a colleague's machine asks yours for a room, your machine's answer says how many of its
  own sessions are in the room and how many of those are paused, and nothing about why or since
  when. The colleague's machine keeps that only in memory, shows "paused" beside your machine while
  it can reach it, and forgets it when it cannot.
- Everything your machine sends carries the record that ties it to you, which your passkey and
  this machine both signed: your identifier, this machine's name and number, and where you said it
  runs. Your own machines also send each other those records of each of your machines, which
  machines each one added, your list of colleagues with their labels and whether you verified
  them, and your list of rooms.
- An invitation your machine sends to an enclave carries the enclave's founding: who created it,
  the random value its identifier was made from and the operators it allows, which the invited
  colleague's machine checks against the room's identifier so that it can tell them, before they
  join, that the room is an enclave. A passkey user's machine also sends the certificate cogmer's
  root signed for their domain, which carries the operator's statement of where it departs from
  cogmer's commitments, so that colleagues of other domains are shown it.
- A cloud session you approve holds its own key. It fetches from your machines your list of
  colleagues with their labels, addresses and whether you verified them, your list of rooms, and
  your machines' names and addresses. It sends your machine the rooms it is in and, for each room
  that is not an enclave, the keys and addresses of the colleagues' machines it syncs with there,
  which go onto your list of rooms, so that your default machine can fetch the room from those
  machines after the session ends. Anything that runs in that session,
  including the model's shell, can read its key and these lists. When you remove one of your
  machines on its page and say the machine is in your hands, it sends your default machine the
  removal and that answer, so that your default machine asks the removed machine to erase its key.
- A passkey identity's cloud session prints a link to a page that `cogmer.ai` serves beside the
  signing page, at `sign.cogmer.ai/sign/cloud.html`. On it you approve the session for the room with your
  passkey, and until you do, neither your colleagues' machines nor your own take part with the
  session there. `cogmer.ai` sees your network address and that you opened the page, and serves its
  script, which chooses what your passkey signs. It does not receive your session's key or the token,
  which are the part of the link after the `#`. The page reaches your session through
  `cogmer.ai`'s relay, which sees your browser's network address as it sees a daemon's, and reads the
  room while the session's daemon is awake. The link alone shows nothing: the page reads the room only
  once your passkey signs you in on that browser, once in each browser. The tap that approves a
  session signs in the browser you approve it in, so the first browser needs no second tap. The browser then keeps a key
  in its storage for `sign.cogmer.ai`, which no script can copy out, and your session keeps the key's
  public half, so later visits from that browser sign in with no tap.
- A colleague who works in a cloud session holds there their list of colleagues, you among them,
  with the label they gave you and the addresses their machines reach yours at. Anything that runs
  in that session, including its model's shell, can read the list.
- A cloud session prints the same link when a command needs your identity, and you
  approve the session there with your passkey, once for the session and the room its command creates or
  joins. The page sends the session your passkey's credential identifier, and the user and machines
  this browser remembers from signing on `cogmer.ai`, and the session asks `id.cogmer.ai`'s copy of
  signed keys which user that credential is and which machines are yours, so `cogmer.ai` sees the
  session's network address and the credential. The browser keeps, in its storage for `cogmer.ai`, your identifier, the credential and
  the keys of the machines your passkey signed for, all of them public. Your machines renew the
  session's approval while it fetches your lists from them, for up to 30 days, and a session none of them
  renews for three days pauses its sharing until one does or you approve it again. The browser also
  keeps there the session's request, with this browser's sign-in to the session, while you make your
  identity elsewhere, and your passkey's answer to it until you return, so that the tap that signs
  for your new identity approves the session and signs this browser in to it too. When you
  choose a hosted machine there, the page sends `account.cogmer.ai` its own address with nothing of
  the session's in it, and your new machine's page sends you back to it.
- When a session's command joins a room by its name and this browser remembers your machines, the session's
  page asks those machines, through `cogmer.ai`'s relay and sealed to each machine's key, whether you
  have a room of that name, naming your passkey's credential and the name, and shows you the room
  before you tap. A machine answers only for your credential, with that one room's identifier. The
  credential is not secret: whoever knows it and one of your machines' keys, such as `cogmer.ai`, can
  ask whether you have a room of a name they guess, and learn its identifier, which admits nobody.
  Each machine answers at most 5 such questions a minute and 20 an hour, and answers one past that as
  it answers a name you have no room of.
- Your passkey signs only on the page at `cogmer.ai`, which cogmer serves. A plugin that an
  organization gives its users names that organization's domain, which serves its own page, copy
  and relay in place of cogmer's for each item below, and its users share rooms with cogmer's. Whoever serves it sees
  your network address each time you sign, and supplies the script that chooses what your passkey
  signs, so you trust it, as you trust an email provider not to send mail as you, not to have your
  passkey sign for a machine of its own, which would speak as you until you removed it on your
  machines page. If cogmer ever loses the name `cogmer.ai`, no passkey made for it can sign again, so you
  could no longer add, rename or remove a machine, though everything signed before still verifies. The
  gain is that nobody, cogmer included, can copy your identity's key.
- Each of your machines sends `id.cogmer.ai` the record your passkey and the machine signed of where
  it runs, with your passkey's credential, when the machine is made and whenever the record changes,
  and a hosted machine also sends the certificates that name it, so that a new machine finds your
  machines from your passkey alone and can go on as yours after you lose every machine, so that the
  passkey page can send you back to a hosted machine's page your passkey was not made on, which it
  checks against that copy, and so that a cloud session you approve from any browser, a phone's
  included, reaches your machines. These are public records: cogmer learns them, which includes each
  of your machines' keys and names and where you said each runs, as its relay sees each machine's key
  when the machine connects. It can withhold them or serve an old copy, which would leave a new
  machine or a session without your machines, but cannot forge them.
- When your daemon makes your identity, it fetches cogmer's certificate of your domain from
  `https://id.cogmer.ai/operator.json`, or from `id.` and your organization's domain under a plugin
  that names it, and makes no identity under a domain cogmer has not certified. It fetches the certificate
  again once a day, with the list of revoked operators from the same place, and sends it to your
  colleagues so that they see your operator's statement of where it departs from cogmer's
  commitments, so whoever serves it sees your network address daily.
- When your daemon makes your identity, it asks cogmer's stamp service, through
  `https://id.cogmer.ai/.cogmer/stamp` or the same path at `id.` and your organization's domain, to stamp it,
  sending your domain and a hash of your identity's identifier and nothing else. Colleagues
  accept your identity only with that stamp. cogmer learns how many identities each domain makes
  and when, and keeps your domain and the hash it stamped so that it can stamp your identity again;
  the stamp is never checked against a date, so it counts for as long as your identity
  does, unless cogmer withdraws the key that stamped it, as after that key leaks. Your daemon then
  asks for a new stamp in the same way, by itself, when it starts and after each daily fetch of the
  list below, and is stamped again even if cogmer no longer certifies your domain's operator, as long as your
  domain still passes the request on.
- Your daemon fetches the list of hosting operators and stamp keys that cogmer has revoked from
  `id.cogmer.ai` when it starts and once a day after, so that a machine hosted by an operator cogmer
  has shut out stops reaching you within a day, and with it whether `cogmer.ai` offers hosted
  machines, so that your machines page offers one only when it does. cogmer sees your network address at each fetch and learns nothing
  else; it can hold back a newer list but cannot forge one or make your daemon take an older one.
- When you press "Get a hosted machine" on your machines page, `account.cogmer.ai` makes the machine
  and sends you to the passkey page, where one tap signs that the new machine runs on a computer
  `cogmer.ai` hosts. The passkey page sends that signature, your identifier, your passkey's
  credential and the keys of the machines your browser remembers back to `account.cogmer.ai`, which
  keeps your identifier and credential with your email address and passes the rest to your new
  machine's page, which has one of your machines that is on add the new one. While `cogmer.ai` has
  paused new hosted machines, the button reads "Join the waitlist for a hosted machine", and the
  invitation emailed when your turn comes opens the same steps. Until you tap the link
  emailed to that address, your hosted machine holds no images, and 14 days after it was made it
  stops sharing until you do.
- On your own computer and in a cloud session, your daemon fetches the newest release's version from
  `id.` and your domain, such as `https://id.cogmer.ai/release.json`, when it starts and every six
  hours after, so that `/cogmer:self-status` and the page can tell you when your plugin is older. Your
  domain sees the network address of your computer or of the session's sandbox at each fetch and
  learns nothing else. A machine cogmer hosts for you fetches it too, and shows it nowhere.
- cogmer's root key, which signs that list and the certificate of each hosting operator, is a key
  in cogmer's AWS account, with a security key cogmer keeps offline as its backup. cogmer's
  maintainer is that account's only administrator, the key signs only for a role that needs the
  maintainer's second factor, and no server cogmer runs can sign with it. AWS, anyone who becomes
  an administrator of that account, or anyone who holds the security key and its PIN could sign a
  list or certify an operator, and your daemon would then show a machine as hosted by that
  operator. The gain is yours: cogmer can sign the revocation of an operator within minutes, from
  any computer, with a second factor, where a key kept in a safe could sign it only when someone
  could reach the safe, so your daemon, which fetches the list of revoked operators once a day,
  stops trusting a revoked operator sooner. cogmer can also still revoke an operator, and certify
  operators, after losing either key, since an AWS account fails by lockout or suspension and a
  security key by loss.
- Before your daemon sends a turn or an invitation to a machine that an
  operator hosts, it sends an empty request naming that machine to the operator's wake host,
  `wake.cogmer.ai` for cogmer, so that a hosted machine stopped while nobody needs it starts. The
  operator sees your network address, when you did so, and which hosted machine you reached, and
  nothing of what you send it. For a machine an operator of another service hosts, your daemon sends
  the request to cogmer's relay, which passes it to that service's relay and on to its wake host, so
  that operator is told which service's relay passed it on, in place of your address, and cogmer's relay sees which machine you
  woke. Your daemon's polls never send a wake request.
- If you have a hosted machine, its page at your address under `cogmer.ai` reaches the machine, the
  relay, the wake host and the account service through that address alone, which the server in
  front of hosted machines passes on. It reaches the machine through that server or through cogmer's relay, encrypted to the machine's key, and
  each browser you sign in on with your passkey keeps a key of its own, which your machine accepts
  until it goes unused for 30 days. The server and the relay see when the page connects and how
  many bytes pass. `wake.cogmer.ai` receives a request naming your page's address, from your
  browser's network address, before each request you make on the page. When your page has made
  your identity on a new hosted machine, it sends `account.cogmer.ai` the code from your sign-up,
  the record your passkey signed of where your machine runs and your passkey's identifier, from your
  browser's network address, so that cogmer certifies the machine as one it hosts for you. When you
  finish setting up a machine from its page, the page sends the same record and identifier to `account.cogmer.ai` with
  your passkey's signature over a challenge from it.
- cogmer's relay, at `relay.cogmer.ai`, connects this machine to every other machine it reaches,
  wherever each one is, and carries what passes between them. The one exception is a hosted machine
  under your service's domain, which your daemon dials at its public name first and through the
  relay only when that does not connect within a second or the connection fails before it is encrypted. The conversation is encrypted between the two
  machines, and between a machine and a page that reads a room, so the relay cannot read it. The
  page on this computer reads a room only another of your machines holds through the relay, by way
  of the daemon, which passes on what is encrypted and cannot read it. The daemon holds a connection to the relay for as long as it runs, so the relay sees this machine's
  key and network address whenever the daemon is up. For each connection made through it, the
  relay sees the network address it comes from, the key it reaches, whether it is a page or a
  machine, when and for how long, and how many bytes pass each way. It does not see who is
  connecting, or any room, name or turn. A colleague whose identity belongs to another service is
  reached through cogmer's relay, which passes the connection on to that service's relay only when
  cogmer's root certifies that service now. cogmer's relay then also sees which service it passes the
  connection to, and that service's relay sees the connection come from cogmer's relay, not from your
  network address. A service cogmer's root no longer certifies, and any service while cogmer's relay
  holds no current certificate of its own from cogmer, is reached at its own relay, which then sees
  your network address as cogmer's relay does. cogmer's relay keeps no log of connections, which you
  cannot check from this plugin, since the relay runs on cogmer's server.

## Updating

Manage plugin updates through the host where you installed cogmer. The marketplace
commands and desktop controls below apply to Claude Code. In Codex in a terminal, run
`codex plugin marketplace upgrade blue-rocket`, which brings cogmer's newest release from its
marketplace. If you installed cogmer in the Codex that the ChatGPT or Codex app carries, run the
start page's install line again in Terminal.

Releases are published only to the marketplace `Blue-Rocket/cogmer-plugin`. If you added
cogmer's source repository, `Blue-Rocket/cogmer`, as a marketplace, remove that marketplace and
add `Blue-Rocket/cogmer-plugin` in its place, in each host and on claude.ai: a copy installed from
the source repository carries no program and receives no release.

Claude Code learns that a new version exists only when it refreshes its copy of the
`blue-rocket` marketplace, and for a marketplace from outside Anthropic it does that
on its own only once auto-update is on. Until then, the plugin's update button stays
grayed out.

In the Claude Code desktop app, open Manage plugins, choose Manage marketplaces from the menu on
the Add button at the top right, and choose Check for updates from the `blue-rocket`
marketplace's menu. Then update cogmer from Manage plugins. In a terminal, the same
two steps are `claude plugin marketplace update blue-rocket` and
`claude plugin update cogmer@blue-rocket`. Asking Claude in a session to update the
cogmer plugin also works, because it can run those two commands, provided `claude`
is installed as a command on the machine.

If you installed cogmer with the start page's button in Claude's desktop app, cogmer is in the
folder `~/.cogmer-plugin`, which Claude Code adds as the `blue-rocket` marketplace and loads cogmer
from, so leave that folder where it is. A new release reaches it only when the folder is replaced.
When your plugin is older than the newest release, `/cogmer:self-status` says so, and this computer's
cogmer page gives an "Update cogmer" button. The button opens a new session in the app's Code tab
with a prompt, unsent, whose one command downloads the newest release into the folder and updates
cogmer from it. A session started after that runs the new release.

`/cogmer:self-status` speaks of the copy of cogmer that ran it, and gives the one way to update that
copy. This computer's cogmer page names each host's copy that is older than the newest release, with
its version and its one way.

To have new versions arrive by themselves, turn on auto-update for the marketplace.
The Claude Code desktop app has no switch for it. In a terminal, run `claude`, then `/plugin`,
open the Marketplaces tab, select `blue-rocket` and turn on auto-update. This is done
once on each machine.

Every Cowork session, on your computer or in the cloud, uses the copy of cogmer on your Claude account, which
does not always follow a release by itself. `/cogmer:self-status` in a cloud session, and the session's
page, say when that copy is older than the newest release. On claude.ai under Settings,
Customize, Plugins, open Manage marketplaces and choose Check for updates on cogmer's
marketplace. Cogmer's page there then shows the version a cloud session will run.

A cloud session's sandbox reaches only the domains your account or organization allows, and cogmer needs
`*.cogmer.ai` among them, one entry for every name cogmer's daemon reaches there, colleagues on
other services cogmer certifies included, whom it reaches through cogmer's relay. When the sandbox
refuses one of those names, `/cogmer:self-status` in the session, and the session's page with a button that
copies it, give a message to send an owner of your organization, naming the entry and where it goes.
On a Pro or Max plan you add the entry yourself, to your account's allowed domains in Cowork's network
settings.

cogmer has no Cowork bridge. If you set one up with `/cogmer:self-cowork`, remove the `cogmer` entry
under `mcpServers` in Claude Desktop's configuration file and the cogmer plugin you uploaded in Cowork,
since a Cowork session now uses the copy on your Claude account and the uploaded plugin's hooks call a
bridge that cogmer does not have.

The next session after an update unpacks the new program and replaces the daemon that is
running, so there is nothing to stop or restart.

If cogmer is installed in two places on one machine, such as with the terminal commands above and from the
desktop app's Plugins page, the newer plugin's program stays whichever one starts a session, and
`/cogmer:self-status` says when a plugin is older than the program. Keep one copy, and remove the older one
if the status says so.
