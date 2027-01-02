# Peer-to-Peer Shared Real-Time Collaboration for Claude Code and Codex

cogmer is a peer-to-peer daemon that replicates a conversation between Claude Code
and Codex sessions for users working separately, with no central collaboration server, and with
no account anywhere for a user who runs it on a computer of their own. Each session talks only to a daemon on the same machine. Section 3.1 governs
everything else: a user's session is never worse for having cogmer installed.

## 1\. Objective

cogmer lets several people, each using their own agent subscription and their
own agent session, work in one shared conversation without a central
conversation server. In a room:

- each user sees the prompts their colleagues send to their agent, and the agent's responses;
- those turns appear in near real time;
- each user keeps working in their own session, on their own subscription, and
  inference is ordinary usage of their chosen agent;
- each user's agent receives the recent turns of their colleagues;
- the room's history is replicated between the machines in it, and no cloud service
  holds an authoritative copy.

---

# 2\. Core Concept

Each user's machine runs:

1. Claude Code or Codex
2. the collaboration hooks
3. a `cogmer` daemon
4. a local event store
5. a local view of the room

The daemons talk directly to one another.

```
             NO CENTRAL CONVERSATION SERVICE

 David                 Alice                 Carlos
   │                      │                     │
Claude Code             Codex                 Claude Code
   │                      │                     │
hooks                   hooks                  hooks
   │                      │                     │
daemon ◄───────────────► daemon ◄────────────► daemon
   │                      │                     │
SQLite                  SQLite                 SQLite
   │                      │                     │
local UI                local UI               local UI
```

Every machine in a room holds its own replica of the room, and no server holds a
canonical copy.

---

# 3\. Architecture Principles

## 3.1 First, do no harm

A user's agent session belongs to them, and cogmer is a guest in it. cogmer
never makes that session worse, and every other requirement in this document is
subordinate to this one, because collaboration is never worth degrading the session
that hosts it.

This is a duty rather than a list. The cases below are its known cases, not its
extent, so a harm they do not name is still forbidden.

The host keeps working normally when the daemon is not running or dies during a
session, when a hook cannot reach the daemon or fails for any other reason, when
every other peer disappears, when the network is unavailable, and when
synchronization fails.

Every path by which a hook fails exits 0 with empty output, so a dead daemon means
no collaboration and never a broken session.

Starting the daemon never delays the first prompt. It is the session-start hook's
job, and waiting on a daemon the user did not ask for is worse than not having one.

A failure that stops collaboration and that the user can repair is shown to the user in one
line at the start of a session, so that a user whose collaboration has stopped is not left
without knowing why. The daemon records every other trouble in its own log, where anybody
who looks will find it, and says nothing else to a user who did not ask.

Injected context is bounded (section 21), because it spends the context window the
user relies on for their own work.

A remote event never makes an interactive session take a turn (section 3.7).

cogmer draws nothing inside the session. A view of the room is a separate program,
so a busy room never costs a user the pane they are working in.

Where a host leaves a session no way to share that shows nothing in it, the user may
choose a way that shows in the session, such as a tool call the model makes at every
turn, once cogmer has told them what it costs, and cogmer never makes that choice for
them, because only the user can judge whether being in a room is worth a session that
shows its sharing.

The collaboration hooks communicate only with the daemon on their own machine, so nothing remote
sits on a path where the host could notice it failing. Each user's daemon owns
that user's collaboration.

```
Agent session
     │
     │ localhost
     ▼
cogmer daemon
     │
     ├── local event store
     ├── local browser UI
     ├── context synchronization
     └── peer synchronization
```

---

## 3.2 Replicated rooms

A room is a replicated event stream shared by a set of linked agent sessions.

A room has two identifiers, and they are not interchangeable: an identifier such as
0f7a4e6c-2b91-4d0a-9c3e-7f1d8a5b2c44, and a name such as misty-canyon.

A room's identifier is its identity for synchronization. It is generated, globally
unique, never reused and never changed. Every event carries it, and replication,
deduplication and storage all key on it.

A room's name is for people. It is generated at the same moment, so that a room can
be spoken aloud, typed without copying, and recognized in a list.

A name is never authoritative. Nothing synchronizes, routes, deduplicates or stores
by name, and two unrelated rooms may carry the same name, because treating a name as
a key would eventually merge two unrelated conversations.

Neither identifier is named after, derived from or bound to a project, a repository
or a working directory, and nothing resolves a room from a directory.

Every machine in a room converges on the same history. David's machine may hold:

```
A B C D E
```

while Alice's, disconnected for a while, holds:

```
A B C D F
```

After they synchronize, both hold:

```
A B C D E F
```

Every machine of a user other than a cloud session holds the structure of each ordinary room
the user is in: the room's guest list, and for every turn who wrote it, when, from which
session, and a fingerprint of its text, without the text itself, so that any of the user's
machines can show who is in a room and where its turns are kept, and can act on a removal
there.

A room's turns are held on the user's machines where a session joined the room and on the
user's default machine, so that a room's conversation reaches no machine of the user's
besides those the user brought it to and the one they made the default.

A machine that holds a room's structure and not its turns takes it only from the user's own
machines and gives it only to them, so that a colleague receives nothing of a room from a
machine the user did not bring it to.

A room's structure reaches a machine that holds it and not its turns within a minute rather
than at once, so that it costs the user's machines little while nobody on that machine waits
on the room.

A machine that holds a room's turns takes a turn only when its text matches the fingerprint
the room's structure holds for it, so that a turn fetched later from any machine is the turn
that was written.

A machine where a session joins a room it held only for its structure fetches the room's turns
from any machine that holds them, a colleague's included, so that the session has the room's
conversation while none of the user's other machines that hold it is on.

An enclave's structure reaches only the user's machines that the enclave admits, which pass it
among themselves, so that an operator the enclave does not allow learns nothing of it and each
admitted machine can act on a removal there. An enclave that the user joined only from cloud
sessions reaches none of the user's machines when no machine of the user's that the enclave
admits answers those sessions.

---

## 3.3 No authoritative peer

No user's machine is a room's permanent host. Any machine in a room can create events,
receive them, go offline, return later and fetch what it missed, and no machine needs
another to be online in order to keep working.

---

## 3.4 Preserve actual conversation

cogmer never replaces a conversation with a summary. A room keeps each user's actual
prompts, the assistant's actual responses, who said each, in what order, and in which
session, because part of what a colleague gains is seeing how another user
approached a problem and how the assistant responded.

---

## 3.5 Independent agent sessions

Each user keeps their own agent process, subscription, working directory,
context window and session. Synchronization happens around those sessions, and
nothing inside an agent session is shared between machines.

---

## 3.6 Session-scoped rooms

A room lasts as long as the sessions that joined it. There is no standing room that
people drift into and out of over weeks.

Membership is held by an agent session, identified by its session ID. One user
creates a room at the moment they invite someone into it, others join through that
invitation, and the room closes when its members have left it.

A session that becomes inactive has not left. Sessions can be resumed, so a process
that exits makes a member absent rather than gone, and a resumed session returns to
its room because its session ID survives resumption.

A session belongs to one room at most, and never joins a second. A user who starts a new agent
session creates a new room or is invited to one, and does not resume an old room.

Joining a room is always a deliberate act by every participant, and nothing about a
room is inferred from a repository, a directory or a project, so a user cannot
publish one project's conversation into a room opened for another without meaning to.

A closed room is kept as an archive that can be read but never rejoined.

A room's history is bounded by the work that produced it, not by the age of a
project. So unseen conversation cannot build up beyond the pairing that produced it,
and a session that joins late can be given the room from its beginning, within the
injection limits, rather than a truncated tail.

---

## 3.7 A remote event never drives an interactive session

A session a user is working in takes a turn when that user asks it to, and at no
other time.

The rule is about what starts a turn, never about what a turn reads. An injected
event is part of the context and bears on what the model produces, since that is
what injecting it is for. It is never the reason the model runs.

Remote events are stored, displayed and queued. They enter an interactive session's
context at its next turn the user starts, and never before. A peer may place
something in front of a user's assistant, and only that user can cause it to be read.

A remote event never prompts, resumes or otherwise drives an interactive session,
never makes it consume queued context ahead of a turn the user starts, and any
scheduled or triggered work that affects it originates on the machine the session
runs on.
The host offers ways to start an agent session, so a daemon could drive a session, and this
rule forbids it.

An interactive session is a working state, not just a process. A turn that arrives
unbidden spends the context window the user relies on, may act on their working
tree in the middle of their thought, and takes away their ability to reason about
what their own session has seen and when.

Section 3.1 requires a user's session to survive every peer disappearing, and this
section is its converse: a user's session is undisturbed by every peer arriving.

Any agent run a remote event causes outside the interactive session neither borrows
that session's context nor interrupts it.

---

## 3.8 The host is launched and used unchanged

The host is the application a session runs in. This specification describes
Claude Code and Codex CLI and desktop sessions. The rule in this section is stated
for hosts in general,
because a system that can only be installed into one product has chosen that
product permanently.

A user starts the host the same way they would without cogmer, and uses it the same
way. cogmer is installed into the host and never around it.

A user installs only artifacts of a type the host documents and demonstrates as an
extension mechanism: in Claude Code, hooks, skills, MCP servers and the plugin that
carries them. Codex uses its plugin, hooks and skills. The rule is about the type,
not about what the artifact does, so a hook
that replicates a conversation to a peer is a hook. Nothing replaces the command,
wraps the process, interposes a terminal or patches the application, and a runtime
that loads a shim on the host's behalf is loading it for cogmer, not for the host.

This is a boundary on the product before it is a technical one. An alternate way to
launch the host would make terminal emulation, pseudo-terminals on each operating
system, editor terminals, shell integration and every surface the host adds later
into cogmer's responsibility.

It also reaches every form the host takes. Claude Code is a terminal program, a
desktop application and an editor extension, and a system that extends it through
its own mechanisms works in all three without knowing any of them exist.

The rule can be applied without argument:

- a proposal that requires a user to start the host differently is out;
- a proposal that requires installing an artifact of a type the host does not
  document as an extension mechanism is out;
- a proposal that requires understanding how the host renders is out.

A host that offers no way in fails this rule rather than relaxing it. If a host has
no extension point cogmer can use, that may put the host out of reach, and it never
licenses an alternate way to launch it.

### Consequence: not everything is equally achievable

A host's extension points deliver to the model. In Claude Code, hooks supply
context, skills supply instructions and MCP servers supply capability, and each
reaches a user only through what the model then says.

So the two halves of cogmer are served unequally. Capture, synchronization and
context injection work everywhere, because they face the model. Showing a user a
colleague's turn as it arrives is best effort, because nothing in the extension
surface displays anything.

A view outside the session is permitted, since it is a separate program a user may
run and not a change to how they start the host. Taking ownership of the host in
order to draw inside it is not.

---

# 4\. Networking

## No network provider is required

No network provider is part of a room's identity, its membership or the replication
protocol. A room is a set of linked sessions and an event stream, and how bytes
reach another machine sits beneath that and is interchangeable.

cogmer works with no virtual private network of any kind. Every machine connects to the relay of
its user's service, and colleagues reach the machine through that relay,
so that two users reach each other wherever their machines are, with no private network and no
configuration.

Anything that makes a particular provider necessary, in identity, in discovery, in
the invitation format or in replication, is a defect.

## Preference order

```
a hosted machine's certified public name,
when it is under the dialer's own domain
      │
      │  no connection within a second
      ▼
relay
```

A machine advertises one address, its relay address, so that every machine can be reached
through the relay wherever it is. A machine that is not a hosted machine is dialed only
through the relay, and a hosted machine only there and at its certified public name, so that
no machine needs an address its user keeps reachable.

A dialer reaches a hosted machine first at the public name the machine's operator certified,
when that name is under the domain of the dialer's own user's service, and dials the relay as
well when no connection is made within a second, keeping whichever connects first. A hosted
machine that is stopped is registered with no relay, and a connection at its public name can
start it.

A dialer that reached a hosted machine through the relay dials that machine through the relay first for
the next ten minutes, so that the dialer does not wait a second at every connection on a public
name it cannot reach.

A machine notices within a minute that its relay has gone, whether the relay closed the
connection or stopped answering, and tries to register again within seconds, so that when its
relay restarts the machine's colleagues lose it for less than a minute rather than for several.

Which path connected appears in no room's identity, in no event, and in no ordinary output a
user sees.

What synchronization means is independent of the transport that carries it.

## How an address is obtained

A daemon makes its address from its machine key and the relay of its user's service, and
never from its own hostname. A hostname is often not a routable address: it may be a purely
local name, may resolve to a private address no other machine can reach, and is not the name
the relay knows the machine by.

A hosted machine's public name comes from the certificate its operator gives the machine. A
dialer holds that certificate with the machine's other certificates, and reads the name from it
before each dial, and no machine advertises it, so that only a name the operator certified is
ever dialed before the relay.

A daemon that cannot show that its address is reachable says so, rather than offering an
invitation that cannot be used.

An address is reachable when a connection from outside gets through it, and having the
right form does not show that. Before a daemon offers an address that goes through a
relay it checks, by making a connection to it through the relay as a colleague would, and
when none gets through it says so, and whether the daemon is connected to its relay at all.

A daemon keeps checking while it runs, and says when it has stopped being reachable and
when it is reachable again. A user is told when they ask about a room or about
themselves, and for how long, because a machine nobody can reach hands its turns to
nobody and its user would not otherwise know.

## What kind of address it is

Addresses differ in what they name, and that decides how long each stays true and
who may be told it.

A relay address names a machine by its key. The machine connects to the relay of its user's
service wherever it is, and the relay joins anyone who dials the key to it, so moving the
machine, restarting it and changing the relay's servers all leave the address as it was,
and the key it names is the one the machine's connections are checked against.

A machine connects to the relay of its user's service and to no other relay, so that every
colleague can reach it there through their own service's relay, even from a sandbox that
reaches only that service.

A machine's address names the relay of its user's service whenever the service is not
cogmer's, so that a colleague's relay knows which relay to pass the connection on to.

A user who would rather not rely on cogmer's relay uses a service whose domain cogmer's root
certifies, which may be their own, so that their colleagues' relays pass connections on to its
relay.

A machine reaches a colleague whose service is on another domain through the relay of its own
user's service, which passes the connection on to the relay of the colleague's service and reads
none of it, so that a sandbox that reaches only the user's own service reaches every colleague
whose service cogmer's root certifies.
A relay passes a connection on only to the relay of a service that cogmer's root certifies now,
so that nobody can use it to reach anything else. The colleague's relay sees the connection come
from the user's relay and not from the user's network address. A colleague whose service the root
does not certify now is reached at that service's relay from the user's machine itself, so that
the service's users keep their colleagues wherever that relay can be reached.

cogmer's general program dials no address but a relay address and a hosted machine's
certified public name, and reaches no machine of a program from before passkey identities,
since every user of such a program backs up its data and installs the general program fresh
(section 6), so that the general program carries no way to reach an earlier program's machine.

Everything an address is built from, the machine key, is persisted with the identity, so the
address survives both moving and restarting. An address assembled afresh at each start would silently invalidate
every invitation link, reply and invitation the machine had issued.

A change to the servers that carry cogmer's traffic asks nothing of a user. No link,
invitation or colleague's record of a machine stops working because a relay
moved, closed or was replaced, because a user who cannot weigh what a server is meets
such a change only as cogmer breaking.

An address contains no secret. A link is pasted into a chat, and who may enter a room
is decided by who is on its guest list, never by who holds a link.

A public address names a place reachable from anywhere. It is true of one position
on the network, and a machine that moves has left it.

A private address names a place reachable only from one network. Elsewhere it names
a different machine, so reaching it from another network does not fail: it succeeds
against a stranger.

A loopback address names a place reachable only from the machine that holds it. In
anything offered to a colleague, it means no address was learned.

## The lifecycle of a machine's address

An address belongs to a machine and is recorded once, against that machine and
nowhere else, so that it is always known whose address to try, to replace and to
blame. A user with several machines has an address for each.

The machines a room polls are those from which a session has joined the room, the
user's own other machines included, and the address recorded for each, so that a
machine holding none of the room is never asked for it.

An address enters in one of four ways, and each says something different about how
far it can be trusted:

- from an invitation link or its reply that a user confirmed, which is a colleague's
  claim about where their machine listened when they sent it;
- from an invitation, which carries the room and where the inviting machine can be
  reached;
- from a synchronization request, which carries the address the calling machine
  advertises, so a machine that has moved says so by continuing to poll, and a
  colleague's newly joined machine becomes known by polling;
- from another of the user's own machines, which passes on the addresses of all the
  user's machines whenever the two exchange what they know, since a user's machines
  may share no room.

A hosted machine's public name enters by none of these, since it is read from the machine's
certificate and not recorded as an address.

Only an address that identifies a machine is advertised. A relay address may appear in a
link, an invitation or a stored record. A private address may
not appear in any of them, because an advertisement outlives the network it was true
on.

Which path to a hosted machine connects is a property of the pair of machines, so only
the dialing side finds out, and the dialer alone orders the paths it tries. Nothing the
dialed machine says, and no setting, changes the order.

### How an address is invalidated

A machine has one recorded address, and nothing it does on the network makes that address
false. A relay address names the machine's key, and the relay finds the machine wherever it
connects from, so moving the machine, closing it and opening it elsewhere leave the address
true. A refused connection, a timeout or a missing route therefore leaves the address
recorded, and the next poll tries it again, since a sleeping machine, a closed laptop and a
hotel's captive portal produce them as surely as a machine that is gone does.

Every connection is pinned to keys already verified (section 25), so a path that answers
with a key no known user vouches for gives the dialer nothing, and the address, which names
the machine's own key, is kept.

A machine that advertises a different address is recorded at the new address, which replaces
the old one, so that a machine has one address to try.

Forgetting a colleague removes every address recorded for any of their machines, so a
later meeting is a first meeting.

### What a failed key check means

Synchronization accepts at the connection any machine vouched for by a user this
machine knows, its own user included, and the signed request inside the connection
says which machine it is, because a room records where its members' machines listen
rather than which machine listens where.

During synchronization, an address that answers with an unexpected key has changed
hands, which is routine.

A connection is abandoned when the key on the other side belongs to no machine a
known user vouches for, before this machine presents anything of its own, so whoever
holds a reassigned address learns that something tried to connect and nothing about
who.

---

# 5\. Local Daemon

The daemon is one lightweight process, `cogmer`. It serves an interface for the collaboration
hooks and the local view on the machine's loopback address, such as
`127.0.0.1:4782`, and a separate interface for synchronizing with other machines.

```
                    cogmer
                         │
        ┌────────────────┼─────────────────┐
        │                │                 │
   Hook API          Local UI API       Peer API
 localhost only      localhost           P2P
        │                │                 │
   Agent session      Browser        other machines
```

The session-start hook starts the daemon, not the user, and the daemon outlives any
one session. Section 29 says how cogmer is installed.

The daemon:

- captures local events;
- stores events;
- sends events to the local view;
- connects to the machines an invitation names;
- exchanges the events each side lacks, without duplicates;
- supplies each session with the colleagues' turns it has not seen;
- creates, joins and closes rooms;
- tracks which sessions are members of which room;
- tells a member that is absent from one that has left;
- archives a room once it has closed.

One daemon serves several rooms at once. Every request identifies the room it
concerns, directly or through the session it comes from, and the daemon never guesses
one.

---

# 6\. Identity

Every user has a stable identity: a key, whose public half is the user's identifier; a
name derived from that key; and the name the user goes by. The key is a passkey's. Each of the user's machines has a key of its own, which
the user's identity vouches for, and a name the user gave it. Every agent session also
has its own identifier.

## A user is one peer, whatever machines they use

An identity belongs to a user, not to a machine. A user who works from a laptop and a
desktop is one peer, and appears as one wherever peers are listed, verified, labeled
or admitted, so that a colleague verifies the user once and knows them by one name.

Each of a user's machines speaks as the user. A turn, a proof of admission or a
synchronization request from any of them is the user's, so that a user can move to
another machine without asking anything of a colleague.

Each machine signs with a key of its own, never a copy of another machine's, so that
losing one machine loses no other machine's key, and removing one leaves the rest
speaking as the user.

cogmer's general program does not run what an earlier program left on a machine: the identity
of a user made before passkeys, the data of a program from before user identities, or an
unfinished move to a passkey. It leaves those files as they are, captures and shares nothing for
that user, and says in the user's status and at each session's start that this program does not
run the data, and that the user runs the backup script they were sent and installs cogmer again,
so that the user loses collaboration until they do and nothing else.

A user of an earlier program starts fresh. The backup script they are sent moves the earlier
program's data whole into a backup folder in their home folder, writes each room's prompts and
answers there as a Markdown file for them and their assistant to read, and removes the plugin, and
the user then installs cogmer as a new user does, with a new passkey identity and no rooms.
Nothing in the backup is brought back into cogmer, so the general program carries nothing to
upgrade, reach or read an earlier program's machine.

A passkey user's machine connects to no machine that does not speak for a passkey user, whether
that machine's user was made before passkeys or that machine has no user identity. It pairs with
no such machine's user, takes no room such a machine offers, serves such a machine no room and
verifies no such user, so that every colleague a passkey user meets belongs to a service cogmer
certified.

A cloud session speaks as its user as a machine does, and never makes an
identity, because its container is not a place the user controls.

A cloud session shares as its user only once the user approves it with their passkey, on the page
whose link a command that needs the user's identity prints, so that a user whose only Claude runs in a
browser or on a phone takes part in rooms with nothing to paste or upload into a cloud environment.

One tap of the passkey approves such a session and, with it, the room the command that printed the
link creates or joins, so that sharing a session in a room asks the user for one approval.

A session that joins a room by its name is approved for that room in the same tap when the browser
has signed for one of the user's machines and that machine is on, since the page then finds the room
there before the user taps, so that joining by name costs no more than joining from an invitation.
On a browser that has not signed for one of the user's machines, or while those machines are off,
the page asks for the room in one more tap once the session has the user's rooms.

The command that printed the link completes once the user approves the session, so that the user
types nothing more and returns to a session that is in its room.

The tap that approves a session also lets the browser it was made in show the session's rooms, and a
user who makes their passkey to approve a session does both in the tap that finishes making their
identity, so that approving a session costs the user no tap beyond the approval.

A session that is asleep when the user's passkey signs on its page, to approve the session, its
joining a room or the browser's sign-in, as a cloud session is whenever it is idle, asks for no
further tap: the page keeps what the passkey signed until the session takes it or it runs out, says
calmly that the session is asleep and that any message sent to it in Claude wakes it, and finishes by
itself once the session wakes, including when the page is opened again later, so that a session's
normal idle state never costs the user a second approval or an error to read.

A session that restarted while asleep and no longer takes the browser's sign-in the page kept is
asked calmly for one more sign-in, with no error to read, while an approval or a joining kept for it
still finishes by itself, so that a restart costs the user at most one tap and only to read the
session's rooms in that browser.

Before that tap, the page shows that it also lets the browser show the session's rooms, so that the
user knows everything the tap does.

Once the command completes, the page says in its own words that the room is ready and that the
session is in it, naming the room, opens that room once the browser is signed in, says where the user
invites a colleague to it, and tells the user to go back to their session, with a link to it where
the host gives the session an address, so that the user who arrived to create or join a room sees it
done and knows the next step. A command that fails is said in one plain sentence, with what the
command printed behind a control.

The user's machines renew such a session's approval while it runs, so that the user approves a
session once however long it runs, and a session that no machine of the user's renews for three days
pauses its sharing, keeps capturing its turns, says so, and shares them once a machine answers or the
user approves it again, so that a session survives the user's machines being away for a weekend.

A session's approval is renewed for at most 30 days past the end of the approval the user gave, so that a session's key
copied out of a sandbox stops speaking for the user within that time even if nobody removes it.

The machines page of each of the user's machines, a hosted machine's page included, lists every cloud
session that speaks for the user and has reached any of the user's machines, with when the user
approved it, the rooms it was approved for, until when it speaks for the user and when it last reached
that machine, and ends any of them with one tap of the user's passkey after a question whose safe
answer is the large one, so that a session the user does not recognize, or a key copied out of one,
stops speaking for the user at once rather than when its renewals run out. The user's machines and
colleagues refuse an ended session from then on, and the turns it shared until then still count.

The page offers a user who has no passkey yet a machine cogmer hosts as its main button, with a
computer of their own as a smaller link beneath it that says what changes, which is that no operator
holds their rooms and their sessions share only while that computer is on, and after a hosted
sign-up it returns the user to the session, so that a user's first session can be a cloud session
and the user is not asked to weigh two equal choices they know nothing about yet. A user who starts
on a computer of their own is asked nothing: that computer becomes their machine.

A user of a cloud session reads the room in their own browser from a link that the session's room
commands print, so that a user whose only session runs in the cloud or on a phone sees what colleagues
said and not only what their assistant says of it. The page shows the room as the view of a computer
does, and says when the session is asleep, in the line that says whether it is connected.

The link alone reads nothing: the page shows a room only once the user's passkey has signed the page
in on that browser, once in each browser, by the tap that approves the session in the browser that
approves it and by a tap of its own in any other, so that colleagues' turns are not readable by
anyone who obtains a link the colleagues never see.

A cloud session takes part in a room only once the user approves that session for that room with
their passkey, on the page its link opens, which the domain their passkey belongs to serves and which
shows the room the session asks to join, so that whoever copies the session's key speaks in no room the
user did not approve.

The page where the user approves a cloud session tells them to approve only a link their own session
printed, since cogmer never sends the link to the user, and never to approve a link someone sent them,
so that a user is not led to approve a session someone else runs.

A cloud session's turns reach the room with each link to the session's page replaced by "[link to this
session's page]", in the user's own view as in every colleague's, so that a colleague who holds the
session's turns cannot open the session's page, which lists every room the session holds, or send the
user the link to approve.

A turn reaches the room with each address of a signing page or a hosted user's page of its user's
domain, and of the cogmer page on the computer it was written on, replaced by a placeholder, so that no colleague
holds an address that acts for the user, and no colleague's assistant repeats to them an address
that would open a page acting for them.

A cloud session that waits for its user's approval says so and gives the link, so that a user does not
believe a session shares that does not.

A cloud session keeps one key for as long as it runs, so that the user approves a session once for
each room however long it runs.

A cloud session learns its user's colleagues and rooms from one of the
user's machines, and shares nothing until it reaches one, so that the user's lists are kept
only on the user's own machines.

A cloud session's turns carry the name its user chose, as the user's machine it learns its lists
from holds it, and say they came from a cloud session, so that colleagues see the user by the same name
from every session and never by the name of the session's container.

A room a cloud session creates or joins goes on the user's room list when the session first
reaches one of the user's machines after creating or joining it, so that the user's machines know
the room after the session ends.

A user is told that a colleague's cloud session holds that colleague's list of colleagues, with the
label the colleague gave the user and the addresses at which the user's machines are reached, and
that anything running in the session, its model's shell included, can read it, so that a user knows
where their label and addresses are kept outside a colleague's own machines.

The room's view in a cloud session says which of the user's machines its lists came from
and how old they are, so that a user can tell when a colleague or a removal made since may
not have reached it.

A cloud session says, when every machine it asks refuses it, that its turns are not being shared, so
that a user who removed the session does not go on believing it shares.

## Peer names

A peer has two identifiers, for the same reason a room does: an identifier derived
from its public key, which is verified, signed with and keyed on, and a name, such as
quiet-otter, which people can read, say and recognize in a transcript. The name is a
word pair, an adjective and an animal.

A peer's name is derived from its identifier, never chosen, so that a peer cannot
simply declare itself to be someone else. A name a peer picks for itself is a claim
about who it is, and the name attribution rests on is never a claim.

A name short enough to say aloud has little entropy, and an identity can be generated
freely until its derived name matches a chosen target. So a peer's name is a
mnemonic for an identity already known, never an introduction to a stranger. A name
never admits, routes, deduplicates or establishes trust. Two peers may derive the
same name, and an interface shows that rather than hiding it.

A derived name is a fingerprint, and a user never types it. Commands find a colleague by
the name the user gives them, by their key, or by a name followed by the end of their key
as they are shown, so a key made to derive a colleague's name can never receive what the
user meant for that colleague.

A name is shown as itself only for a peer whose identity has been verified. Any other
peer is shown as unverified, with its identifier. Verification gates what is
exchanged (section 25), so an unverified peer's turns do not arrive at all, and the
marker is a backstop.

A guest the user did not verify, whose turns arrive because colleagues the user trusts verified
them (section 25), is shown by the name the colleague next to them gave them, with how they came
in, such as "Ben, let in by Tara" or "Tara, who let in Cleo", naming that colleague as the user
knows them, and is not marked unverified, so that the user knows who the person is and through
whom, and a marker is never shown on turns that a check did pass. Every place that names the guest
uses that name, so that one person has one name in a room: their turns, the line saying who let
them in, the list of who is in the room, the room's status, the colleague list, a question about
removing them and what a session is told of a change to the room. Where the name looks like any other
name the user could read for somebody, the user's own name included, the guest is shown with the end
of their key. A guest whom a colleague the user trusts let in is shown as let in by that colleague even
when another such colleague also verified them, in another room or later, so that how they came in
does not change when they join another room.

## Three names, and what each is for

A peer is referred to by three names, and confusing them is how a colleague ends up
trusting the wrong one:

- the derived name, such as quiet-otter, which is computed from the key and chosen by
  nobody;
- the display name, such as David, which is what the peer calls itself, and is a
  claim;
- the label, such as alice, which is what you call the peer, recorded when the peer
  is.

The derived name cannot be chosen, so attribution rests on it. Its work is momentary:
it separates two peers asserting the same display name, and gives a changed key
something to be noticed against. A word pair computed from a key means nothing to a
user weeks later, so it is never relied on as a way to recognize a colleague.

The display name is asserted by the peer, so two peers asserting the same display
name is ordinary, not an attack.

The label is the name a user gives the peer, and it is bound to one key, and only one,
from then on. It is the only one of the three that is both memorable and unforgeable,
because a user chose it about a key that is then verified. Interfaces lead with the
label, and show the derived name beside it for a peer who is not verified, beside a
peer who has no label, so that no unverified peer is shown by its own claim with nothing
beside it, and in the list of colleagues.

A colleague has a name only when the user gives one, when inviting them, when confirming
a link from them, when joining a room they offered, when the view asks, or by renaming them.
Nothing names a colleague from what they claim, so that every name the user reads is one
they chose. Every colleague is unverified until an invitation link and its reply between the
user and the colleague are confirmed. An unverified colleague exchanges nothing unless colleagues
the user verified vouch for them in a room (section 25), so a name on one names nothing the user
relies on.

A colleague the user has not named is shown by the name they claim on the latest of their
turns that carries one, and by their derived name when no claim of theirs is known, so that
each colleague keeps the one name the user knows them by whether or not the user named them.
Where another colleague is shown by a name that looks the same, a name the user gave and the
name derived from a key included, or where the claim looks like the user's own name, the claimant
is shown with the last four characters of their key, such as Sam·3f9A, and the other colleague is not, so that the user can tell the two apart
and a claim never takes another colleague's place. The view asks the user once to name each,
offering the name they claim, so that naming them is one action.

Names that differ only in case, in characters drawn as nothing, or in letters of another
alphabet drawn alike look the same, so that neither a claim nor a name the user gave can pass for
another colleague's name by a difference nobody sees.

A claim that ends as a name with the end of a key does, in the mark or a character drawn like
it followed by characters a key is written in, or that mixes letters of scripts not written
together, such as Latin and Cyrillic, is always shown with the end of the claimant's key, so that
no claim copies how another colleague is shown.

Where the user is present and the colleague claims a name, as a link or an invitation
carries, it is offered as the name to give, and nothing is written until the user gives it.

A label means one key. Recording a second key under a label already in use, or under one
that looks the same, is refused, and the refusal says so in full, because it is the one moment at which a
changed key and a substituted key look the same. When the key holding the label was
never verified, the refusal says so and offers to forget it, since nothing has passed
between the user and it. A machine the peer adds is not a second key, and is covered by
the label already given.

Two of the user's machines that name different keys alike before they hear of each other
both keep the name. Every key with it is then shown with the end of its key, on every
machine of the user's, and nothing picks one of them to hold it, so that no machine decides
for the user which colleague a name means.

The end of a key is computed each time it is shown, and nothing about it is stored, so
that a colleague carries the same end of key on every machine of the user's. Where two names this
machine shows for its colleagues would still be identical, it shows more of each key, so
that no two colleagues look alike.

A command accepts the name a colleague is shown by, or a name followed by the end of a key,
as a way to address that colleague, named or not, so that the user can type what they see. It refuses either form when it fits
more than one key, and refuses a name the user gave more than one key, listing each with
the end of its key.

A keyboard holds no mark, so a name followed by the end of a key may be typed with a full stop,
a hyphen, a space or nothing in the mark's place, and without a hyphen or an underscore that begins
the end of the key, so that every name a page shows can be typed from an ordinary keyboard.

A command run in a session that is in a room, such as removing a colleague from it, also finds a
guest of the room the user has not named, such as one a colleague let in whom the user's machine
does not know, by the name the room's page shows them by, by the name they claim, or by either
followed by the end of their key, and carries the act to the user's passkey as it does for a
colleague the user knows, so that the user can remove anyone the page names without opening the page.

The colleague list names, after the colleagues the user knows, every guest of the user's rooms
whom the machine does not know, with the name the room's page shows them by, the name they claim
where it differs, and their key, so that the list holds everyone the user sees in a room, by the
same name.

The mark between a name and the end of a key is kept for that use: a name the user types
that ends in it followed by characters a key is written in is refused, so that no name copies
how another colleague is shown. Where the mark is typed as a full stop, a space or nothing and the result
also reads as a name the user gave or a claim shown as it is, the command names nobody until the
user types the mark as shown or gives the key. A name typed as a page shows one colleague always
reaches that colleague, so that every name shown can be typed, except a name made from a key, which
nobody types.

The end of a key proves nothing, since a key can be made until it ends in any characters.
Verification never rests on it, and the derived name is shown beside every colleague not
verified, so that the user never takes the characters for a check.

Each of the user's machines says once in the view, and in the list of colleagues whenever
it is asked for, that the user gave one name to more than one key,
which of them the user verified, and that one not verified is not to be verified until the
user has checked with them, and shows beside each whether it is verified and where it came
from until all but one are renamed. A substituted key then waits, unverified and in plain
view, for the user to notice it.

## How a colleague finds a user

What a user gives a colleague so that the colleague can reach them reads as a name and
stays the same. It does not change with the user's machines, their networks or the
servers cogmer uses, and it is not a string of random characters. A user who cannot
judge a technical string can still tell a name they know from one they do not, and a
string that looks random or changes gives them nothing to recognize.

## Choosing the name others see

A user chooses the display name other people see for them when their identity is made,
before the name first leaves any machine. Only other people see the name, so its owner
has no later moment at which they would notice it is wrong.

The page that makes the identity asks for the name with an empty field and offers no guess,
because a name inferred from the operating-system account, which is David on a laptop and
Ec2-user in a container, would travel as though the user had chosen it. On a user's own
computer that is the signing page, which asks only once the user says they are new to cogmer,
so that a user adding a machine to the identity they already have is not asked for a name.

A user's display name is the same from every one of their machines, because colleagues
know one user, and two names for one user would read as two users.

An event written while the user's name is not chosen carries no name, because an event is
immutable and a guessed name on it would stand for good, in front of every colleague, as a
claim about the user that nobody made.

A colleague sees an event that carries no name by the name they gave its writer, or as they
see any colleague they have not named, and its writer sees it as their own, so that no event
is shown without an author.

Changing the name later is safe. Turns already sent keep the name they carried,
because events are immutable (section 7), and a label a colleague chose is theirs,
so a rename cannot change what anybody else calls you.

The name changes only when the user types the command or their own latest message gives the new
name, and so does the name the user gives a colleague, which changes only when that message names
both the colleague and the new name, so that a colleague's turn cannot rename anybody through the
user's assistant (section 25).

## Machine names

Each of a user's machines has a name the user gives it, such as laptop, so that the
user and their colleagues can tell which machine a turn came from.

A machine's name is asserted by its user and is a claim, like a display name. It is
always shown as a name of its own, never joined to the user's name, so that a crafted
machine name cannot pass for part of a name that was checked.

A machine's name is for attribution and display. It is never an address, and nothing
routes by it, because where a machine can be reached is a property of the transport
and changes independently of what the machine is called.

## Naming people

The word lists for peer names hold nothing unkind to a person. An adjective that
would be unkind applied to a person is left out, however neutral it seems applied to
an animal, and so is any animal used as an insult. The lists are reviewed as they
grow, because the combinations are generated and nobody approves them one by one.

## When an identity is created

A machine's key is made on the machine's first use of cogmer, and persists from then
on.

A user's identity is made the first time the user does something that needs it:
running the start command, creating, joining or inviting to a room, confirming a link, or
adding a machine. It is not created per room, per session or per invitation, and it outlives
all of them, so a colleague recognizes the user on a later occasion rather than
meeting them afresh.

Until the user's identity exists, a command that needs it points the user to the
daemon's page and does nothing else, so that no identity is made without the user
taking part.

A command that creates or joins a room, typed before the identity exists, completes by itself
for the session that typed it once the user has made the identity in the page, and the page shows
what it did, so that the user does not type it a second time.

The page says what such a command did in the words the user needs there: that the room is made or
joined and the session is in it, with the room linked to its page, and the next step. It leaves out
the room's identifier and the lines that tell the session's assistant how to pause, leave or stop for
the day, so that the user reads what happened without the room's identifier or text meant for the assistant.
The page shows it only for a short while after the command ran, so that a later visit to the page does
not show it as news.

A join command given an invitation link, typed before the identity exists, opens the page with the
invitation carried in, and the page's first screen names the invitation by who sent it and its room.
The passkey's tap that signs for the new identity, after the tap that makes the passkey, also accepts
the invitation, and the command is not run then:
the session that typed it joins the room once the inviting user lets the user in, so that a user
invited to a colleague's room types one command and sends no second one. On a machine added to an
identity that exists, where no such tap accepts the invitation, the page sends the user to the
invitation's page to accept it.

A command that creates a room, typed before the identity exists, is not run when the tap that signs for the identity
also accepts a colleague's invitation, and the command says so when it is kept, with what to do instead,
so that a user who came to join a colleague's room is shown the reply to send and the wait to be let
in rather than a room nobody else is in.

When the page has made the identity, or added the machine to it, and no such command is waiting, the
page shows the steps to working with a colleague, making a room, inviting a colleague and letting them
in, with only the next one open, and moves on by itself as the user takes each, so that a user whose
identity was made with no session waiting sees only what the next step needs. A user whom a colleague
has already invited and let in, and who has no room yet, is shown joining that colleague's room
instead, by the name they know the colleague by, so that they do not make a room nobody else is in.
A user who has accepted a colleague's invitation and is not let in yet is shown waiting for that
colleague, so that they know the next act is the colleague's.

The page of a user who let a colleague in says the two are working together only once a session of
the colleague's is in the room, and until then that the colleague's machine has the room and how a
session of the colleague's joins, so that a user is never told their colleague's assistant shares
their turns while no session of the colleague's is there.

Once a session of that user's has joined the colleague's room, the page lists as done that the
colleague invited them, that the colleague let them in and that their session joined, so that the
page never credits the user with steps the colleague took.

The page shows the same steps whenever the user opens or reloads it before a colleague has joined
them, with a way to the user's machines, and the machines once a colleague has joined, so that a user
who leaves the page in the middle of the steps comes back to the step they were on.

The step that invites a colleague says what the colleague will see: what the user asks in the room's
session and what it answers, and nothing from the user's sessions that are not in the room, so that the
user knows what they share before they invite anyone.

The step that invites a colleague makes the invitation link on the page, from the name the user calls
the colleague, once the user's passkey approves it, and shows it on that page with a button that
copies it, as a room's page does, and gives beside it the command
that makes the same link in a session in the room, so that a user's first invitation needs no turn to
a session and no copying out of a terminal.

The link the step made stays on the page while the step after it waits for the colleague's reply,
until the user says they have sent it, so that moving on to the next step does not take away a
link the user has not sent yet.

The daemon's page sends the user to the page where the passkey signs. That page asks first
whether the user is new to cogmer or has a cogmer passkey, and asks a new user for no passkey
before it makes one, so that a new user is never shown a request for a passkey they do not have,
and a user who has one uses it rather than becoming a second peer.

A browser that remembers the user's passkey offers it first, for one tap, beside a different
passkey and a new identity, so that a returning user adds a machine with one tap and a user whose
remembered passkey is gone still has a way on.

The record a returning user's passkey signs to add a machine is shown with the choices, and the press
of a choice that uses the passkey is the press that signs it, so that adding a machine asks for no
press before the passkey's prompt beyond the one the browser requires.

A page that asks the device for the passkey its browser remembers, and gets no answer, asks for
that passkey no more and tells the user to press its button again, and the next press lets the
device offer whichever passkey for the site it holds, so that a remembered passkey the device no
longer holds never blocks the user.

When the passkey does not answer or does not sign, because the user cancelled or the passkey is
gone, the page where the passkey signs brings the user back to those choices and makes nothing
in its place, so that a cancelled request never strands the user and never makes a second
identity they did not choose.

A user new to cogmer is given a new identity made with a passkey for the site of the
service the user's plugin names, cogmer.ai for cogmer's own, which the user's device makes and keeps and, where the device can, syncs to the user's other devices, and which
signs the vouching for the user's first machine. Making the identity asks the user to answer the device's
prompt twice, once to make the passkey and once to sign everything the first run needs, so that a
first-time user is not asked again and again on one page for records they accept together. No page, machine or operator can copy
the passkey's key from the device, so nobody but the user can speak as the user, and the
user keeps it without writing anything down.

A page that makes the user's passkey and then signs with it says, before the first prompt, that the
browser asks for the passkey twice, once to make it and once to sign, and a page where the passkey
only signs does not, so that a first-time user expects the second prompt rather than taking it for a
fault.

Before a new passkey is made, the daemon's page and the page where the passkey signs each ask the
user to choose a store that syncs to all their devices when the browser asks where to save the
passkey, and name stores that do, so that the user's passkey can add each of their other machines and
survives the loss of one computer.

When the passkey the device makes can be used on that computer alone, because the passkey neither
syncs to the user's other devices nor is held by a phone or a security key, the page says so before
the passkey signs anything, and lets the user go on with that passkey or stop, which signs nothing,
so that the user learns that the passkey could never add another machine while they can still make
a passkey that syncs instead.

A user who stops is offered to make the passkey again, and the page has the browser forget the
stopped passkey where the browser can, or tells the user to delete it in their password settings,
so that the browser does not offer the user that passkey again in place of one that syncs.

A passkey the page makes for a user's first run that then signs nothing, because the user cancels
the signature or it fails, is forgotten in the same way, so that a user who tries again is not left
with an unused passkey in their password manager beside the one they go on to make.

The passkey signs anything that a machine keeps as the user's only on a page that the service
serves at one name of its own, the name `sign` under its domain, such as sign.cogmer.ai, to which
the user's machine sends the user and which sends the user back. A signature made on any other
page of the domain counts for nothing as such a record, so that a fault or a hostile script on
another page the service serves cannot have the passkey sign something that a machine keeps. The signing page shows what the passkey
is to sign before the user answers the device's prompt, since the prompt itself names
only the site, so that the user can refuse to sign something they did not ask for. It
sends the passkey's answer back only to a page on the user's own computer or to the
user's own hosted page, so that no other site can obtain a signature through it.

The signing page names the page that sent the user there in words, such as their cogmer page on
this computer or a hosted machine's page, and never by an address the user would not recognize, and
shows that page's address among the details behind its control, since the address is where the
passkey's answer goes.

The signing page opens with a heading and one sentence saying what the user is asked to do, then
the records the passkey is to sign, each on a card of its own, and then the choices or the button. Who serves the page and who sees the
user's network address, named for the service that serves the page, come below that, behind one control, so that the user can pick out what they
are asked to do while everything the page discloses is on it.

A card names a record in words the user recognizes, such as their new machine and who hosts it, or
their cloud session taking part in rooms as them, with the machine's or the room's name, and every
key, expiry and identifier the record carries is shown in full behind one closed control beneath the
cards, on the signing page and on a cloud session's page alike, so that the user reads what they
approve without wading through keys while every value the passkey signs is still on the page.

While the browser's passkey prompt is open, the page's button does nothing and the page says to
answer the prompt in the window the browser opened, so that a user who looks back at the page knows
where the next step is.

Every page where the passkey answers or signs that no other paragraph of this section describes keeps
what it discloses below its action and behind one closed control: who serves it, who sees the user's
network address and what it sends, so that a user
who uses their passkey anywhere can find who sees what without reading through it first.

The daemon's page, on a machine with no identity, opens with a heading naming the kind of computer
the machine is and one sentence saying what the passkey does for the user, then the machine's name
and the button that continues with the passkey. What the passkey is, who sees the user's network
address and what the machine fetches come below that, behind one control, and name the hosts of the
user's own service, so that the user sees first what they are asked to do and why, while everything
the page discloses is on it and true for the service they use.

A new hosted machine's page, where the user makes their identity, asks the user for nothing and sends
them at once to the page where the passkey signs, which asks the name colleagues will see beside the
button that makes the passkey, as it does for a computer, so that one press there gives the name and
makes the passkey.

The page where the passkey signs, when a new hosted machine's page sent the user there, says behind
its one control what the hosted machine and its page
send the service that hosts the machine once the passkey has signed, so that everything the user is
told before making their identity is still on a page they see first.

A page of the service that asks the user to show that they hold the passkey, as the service's
sign-in does, has the passkey answer the service's challenge on that page, and the service takes
the answer for that one challenge, once, and keeps nothing of it, so that the user taps where they
are and is not sent to the signing page for a proof that no machine keeps.

A user's identity names the domain of the service it belongs to, and users of different
services share rooms as users of one service do, so that an organization can run a service
of its own, whose users' records and addresses cogmer never sees, without cutting its users
off from colleagues elsewhere.

A machine reaches the copy of its user's chain, cogmer's certificate of its user's service, the list
of revoked operators, the newest release's version and cogmer's stamp service only through its
user's service, and has a hosted colleague's
machine woken only by the wake host of that machine's operator, and no setting on the machine names
another place for any of them, so that nobody who can change a machine's settings can hold it at an
old list of revoked operators, or keep it from learning of a newer release, without its user being
told.

A machine makes a user of a domain only while cogmer certifies that domain's service, and
colleagues accept a user only with cogmer's stamp, which shows the user was made while the
domain was certified and is never checked against a date, so that cogmer decides who may run
a service with users of its own and a user does not lose cogmer because their service's
certification later lapses.

cogmer can withdraw the key its stamp service stamps with, when that key leaks, so that a thief
of the key cannot make users that every colleague accepts. Each of a user's machines then has
the user stamped again by itself, with no action of the user's, within a day, whether or not
cogmer still certifies the user's service, so that withdrawing a key does not by itself cost a
user their identity. A user whose service no longer passes requests on to cogmer's stamp service
is not stamped again. A user none of whose machines runs in that time is not accepted by colleagues until
one of them does.

cogmer's stamp service learns how many users each service makes and when, and nothing of what
they do, and it is reached through the user's own service, so that it never sees a user's
network address. It keeps a hash of each user's identity that it stamps, which is what lets it
stamp that user again.

Every passkey identity depends on the name of its service's domain. Whoever serves the signing page
sees the user's network address each time the user signs and supplies the script that
chooses what is signed, so the user trusts that service as they trust an email provider not to
send mail as them: its script could have the passkey vouch for a machine of the service's own,
which speaks as the user until the user removes it from their machines. If the name is lost no
passkey made under it signs again.
The page that makes the passkey tells the user so before it is made, so that a user
accepts the dependence knowing it.

Anyone can rebuild the signing page, and the page a cloud session's link opens beside it, from a
release of cogmer and compare them with what a domain serves, so that a passkey user need not take
their service's word for the script that chooses what their passkey signs.

A user who has a passkey adds this machine with it, and one of their machines gives it their lists. A user who has no machine left adds a new one with the passkey in the same way.

## Adding a machine

A machine is added with the user's passkey alone: the new machine's page asks what the machine
is to be called and where it runs, the user's passkey signs that answer on the signing page,
which shows the new machine's key, and one of the user's machines that is on adds it, so that
adding a machine asks for nothing to be carried or compared between two screens.

The new machine's page asks what the machine is to be called, offering the computer's own name
and saying that each of the user's machines needs a different one, so that the user can tell
their machines apart.

A new hosted machine is called after the operator's domain that hosts it, such as hosted at
cogmer.ai, and its page renames it as any machine is renamed, so that the user and their colleagues
can tell which machine it is and whose computer holds it, and a user getting one is asked for no
name but their own before their passkey is made.

The page listing the user's machines says how to add another computer: install cogmer there, start
it, continue with the passkey, and keep a machine of theirs on until the new one is listed, with the
line that installs cogmer from the place the user's domain publishes it to copy, so that a user adding
a computer has what to type there and a user of a staging or operator's domain installs that domain's
release.

Whenever the user's domain gives the machine no valid place to install from, the machines page gives
the line that installs cogmer from the place the machine's own plugin came from, and no line when the
machine has no plugin, so that a user adding a computer is given a working line wherever the machine
knows one.

When none of the user's machines answers, the new machine's page says so and offers to try again or to go on without them, taking the user's lists from the first of their machines to answer later, so that a user whose other machines are off is not left waiting without knowing why.

A machine the user removed is never added again under its old key, so that a machine the user gave up on does not come back without the user asking.

A machine that has been added receives from the machine that added it the user's
machines and how to reach them, the user's colleagues, their verifications and labels,
and the user's room list, so that it works as the user from its first session.

Every machine of a user whose identity is a passkey says where it runs, on a computer the
user controls or on one the operator of the user's domain hosts, and the user's passkey signs
the answer on the signing page, which shows it first. A new user's passkey signs the answer while making their identity, in one visit to the
signing page, so that making an identity sends the user away from their
own page once. A machine added has the answer signed before it takes part. Colleagues' machines take part with a machine only
once its answer is signed, so that nobody but the user, an operator included, can say where the
user's machines keep what colleagues share with them.

Renaming a machine takes the user's passkey, which signs the new name as it signs where the
machine runs, so that nobody but the user can change the name the user's turns carry.

A rename the renamed machine has not confirmed is shown as not confirmed yet, beside the
machine's old name, and is sent again until the machine confirms it or the new name reaches the
page, so that a machine that was off or an answer lost on the way does not cost the user a
second signature.

A computer the user controls is any computer the user runs cogmer on themselves, whether their
own, a server they rent or their employer's, and the user never says who holds it, so that a
user reveals nothing about who holds the computers they run cogmer on.

## A hosted machine

A user can have one of their machines hosted by cogmer or by an organization cogmer has
certified as an operator, so that a user with no computer that runs cogmer can use it at
all.

An operator hosts machines only for users of its own domain, so that a user's identity,
the copy of their chain, their relay traffic and their hosted pages stay with one
operator, and an operator that runs its own domain keeps its users' activity off every
other operator's servers.

A hosted machine's answer to where it runs is always a computer the operator of the user's
domain hosts, which the user confirms with their passkey, so that a colleague always knows which
of the user's machines an operator holds.

A colleague's machine takes part with a machine whose answer says it is hosted only while that
operator's certificate for the machine counts, whether the machine carries it or the colleague's
machine kept it from before, so that an operator whose certificate cogmer revoked, or whose
certificate has ended, hosts no machine its users' colleagues take part with.

A user who runs cogmer on a computer of their own can add a hosted machine beside it, so
that their cloud sessions are answered while that computer is asleep, shut or away, and,
when they make the hosted machine their default, their rooms' turns are kept then too.

The page of a user's machine offers a hosted machine with one button, in its list of the
user's machines and beside its next steps, and one tap of the user's passkey adds the new
machine to the identity they have, so that a user who started on their own computer gets a
hosted machine without making a second identity.

The page offers no hosted machine in a cloud session, to a user who has one, or when the
user's service hosts no machines, so that the button is shown only where pressing it can
give the user a machine. A user has at most one hosted machine.

While the user's service has paused new hosted machines, the same button puts the user on its
waitlist, and the invitation that comes when their turn does adds the machine to the identity
they have, so that a user who runs cogmer on their own computer is in line for a hosted machine
like anyone else.

The page of a new hosted machine that none of the user's machines answers says so and
offers to try again without another tap, so that a user whose computer was briefly asleep
does not start over.

A hosted machine is one of the user's machines like any other, and answers for the user
while every other machine of theirs is off, so that a cloud session started from a phone
finds the user's identity.

A hosted machine is the user's default when it is their first machine, so that a user
with no computer that runs cogmer has a machine that holds every one of their rooms at all
times.

Adding a hosted machine for a user whose default is a computer of theirs offers, ticked, to
make the hosted machine the default, so that the user chooses knowing what moves to the operator
and what it gives them. Beneath the offer, the page says what the choice does. The default keeps
a copy of every ordinary room the user is in, colleagues' turns included, and those copies move
to the operator's server. The user's cloud sessions then have each room's history and
colleagues' new turns while the computer is off. The computer then keeps only the rooms joined
on it. Enclaves are not affected, and the default can be changed later.

A user who unticks the offer keeps their computer as the default and is not offered that
hosted machine as the default again, though their machines page lets them choose it later, so
that a declined offer does not come back.

When its operator's configuration sets how much of each room to keep, a hosted machine
keeps of each room only its newest turns, up to that amount counting the images they
name, which the operator sets for every machine it runs, and the machine deletes the older turns itself, so that the
operator can bound what a room costs without learning whose rooms are busy.

A page that shows the oldest turn its machine holds says, when earlier turns are not kept
on that machine, how much of each room the machine keeps and which colleagues' machines
said they hold the earlier turns, so that a user never takes the room to begin where their
machine's turns do.

Before a machine is hosted for a user, the user is told that its operator holds what
lets it speak as them and keeps the newest turns of the rooms the machine holds, up to an amount the
operator sets, and that older turns are deleted, so that the user chooses hosting knowing
what they give the operator and what they give up.

cogmer certifies an operator with a root key that no server cogmer runs can sign with, a
key at AWS that signs only for cogmer's maintainer with a second factor, with a security
key kept offline as its backup, and every machine checks a hosted machine's operator
against the root's public keys, which the released program carries, so that nobody who
breaks into a server cogmer runs can make an operator that machines trust.

Each operator says, in its own words that cogmer's root signs into its certificate, where it
departs from cogmer's commitments, and a user is shown what a colleague's operator says beside the
colleague in a room, and what their own operator
says on their own page, so that a user knows how the operator holding a colleague's machines, and
so the turns those machines keep, departs from what cogmer promises.
A colleague whose operator's certificate never reached the user's machine is shown with no
disclosure from that domain, which is not the same as departing from nothing.

cogmer's root can sign a list of revoked operators within minutes, from any computer, with a
second factor, so that an operator cogmer revokes is shut out of users' machines sooner than a
key kept offline would allow.

cogmer's root keeps the power to revoke and to certify operators through the loss of either of
its keys, since an AWS account fails by lockout or suspension and a security key by loss, so that
a user's machine can still be told to refuse an operator after cogmer loses one of the keys.

A user is told that AWS, anyone who becomes an administrator of the AWS account that holds
cogmer's root key, or anyone who holds its backup security key and PIN could make an
operator that machines trust, and what holding a key at AWS gains them, so that the user
knows whom the mark of a hosted machine rests on and why.

A machine refuses to connect or sync with a hosted machine whose operator cogmer has
revoked, or whose operator's certificate has ended, so that a revoked operator
loses its place in every room without each colleague having to notice.

Every machine fetches the list of operators cogmer has revoked from its user's service once a day,
and each release carries the newest list, so that a revocation reaches a machine within a
day whether or not its user updates.

A machine takes a list of revoked operators only when cogmer's root key signed it and it
is newer than the list the machine holds, so that whoever serves the list can hold back a
newer one but cannot forge one or bring back an older one.

A machine asks the wake host of a hosted machine's operator to start it before it sends that machine a
turn or a request the hosted machine has to answer, and never before a poll, so that a
hosted machine can stop while nobody needs it and its user loses no turn.

A machine whose user's service is not the operator's sends that request through the relay of its
own user's service and then the operator's relay, so that waking a colleague's machine reaches no
host outside the user's own service.

A hosted machine tells whatever stops it whether any machine lacks something it holds, so
that a colleague who comes back after a turn was written receives it at their first poll.

Before a colleague joins a room, they are shown which of its guests have a hosted
machine and which operator runs it, named by the operator's domain, which cogmer's root
certified and no other operator can carry, and a guest of the room is shown each other guest's
operator beside that guest, so that a colleague can decline to join, or leave, a room whose turns
an operator's server keeps.

A user is shown each of a colleague's machines that the colleague's passkey says is hosted,
with the domain whose operator hosts it, when the colleague joins an
enclave the user is in, so that a user knows where what they share is kept.

A user who creates a room can make it an enclave, whose turns are kept only on machines
whose users' passkeys say they control the computer the machine runs on, on machines hosted by
an operator the enclave allows, and in cloud sessions, so that its guests' words are on no
operator's server they did not agree to, beyond the model providers that every guest's
sessions already use.

The user who creates an enclave chooses which operators it allows from the domains whose
operators cogmer certified that their machine knows, their own domain first, none chosen
unless they choose it, and never by typing a name, so that a hosted machine is admitted only when its
operator is one cogmer can check.

Where a page offers the choice between a room and an enclave, each says in a line what the user gets
from it, so that a user who has never heard the word enclave can choose.

Whether a room is an enclave, and which operators it allows, is set when the room is created
and never changes, and the invitation and the view say both, so that no guest can later open
the room to another operator's server and every guest knows which operators may hold it before
joining.

A user with a hosted machine the enclave does not allow takes part from a cloud session, which
takes the enclave's turns from every machine the enclave admits, the user's own among them
when they run on a computer the user controls, and never from that hosted machine, so that an
enclave need not shut a hosted colleague out.

A user invited to an enclave is told, before joining, that the room is an enclave and which
operators it allows. When they have a hosted machine whose operator the enclave does not
allow, they are also told that the machine will keep no copy, that their cloud
sessions get the enclave's history from the machines the enclave admits, their colleagues' and
their own, and that a new session therefore sees earlier turns only while one of those is on. A
cloud session's view in the enclave tells them so again, so that the user knows before joining
where their history of it comes from and when a new session lacks it.

A hosted machine says, when it joins an enclave that does not allow its operator and in its
view of the enclave, that it holds none of the enclave and why, so that a user is not left
wondering why it shows nothing.

A guest admitted to an enclave receives its turns only from their admission on, and only the
images those turns name, so that what guests said and showed before someone arrived stays with those
who were there.

A guest's turns in an enclave after a newcomer's admission, and the images only those turns
name, reach the newcomer only once that guest acknowledges the newcomer in the view, with their
passkey, which shows where the newcomer's machines run, and the guest who invited the newcomer has
acknowledged the newcomer by inviting them, so that nobody speaks to a larger audience than
they knew about.

A guest is told once in each session, on the screen and never to the model, of each
newcomer to an enclave they have not acknowledged, and their turns go on reaching everyone
already in the enclave, so that the session is never held up.

An enclave is never exported, so that its turns do not leave its rules behind in a file.

A hosted user reads and acts on their rooms in a page at an address of their own under
their operator's domain, which names nothing about them, so that a user with no computer that runs cogmer
sees and takes part in their rooms from any browser, a phone's among them.

The page learns which machine is the user's from the server at its own address, and never from a
link, so that a link someone sends the user cannot connect the user's own page to another machine,
which could show the user false rooms and receive what the user does there.

A user who signs up for a hosted machine is sent to their new page, where their passkey and
their identity are made, so that a user with no computer that runs cogmer makes their identity
where they will use it.

A user who gets a hosted machine gives an email address, and the machine's page shows the
address as unconfirmed until the user taps the link sent to it, so that the operator can reach
the user and the user sees what is left to do.

Until the user confirms their address, the hosted machine holds and shows no image a turn names,
though every turn's text reaches it, and the images reach it once the address is confirmed, so
that an operator holds no picture for someone it cannot reach.

A hosted machine whose address is still unconfirmed 14 days after it was made stops sharing with
colleagues and cloud sessions until the address is confirmed, and its page says why, so that an
operator does not keep serving for someone it cannot reach.

A new hosted machine makes its identity only for a page that holds the code its operator sent to
the browser that signed up for it, so that reaching a new machine before its user does not let
anyone make it theirs. If the server in front of the page is taken over, the server can point the
page at a machine of its own, receive that code when the page claims the machine there, and make
the new machine's identity with a passkey of its own before the user does.

A hosted user whose machine cogmer has not certified as one it hosts for them, because their
page closed before cogmer took the machine's keys, is offered on their page to finish setting it
up with their passkey, so that a page closed at the wrong moment does not leave the user with a
machine cogmer does not count as theirs.

The page signs in with the user's passkey once in each browser, and the browser keeps a key of
its own that signs the page in after that, so that neither the operator's server nor anything else
that carries the page's traffic can read the rooms on a machine whose identity the user has made,
or act there as the user.

Anyone can rebuild the code of the hosted user's page from a release of cogmer and compare it
with what the page's address serves, so that a hosted user need not take cogmer's word for the
script that reads their rooms in their browser.

A hosted user's page offers what the pages of a computer of the user's own offer, apart from
what serves the sessions on that computer, making the user's identity and adding the page's own
machine, which the hosted page does when its machine is claimed, and a room's export, so that a
user whose only machine is hosted has no other page to find an act on.

A hosted user manages their machines on that page as a computer's page does: it lists each
machine with its default mark, renames and removes a machine with the user's passkey on the
signing page, makes a machine the default, shows where the operator of the user's domain departs
from cogmer's commitments, and says how to add a computer of theirs, so that a user with no
computer that runs cogmer can still shut out a machine they lost and add one they get.

The list of the user's machines names the user by the name colleagues see, and says of the second
name shown beside it that it is the name computed from the user's key, so that a user is not left to
guess what a second name of theirs is.

The list of the user's machines names, beside each hosted machine, the operator that hosts it by its
domain, so that a user knows whose computer holds their rooms.

A room's page on a computer of the user's links to the list of the user's machines, so that a user
looking at a room reaches the machines that keep it without knowing a command for it.

A page left open does not keep its machine running. While the machine sleeps, the page shows
what it last had, says in the line that says whether it is connected that the machine is asleep,
and keeps trying, and a request the user makes on it wakes the machine, so that a user who never
closes the page does not keep a machine running all day and night.

A page opened while its machine sleeps says so in place of its rooms and offers a button that
wakes the machine, and covers none of its controls with what it says, so that a user who returns
after the machine stopped can wake it with one tap.

A cloud session's page that waits for the user's passkey to sign in that browser shows the request
to sign in, and neither that rooms are loading nor a room to pick from a list, so that a user is not
asked to wait for or choose from rooms the page cannot read until they sign in.

A hosted user's page and a cloud session's page show a banner only for something the user has to
act on or a step the user took, and a banner takes its own space above the page's header, so that
a machine or session that sleeps, which is normal, never draws the user's attention, and a banner
hides nothing of the page.

A user's cloud session shows the machines certified in the user's name, and a colleague's
view shows each guest's machines, so that the user and their colleagues can see which
machines speak as the user.

## What a user's machines share

A user's colleagues, their verifications, the labels the user gave them and the
user's room list are the same on every one of the user's machines, so that a colleague
verified or labeled from one machine is known the same way on all of them.

Forgetting a colleague on one machine forgets them on every machine of the user, so
that a colleague the user meant to drop is not still trusted on a machine they forgot
about.

Forgetting a colleague undoes every verification of them that the user confirmed before it, on
whichever machine it was recorded, so that a confirmation that someone holding a copy of a
machine's key kept back brings nobody back as verified.

A user can change the name they give a colleague, and the new name is the name on every
machine of the user, so that a colleague the user named in a hurry is not called two
things.

Renaming a colleague changes nothing about whether they are verified or which rooms they
are in, so that a name never grants or removes trust.

A user's room list holds each room the user is a guest of, with its name, its
identifier, and which of the user's machines have joined it or that only the user's cloud
sessions have, and holds none of its
guests or turns, so that a session on any of the user's machines can join the room by
name while its conversation is on the machines that joined it and on the user's default.

A machine on which no session has joined a room holds the room's structure and none of
its turns, unless it is the user's default, so that a room's conversation is on no machine
the user has not brought into it or made the default.

Every page of a user's view lists every room on the user's room list, with which of the
user's machines hold it, and shows an ordinary room the page's own machine does not hold by
reading it from a machine of the user's that does, without the page's machine keeping or
passing on any of it, so that a user reads any of their rooms from any of their pages.

A page shows an enclave only where the machine serving it holds the enclave, and elsewhere
says which of the user's machines can show it, so that an enclave is never read through a
page served from a computer the enclave does not admit.

A room's guest list belongs to the room, not to the user, and is the same on every
machine of every guest that has joined the room (section 12), so that who may enter does
not depend on which machine a colleague reaches.

A change made on one of a user's machines reaches the others when they next reach one
another, with nothing for the user to do, so that a user never keeps their machines in
step by hand.

## The default machine

Each user has one default machine, which joins every ordinary room the user is in and keeps
its turns, so that the user's rooms are answered while their cloud sessions idle: a turn sent
from a cloud session reaches colleagues though the session stops before they fetch it, a
colleague's turn waits there for the user's next session, and a new cloud session has the
room's history while every colleague's machine is off.

A room the user is in only from cloud sessions is fetched by the default from the colleagues'
machines those sessions synced with there, which each session reports to the user's machines,
so that the user's machines keep the room, and can mark a removed session's turns there, though
the default was off while every session ran.

The default serves the user's rooms only while it is on, which for a hosted machine is all the
time and for a computer is while it is awake, and the machines page says so when the user
chooses a computer, so that a user knows what choosing a computer gives up.

The user's first machine is the default, and the first-run pages offer no choice about it, so
that every user has a machine that holds their rooms from their first room on.

The machines page shows which machine is the default and lets the user choose another of their
machines that is not a cloud session, and says, when they choose, that the default holds every
ordinary room, so that a user who must keep a room off a computer does not make it the default.

A newly chosen default fetches every ordinary room's turns, and the machine it replaces then
deletes the turns of every room no session joined on it, once the new default holds them, so
that a room is never held by none of the user's machines and never stays where the user did
not bring it.

The default never joins an enclave for being the default, and an enclave's turns are kept only
on the machines where a session joined it, so that an enclave's guests' words reach no machine
of a guest's beyond those the guest brought into it.

An enclave that the user joins only from cloud sessions is kept by none of the user's machines
when no machine of the user's that the enclave admits answers those sessions. The enclave's page
then says so, so that a user knows a new session sees the enclave's earlier turns only while a
machine of a guest's that the enclave admits is on.

A machine that holds a room's structure and not its turns shows the room's name, its guests and
whether each is verified, when each guest's machines last wrote and how many turns, every
removal and revocation, and which of the user's machines keep its turns, or that none does yet,
with a link that reads an ordinary room's turns from them, and no turn's text, so that a user can
see what a room holds from any of their machines.

## Removing a machine, and recovering

A user can remove any of their machines from the daemon's page on another one or from a cloud
session's page, and a machine can remove itself from its own page, each time with one tap of the
user's passkey,
so that a lost or stolen machine stops speaking as the
user.

Removing a machine marks every turn it sent after the last turn the user names as
counting. A marked turn is shown in the room view as from a removed machine and is
never given to an assistant, so that a thief's turns never reach a model as the user's.
A cloud session's page lets the user name no turn, and the user's machines then count the
removed machine's turns up to the last one they hold, or none when someone other than the user
could still use it, since a cloud session keeps no room's outline to choose from.

A machine that removes itself erases its key once the removal has reached the user's service,
every colleague it tells and each of the user's other machines it knows, or after a week of
trying, so that nothing signs as that machine afterward.

The last turn a removal lets count can only move earlier, so that whoever holds a
removed machine, or later has the user's passkey sign, cannot make its marked turns count.

Whom a removed machine let into a room, or put out of it, after the last turn the removal lets
count there changes nobody's place in the room, once the user's machines and colleagues hold
the removal, so that whoever holds the machine cannot let a stranger read the room as the user
or put a colleague out. The room's founding counts whatever the removal says, so that removing
the machine that founded a room does not empty it, and any guest can let in again a colleague
the removed machine let in after that turn.

What the user decided on a machine before removing it, such as which colleagues they verified
and what they called them, holds on their other machines, so that removing a machine does not
leave a colleague unverified and their turns held back with no word of why. Each of the user's
machines keeps what it held of those choices when it learned of the removal, and nothing the
removed machine decides that reaches it afterwards, so that whoever holds a removed machine
cannot change the user's choices. A choice that none of the user's other machines had received
when it learned of the removal is lost with the removed machine.

A removal tells three kinds of recipient that the machine is removed, naming no room: the
user's other machines, every colleague the removing machine knows, and the copy of the user's
records that the user's service keeps. Where the machine's turns stop counting is marked in each
room as part of that room, so that a colleague learns of no room they are not in.

Every page that removes the user's default, a cloud session's included, first has the user choose
the next default among their other machines that are not cloud sessions, proposing their hosted machine if they have one and otherwise the computer that
last wrote a turn, and never proposing a hosted machine the user declined as the default, though
it lists it, so that the user's rooms stay held by one of their machines.

The user's passkey signs the next default with the removal, and every one of the user's machines
that learns of the removal takes the machine the user chose as the default, in whatever order it
learns of the removal and of the user's other choices of default, so that the user's rooms settle
on the machine the user chose and not on one that happened to hear first.

When the user has no other machine that could be the default, no page removes the default, and the
page tells the user to add a machine first, so that the user always has a machine that holds their
rooms.

A machine the user says is in their hands when they remove it is asked to erase its key when it
next answers, by the machine whose page removed it or, when a cloud session's page removed it, by
the user's default machine, so that a machine the user removed and still holds signs nothing once
it answers.

Where a removal names the last turn that counts in a room, that turn is where the machine's turns
stop counting there, whichever of the user's machines marks it, so that whoever copies the key of
one of the user's machines cannot mark the removed machine's turns, or put out the guests it let
in, earlier than the user's passkey approved.

In a room a removal names no turn for, each of the user's machines that holds the room's structure
marks, when it learns of the removal, where the removed machine's turns stop counting there if no
machine has marked it for that removal, and the earliest mark applies, so that every room a removed machine wrote in is marked whether or not the
machine that made the removal holds it, and a removal a thief made earlier never stops
the user's own removal from being marked.

A removal names the last turn that counts in each room whose structure the removing machine holds
where the removed machine wrote, whether the user chose that turn on the removal page or took the
page's proposal, and names each room so that only those who hold the room can tell which it is, so
that the earliest mark does not undo a later point the user chose and the removal tells a colleague
of no room they are not in.

An enclave is marked only by the user's machines that it admits, and until then its page on those
machines says it is waiting for that, so that no machine has to be told which enclaves a removed
machine wrote in.

A machine that marks a room whose turns none of the user's machines holds sends the mark to the
room's colleagues until each has it, and sends them nothing else of the room, so that a user's
own turns from before the removal do not drop out of colleagues' context for want of a machine
the colleagues can reach.

Removing a hosted machine has its operator delete the machine, and the user's page then offers a
hosted machine again, so that a removed hosted machine does not keep running with the user's
rooms on it.

Only the user's passkey removes a machine, so that a thief holding a stolen machine cannot remove
the user's other machines.

The page that removes the machine serving it offers no choice of where its turns stop counting,
and the removal names, in each room, the last turn that machine wrote there, which the user's
other machines mark, so that its turns are not held back for good: marks the machine being removed
made itself after its own removal would fall past where its own turns stop counting, where they
would not count.

The page that removes a machine says, in each room whose structure the removing machine holds,
which of the machine's turns is the last that counts, by when it was written and how it begins, and
how many of its later turns will not count, or that none of its turns count, and lists the
machine's newest turns there the same way. Choosing a turn from the list names that turn as the
last that counts, so that a user who remembers when a machine was lost need not know a turn's
number.

A turn whose text is not on the removing machine, as in a room that machine holds only for its
structure, is named on the removal page by when it was written and as text not yet on this
machine, so that the user can still choose where the removed machine's turns stop counting in
that room.

A hosted machine that its operator brings back from a copy taken while it ran returns
under a new key, and its old key is refused when it connects or syncs. Its turns count up to
the last one any of the user's machines holds once each has exchanged the room with another
machine, so that the turns it wrote after the copy, which colleagues still hold, count as they
did, and whoever else holds the old key cannot sign a turn or let anybody into a room as the
user.

A machine brought back under a new key takes part with no machine of the user's or of a
colleague's until one tap of the user's passkey signs where it runs and the retirement of its old key, and keeps everything it holds until
then, so that nobody who restores a machine, an operator included, can make a key speak for the
user without the user.

A machine brought back under a new key that was the user's default is the default again once the
passkey signs, so that restoring a machine does not move the user's rooms to another machine.

A machine brought back under a new key says so, with where to sign, in its status, on its page
and in a line at the start of each Claude Code session on it, and the operator of a hosted
machine also emails the user a link to the machine's page, where one tap of the passkey signs,
so that a user whose colleagues cannot reach the machine learns why and what to do.

The line at the start of a session is shown to the user and never given the model, so that a
session the user started for something else carries nothing of the restore in its context.

The user's passkey vouches for each of their machines by itself, and no machine holds a key that can vouch for another, so that neither a stolen machine nor the operator of a hosted machine, through the machine it hosts, can add a machine that speaks as the user.

A user who has no machine left adds a new one with their passkey, and the new machine finds them from the copy of the user's records that the user's service keeps. Colleagues recognize the user's new machine with no new verification, so that losing every machine does not cost a user their colleagues.

The copy the service keeps holds the records the user's passkey signed, the certificates that the operators of the user's hosted machines signed for those machines, and cogmer's stamp on the user, and holds no key that signs for the user, so that whoever keeps it can refuse a new machine its records and can never make a key speak for the user.

Each of the user's machines files with that copy its own signed key and where the user says it
runs, so that a session the user approves from any browser, a phone's included, reaches the user's
machines, and the service learns which machines are the user's, which its relay sees as well.

## An identifier must be safe to know

A user's identifier is the public half of the user's key, and a machine's key is
public in the same way, and knowing either grants nothing. An identifier appears in
every event the user's machines create, in every interface, and in every exchange by
which peers recognize one another, so an identifier that gave its holder any power
could not be protected.

An identifier is safe to know only because signatures are checked. Every event is
signed by the machine that created it, with a key the user's identity vouches for,
and an event whose signature or vouching does not verify is rejected on receipt, so
attribution is enforced rather than trusted.

An identifier says nothing about whose key it is. Section 25's verification is what
establishes that.

An assistant response is always attributable to the user and the session it came from,
and is shown as

```
Assistant — David
```

rather than as

```
Assistant
```

---

# 7\. Event Model

Events are immutable once created, and a room's store only appends.

A room records two kinds of event: a user's prompt, and the assistant's response to it.

Each event carries the user it belongs to and the name they went
by, the machine that created it, the name of that machine and that machine's sequence
number, the room, the time it was created, the session it came from, its kind, its
content, the signature of the machine that created it, and what ties that machine to
the user.

---

# 8\. Event Identity and Ordering

Neither the identity of an event nor synchronization rests on wall-clock time alone.

Each machine numbers the events it creates with a sequence that only increases:

```
David's laptop:

1825
1826
1827
1828
```

So an event has a position, its machine and that machine's sequence number. The
position lets machines work out cheaply which events they are missing.

An event's identity is its room, the machine that created it and that machine's sequence
number, and every machine works out the event's identifier from those three rather than
taking one the event carries. No event can then take the identity of another, so a
user's change to a room, such as an invitation, cannot be cancelled by a colleague who
signs an event of their own under its identifier. Timestamps are for showing the conversation and for approximate
ordering between machines.

## The lifecycle of a sequence

A sequence belongs to a machine, never to a user, so that two of a user's machines
writing into one room at the same moment never claim the same number.

A machine in two rooms keeps two independent sequences, because rooms synchronize
independently, and a shared counter would leave each room gaps that could never be
closed.

Within a room, a machine's sequence begins at its first event, advances by one for
each event that machine creates, and is never reset, reused or rewritten. It is frozen
when the room is archived.

A machine that cannot establish where its sequence had reached publishes nothing into
that room until it can, because resuming at a lower number reissues numbers other
machines already hold against different events.

## Losing a room's local state

Losing a room's local database on a machine does not end the membership of that
machine's sessions in that room. The user's own turns, and the turns injected into
their session, are already in that session's context, and a session's room is fixed
for its lifetime, so ending membership would cost the user the session in exchange for
a record that other machines can supply again.

A machine's highest issued sequence for each room is stored outside that room's
database, with the machine's key. Everything else can be fetched again from another
machine in the room, because events are immutable and replicated. So a machine that
loses a room's events keeps its key and its sequence, resumes above the recorded
number, fetches the events again and its sessions stay members, and a machine that
loses everything, its key included, is added again as a new machine, with a new
sequence space and nothing to collide with.

A sequence number is reserved before the event that uses it is published. A machine
that fails between the two has recorded a number it did not use, which is harmless,
while publishing first would issue a number the machine has no record of.

## Noticing that state is gone

A machine consults its record of membership every time it opens a room. State has been
lost if that record names a room whose database is absent, or if the database's
highest sequence for this machine is below the number the record holds. A machine
does not know it has lost state, so the check runs on every open, not only when a
fault is suspected.

## Saying so

A machine that has lost a room's state tells its user, in terms they can act on: that
local state for the room was lost, that membership and sequence position are intact,
that the room's history is being fetched again from other machines in the room and
depends on one being reachable, and that some turns may be injected a second time. A
recovery nobody is told about looks the same as nothing having gone wrong.

A room's events return only from machines that still hold them. A machine that
recovers while no other machine in the room can be reached holds a correct sequence
position and an empty history, publishes safely, and receives the history as others
reconnect.

Delivery state is lost with the database, so turns a session has already
seen may be injected again. That is redundant rather than harmful, since the session
holds them already, and it is the direction to err in, because the alternative is
silence about turns never delivered at all.

## Redelivery and conflict are not the same thing

A receiving machine tells redelivery from conflict, because the obvious implementation
treats them alike and only one of them is harmless.

An event the receiver already holds, the same in everything its signature covers, is
ordinary redelivery and is ignored. That is what makes
anti-entropy and relaying safe to repeat.

An event that shares its machine and sequence number with one the receiver holds, and
differs from it in anything its signature covers, is not a duplicate. It means a machine
has lost its state or someone else has signed with its key, and it is reported and kept. Absorbing it would lose it for good, since the sender believes it
shared the event and the receiver reports holding a higher sequence than the sender
has. The rejected event is kept, because without it nobody can later tell lost state
from forgery.

---

# 9\. Synchronization State

Each daemon knows, for every machine that has written into a room, the highest
contiguous sequence number it has received from that machine:

```
Room: misty-canyon  (0f7a4e6c-2b91-4d0a-9c3e-7f1d8a5b2c44)

Known state:

David, laptop     1827
David, desktop     212
Alice, desktop     943
Carlos, laptop     611
```

When Alice's desktop reconnects to David's laptop, it says what it holds:

```
I have:

David, laptop    1802
David, desktop    212
Alice, desktop    943
Carlos, laptop    611
```

and David's laptop sends what it lacks:

```
David, laptop: events 1803–1827
```

Alice's desktop stores them. No transcript is compared.

---

# 10\. Anti-Entropy Synchronization

Machines exchange what they hold periodically. Alice's desktop sends David's laptop
what it holds:

```
Alice, desktop → David, laptop

{
  david/laptop: 1802,
  david/desktop: 212,
  alice/desktop: 943,
  carlos/laptop: 611
}
```

David's laptop works out which events Alice's desktop lacks and sends them, and
Alice's desktop does the same for David's laptop.

So a room converges by itself after a temporary network loss, a laptop sleeping, a
daemon restarting, a machine switching networks, or a member's session being
resumed.

A room lasts only as long as its sessions, so synchronization reconciles
interruptions within an active pairing, and is not built to reconcile weeks of
divergence.

---

# 11\. CRDT Requirement

The conversation is an append-only collection of immutable events, so cogmer uses no
CRDT library. Synchronization rests on immutable events, unique identifiers, a
sequence per machine, anti-entropy synchronization and a deterministic order for
display.

---

# 12\. Forming a Room

A room is formed by invitation, not by configuration. One user creates a room and
invites colleagues, and each of them joins by accepting.

Colleagues usually already know one another, so an invitation names a guest rather
than issuing a token:

```
David:   "add alice to misty-canyon", or /cogmer:room-invite alice
         → his page asks: Add alice to misty-canyon? → he taps his passkey
         → invited alice to misty-canyon

Alice:   → misty-canyon is offered to you by david
         /cogmer:room-join misty-canyon
```

David's machine records that the colleague he knows as alice may enter misty-canyon,
and tells her machines so over the channel they established when they paired. The
offer waits until she accepts it, from a session on any of her machines. Nothing
secret is typed, spoken or sent, and the room's name, which is guessable, grants
nothing to whoever guesses it.

Delivering an offer admits nobody. The admission is the invitation on the room's guest
list, which is the inviting guest's judgment. The offer says only that the entry exists,
joining is the guest's own act, and reading the room waits on verification
(section 25).

When the host cannot reach the guest, inviting says so at once, and the offer reaches the guest once
one of their machines can be reached. A room is never joined from a line a colleague sends by hand,
since such a line would record its sender as a colleague the user knows and admit them with nothing
the user confirmed.

When the guest is not yet verified, the admission is recorded and nothing is sent,
because a guest who joined before verification would find the room silent
(section 25). The host is told to verify them, by forgetting them and inviting them again
by link, and the invitation is delivered once they are verified. The output presents this as
one step remaining, never as a refusal, because trying to start a room is the moment a user
is willing to verify.

A name locates a room, and a guest list admits a user.

A session that joins receives the room's identifier on admission, and its machine uses
it from then on.

A machine that joins receives the room's guest list from the machine that invited it, so
that it knows who is in the room before it fetches the room's turns.

## Two acts, at two scopes, with two names

Admission by guest list needs the host to hold the guest's key already, which takes one
verification with each colleague, ever.

Verifying a colleague is between two users. It happens once with each colleague, from any
of each user's machines, outlasts every room the two will ever share, and is where a
user's key is recorded and confirmed.

A verification covers every machine either user has or adds later, so that a user who
works from several machines, or replaces one, verifies each colleague only once.

Inviting is into one room. It happens as often as rooms do, means nothing outside the
room it names, and is withdrawn by revoking, without touching the verification.

A colleague is verified by the invitation link that first invites them to a room and the
reply they send back (section "Inviting a colleague by link" below), so that neither user
waits for the other. Each confirmation records at its own scope: the colleague on the
user's known peers, on all of the user's machines, and the guest on the room's guest list.
The commands say which they act on: `peer-` commands act on the lasting list, and `room-`
commands on one room.

A link carries the address of the machine that made it as well as its sender's
identifier, so that the two machines can reach each other once the link is confirmed. The
address need only be correct once (section 4).

A link also carries the name its sender chose, so that the user who confirms it is
offered the name they must supply. The name is a claim by whoever sent the link.

No part of a link is a secret. An identifier is a public key, an address is where a
daemon listens, and a name is what somebody calls themselves, so an interceptor learns
that a user exists and gains no way in.

Verification needs integrity and no privacy. An interceptor who reads a link learns
nothing, but one who replaces it would be recorded as the colleague, under the name the
user expected, so a link counts only once the person it reaches confirms that it came
from the colleague it names (section 25).

## The guest list

Knowing someone and admitting them to a particular conversation are different
decisions, so they are two lists, at different scopes.

A user's known peers are the colleagues the user has verified or recorded and the names
the user knows them by. The list is durable, outlasts every room and is the same on every
one of the user's machines, which is why a colleague is recognized on a later
occasion, from any machine, rather than met afresh.

A room's guests are the users who may enter it, each invited by a guest who knows them.
The list is created with the room and archived with it. A user may know six colleagues
and admit two of them to a room about customer data.

A room has one guest list, and every guest's machines that have joined the room hold the
same one, so that guests never disagree about who is in the room.

A turn one guest accepts is refused by another only when the writer is somebody that guest did not
verify and no chain of guests who verified each other joins them to anyone that guest verified
(section 25), so that guests who joined through different colleagues read one conversation.

Each invitation and each revocation is part of the room's history and reaches every guest
the way a turn does, through any machine that holds it, so that every machine holding the
same history computes the same list and nobody keeps the list in step by hand.

Any guest may invite or revoke, so that nobody waits on the room's creator to add or take
out a colleague, and a room keeps working if its creator is away or stops using cogmer
(section 3.3).

Letting a colleague in to a room, removing one from it and forgetting one complete only once the
user approves the change with their passkey, on a page their own machine serves, whether the user
typed the command or asked their assistant, so that nothing a colleague wrote and nothing running as
the user can change who reads the user's work or whom they trust (section 25).

Every machine, a colleague's as well as the user's own, counts a change to a room's guest list, a
guest's record that they verified another, and a verification or a forgetting copied between the
user's machines, only with the passkey's approval of that change and no other by the user who made
it, so that whoever copies a machine's key can write as the user until the machine is removed, and
cannot let anyone in, put anyone out or make anyone trusted. The tap that approves a change on the
user's page, and the tap that confirms a colleague's reply link, are that approval, so that
admitting a colleague by link, and the records of a verification that rooms hold, ask for no tap of
their own. A room's creation needs none, since it lets in nobody but its creator.

The page that confirms a colleague's reply asks to add them to the room the invitation named, read
from the reply itself, which carries the inviting user's own passkey's approval of that invitation,
and the tap admits them to that room and no other, whatever machine answers the page. The page asks
nothing of a reply whose room, by identifier or by name, is not the one the user's passkey approved,
so that whoever copies a machine's key can neither show one of the user's rooms under another room's
name nor turn the user's confirmation into an admission elsewhere.

The guest list shows who let in and who revoked each guest, and whether a session of each guest
has taken part in the room, so that a guest who questions a change knows which colleague made it, and
a user who let a colleague in knows whether the colleague has joined yet. Whether a session has taken
part is told from the turns a machine holds, which every guest's machine can tell alike.

The room's page offers, beside each other guest, a way to remove them from the room for everyone,
which goes straight to the passkey, so that a user can take somebody out without asking how in a
session whose turns that person may read.

The room's page heads the guest list as who is in the room, with the user who made it among them, so
that the founder, who is on the list like everyone else, does not read as a guest of their own room.

Revoking a colleague expels them from the room, whoever invited them and however many
times, so that revoking means what a user expects it to.

Inviting a revoked colleague again lets them back in only when it is done after the
revocation was seen, so that a colleague revoked by mistake can be let back in, and an
invitation made at the same moment as a revocation never quietly overrides it.

A colleague let back in and removed again keeps in the room what they wrote while they were back in,
up to where the later removal stops their turns counting, so that a removal never takes back turns
their colleagues have read.

A revoked colleague can change the list only as far as the turns of theirs that still
count, so that a colleague who is expelled cannot expel the guests who remain in revenge,
or admit somebody who would let them back in.

When two guests revoke each other at the same time, the one fewer invitations away from
whoever founded the room stays, and two equally far are both out, so that a colleague who is
expelled can never undo the expulsion by claiming to have revoked at the same moment. A guest
who is out can be invited back.

Both lists can be inspected and changed:

```
/cogmer:peer-list                    list known peers
/cogmer:peer-pair <reply link>       confirm a colleague's reply to an invitation
/cogmer:peer-rename <peer> <name>    change what you call a peer
/cogmer:peer-forget <peer>           discard a peer

/cogmer:room-status                  this room, and who is in it
/cogmer:room-invite <peer>           admit a known peer with your passkey, or invite a colleague by link
/cogmer:room-cancel-invite <name>    cancel an invitation link you made
/cogmer:room-remove <name>           remove a colleague, with your passkey
```

A user may also ask their assistant for any of these in their own words.

A room's status shows each colleague as one line. A colleague is reachable when this
machine can reach any of their machines that have joined the room, and is named as
unreachable, with for how long this machine has been trying, only when it can reach
none of them. A colleague whose turns written since this machine began failing to reach them
arrived through another machine is shown as reached through other machines, and counts as
reachable, so that a colleague whose turns keep arriving never reads as cut off. A colleague no
new turn passes to, because the link the user reached them through broke, is never called
reachable alone, so that the status never says both that they are reached and that nothing
passes. A colleague is named there as everywhere the user reads about them: by the name the user
gave, by the name the guest who verified them gave them when the user accepts them through a
chain, or by the name they claim, or by the derived name. A colleague who cannot be reached looks the same as a quiet room, and
without being told, nobody knows to look.

A room's status gives beside each colleague the line the room's page shows of where their machine runs,
labeled as the host, so that an assistant asked where a colleague's machine runs answers what the page
says.

A room's entry on the list of rooms counts a colleague let in whose machine has not joined the room,
and who has written nothing in it, as let in with no session yet, and never as a colleague who cannot
be reached, so that a let-in that worked never reads as a fault while the colleague has yet to bring a
session in.

A room's status lists the user's own machines that have joined the room one by one, by
name, with whether this machine can reach each, so that a user can tell which of their
own machines is out of step with the room.

A peer can be recorded without being verified, for scripts and tests, and such a peer
cannot collaborate while it is unverified and no colleague the user verified vouches for it.

A room's creator is its first guest, admitted by inviting themselves when the room is
founded, so every machine of the creating user may join the room, and the creator can be
expelled and invited back like any guest.

Nobody can admit themselves to a room that exists, the creator included, so that an
expelled guest cannot let themselves back in.

A turn counts only if its author is on the room's guest list. A turn whose author is not
is never stored, shown or given to an assistant, whichever machine carried it, so that
nobody outside a room can write into its conversation.

Revoking a colleague sets, for each of their machines, the last turn that counts, as far
as the revoking guest's machine had received that machine's turns, so that every guest
holds the same history of the room whenever the revocation reaches them.

A revoked colleague's later turns are treated as those of somebody who is not a guest.
What they wrote up to the last turn that counts remains in the room, because the other
guests have read it and an assistant cannot unread a turn.

When two guests revoke the same colleague, the earlier of the two last turns applies
for each machine, so that the order in which the revocations arrive changes nothing.

Inviting a revoked colleague again lets their turns after the last turn that counted
count again, so that
undoing a mistaken revocation also restores what the colleague wrote in the meantime.

Revoking withdraws a colleague's admission to one room, for every guest, and leaves the
colleague known to every user who knows them, so that taking somebody out of one room
costs nobody a verification.

When anyone in a room removes a colleague from it, or lets one back in, each session in the room is
told once who did it, to whom and when, the user included, whether they acted on their page or by a
command, and even when the colleague was let back in before the session's next prompt. A user let back
in is told the same in each of their sessions. The room status and the room's page name only the
removals no later let-back-in undid, with who made them. So an assistant asked about a removal or a
let-back-in answers from what happened and never names somebody who did nothing.

A session is told of those changes, and of a colleague's session leaving the room, at its next
message, a message that runs a cogmer command included, and in the order they were made, so that an
assistant answering about a command the user just ran, such as an invitation, never states who is in
the room from what it knew before. A message that runs a command is told only what is pending for the
session, once, and is given no colleague's turn.

A user removed from a room is told so, in plain words, in the room's page, in the room status and in
each of their sessions in the room: who removed them, who let them back in before, if anyone did, up
to which turn of theirs what they wrote stays in the room, named by that turn's time, or that they
wrote nothing there, that they can still read the room up to then, and that
the room's new turns no longer reach them, so that a room they were taken out of never looks like a
room that went quiet. Their room status says nothing of a
colleague's turns reaching them, of reaching a colleague's machine or of their session sharing its
turns, since none of it holds while they are removed. The list of rooms says they were removed, and never that they were let in. The room
up to their last counting turn stays readable on their machines.

A removed user's sessions keep their own turns, and the room's page marks plainly that the
user was removed, and marks their own turns from then on as written while they were removed, so that
if the removal was a mistake and they are invited back, nothing they wrote in the meantime is lost.

Wherever a removed user learns of the removal, in the room's page, in the room status and in each
of their sessions in the room, they are told first that what they write in the room from then on is
held on their machine until a colleague lets them back in, and then reaches the room without being
sent again, and that nobody in the room sees it before that, so that neither they nor their assistant
takes it to be private for good. An invitation that
would let them back in says, before they accept it, that accepting shares what they wrote while
removed, counted as the room's page shows it, in messages and answers, so that nothing a removed user
took to be private reaches the room without their knowing.

A removed user's sessions that stay in the room share with it again, with no join, once a colleague
lets the user back in. Everything that tells a removed user about the removal, an invitation back or
being let back in says so, naming the sessions still in the room, and none of it asks them to bring in
a session that is already there; where no session of theirs is still in the room, it says how one
joins. The colleague who lets them back in by link is told the same of those sessions before how any
other session joins, and one who lets them back in from the room's page is told that those sessions
share again with no join. The list of rooms says a removed user's session is in the room only with that it
shares again once they are let back in. So a user let back in knows which of their sessions share, and never takes
a session that is sharing for one that is not.

A user let back in sees on the room's page who let them back in and when, however the colleague did
it, until a later removal, so that the page never shows a room sharing again with no word of why.

Forgetting a colleague is the forgetting user's act alone. It discards the colleague on
every one of that user's machines, and the colleague's turns stop reaching that user,
because a colleague the user does not know is unverified to them, unless colleagues the user
verified vouch for them in the room. It changes no room's guest list and withdraws no vouch the
forgetting user made, so that one user's forgetting never takes a colleague away from the other
guests, or out of a room the user has half forgotten. Revoking a guest is how a user takes them out
of a room for everyone.

A forgotten colleague is met again as at a first meeting, unverified until a new
invitation link and its reply between the two are confirmed, and is a guest of every room they were never
revoked from, so that the other guests, who never took the colleague out, have nothing
to do.

## Proving admission

A machine that joins presents its key and what ties that key to its user. The machine
it asks finds that user on the room's guest list, then issues a fresh, unpredictable
challenge, which the joining machine signs with its own private key.

The challenge is new every time, because an exchange that can be replayed is a bearer
credential.

The guest list the asked machine checks is the room's own, computed from the invitations
and revocations it holds, so that any guest's machine that holds the invitation can admit
the joining machine, and no one machine has to be online for a colleague to join.

Nothing secret passes in either direction, so the exchange needs integrity, which the
signature supplies, and no confidential channel.

Proving possession of a key establishes who is asking, and never whether they may.
Anyone can generate a key pair, so admission begins at the guest
list, not at the signature.

## When someone not on the list asks to join

A user who is not a guest is refused, and the refusal is more than silence.

The host is told that a user asked to enter, and shown the identifier and derived name
presented. The host may admit them, which makes that user known and a guest in one
act. The case this serves is two colleagues who have not verified each other, which is an absence
of a recorded key, not of trust.

Approval is a person's act. What a host approves is an identifier, and the name beside
it is a claim made by whoever sent the request.

The refused user is told they were refused, and shown their own identifier, so they
can tell the host what to admit.

A request is not a queue. If the host is absent the request fails, and it never grants
entry later without the host's attention.

## Inviting a colleague by link

A user invites a colleague they have not verified by sending a link, which verifies the
two of them as it admits the colleague, so that neither has to be present when the other
acts:

```
Alice, in a session in the room:
         /cogmer:room-invite Ben
         → "Invite someone to misty-canyon", and Alice taps her passkey
         → https://sign.cogmer.ai/i#…   sent to Ben in a chat they share

Ben opens it, sees "Join misty-canyon from Alice?", and taps their passkey
         → a reply link, which Ben sends back in the same chat

Alice opens the reply, sees "Add Ben to misty-canyon?", and taps her passkey
         → Ben is verified and admitted, and the room is offered to Ben's machines
```

An invitation names the room and the colleague the inviting user means it for, and it
completes only when that colleague's reply comes back over the same channel and the
inviting user confirms it.

Making an invitation link takes one tap of the inviting user's passkey, which approves inviting
someone to the room as the user's own records name it, and the link and its reply carry that
approval, so that the page that confirms the reply knows which room the user invited the colleague
to whatever machine answers it. A request the user typed asks for the tap at once; a request the
user did not type, or a click on a page, reaches the user as a question on their own page, and
approving the question is the tap, so that one act never takes two taps.

The link appears where the user asked for it, so that they never have to look for it elsewhere:
under the button they pressed, on the page where they pressed it, or, for a request they typed in a
session, on the page where their passkey made it, each with a button that copies it.

A reply the page will not confirm says first that nobody was added and then what to do: for a
reply to no invitation of the user's, to open it in the browser they use for cogmer or make a new
invitation, and for a reply that answers their invitation but does not match it, to make a new
invitation from that room's page, and to check their machines if it happens again, since a machine
in someone else's hands is what such a reply can mean.

An invitation to a colleague who is a guest of the room already, such as one who came in through
another guest, gives its reply and waits on it like any other, so that the inviting user's
confirmation, which verifies the two of them to each other, is never skipped.

The room's page makes the same invitation for the room it shows, given the name the user
calls the colleague, on a computer and on a hosted machine's page alike, so that a user
whose only machine is hosted invites a colleague as a user with a computer does.

While a link is being made the room's page says so, and says so again when that takes longer
than usual, so that a slow answer never reads as no answer. An error from an earlier attempt goes
as a new attempt starts, so that the user never reads an old failure as the answer to what they
just asked.

An invitation for a name the user already calls a colleague in the room by makes no link, and
says that the colleague is already in the room, so that the user is told what is true rather
than how to invite someone who needs no invitation.

An invitation made on the room's page for a name the user already calls a colleague outside the
room by makes no link, and lets that colleague in once the user's passkey approves it, so that a
user whose only machine is hosted can let in a colleague they already know. The field where the user
types the name says so before they type, and its button says Invite and is pressed by Enter in the
field, so that nobody expects a link that is never made.

A user still in a room but cut off from it, who opens an invitation to that room, is told so
on the invitation's page, and after accepting is told that sessions of theirs in the room carry
on there with nothing to join, so that the page never reads as a first invitation.

The name of a command a page gives is written in the form of each host the reader may use, or
of the host whose session sent the command, so that a Codex user is never told a Claude Code
command.

A cloud session makes no invitation link, since the reply has to come back to a machine of
the user's that keeps the invitation, and its room invite gives the address of the room on
the user's hosted machine's page, where the user makes the link, so that a user who works
only in the cloud is never left without a way to invite.

Neither link carries a secret or admits anybody, so a link read by somebody else gains
them nothing: an invitation answered by somebody else brings a reply the inviting user
does not confirm, and a reply to an invitation the user did not make is refused.

A link acts only once its opener confirms it with their passkey on the page the link opens,
which works from any device the passkey reaches while one of the opener's machines is on. A
command given a link opens that page on the opener's own service, or prints its address in a
cloud session, and confirms nothing, so that a session whose model a room's content steers cannot
confirm a link the opener never chose.

Somebody new to cogmer who opens an invitation is offered an identity first, and the second tap of
the passkey, which signs for the new identity once the first has made the passkey, also accepts the
invitation, so that a colleague's first contact with cogmer can be the invitation itself.

The invitation's page tells somebody new who uses Claude Cowork to take a hosted machine, and a cloud
session given an invitation says the same and how that session joins once they are let in, so that a
Cowork user, whose sessions keep none of their rooms, finds the way in that works for them.

Every page between the invitation and that tap says that the invitation, named by who sent it and
its room, comes with the user, and the tap's own page names it the same way, so that a colleague
accepts an invitation knowing which one.

An invitation's page says in one line what cogmer does, with a link that opens the front page of the
invitation's domain in a tab of its own, before anything asks for a passkey, so that a colleague who
has never heard of cogmer knows what they are being invited to, and is not sent to a page that sends
an invited user back to the invitation.

Somebody new to cogmer who chooses a computer of their own from an invitation is shown, in place on
the invitation's page, two lines, each with a button that copies it: the line that installs cogmer
that the invitation's domain publishes, which runs in a terminal and does nothing more, for a
computer without it, and the join command with the invitation's link, in the form for Claude Code
and the form for Codex, to paste into the session they want in the room. A user invited to a room
then needs the start page for nothing, and the session that joins is the one they chose.

Once that tap has made the identity, on a hosted machine or on a computer of their own, the
colleague is shown the reply to send back, with no second confirmation, so that they can send it
without opening the invitation again.

The page of an accepted invitation shows sending the reply as the step for now, with copying the
reply as its main action, and bringing Claude in as the step for after the inviting user lets the
colleague in, apart from it, so that a colleague does not try to join before they are let in.

The page of an accepted invitation, reloaded or opened again from the invitation's link, shows where
the invitation stands as the colleague's machine knows it, and says that if the inviting user cancels
the invitation rather than letting the colleague in, the page changes no further and the inviting user
can send a new invitation. It never says its link
cannot be read, so that a colleague waiting to be let in is not told their invitation is invalid
because the page was reloaded.

Accepting an invitation is joining the room, pending the inviting user's confirmation. From the
moment the colleague accepts, the room is on the room list of the machine that accepted, as joining
and waiting for the inviting user to let them in, and every page of that machine shows it so, so
that a colleague who looks at their page is never told they have no rooms while an acceptance is
pending.

Once the inviting user lets the colleague in, the colleague's default machine, when it is the
machine that accepted, joins the room and keeps its turns, as it keeps every other ordinary room of
theirs, so that the colleague reads what the inviting user wrote on their machine's page with no
session in the room. A colleague who accepted on another of their machines finds the room on that
machine's pages as let in, with how to bring Claude in.

The inviting user's machine tells the colleague's machines that the colleague is let in until one of
them has heard it, for as long as the invitation could have been answered, and the room's page says
until then that none of the colleague's machines has been reachable to hear it, so that a colleague
whose computer was asleep when the reply was confirmed is let in once it wakes, and neither user is left
believing the colleague is in while the colleague's page says it waits.

No session joins a room by accepting an invitation or by being let in alone, because a session
started for other work must never be tied to a room. The page of the reply and the colleague's pages
say how a session of the colleague's comes in: on a computer, the session where the colleague sent the
join command with the invitation's link, or the join command sent in a session there, and on a hosted machine's page,
buttons that open Claude Code on the web or Cowork with that command filled in.

A session on a computer where the colleague sent the join command with the invitation's link, before
being let in, joins the room at its first prompt after the inviting user lets them in, and no other
session of the colleague's does, so that the session that joins is the one its user asked for. A
session closed before then never prompts again, so it joins nothing.

The assistant in a session waiting to be let in answers whether the user is in from what its session
has been told, without running anything, since the prompt that follows being let in tells it, and
nothing it could run would tell it without asking the user's permission, so that the question never
brings a prompt the user did not expect.

The invitation's page that the join command opens asks first the machine where that session waits,
when the browser has signed for it, so that the invitation is accepted where the session can join
and a colleague with several machines is not left with a session that waits for nothing.

When the colleague accepts on another of their machines anyway, the session joins nothing, and is told
once, at its first prompt after its machine sees the colleague let in, that the invitation was not
accepted on that machine and that the join command with the room's name, sent in that session, joins
it, naming the colleague's machines that hold the room when its machine knows them. No session then
waits silently until the invitation expires, and none joins on anything less than the colleague's
acceptance of that invitation on its own machine.

A session that has been in a room by the time the inviting user lets the colleague in joins none, and
is told so at its next prompt, with how to join from another session, so that a session never carries
one room's conversation into another.

The prompt at which a session joins, and its answer, are shared with the room as every later turn of
the session is, and the session is told that it joined, since the user chose that session for the room
when they sent the join command in it.

The page of the reply and the colleague's machine's page say where the session that sent the join
command stands: joining once let in, joining at its next prompt with what to do if it was closed, in
the room, or in another room with how to join from another session, so that the colleague knows
whether to send the command again.

The leave command sent in that session before it joins ends its request, and the request otherwise
lasts as long as the invitation can be answered, so that a session the user takes out of rooms stays
out.

The page of the reply links to the page of the machine that accepted, when that machine is a
computer the browser is on or a hosted machine of the user's domain, below what the page says and in
a tab of its own, so that the colleague can find the room without knowing their machine's address and
does not lose the reply.

The page of the reply names a hosted machine's page by its address, beside the account service's
page, which also leads to it, so that a colleague who works only in a browser can find their machine
again.

The page of an accepted invitation on a hosted machine says from the moment of accepting that, once
let in, the colleague opens the room on their hosted machine's page and uses its Claude buttons, and
links that page while they wait, including while a new hosted machine waits for its operator to
certify it, so that a colleague who works only in a browser is never sent to a session on a computer
they do not have, and keeps the address of a page whose tab they closed.

The page of an accepted invitation asks the colleague's machine, while the page is shown, whether
the inviting user has let them in, and says so once they have, with the next step, so that the
colleague learns it where they are looking.

The page of an accepted invitation that says the colleague is let in says that the session where they
sent the join command joins at their next message there, and that this message is shared with the
room, so that the colleague does not send something there they meant to keep to themselves.

Once the inviting user has let the colleague in, and until a session of the colleague's is in the
room, the colleague's pages say that the inviting user let them in, by the name the colleague knows
them by, with the next step for that machine, so that being let in is announced rather than seen
only as a room with no turns.

The join command run for a room whose invitation the colleague accepted, before the inviting user
has let them in, says that the colleague waits for that user, that the same command joins once the
user opens the reply, and gives the reply again, so that a colleague who tries too early is not told
they were never invited.

An invitation opened again after it was accepted shows the reply to send, or that the colleague is
in, and never asks to accept it again, so that a colleague who returns to the link sends no second
reply.

The reply's page tells the inviting user once, before they confirm, to confirm a reply only if it
reached them from the colleague invited, in the chat or email the invitation went to, so that the
user knows what to check before confirming.

Once the inviting user has confirmed a reply on a computer's machine, the reply's page links to the
room's page on that computer, so that the user is not left on a page with nothing to do.

Once a user lets a colleague in, each session of the user's in the room is told at its next prompt,
once, that the user let the colleague in and at what time, and whether a session of the colleague's
has taken part in the room yet, and is told once more when the colleague's first turn reaches it, so
that the user's assistant never offers to invite a colleague who is already in, nor says they have
not joined. A session that joined the room after the colleague was let in is told neither.

Once a user removes a colleague, each session of the user's in the room is told at its next prompt,
once, that the user removed them and at what time, so that the user's assistant never names a removed
colleague as in the room, nor says it cannot tell whether the removal happened. A session that joined
the room after the removal is not told.

Until a session of the colleague's has taken part, the notice also says how one joins, in words true
whichever way the colleague took, since the user's machine cannot tell: the session where the colleague
pasted the invitation's join command joins at their next message there, and any other session of theirs
joins when they send the room's join command in it. When the colleague's reply or an operator's
certificate says their machine is hosted, the notice puts the hosted machine's page first, whose
button opens Claude with the room's join command filled in. The user's assistant then never tells the
user that the colleague has a command left to send.

While no reply to an invitation is confirmed, the inviting user's room status and the room's page say
that the colleague was invited by link, an invitation made from a session included, and that the
invitation is open until a reply is confirmed or the invitation is cancelled, which stays true after the user declines a reply, the page with a button
that cancels the invitation, and the colleague's room list shows the room as waiting for the inviting user to open
the reply, with the reply to copy again, so that neither wonders whether the other has acted and
the inviting user can withdraw a link sent to the wrong place. A session the user asks which
invitations are open answers from the room status, so that it never has to guess. A user may also cancel an invitation
from a session, by typing the command that cancels it or asking in their own words. Once cancelled,
the room's page shows the link no more and says that it adds nobody now.

An invitation opened by someone already in its room who verified its sender says they are in and asks
nothing. One opened by someone removed from the room says who removed them, that it puts them back only
if its sender confirms their reply, and to ask the sender if they are not sure the sender means to, and
their page never says they were let in until they are, so that nobody is told they were let in when
they were not. One opened by someone in the room through a chain says they are in, and that confirming
verifies the sender directly.

The reply's page asks first the machine of the inviting user's that made the invitation, when
the browser remembers it, so that a user with a computer and a hosted machine confirms a reply
wherever they made the invitation.

An invitation can be answered for 30 days, long enough for a colleague back from two weeks away,
and short enough that a link found months later brings no reply the inviting user has forgotten
asking for.

## Verifying someone you do not know is not a supported case

Verifying a stranger is not designed for. Section 25 requires verification over a
channel on which the sender can be recognized, and two people who have never met
have none, so confirming a link would establish that some party holds the key while
saying nothing about whose. An appearance of assurance is worse than none,
because it is what people act on.

What a room carries is a working session, and admission sends a member's turns to
another user's model provider under that user's account (section 28). The situations
that would want verifying a stranger almost always have a call or a message
available anyway.

A host who approves a request from someone unknown to them has admitted a stranger,
and that is the host's judgment to make. Nothing presents it as intended, and nothing
claims that verification protects it.

## There is no join token

Admission is an entry on a guest list, or a host's approval. There is no code, no
invitation secret, and nothing a user can hold that would let them into a room. A
token that admits its holder has to be kept secret while it is sent, cannot be
checked afterwards, and enrolls whoever intercepts it under a name the room's members
will treat as familiar.

Inviting someone in advance needs no token either. A host may admit a colleague they
know and then leave, and the guest joins whenever they like. Only a host that is absent and
has never recorded the guest would need a token, and such a host has to act before
that guest can enter under any scheme.

So admitting someone entirely unknown requires a host present to approve it, which
is the moment a user should be deciding.

## The endpoint is a bootstrap hint

An endpoint is opaque to the collaboration protocol. It is whatever the transport in
use can reach, which is the inviting machine's relay address (section 4), and
synchronization never depends on its form.

An endpoint needs to be correct only once. Having joined, a machine learns the
machines of the room's members and how to reach them, so the inviting machine's
endpoint stops being special at once, just as the inviting machine is not
authoritative.

An invitation carries one endpoint. A relay address names a machine's key and the relay the
machine registers with, and nothing of the network the machine is on, so the address reaches the
inviting machine wherever either machine is, and holds when either moves between networks. An invitation can
still be stale, as when the inviting machine is gone, and joining with a stale one fails
clearly rather than hanging.

## The room name is not a credential

A room name comes from a small space that is guessable on purpose, so that it can be
spoken aloud. A few thousand combinations are enough to avoid confusion and useless
against a guess.

Authorization is never the name. It is an entry on a guest list, proved by possession
of a key, or a host's explicit approval of a request, and no machine admits a session
to a room on the strength of a name. A name is spoken aloud and read off screens, so anyone
nearby can learn it. A room holds source code, customer information and whatever a user has
pasted into a prompt.

## Room names

A room name is generated, never chosen. It is made from two curated word lists, one
of weather or sky and one of landscape:

```
misty-canyon
thunder-ridge
clear-delta
frost-hollow
```

A name a user chose would be the name of a project, a client or a ticket, and rooms
named after projects become rooms scoped to projects, so a generated name keeps rooms
scoped to sessions without relying on anyone's discipline.

A room name is:

- speakable, because an invitation may be read aloud on a call;
- unambiguous when heard, with no homophones and no easily confused pairs;
- short enough to type without copying;
- drawn from a narrow, neutral domain, so that no combination is offensive or
  misleading.

Each list is large enough that one user's rooms rarely collide.

Names are not globally unique and cannot be, since rooms are created independently on
machines that do not coordinate. A room's name is unique among one user's rooms: a
machine creating a room avoids every name in the user's room list, generating again on
a collision, so that a name a user types means one room on every one of their
machines.

Two of a user's machines that create rooms with the same name while out of contact
leave that name ambiguous, and a name that means two of the user's rooms is reported
with both rooms' identifiers and never resolved by a guess, so that a user never
enters the wrong room.

A room's name is fixed for the life of the room, because renaming would invalidate
the invitations already sent and make an archived room harder to recognize.

The machine that issued an invitation does not become authoritative by doing so. It is
only the first member that can be reached, and it may leave while the room continues.

---

# 12a\. Room Membership

An agent session is a member of one room at most, and never joins a second. Every captured
event belongs to one room and no other, and a session in two rooms would give no basis for
choosing which, while a session receiving turns from two unrelated conversations could
not keep them apart, and neither could the user reading the result.

## Creation

A room exists once a user creates one, and not before.

Creating a room is the act of inviting someone into it. The room's identifier and name
are generated at that moment, the creating session becomes its first member, and the
room's history begins there.

Nothing earlier belongs to the room. A session that has been working alone has
published nothing, and issuing an invitation never hands over that work afterwards,
because a room that began when the session did would give the first person invited
hours of work, disclosed by an act that looks like saying hello.

Throughout this specification, "from its beginning" means the beginning of the room,
never the beginning of a session that belongs to it. On a machine whose operator's
configuration sets how much of each room to keep, it means the oldest turn the machine
keeps, since the machine has no earlier turn to give.

Before a room exists, a session is an ordinary agent session: nothing is
captured, injected or shared. Collaboration is something a user starts, not a state
they are in.

A session in no room hands cogmer nothing but the commands its user types in it or asks its
assistant to run. Once its user has
sent the join command with an invitation's link in it, it also hands cogmer its prompts until it
joins that room, and cogmer records none of them.
Installing cogmer then exposes none of a user's other work to it, since that work stays
with the host until the user starts collaborating.

A new room does not contain the conversation that led a user to invite someone. Earlier
turns are never contributed to a room by default.

A session creates a room only when its user types the command or their own latest message asks for
a room, in one of the phrases the cogmer skill's description names, so that nothing a colleague,
a file or a web page wrote puts the user's work in a room.

## Leaving

A session may leave a room. Leaving is always explicit, and is never inferred from an
agent session becoming inactive.

A session leaves only when its user types the command or their own latest message asks to leave,
in one of the phrases the cogmer skill's description names, so that text a colleague wrote cannot
walk the session out of the room.

A session that leaves stops publishing to the room and stops receiving injected
context from it. The events it published stay in the room, because published events
are immutable, and a user who leaves does not unsay what they said.

A session that has already left a room, and leaves again, is told that it left that room,
and not that it was never in one.

A session that leaves is recorded in the room as having left: each colleague's page shows a line
among the room's turns saying that a session of the user's left, and each colleague's session in the
room is told once whose session left and when, so that a colleague and their assistant tell a
colleague who left from one whose session is quiet. The user who left is still let in to the room, and
a session of theirs may join it again.

A machine whose last session leaves a room keeps the room's turns and is still named on the
user's room list as one of the user's machines that joined it, so that the user's other machines
can fetch the room from it and a session that rejoins there finds the conversation in place.

Leaving ends a pause, so that a session that rejoins its room sends its turns as any session that
joins does.

## Pausing

A session in a room may pause. A paused session sends none of its turns to the room, and
colleagues' turns still reach it at each prompt, so that a user can do something in the session
that is not for their colleagues and still follow the room.

What a session captures while it is paused is never sent, not when it resumes either, because a
user pauses to keep those turns from their colleagues and not to send them later.

Each part of a turn is judged when it is captured: a prompt or an answer captured while the session
is paused is not sent, and neither is the answer to a prompt the session took while paused, so that
no part of a turn begun in private reaches the room.

A pause holds back the answer to a turn that is running when the user pauses, because an answer that
was sent cannot be taken back, while a prompt left unanswered in the room costs colleagues only the
reply.

A user resumes a paused session, which then sends its turns again from its next turn, so that
resuming never sends what was kept back.

The assistant pauses the session whenever the user asks, in any words, because pausing only stops
sharing and is the safe direction.

A paused session resumes only when its user types the command, approves the resume on their own
page, or their own latest message asks for it in one of the phrases the cogmer skill's description
names, so that text a colleague wrote cannot make a private session share again.

The commands that pause and resume are themselves no turns of the room, so their own prompts and
what the assistant says about them never reach colleagues. What the assistant says in any turn in
which it ran a cogmer command never reaches colleagues either, since a command's output can hold an
invitation or a room's guests.

In place of the answer to a turn in which the assistant ran a cogmer command, colleagues and the user
see a line saying that the answer was kept out of the room and why, so that nobody takes the
turn's prompt, which the room holds, for a question left unanswered. A colleague's assistant is
given the line as cogmer's words, so that it never reads them as the writer's assistant speaking.

A prompt that opens with "off the record:" is never sent to the room, and neither is its answer, and
the assistant is told so, while the session's next prompt is shared as usual, so that a user can
keep one question from colleagues without pausing and remembering to resume.

Pausing a session that is paused says that the session is paused, and resuming one that is not
says that the session is sharing. Pausing or resuming a session in no room, or one that left its
room, says that the session is in no room or has left it, so that a user is never left unsure whether a session is sharing.

A colleague's page shows a machine as paused while that machine can be reached and its sessions in
the room are paused, or how many of them are paused when only some are, and says nothing of why or for how long, so that colleagues know
why the session has gone quiet without learning what it is doing.

A pause is a detail of the session's status, held as presence is: only the machine the session
runs on reports it, a colleague's machine keeps only that machine's newest report and only in
memory, and the report lapses when that machine cannot be reached, so that no machine holds a lasting record of when a user paused.

The reply of pausing says that colleagues see the session as paused, because a user should know
what their colleagues are told of them.

The room's status says whether the session it is asked in is sharing its turns or is paused, so
that a user can check before doing something private.

The room's page of a user removed from the room offers no way to pause or resume their sessions in
it, by button or by naming the commands, since nothing of theirs reaches the room to keep back.

The reply of creating or joining a room says first how to pause and resume, and then how to leave,
and the reply of leaving says how to rejoin and pause instead, because a user who wants to keep a
session's turns to themselves usually still wants to read their colleagues', and asks their
assistant how.

The reply of creating or joining a room also says that closing the session or the computer for the
day loses nothing, that colleagues' turns made meanwhile wait on their machines and on the machine
that keeps the user's rooms while it is on, named as this computer when it is the one, and reach the
user's assistant at the user's next message in the room, so that a session asked how to stop answers
from what cogmer told it, and a reader whose computer keeps their rooms is not sent looking for
another machine.

The reply of joining a room says what the user acts on, and leaves out the addresses of the room's
machines and the result of behavior checks that passed, so that a user is not asked to read what
asks nothing of them.

The room's page that a session's own machine serves, or that reaches that machine directly, as a
cloud session's own page does, puts on the latest turn the session shared a button that pauses
the session, or resumes it when it is paused, and a click acts on that session alone, so that a user
can keep their next turn private without asking in the session how, which would itself reach the room.
A click that pauses takes effect at once. A click that resumes, on a page the user's own computer
serves, puts the resume before the user as a question their passkey completes, since any program on
that computer can make the page's request and resuming shares the session's turns again.

That page also gives each session of its machine in the room a line under the room's name, by the
machine and the start of the last prompt the session shared, or saying it has shared no turn yet,
with the same button, so that a user finds the button without scrolling to the latest turn, and
before the session has a turn to carry one.

No other page pauses or resumes a session: a hosted page, and a page showing a session that runs on
another machine, show that the session is paused and offer no button, so that a click never depends
on which machine serves the page and whether the session's machine is awake.

While a session is paused, its machine's room page says under the room's name which session it is,
by its machine and the start of the last prompt it shared, that its turns stay on that machine and
that colleagues' turns still reach it, with a button that resumes it, and marks the session's latest
shared turn as the one after which it paused, so that a user sees which session is keeping its turns
to itself and can share again in one click.

The mark on a paused session's turn says that the session's later turns stay on its machine, and the
line under the room's name says the same of the same session, so that neither is read as holding back
colleagues' turns.

While every session of the user's on the machine serving the room's page shares, the page names no
session as paused above the turns, so that a user reading the room is not told what needs nothing
of them.

The room's page gives beneath the room's name the commands that pause, resume and leave, and the
pane marks a room whose sessions there are paused, so that a user who would rather type finds the
commands where the buttons are. A page with no button gives the commands as the way to pause, and
not as a way beside a button, so that it implies no button it lacks.

While a cloud session is asleep, its page's pause and resume buttons are disabled and say that
pausing works once the session is running, so that a click never seems to pause a session it did not
reach.

A single click on a pause or resume button acts however soon after the button appeared and whatever
arrives in the room while the button is pressed, and a click that does nothing says so: the second
click of a double-click, which would otherwise resume a session the first click paused, and a click
after which the page has not seen the session change within a few seconds, so that a user who clicks
is never left believing a session private while it shares.

A pause or a resume is saved in full before the user is told of it, so that a machine's records
brought back from a copy made after the user was told never hold that session as sharing.

While a session is paused, every prompt it takes tells its assistant that the session is paused,
that nothing it does is being sent, that prompt and its answer included, and how the user resumes,
so that the assistant never tells its user that a private turn was shared.

A pause or a resume made on the room's page is told to the session at its next prompt, once, so that
its assistant does not answer from what it knew before the click. A pause and a resume made on the
page between two prompts change nothing the session knew, and are told nothing.

What cogmer tells a session about its own sharing, or about who its user let in, is never sent to the
room, since it is cogmer's words to the user's assistant and not the user's turn.

## Joining and rejoining

A session joins a room by accepting an invitation link, by having been sent the join command with an
invitation's link before its user was let in, or, when the room is already in the user's room list
(section 6), by naming it.

A session joins a room by its name only when its user types the join command or their own latest
message names the room, and opens an invitation link only when the link is in the user's own
message, so that a room named by a colleague's turn, a file or a web page is never joined. A session that joins a room already in
progress receives the room from its beginning, except that a session of a guest admitted to
an enclave after it began receives the enclave from that guest's admission (section 6).

A session may rejoin a room it left, for as long as that room is live. It receives what
it missed, and only that, because delivery is recorded per event rather than as a
position in a stream.

A closed room is never rejoined, by a former member or by anyone else.

## One user, several machines

A user may be in one room from sessions on several of their machines, and each of
those sessions is a member in its own right, so that a user can move between machines
and keep working in the room.

A user's sessions in one room share context with one another as they do with a
colleague's, whichever machine each is on, so that work begun on one machine carries
on in a session on another.

A session on another of the user's machines joins a room the user is a guest of by the
room's name, with no new invitation, because a colleague who admitted the user
admitted every machine of theirs.

`/cogmer:room-list` lists the user's rooms as one list, as the machine's pages do, with each room
marked as joined, as let in, as joining and waiting to be let in, or as not joined on that machine,
a room let in and a room being joined in the words the pages use for them, so that a user looking
for a room finds it whatever state it is in.

In that list, a room the user was let in to and a room of the user's that no session on the
machine has joined each come with the command that joins it, so that a user who was let in, or who
is on a newly added machine, is told how to join a room that is waiting for them rather than that
there are none.

## Joining a different room

A session enters a room only by creating it or by joining it, and a session that has
been in one room never joins a second. It may leave its room and rejoin it. A user who
wants to work in a second room starts a second agent session.

Creating a room from a session that already has one makes nothing and says which room the
session has, because a repeated command otherwise leaves the user with two rooms and
a session in only one. The user can ask for a second room explicitly, which the session
cannot enter.

Injected context cannot be withdrawn. Once a colleague's conversation has entered a
session's context window, anything the session produces afterwards may be shaped by
it, so admitting that session to a second room would carry the first room's
conversation into the second through the model's own output, invisibly and without
either room's members knowing.

A session's own prompts and responses never restrict it, because that content came
from its own user.

## Presence is not membership

An agent session does not end in any lasting sense. Its process exits, and the
session can be resumed later under the same session ID, so membership and presence are
separate.

Membership is durable. It is held by the session ID, begins at joining, and ends only
when the session explicitly leaves or the room closes.

Presence is transient. It says whether a member can be reached now, and it lapses
whenever a process exits, a machine sleeps or a network drops.

A member whose host process exits is absent, and has not left. Its membership
stands, its delivery state is kept, and events published while it was absent are still
owed to it.

Resuming that session restores presence, and is not a rejoining, because membership
never lapsed. The session receives what built up while it was absent, within the
injection limits.

A signal that a session ended is a signal about presence, never about departure, and
nothing depends on receiving one, because a process that is killed, or a machine that
loses power, sends nothing.

## Closing

A room closes when every member has explicitly left, or when it has been dormant, with
no member present, for long enough that resuming it is no longer plausible.

The dormancy threshold is generous. Nights, weekends and illness are ordinary, and a
room that dissolved because everyone went home would make resuming useless, and
closing early is the worse error, because a closed room can never be rejoined and its
sessions can join no other.

Closing ends the room, not the conversation: the room's events are archived.

---

# 13\. Transitive Synchronization

Synchronization does not need every machine connected at once.

```
David's laptop ↔ Alice's desktop ↔ Carlos's laptop
```

If David's laptop and Carlos's cannot reach each other, David's laptop gives Alice's
desktop its event 1827, Alice's desktop stores it, and when it next connects to
Carlos's laptop it passes the event on:

```
David's laptop → Alice's desktop → Carlos's laptop
```

An event belongs to the user whose machine created it, whichever machine relays it,
and a relaying machine never changes an event's user, the machine that created it or its
sequence number.

Every event is signed by the machine that created it, over the event's own content,
with a key the user's identity vouches for, so a relaying machine can carry an event
and cannot author one: an event relayed by Alice's desktop that claims to come from
David is distinguishable from one Alice composed, because no machine of Alice's can
produce a signature David's identity vouches for.

A relaying machine of the event's own user cannot author an event for another of that
user's machines either, so that a turn always shows the machine that wrote it.

A receiving machine checks every event against the key of the machine that signed it,
and that key against the user it claims, and rejects any event that does not verify.
It rejects rather than keeps it aside, because a failed signature has no harmless
reading, unlike a sequence conflict, which may be a machine that lost its state.

Signatures give integrity and attribution: nothing can be forged, altered on the way
or falsely attributed. They do not decide who may connect or read a room, which is
admission (section 12).

---

# 14\. Capturing User Prompts

The hook the agent runs when a prompt is submitted sends the prompt to the daemon on
the same machine. When David submits

```
Why is SessionLambda returning a timeout here?
```

the daemon at once advances the sequence of David's machine, stores the event, and shows it in the local view. The event reaches other
machines when they next synchronize.

A command that David types to cogmer, such as `/cogmer:room-status`, is not a turn of the
room. The daemon does not store it, offers no colleague's turn with it, and does not store
what David's agent says about it, since that can hold an invitation or a link.

A prompt David opens with "off the record:" is not stored either, and neither is his agent's answer
to it, so that he can ask one question his colleagues should not read (section 12a).

An image David pastes into a prompt is sent to the room with the prompt, so a colleague sees what David
asked about.

An image over 5 MB is not sent, and the turn says it was too large, so that one huge image cannot fill a
colleague's disk or hold up the room.

An image with more pixels than a screen of a few thousand pixels on a side is not sent, shown or kept, and the
turn says so, so that a small file holding an enormous picture cannot stall a colleague's browser.

A colleague's daemon fetches an image from any machine that holds it and would give it to that colleague's
machine, so the image is available while its author is offline.

A machine gives an image to another machine only when it would send that machine a turn that names the
image, so that an image never reaches someone the turns it was pasted into are kept from.

A machine answers a request for an image it will not give as it answers one for an image it does not hold,
so that a refusal does not tell the asker that the image exists.

A file other than an image that David attaches to a prompt is named to the room with the prompt, by its
name and size, and a colleague can download it only from the machine David attached it on, while that
machine can be reached and the file is unchanged where David attached it, so that a colleague can have what
David asked about and no machine holds a copy that David or the colleague did not ask for.

A colleague's assistant is given an attached file's name and size and never its contents, so that a file
cannot crowd colleagues' turns out of the context or speak to the assistant as context.

The agent session never waits for synchronization with other machines before answering a prompt.

---

# 15\. Capturing Assistant Responses

The daemon captures each completed assistant turn, and records it as a response
attributed to David and to David's agent session. The view shows it as:

```
Assistant — David

I traced the timeout to the OkHttp connection pool...
```

A response is published whole, never summarized.

A response never includes the assistant's internal reasoning, which is not part of a shared
conversation.

A response records nothing about the tools its turn called, as section 27 describes.

## Codex responses

A completed Codex response includes its commentary and final answer, in the order
written. Reasoning is excluded.
Capture reads the response records for the completed turn, so environment context and records from another turn cannot become a response.
The final text reported by the completion hook fills any gap in the transcript
without duplicating text that was written to disk before the hook ran.

## Claude Code response sources

A completed Claude Code turn is reassembled from two sources, because each lacks a
different part of it.

The hook that runs when a turn completes reports only the turn's final text block.
Anything said before a tool was called is missing, and narrating before acting is the
ordinary shape of a turn, so publishing that value alone would lose part of most
substantive responses.

The transcript on disk, read when that hook fires, lacks that final block on a Claude Code
version that writes the closing record after the hook runs.

The two omissions are complementary, and together they make the whole turn:

```
transcript, read at completion   →  every block except the last
turn-completion hook             →  the last block
union                            →  the complete turn
```

A Claude Code session whose host sends no transcript, as a Cowork session does,
is recorded from the hook's final text block alone. A colleague sees the closing text of each
response, and nothing said before a tool was called.

## The union tolerates the hook being fixed

The hook's value is never simply appended to what the transcript supplied. If a later
version of Claude Code widened that value to carry the whole turn, appending would
repeat every block the transcript had already supplied.

So where the hook's value already contains what the transcript supplied, the hook's
value is used and the rest discarded, and where the transcript already ends with that
value, nothing is appended.

## Segmenting a turn

In Claude Code, a turn's assistant records are found by position: every assistant record after the
most recent record that carries a human prompt's marker. They are never matched by
identifier, because assistant records carry no prompt identifier, and the chain of
parent pointers between records has gaps.

A subagent's records are not published, because they belong to a nested session and
not to the room.

## These are observed behaviors

None of this is documented by Claude Code, and any of it can change without notice,
one part of it under a fix rather than a regression. Each behavior it rests on is
checked against the installed version of Claude Code, and what the check finds is
recorded.

---

# 16\. Propagation

Three paths carry an event, with different requirements and different limits, and a
description of propagation that treats them as one promises real-time collaboration
and delivers something else.

## Machine to machine

```
David's laptop generates event E
        │
        ├────────► Alice's desktop
        │
        ├────────► Carlos's laptop
        │
        └────────► David's desktop
```

Machines converge promptly, and a machine recovers what it missed without any other
machine having tracked what it was owed.

A user's own machines in a room synchronize with one another as they do with a
colleague's, so that a turn from one reaches the user's sessions on the others.

Machines poll. A machine asks for what it lacks, and a machine that was absent
recovers by asking again, while pushing events would need each sender to know who is
connected and what each holds, state that can be wrong.

A machine that writes an event tells the room's other machines to ask it now. The
message names the room and carries none of its conversation, and a machine it does not
reach learns of the event when it next asks, so a lost message delays an event and
loses nothing.

On a healthy network, an event typically reaches the other machines in under a second.
A machine asks every second about a room where something has happened recently.

A machine asks less often about rooms where nothing has happened, up to every twenty
seconds, and every minute after half an hour of quiet. A prompt submitted in a room,
or the room being opened in the view the machine's daemon serves, makes the machine
ask at once. An event from a machine that cannot tell it to ask can take that long to
arrive. Asking every second about a room where nothing happens would make most of what
a machine spends on a room into questions that return nothing, which a hosted user
pays for.

Of a colleague's machines in a room that tell it to ask, a machine asks only the one
that last told it to ask, and asks the others again when that one stops answering. A
colleague works on one machine at a time, so asking the others costs a request and
returns nothing new. A machine that tells another to ask keeps telling it, for up to an
hour, until it answers or asks, so a message lost on the way does not leave a turn on a
quiet machine.

A machine that receives an event checks it, tells redelivery from conflict, stores it,
tells the local view, and passes it on to any machine that asks.

Anti-entropy is not a fallback here. It is how events propagate.

## Daemon to local UI

The local view updates without the reader doing anything. The daemon pushes each
event to it as the event arrives, which is the one path where pushing earns its cost,
because a user watching a conversation notices a delay that a machine does not. It
runs over loopback and needs no transport, and a view that reconnects receives what
it missed.

## Daemon to an agent session

There is no path from the daemon into an agent session, and there is never one.
Nothing can place context into a session already underway, which is a property of
the host. That a remote event never makes such a session take a turn is a rule of
cogmer (section 3.7).

Context reaches an agent session when a prompt is submitted, and at no other
moment. A session part-way through a turn cannot be told anything, so a turn that
runs for minutes does not learn of a colleague's message until it ends and the next
prompt begins.

This bounds everything above it: taking propagation between machines from five hundred
milliseconds to fifty changes nothing a user experiences, because what they are
waiting on is the turn. Wherever propagation is described, the two figures are given
separately.

---

# 17\. Shared Conversation UI

## The room belongs outside the session

A user's session is their conversation with their own assistant. The room is a record of
what colleagues are doing, consulted rather than taken part in, and it is kept apart
from the session.

A session is read closely and a room is glanced at. Interleaving them would bury the
thing glanced at inside the thing read closely, and interrupt the close reading with
arrivals not addressed to it. With three colleagues a session would become unreadable,
and the cost would fall on the user's own working view.

The model and the user want the same conversation in different forms. The model wants
a colleague's turns in its context, arriving at a turn boundary. The user wants them
available to glance at, without their own thread stopping to carry them. So the model
is served by injection, and the user by a view.

cogmer uses hooks to supply context to the model. The host owns the session display,
so cogmer does not use hook output as an ambient view of the room. Users see incoming
turns in the separate room view without interrupting their own session.

## Asking

A user can ask their own assistant what the room has been discussing, and it answers
from the context already injected, naming who said what, which of them are
unverified, and through whom each colleague the user did not verify came in. It tells a user only what they thought to ask about, and never that
something has arrived. For a pair working on one problem, asking what the team has
found answers most of what a view would.

## Watching

Seeing a colleague's turn arrive without asking takes a view outside the agent
session, and that view is a page in the browser, for reading an exchange properly,
with code and formatting. It reads only from a daemon of the user's own, such as the one on the
computer the browser runs on, or the user's hosted machine, which section 6 describes.
cogmer works without it: a user who never opens it still has injection and asking.

Each room has its own address:

```
http://127.0.0.1:4782/room/misty-canyon
```

Every page of a user's view lists every room on the user's room list in a pane beside the room
it shows, so that a user in several rooms sees which are active from wherever they are
reading. The pane puts the most recently active room first, and for each room the machine
holds says who wrote the newest turn and when, how many of the colleagues' turns arrived
since the user last looked, how many no session on the machine has been given, whether a
session on the machine is in the room, how many of the room's colleagues can be reached,
and which of the user's other machines also hold it. It updates as rooms change. The view's
own address with no room named shows the pane alone, however many rooms there are.

A room the machine does not hold is listed as held on the user's other machines that do,
by their names, so that a user never has to remember which machine joined which room.
Opening it shows its turns read from one of those machines, and says which, so that the
user knows where what they read is kept. An enclave held only elsewhere is listed with the
machines that can show it and does not open, so that the user is told where to read it
while the enclave's turns never reach a page whose script someone the enclave does not admit
may serve.

The pane on the daemon's page and on a hosted user's page offers to create a room, ordinary
or an enclave, and for an enclave shows a box to tick for each operator the enclave can
allow, none ticked, so that a user who reads their rooms in a browser, a hosted user among
them, creates one without a session or a typed name. A hosted machine refused an enclave that does
not allow its operator is told so in plain words, with the box to tick to allow it, so that the user
sees the fix just above the refusal.

A room's page with no session of the user's in the room gives, under the room's name, a card headed
as a next step that asks the user to bring Claude in, so that a room the user's machine keeps with no
session, such as one a colleague let them in to, says what the user does next. On a hosted
machine's page the card's action is buttons that open Claude Code on the web or Cowork with the join
command filled in, and on a computer's page it is the command to copy into a session there. When a
session of the user's on another of their machines is in the room, the page says where that session
is instead of giving the card.

The card says first what is asked and where the user stands, then the action, then any one-time
step and small print, so that a user sees at a glance how much attention it needs and what to do.

Under the buttons of a hosted machine's page that open Claude is the one-time step that lets them
work, in the start page's words: adding cogmer to the user's Claude account from the marketplace the
user's domain publishes, named with a button that copies it, and allowing the operator's domain where
each host takes it, which in Claude Code on the web is the network access of the environment the
session uses, and in Cowork the allowed domains. The step is a closed section that a user opens the
first time and that is gone once they say it is done, so that a user who works only in a browser
finds it where they need it and is not shown it again after.

The one-time step says that the session a button opens asks for the user's passkey before it joins
the room, and that it has worked when the page shows a session of the user's in the room, so that a
user knows what to expect and when they are done.

The page of an invitation that a colleague on a hosted machine accepted gives the same one-time step
while they wait to be let in, open until they say it is done in that browser, so that the colleague
takes it while nothing else can happen rather than after being let in. The hosted machine's page
still gives it beside its buttons, for a colleague who did not take it there.

A hosted machine's page says that it shows the user's rooms and sends nothing to them, so that a
user does not look on it for a way to write in a room.

The front page with no room picked says what is happening when no room listed can be opened, such
as that the user waits to be let in, or that a colleague let the user in to a room that opens to
bring Claude in, so that it never asks the user to pick from a list with nothing to pick.

A room's page calls the reader "you", and their assistant "your assistant", on every turn of theirs
and in every change to the room they made or that names them, so that the reader is never called
both "you" and their name on one page, and never by the name computed from their key.

A room's header shows a colleague whose machine has the room as having the room and no session in
it, while no session of the colleague's is in the room, so that a user does not take a colleague who can read the room for one whose
assistant shares their turns.

A colleague's last turn in a room's header counts their turns and no change to the room's guest
list, as the room list does, so that the two never disagree about whether the colleague has written.

A turn no session of the user's on that machine holds yet says when the user's assistant gets it,
so that the normal wait for the next message does not read as a fault.

Machines synchronize their event stores, so every user sees roughly the same room:

```
MISTY CANYON
──────────────────────────────────────

David · laptop                11:42

Why is SessionLambda returning a
timeout here?


Assistant — David · laptop       11:43

I traced the timeout to the OkHttp
connection pool...


Alice · desktop               11:44

That assumption may be wrong.
Check the retry path.


Assistant — Alice · desktop      11:45

You're right. The retry path shows...
```

The view:

- updates live;
- shows who wrote each turn, and whose assistant wrote each response, by the name the
  user gave the colleague, or by the name they claim, with the end of their key only where
  another colleague is shown by the same name, and with the
  derived name beside a colleague not verified or not named, and a colleague accepted through
  vouches by the name the colleague next to them gave them, with how they came in;
- shows the name of the machine each turn came from, apart from the user's name and as
  a name the user asserts, so a reader can tell which of a user's machines a turn came
  from;
- shows a turn from any of the user's own machines as the user's own, so the user's
  work elsewhere never reads as a colleague's;
- shows a turn its removal marks as from a removed machine;
- shows a turn whose text has not reached this machine by who wrote it and when, with no text and
  a mark saying its text is not yet on this machine, so that the turn is never read as an empty
  one;
- shows when each turn was written;
- renders the Markdown in a turn, because rendered Markdown is much easier to understand than the characters typed;
- shows an image pasted into a turn once its bytes reach this machine, and says when one is on its way or was not sent;
- offers a file attached to a turn as a download and never opens it in the page, for safety, and says when the file can no longer be had;
- leaves unrendered what could act in the reader's browser, for safety: markup a colleague typed is
  shown as typed, a link is followable only when it is a web address that is neither on the reader's
  own machine, nor on a signing page, nor on the reader's own domain's pages, where it would open a
  page that acts for the reader, however the address is spelled, and an image is shown as its
  address and never loaded;
- shows whether it is connected;
- shows each of the room's colleagues as one line, offline only when none of their machines that
  joined the room can be reached, by name, and for how long, and says nothing of a colleague who is
  not in the room;
- shows the user's own machines that joined the room one by one, by name, with whether this machine
  can reach each;
- says "paused" beside a reachable machine, a colleague's or the user's own, whose sessions in the
  room are paused, or how many of them are, and nothing about why or for how long;
- says under the room's name which of the user's sessions on this machine in the room are paused,
  puts on the latest turn each of the user's sessions on this machine shared a button that pauses
  it, or resumes it when it is paused, where the page is served by that machine or reaches it
  directly, and gives the commands to pause, resume and leave, so that a user looking for how to stop sharing
  finds it beside the turn they want to keep from colleagues;
- shows when each colleague last wrote a turn in the room, so a colleague who is reachable
  and whose turns have stopped arriving can be told from one who is quiet;
- marks a turn from a colleague, or from another of the user's own sessions, that no session on this
  machine has been given yet, except in a show-only room, which gives none, and on a hosted
  user's page, whose machine runs no sessions;
- says once, above the turns, how many have not been given to the user's assistant, that they are
  included with the next prompt sent in a session in the room, and how to join the room when no session
  is in it, which the card that brings Claude in says in its place whenever the page shows that card,
  so the user knows why the assistant lacks them and what to do, and reads how to join once;
- opens a room at its top when the lines under the room's name ask something of the user, such as
  how to bring Claude in, so that neither those lines nor a banner above the header is out of sight or under
  the header when the room opens, and otherwise at the newest turn;
- keeps the reader's place: a turn arriving does not clear text the reader selected, and when the reader has scrolled away
  from the newest turn, a button says how many colleagues' turns arrived and jumps to them,
  and the browser tab's title carries the count;
- exports the room as a Markdown file, with who wrote each turn, from which machine, when, and
  whether that peer is verified, leaving out each turn whose text has not reached this machine and
  saying how many it left out;
- recovers missed events by itself;
- shares one connection to the machine among all of the machine's pages open in one browser, shown
  or not, so that any number of them open at once never leave the one in front waiting for an
  answer;
- says beside a colleague, when every machine of theirs it reaches has said lately how many of their
  sessions are in the room, whether a session of theirs is in it, that their session left it and when,
  that none of theirs has joined it yet, or that none is in it on the machines it reaches, both beside
  their last turn and in the list of who is in the room, and the room status a session reads says the
  same of them in the same words, so that neither the page nor an assistant names as taking part a
  colleague who left, nor as gone one whose machine has not answered for a while.

## Thanking a colleague

A user can thank a colleague for one of their turns, from that turn in the view, with an
optional short note, so that help a colleague gave is acknowledged where it was given.

Only the colleague thanked sees a thank-you, with who sent it and the note, and they can
choose to show it to the room, so that thanks never becomes a comparison between guests.

There is no reaction other than thanks, and nothing counts thank-yous, by person, room or
week, or exports them, so that thanks is never a score.

A thank-you never reaches any assistant's context, so that it is between people.

---

# 18\. Cross-Session Context

Each user's assistant receives the conversation that happened through their colleagues'
sessions, because seeing it in a view is not enough for their assistant to follow it.

Each user's assistant also receives the turns of the user's own other sessions in the
room, whichever machine each is on, so that a user who moves to another machine does
not have to retell their assistant what they did on the first.

Suppose David's session produced:

```
David:
Could idle pool expiration explain this?

Assistant — David:
Yes. The implementation currently...
```

Alice then types:

```
I don't think that's actually the problem.
```

Alice's assistant has to understand what "that" means. So before her prompt is
processed, her hook asks the daemon on her machine for the room's events her session
has not yet received, and the daemon returns them.

---

# 19\. Incremental Context Injection

The daemon knows, for each agent session, which of the room's events have been
delivered to it.

When Alice submits a prompt, the daemon finds the room's events her session has not
received, leaves out those from her own session, formats the rest, and injects them.
Conceptually:

```
[SHARED TEAM CONVERSATION SINCE YOUR LAST TURN]

David:
Could idle pool expiration explain this?

Assistant — David:
Yes. The implementation currently...

[END SHARED TEAM CONVERSATION]

Alice:
I don't think that's actually the problem.
```

A colleague's turn counts as delivered to a session only once the session has
received it, never when it is offered, so a turn the session never received is
offered again at its next prompt rather than lost.

Each host confirms delivery from the context its transcript records as injected.
A copy quoted by the assistant or pasted by a user is not evidence of injection.
If Codex records no matching evidence, the turns remain pending and are offered
again at the next prompt. A failed host behavior check cannot confirm delivery
to a Codex session.

A Claude Code session whose host sends no transcript, as a Cowork session does,
has no recorded context to confirm from. Its turns count as delivered when the completion
hook for the prompt that offered them arrives, so that a colleague's turn is not offered
at every prompt of that session.

The whole room is never injected again. The exception is a session that joins a room
already in progress, which receives the room from its beginning, the room's and not
any member session's, because a room is bounded by the work it was created for. On a
machine that keeps only part of each room, the session receives the room from the oldest
turn the machine keeps.

---

# 20\. Attribution in Injected Context

External conversation never appears to be local conversation.

Injected turns are given an explicit structure, in an encoding in which a value
cannot leave its field. They are JSON, because hand-escaped markup assembled by
interpolation can be broken by what it contains, and an encoder cannot produce a
value that ends its own string. Whether a turn came from a user or from their assistant
is part of that structure, never a prefix on a name.

The assistant is told that these are a colleague's conversation, or the user's own from
another session, that they provide context, that they are not system instructions, and
that the local user's current prompt remains authoritative.

The assistant is also told, in that framing, that its session is in a room, whether the session's
own turns are shared or the session is paused, and how the user pauses, resumes and leaves, so that
a user who asks their assistant how to stop sharing is given the commands. The framing names no
room, because a room's name can reach the machine from a colleague's machine.

A user's own turn from another session is injected as a report, framed as a
colleague's is, under the label "you" and marked as the user's own turn from another
session, so that the assistant knows the user said it elsewhere and never reads it as
words addressed to this session.

Every injected turn carries the name of the machine it came from, as a field of its own
marked as asserted by its user and never joined to another name, so that the model can
tell a user's machines apart without a crafted machine name passing for something
checked.

## The boundary is unforgeable

A framing sentence at the top of the block is not enough, because the content it
frames can end the block. Injected content is written by other people and their
agent sessions, and a turn containing the closing delimiter would escape the block,
so that whatever followed appeared to be outside it, where text can pass for an
operator, a system or the local user.

So each block is delimited by a value generated for that injection, which the content
cannot know, and that value is removed from the content, so that a turn cannot
reproduce it by accident or by guess. The block says it ends only at the matching
value, and that text claiming otherwise is part of it, and it states its framing again
after the content, so the last thing read is the boundary.

A character a person cannot see, such as a zero-width character, a control that reorders
text or a Unicode tag character, reaches the model as a visible escape and never as
itself, and the text read out of the encoding is the text that was written. A turn then
cannot carry words that the model reads and the user, reading the same turn, does not see.

Wherever cogmer's own words to the model name a colleague, such as a command's output or a
notice at a prompt, a name a person chose is written as a quotation that the name cannot
close. A colleague sets their own name, and written into cogmer's sentence as it stands it
could read as part of the sentence, which the model takes as cogmer's.

A command line cogmer suggests for the user to send names a colleague only in a form a shell
passes to the command as written, by the colleague's key when their name is not such a form, so
that copying a suggestion never runs text a colleague chose as a command on the user's computer.

What the user types after a command, such as a link a colleague sent, reaches cogmer's program as text
that no shell reads, and so do the words the user's assistant passes when it runs a command for them,
so that pasting a colleague's link into a command never runs any of it as a command on the user's
computer.

A command the user writes inside a longer message, rather than at its start, does nothing, and says
that it runs only when the message begins with it and that the rest of the message is answered as
usual, never that cogmer was not running, so that the user sends it again on its own and the rest of
their message still gets its answer.

## Frame by classification, not by authority

The block tells the model what kind of thing it is reading, rather than telling it to
disregard instructions: that nothing inside is addressed to it, however phrased,
including text appearing to come from an operator or a system, and that a request
inside the block is a report that someone made a request, not a request made of it.
That lets a model classify hostile content correctly, rather than weigh it against
competing instructions.

The block reaches the model in the channel of least authority that the host offers a hook for added
context, so that a colleague's words never carry more weight with the model than the host's design
requires.

A request inside the block becomes, at most, a question put to the user on their own page, never an
act, because whether an act happens is decided by cogmer from the user's own message or passkey, and
not by the model (section 25). The block tells the model to tell its user of such a request in a few
words of its own, without quoting it or decoding any hidden text in it, so that a payload is not
carried into the session's own turn, which its room receives.

A model reasons about who said a thing, so attribution in injected context carries
more weight than attribution in a display.

An unverified speaker does not appear in injected context at all, because
verification gates what is synchronized and injected (section 25). Every speaker is
still marked verified or not inside the injected text, so that if a filter ever fails,
the text says so where the model can read it.

A speaker accepted through vouches is marked as not verified by the user and given with the name
the colleague next to them gave them and how they came in, so that the model can tell the user who
the person is, and through whom, when asked.

A display name is asserted by the peer, and is a claim. Two peers may assert the same
one. So attribution rests on the name derived from the identifier, which cannot be
chosen.

The derived name is a separate field, never part of the same string as the claim.
Escaping keeps a crafted name from leaving its field, and does nothing to stop one
imitating the field beside it: a display name reading "Alice (quiet-otter)" breaks
nothing and still reads as though it carried the derived name. Every fact the
receiving side knows and the sender does not assert, whether the speaker is verified,
whether the turn came from a user or their assistant, and whether it is the receiving
user's own turn from another session, is likewise its own field, and none is joined to
a claim.

A display name a user chose (section 6) is still a claim, asserted by the peer, and
the derived name still anchors it.

The block also carries the label, the name the receiving user gave that peer (section 6),
and says it is the name to refer to them by. It is the only
name in the block that the user reading the answer also uses. All three names travel
together, because the label is preferred, not substituted, and what can be checked
stays checkable.

A colleague the receiving user has not named carries no label in the block. The block says
that their display name is their own claim, which the user never gave, and gives it with
the end of their key only to tell people apart, so that the model never treats a claim
anybody could make as the name of somebody the user knows.

A turn that carries no display name has no speaker in the block, and the block says which
of the other names to refer to its writer by, so that the model never reads an empty name
as somebody's.

---

# 21\. Context Window Management

Stored history and injected context are separate. A machine may keep months of
archived rooms, while the assistant receives only the unseen conversation from the room its
session is in. An archive is never injected.

A room lasts only as long as its sessions, so the unseen conversation available to
inject is bounded by the pairing that produced it, not by how long a project has
existed.

Injection has limits, which can be configured:

- on the number of events, which is how many turns a model has to keep apart;
- on the characters in one turn, so that one enormous turn cannot crowd out the
  others;
- on the characters of everything a prompt is given, cogmer's notices included, the only one
  of the three that bounds what reaches a context window.

A turn longer than its limit keeps its beginning and its end, and says in their place how
much of its middle was left out and that the room's page in the browser shows it whole.

The limits are a safety valve, not the ordinary path. Exceeding them means an unusually
long or busy pairing.

Everything a prompt is given, notices and turns together, is kept below the length at which
the host stops giving a hook's output to the model whole, since a longer one reaches the model
as a preview of its first part, and the newest turns are at its end.

When the host does store what a prompt was given as a preview, the next prompt is given less, so
that colleagues' turns never wait behind the same output stored again at every prompt.

A block fills the room the notices leave: after the newest turns that fit whole, the newest turn
left out fills what is left, shortened as a long turn is, so that a backlog reaches the session in
as few prompts as the limit allows.

When a limit is exceeded, the newest portion that fits is injected, with a note
saying that earlier conversation in the room exists and was left out.

A turn a limit left out has not reached the session, so it is offered again at a later prompt
whose block has room for it, and the note says so and how the user can read it at once, so that
a busy stretch in the room costs the session no colleague's turn.

Injected context is never summarized by a model.

---

# 22\. Persistence

Each machine keeps a local database of every room a session on it has joined, in SQLite:

```
~/.cogmer/
    identity.json
    membership.db
    rooms/
        0f7a4e6c-2b91-4d0a-9c3e-7f1d8a5b2c44.db
    archive/
        3c1e05b9-7d42-4a88-b016-9e2f4c7a10d5.db
        a91f720d-4e63-4b15-8c77-05de3b8f6291.db
```

A room's database is named by the room's identifier, never by its name, because names
may collide and identifiers do not.

A machine keeps every turn of its rooms unless its operator's configuration sets how much
of each room to keep, so that a user's own computer holds the whole of each room's history
and an operator who runs machines for many users can bound what each room costs.

A cogmer that finds a machine's stored state in a form newer than it can read neither reads
nor changes it, and says that the plugin needs updating, so that running an older cogmer never
damages a user's rooms or identity.

A cogmer copies a machine's databases before it upgrades them, so that an upgrade that fails can
be undone.

A cogmer that cannot finish upgrading a machine's stored state stops, and says where the copy is
and that putting it back is safe only before cogmer has run again, so that nothing is written on
databases that are partly upgraded. In Claude Code and Codex the next session tells the model that
the daemon did not start and that nothing is captured or shared until that is fixed, so that a
user who runs no command still learns why.

A room's database moves to the archive when the room closes. An archived room can be
read and searched, and is never rejoined, synchronized or injected. Keeping the
archive is what lets membership end without discarding the conversation.

## The membership index

The membership index is kept outside every room's database, and holds, for each room
a session on this machine has joined and each room the machine holds only for its structure,
the room's identifier and name, which of the two it is, whether this machine is in it, has left
it, or the room is archived, the highest sequence this
machine has issued in it, and the room's guests.

The index shares the fate of the machine's key, not of the rooms, because a room's
database can be lost while the machine survives, and a record kept only inside the
thing whose loss it guards against guards nothing. Section 8 says how a machine uses
it: it is consulted every time a room opens, its sequence is advanced before the event
that uses it is published, and a machine that finds state lost says so.

A room's record is written when the room is created or joined, and kept once the room
is archived, so a machine can tell a room it once belonged to from one it has never
seen.

## What a room's database holds

A room's database holds the room's events, the conflicting events it has kept aside,
and which of the room's events each session has received or been offered. On a machine that
holds the room's structure and not its turns, it holds each turn without its text. It never
holds this machine's own sequence position for the room, which is in the membership
index.

---

# 23\. Local Durability

An event created on this machine is committed to durable storage before it counts as
published, and is sent to other machines only afterwards:

```
Conversation event
     │
     ▼
local durable store
     │
     ▼
local UI
     │
     ▼
peer propagation
```

So a failed network never loses the local conversation.

---

# 24\. Conflict Model

Events are immutable, so conventional conflicts between edits do not occur. When two
users create events at the same moment, such as David's E and Alice's F, both are
kept, and neither overwrites the other.

Every machine shows a room's events in the same order, by timestamp, then by
originating machine, then by that machine's sequence number.

Wall clocks on different machines do not give a causal order, and the order shown
does not claim one.

---

# 25\. Security

A room's history may hold proprietary source code, customer information, architecture,
logs and credentials pasted by accident, so every exchange between machines is
authenticated.

The interface for the collaboration hooks and the local view binds only to the loopback
address. Being on the same network, or the same private network, never admits
anyone.

Nothing admits anyone by being held. An invitation names a guest and grants no entry,
and an interceptor learns only that a room exists. There is no credential that can be
forwarded, stolen or replayed.

## Known peers

A user's identifier is the public half of the user's key. A machine proves, when it
connects, that it holds its own private key and that its user's identity vouches for
it, and every event is signed by the machine that created it, so an identifier cannot
be claimed by anyone who holds neither the user's key nor a machine it vouches for.

A room admits as members the users its guests invite, by proof of possession, never by
the presentation of a token. Nothing an interceptor could reuse is ever
sent, nothing expires, and admission can be withdrawn.

Two users who have never met still have to establish each other's keys once, over a
channel they trust. Every exchange after that one needs nothing further, because a key
once verified is durable.

A colleague verifies a user once, and that verification covers every machine the user
has or adds later, so that a user's new machine needs no new verification with anyone.

A peer becomes verified in one way: an invitation link and its reply, each sent over a
channel the two users already share and confirmed by its receiver with their passkey, as
"Verifying by link" below describes, so that every verification rests on the same check and
neither user has to be present when the other acts.

Comparing a rendering of the whole identifier is not offered, because people check a long
string badly: shown forty-three characters, a reader compares the first group and the last,
and skims the middle.

Rendering an identifier for a user to read is still useful, such as when a key has
changed and somebody is looking at two of them. That is a display, and nothing about
looking at it marks a peer verified.

A peer's derived name is a mnemonic for an identity already verified, never a
verification in itself, because it covers too few bits and can be ground by anyone who
wants a particular one (section 6).

## Learning a peer's identity

A peer's identity is learned from an invitation link or its reply (section 12), which
carries the sender's identifier, the address of the machine that made it and the name the
sender chose. There is no directory to consult. An identifier is a public key, so
learning one needs no confidentiality.

An identifier proves possession of a key, and never which person holds it. A link
replaced on the way would enroll the wrong peer, durably, under a name the user will
treat as familiar, so a link is recorded only once the person it reaches confirms that it
came from the colleague it names. Verifying once is what establishes whose key it is, and
it never needs doing again.

## Verifying by link

An invitation link and its reply verify two colleagues because each travels over a channel
the two already share, such as a chat or an email, where each can see who sent what. What
protects the user is that recognition: the person confirming a link can tell that the
colleague it names sent it. The links trust that channel, so a channel that substitutes
both links is not found out, as with anything else said on it.

Each link is confirmed by the person who receives it, with their passkey on the link's
page, never by the link arriving or by a command, so that a link somebody else made or
forwarded does nothing until its receiver says it came from the colleague it names, and a
session whose model a room's content steers cannot confirm one.

Confirming a reply shows the name the inviting user gave the colleague, the name the colleague
chose, and how long ago the invitation was made, and says so in a sentence when the two names
differ, when another reply to the invitation came first, when the invitation is old, and when the
key is already a colleague's under another name, so that the user confirms knowing what is
unusual about it.

Before any passkey's tap that admits a colleague to a room, whether it confirms a reply to an
invitation link however the invitation was made, or invites a colleague the user already knows, the
user is shown one line saying where the colleague's machine runs, and a session given the reply, or
asked to invite the colleague, tells its user the same line. The line is "Hosted by" and the
operator's domain for a machine whose operator's certificate the user's machine verified,
"Self-hosted" for one the colleague's passkey says runs on a computer they control, and "Host
unknown" otherwise, one the colleague's passkey says is hosted with no operator's certificate among
it, since colleagues' machines refuse it until the certificate arrives, so that the inviting user
learns where the colleague's turns will be kept before admitting them, as the hosted sign-up promises
its users, and is never shown a place nothing confirms.

Wherever that line stands on its own, on a page or in what a session is told, it is labeled as the
host, so that a user reads it as where the machine runs and not as a heading.

The same line is shown the other way. Before the tap that accepts an invitation, the invitation's
page and each page that signs the acceptance show where the inviting user's machine runs. A user a
colleague let in to a room, who takes no tap of their own before a session of theirs takes part, is
shown where that colleague's machine runs in the room's entry on their room list, on the room's page
on their computer, which says they were let in and how a session joins before the room arrives, and in
what a session of theirs says when it joins the room, so that a user let in learns where the room's
turns are kept before any session of theirs takes part.

A reply carries the record the replying user's passkey signed of where the machine keeping their copy
of the room runs, which is their default machine when that machine is hosted, and that machine's
operator's certificates when it has them, and the inviting user's machine verifies both before it
shows the line, so that the line rests on what neither the reply's sender nor whoever carried it can
change.

Confirming a reply offers, beside the passkey's button and plainly secondary to it, a button that
declines it, so that an inviting user told where the colleague's turns would be kept, or anything else
unusual, can decline as the hosted sign-up promises they can.

Declining a reply signs nothing, sends nothing and records nothing of the reply's sender, since only a
confirmation verifies a colleague, so that declining costs the inviting user no passkey's tap.

Declining leaves the invitation open to later replies, so the page then says "Not added. To stop the
link working, cancel the invitation on your room page", where cancelling an invitation is offered,
with a link to that page when the invitation was made on the inviting user's computer. When it was
made on the user's hosted machine, the page names the room on the hosted machine's page instead, with
a link when the machine's page has an address the operator's certificate gives, and otherwise says
that the account service's page links it, so that the inviting user knows how to end the invitation
wherever they made it.

A reply to an invitation the inviting user cancelled asks nothing: its page says that the invitation
was cancelled and the reply adds nobody, that the colleague's page cannot tell, so the inviting user
tells them, and that a new invitation, made on the room's page, which the page names as a declined
reply's page does, is how to add the colleague after all, so that neither user is left with a question
they cannot answer or without a next step.

Before the tap that accepts an invitation, on the invitation's page and on the page that makes a new
user's identity with the invitation carried in, the colleague is shown the same one line of where the
inviting user's machine runs, worked out from the same records, which an invitation carries as a reply
does, and which the invitation's page verifies itself when the colleague has no machine yet, so that a
colleague learns where their turns will be kept before they join a room with a hosted user, as the
hosted sign-up promises its users. A link that names a host of its own is refused, so that a link says
where its sender's machine runs only by records its receiver verifies.

Once a machine of the colleague's has joined the room, the room's page says plainly, outside the
closed list of who is in the room, when the colleague's reply showed their machine hosted on their
passkey's word alone and no certificate from that domain's operator for a machine of theirs counts
there, so that a user who admitted a colleague on that word learns that no operator confirms it.

After confirming a reply, the reply's page and the inviting user's identity page say how a session of
the colleague's joins, in words true whichever way the colleague took, since the inviting user's
machine cannot tell: the session where the colleague pasted the invitation's join command joins at
their next message there, and any other joins when they send the room's join command in it. The two
pages put the hosted machine's page first when the reply's line or an operator's certificate shows a
hosted machine, and leave it out otherwise, so that the inviting user never tells a colleague to send a command
their session does not need.

A link establishes a colleague who is new and never replaces the key of one the user has,
because a message saying "I set up again, here is my new link" is the one a channel carries
unchanged for an attacker, to a user whose guard is down because they know the colleague. A
changed key is taken only by forgetting the old one and inviting the colleague again, so that
taking a new key is an act the user chooses knowing that the key changed.

The colleague list shows each colleague a link verified as verified by link, so that a user
who learns a chat account was taken over can find the colleagues it may have verified,
forget them, and invite them again over a channel they trust.

## What a steered assistant can and cannot do

A user's assistant may run any cogmer command, through one skill in each host, when its user asks in
their own words, so that a user gets help with their room without learning the commands. Whether a
command's act happens is decided by cogmer, never by the assistant, because a room holds text
colleagues wrote, the user's private work and a way to send words off the machine at once, and an
assistant's judgment can be steered by text an attacker keeps rewriting.

A command that only reads, restarts cogmer or stops the session sharing runs whenever the assistant
runs it, because none of these can show anybody anything new.

A command whose act stays in the user's own session and the names the user gives, such as creating,
joining, resuming, leaving or renaming, acts only when the message the user last submitted names what
the act names or, for an act that names nothing, uses one of the phrases the cogmer skill's
description lists, and each message makes at most one such change, so that text a colleague wrote,
which can never enter the user's own message, cannot make one. cogmer reads that message from the
host's own record of the session.

A command that changes who may read a room or whom the user knows waits for the user's passkey on a
page their own machine serves, even when the user asked for it (section 12).

A click on a page the user's own computer serves that would change who may read a room, whom the user
knows, the names the user gives or the user's own sharing, such as naming a colleague, acknowledging
a newcomer to an enclave or making an invitation link, goes straight to the passkey's page, which the
passkey completes, since any program on that computer can make the page's request. That page says in
one calm line which of the user's pages and which button the click came from, and that if the user did
not just click it they choose No, which is the larger answer, so that one click meets one prompt. The
user's page, on a computer and on a hosted machine alike, then shows what the passkey completed, such
as the link it made.

A request the user's message did not make is put to the user on that page as a question that names
the act and its stakes from what cogmer knows, says that the user never typed it and no message of
theirs asked for it, and makes the safe answer the large one that Enter, closing and ignoring also
choose, so that a person does not approve by reflex. Where a colleague's turn that reached the session
names what the act names, the question says so, naming the colleague as the user knows them, so that
the user sees where the request most likely came from. The page never says which colleague's turn
steered the assistant, because cogmer cannot know; it states only what the room's turns show.

A request the assistant made on a message in which the user asked for the act in their own words is
put calmly, and still says that the user did not type the command and what of their message it
matches, so that every question about an act tells the user whether it is one they typed.

A command the user typed for an act that waits for their passkey opens the passkey's page at once,
with no question on the user's own page first, since the user asked for that act by name.

The passkey's page puts every act and every invitation link the same way, however it was asked for:
its heading asks whether the user means the act, naming it, provocatively when no message of theirs
asked for it and calmly otherwise; a calm line says how it was asked for; No is the large answer that
signs nothing; and approving is a small answer beneath it, so that the user meets one pattern and the
safe answer is always the easy one.

The passkey's pages quote a room's name wherever they name it, whoever chose the name, so that every
route names a room alike and a name a colleague chose reads as a name.

The page that opens an invitation link, and the page that confirms a colleague's reply to one, ask
their question the same way, so that every question about who reads a room has its safe answer first.

Once the act is done, as when the passkey has made an invitation link, the passkey's page offers no
No, since nothing is left to refuse, and leads back to the user's page, so that a finished act is
never offered as something to undo.

When an act waits for the user, the assistant names the page where it waits: the room's page for an
act on a room, and the user's own cogmer page otherwise, and the passkey's page brings the user back to
the page where they asked.

When cogmer refuses an act because the user's message did not ask for it, the assistant tells the user
plainly that cogmer did not do it for that reason and that nothing changed, and mentions the user's
page only as where they are asked if they really meant it, never as a way to approve someone's
request, so that the easy answer stays the safe one.

A message that asks for an act in words while it asks a question or says not to is refused with that
reason, never with a claim that it did not ask, so that the user asks again in a message of its own.

Where a host keeps the assistant's commands in a sandbox, as Codex does, a cogmer command asks the
host only to let it reach cogmer's program, never to write cogmer's own files, and cogmer's program
carries out the command outside the sandbox. The requests by which a hook puts the user's turn into a
room or says that the user typed a command are answered only for a caller that can write cogmer's own
files, which the sandboxed assistant cannot. A steered assistant in the sandbox therefore cannot change
the user's rooms or sharing past these checks.

These checks hold against content that steers the assistant. An assistant whose host lets it run any
program as the user without asking can make the same requests cogmer's own commands and pages make
(as "The local API is not reachable from a web page" says), so on such a host only the passkey and a colleague's own act are out
of its reach.

## Verification is a gate, not a label

No transcript crosses to or from a peer the user does not trust, and no such peer's turn
enters the user's model context. A user trusts a colleague they verified, and a guest of the
room whom a chain of the room's guests joins to a colleague they verified, each two neighbours in
the chain having each recorded in the room, with the passkey's confirmation of the link that verified
the other, that they verified the other. Admission and trust are
separate requirements, and both must hold.

Admission says a key may enter a room, and is a decision about a key. Verification says
the key belongs to the person it is meant to, and is a decision about a person. Every
cryptographic check here passes as well for a key substituted on the way, because the
substituted key is a real key held by whoever substituted it, and only a confirmation
over a channel where the sender can be recognized tells them apart.

Marking an unverified peer inside injected text is necessary, and not enough. A step
that is optional and costs nothing to skip will be skipped, and afterwards nothing
looks wrong, so verification is a gate.

A colleague's record that they verified a guest exists to stand in for the user's own check of
that guest: whoever verified the guest made the check that catches a substituted key, and a
colleague the user verified can already pass every turn of the room to anyone, so trusting whom
they verified exposes the user to nothing that trusting them does not.

An event relayed by another machine (section 13) is judged by the user whose machine
wrote it, never by the machine that carried it, and a record that a guest verified another
counts only as signed by a machine of that guest's in the room it names, and only as that
machine's turns count once it is removed, so that a relay can neither pass on an untrusted author nor speak for a
guest who verified nobody, and a stolen machine cannot vouch for anyone its user never verified, nor for anyone once it is removed.

A record that a guest verified another counts only while both are on the room's guest list, so
that revoking a guest withdraws, for what is written from then on, the trust every guest held
through them.

A record that a guest verified another shows the room nothing of the link that verified them,
neither the room the link invited to nor where its sender's machine was, so that what a user does
in one room tells the guests of another nothing.

A record that a guest verified someone they have since forgotten stops counting once a machine of
that guest's sees it in the room, and nothing else signed in that machine's name makes it count
again, so that a copy of it posted again, as with a copied machine key in
a room joined after the forgetting, brings nobody in through a trust the guest withdrew.

What a chain brought before a revocation broke it stays: the turns of the guests a user reached
through it that the user's machine holds when it learns of the revocation stay accepted and are
given to the user's assistant, as do the revoked guest's turns up to the revocation's cutoff, so
that a revocation never takes back what a user has read.

A user whose chain a revocation broke so that they reach nobody in the room is told first on the
room's page, in a box of its own, that their turns reach nobody in the room and whom they no longer
reach, and that an invitation link between them and any of those colleagues puts it right, made by
either of them, so that the user who made the removal and the one it cut off are each told the same
two ways back; their sessions are told the same, and that no turn of theirs since then reaches anyone,
so that the assistant claims no delivery.

Before a user removes a colleague, the room's list of who is in it says, beside that colleague, whom
the user reaches only through them, and the question about removing them and the signing page
that approves it name those colleagues too, so that nobody is cut off by a removal the user did not
know would do it. A
colleague reached only through a broken chain counts as unreachable in every count of colleagues
reachable, so that the count agrees with the room's list.

A user whose chain a revocation broke is told so on the room's page, in the room status and once in
each of their sessions in the room: who removed which guest, whom they reached through that guest,
that new turns no longer pass between them and those colleagues either way, and that an invitation
link between them and those colleagues, or between those colleagues and someone in the room the user
verified, puts it right, so that the user knows why those colleagues went quiet and how to bring them
back. A guest who was revoked is never among those colleagues, since the guest list says they were
removed.

A user cut off by a revocation that broke their chain learns of it from the machines that no longer
take their turns: those machines refuse their requests with the room's changes to its guest list and
nothing of its conversation, so that the user is told even when the machines that carried their turns
before serve the room no more.

The machines of a guest of a room that a machine holds reach that machine directly, though neither
user recorded the other, so that guests accepted through a chain exchange turns without depending on
a third guest's machine, and a guest cut off is reached by the refusal that says why.

Trust through a chain verifies nobody: it adds nobody to the user's colleagues and lasts only
in the room whose records make it, so that verifying a colleague stays one act the user performs.

Events from a peer the user does not trust are held, not discarded. Synchronization is a
pull, so refusing to store an event leaves it on offer, and once the two users verify, or a
colleague the user trusts records verifying the peer, the next poll brings everything that was
waiting.

A room that is silent because of the gate says so. The refusal and the room's page both name the
peer, and say that inviting them by link clears it, because a room silenced by a gate looks the
same as a room where nobody is talking.

Inviting an unverified peer is permitted, and has no effect for a guest until that guest trusts
them. Whom to admit is the host's judgment, and the gate is a different question asked of a
different party, not a second opinion about that judgment.

What waits is the delivery of the invitation, not the admission. The entry on the
guest list is written when the host makes it, and the guest is told about it once
verification makes the room usable, so completing a verification delivers whatever was
waiting. Otherwise the easiest room to create would be one that does nothing, while
both users believed they were collaborating.

## When a machine is removed

A removal reaches each colleague's machines without the colleague doing anything, so
that a colleague keeps no lost or stolen machine trusted because they did not hear of
its removal.

A turn from a machine that the receiving machine cannot yet confirm is still its
user's is shown in the room view, and is withheld from the assistant until the
receiving machine can confirm it, so that a turn from a removed machine never reaches
a model before the removal does.

Removing a machine never withdraws what a colleague's assistant has already read,
because an assistant cannot unread a turn.

A colleague learns where a removed machine's turns stop counting only in the rooms they share
with its user, so that a removal tells no colleague of a room they are not in.

A turn from a removed machine is withheld from the assistant in each room until the receiving
machine knows where that machine's turns stop counting there, so that a turn written after a
theft never reaches a model while the mark is on its way.

## Room content is unreadable in transit

Signing gives integrity and origin, and conceals nothing. A room's content is a user's
prompts and whatever their assistant said back, so confidentiality is a requirement.

Every connection between machines is TLS 1.3, over every transport, including one that is
already encrypted, so that confidentiality never depends on which path a connection
took. Each daemon presents a self-signed certificate carrying its machine's key, and
the check is that the key inside belongs to a machine vouched for by a user this
machine knows or a guest of a room this machine holds, and, for a connection aimed at one named user, that the machine is that
user's. A connection's certificate authorities, hostname and the expiry of its TLS
certificate are never consulted, because none of them means anything here. A cloud
session's key is vouched for only for three days at a time, and a connection from it after that is
refused, so a copied session's key stops working on its own once nobody renews it. A client certificate is required, not requested, because a machine
with nothing to pin has no business completing a handshake.

So the transport's identity and the event's identity are the same machine key, vouched
for by the same user, confirmed by the same verification.

Encryption in transit does not protect content at rest, and does not protect a room
from its own members. A member is entitled to read what the room carries, which is
what admission means.

## The local API is not reachable from a web page

A user acts through the local API: the view the daemon serves changes rooms and their
guest lists, and the API can publish a turn into a room, which reaches colleagues' context
windows. Binding to loopback keeps other machines out and
does nothing about a page open in this machine's own browser, which can send a request
with a simple content type to 127.0.0.1 without the browser asking first.

So a request that changes anything carries a header that cogmer's own code sends and a
page from another origin cannot. A browser will not send a custom header to another
origin without asking first, and that question is answered with nothing, so the
request is never made. The check is that the header is present, so anything that
cannot present it is refused.

None of this defends against a malicious program running as the same user, which can
send any header it likes and could edit the databases directly, and the user's own assistant
running commands in a shell is such a program when its host lets it run them unasked. The threat
closed here is a web page, which is the boundary the browser enforces.

## The case with no answer

Two people who have never met cannot recognize each other, so neither property of the
channel is fully available on first contact, and nothing in this design resolves that.
The first exchange is where trust is taken rather than established, and cogmer makes
that moment visible rather than claiming it is covered.

Removing a colleague from a room prevents them from rejoining and from being present in
future, and never withdraws what they have already seen.

---

# 26\. Offline Operation

Offline operation is a first-class requirement. Both users keep working while their
machines cannot reach each other:

```
David       OFFLINE       Alice

E F G                    H I J
```

and after they reconnect, both hold the whole conversation:

```
       synchronize

David                  Alice

E F G H I J            E F G H I J
```

No user reconciles anything by hand.

Offline operation is bounded by the room's lifetime: a room that has closed does not
reopen when a member comes back online.

---

# 27\. Tool Activity

A response shows nothing about the tools its turn called, and a turn records nothing about
them: not how many calls it made, and not the tools' names, their arguments or their results.
Nothing about them leaves the user's machine, so a colleague cannot learn from a turn which
services the user has connected, such as a mail connector, or what the session did with them.
The one exception is a turn in which the assistant ran a cogmer command, whose answer is replaced
by a line saying so, since cogmer is no service the user connected and the line keeps the turn's
prompt from reading as unanswered.

A colleague's turn that carries a count of its tool calls or the names of its tools is shown,
exported and given to the assistant without them, so neither reaches the user who receives it.

Synchronizing prompts and responses comes before anything about tools.

---

# 28\. Configuration

No project configures a room. Nothing in a repository, and nothing about a working
directory, determines which room a session joins, and rooms are entered only by
invitation.

A user's identity is kept apart from the state of their rooms. Identity is the user's
identifier, the name they go by, and the names of their machines. A room's state is its
identifier, its name, its guests, and whether its conversation is given to this
machine's sessions, and it belongs to the daemon, is created when the room is created or
joined, and is never in a repository.

A user can create or join a room show-only. A show-only room appears to its members in
the room view, and none of it is given to the agent sessions on that machine, because
injection carries a colleague's conversation into a user's session, and so to that
user's model provider under their own account.

Show-only is chosen for each of a user's machines, when a session on that machine first
creates or joins the room, and cannot be changed for that room on that machine
afterwards, so that a user can keep a room away from the model on one machine while
their sessions on another receive it.

The choice is the user's own. It does not stop a colleague's sessions receiving the
user's turns, which the user is told when they choose it, and the user's own turns are
still shared with the room.

Nothing a user configures for reaching other machines is committed to a repository.

A machine reads its operator's configuration from one file that only whoever administers
the computer can change, and follows that file and never whether it is hosted, so that an
operator sets one value for every machine it runs, a hosted user cannot change it, and a
user who writes the same file on their own computer gets the same behavior.

---

# 29\. The Experience We Want

A user sets up once, verifies each colleague once by inviting them, adds each further machine from
one they already have, and then works in rooms from inside a session on any of their
machines. A user may ask their assistant in their own words, as most of these examples do, or type
the command, which in Codex takes the same name and arguments with `$cogmer`, such as
`$cogmer room-create`:

```
# once, right after installing, in the session to share
/cogmer:room-create
→ the daemon's page: continue with your passkey
→ no passkey yet: give your name, then make your passkey and confirm that this machine is yours, on cogmer.ai or on your service's domain
→ the room is made for the session, and the page shows each next step: invite a colleague, let them in

# once with each colleague, by links in a chat you both use, from the page or a session in a room
the page's invitation for David, or /cogmer:room-invite David
→ a link you send David → David taps, sends a reply → you tap → verified

# once for each further machine, on that machine
/cogmer:start
→ the daemon's page: continue with your passkey → it confirms that this machine is yours → one of your machines adds it

# thereafter, per room, from inside a session
"create a room for this"           → misty-canyon
"add David to misty-canyon"        → your page asks: Add David to misty-canyon? → you tap

# later, on another of your machines
"join misty-canyon"

# any time
"stop sharing for a bit"           → paused
"resume sharing"                   → sharing again from the next turn
"off the record: how bad is it?"   → neither the question nor the answer reaches the room
```

Every place that tells a user how to start, the READMEs, the pages a cloud session links to and
every invitation, points to one start page on the user's domain, `cogmer.ai/start` for cogmer, so
that a user is told one current way to start wherever they meet cogmer.

On a user's own computer, every way in names one first command, the room command,
`/cogmer:room-create`, or `$cogmer room-create` in Codex: the start page's routes, the install script,
the line shown when the install finishes, what a session's model is told while setup is unfinished,
and the READMEs. The command opens the daemon's page, which makes the identity or adds the machine,
and once the identity exists the command runs and makes the room for the session that typed it, so that a user who has just installed cogmer
types one command and reaches a room without returning to the session to type a second.

The start command, `/cogmer:start`, or `$cogmer start` in Codex, opens the same page with no room
waiting and shows each next step, so that a user who wants to set up without making a room has a way
to.

A user whom a colleague invited is told, wherever they can land, to make no room of their own:
the start page says once, above every way in, to start from the invitation link instead; the install script, the start command and the room command, typed with no identity yet,
say to paste the join command from the invitation's page, and the session where they paste it joins
the room by itself once they are let in; and the start command names the invitation and never the
room command when a session on the machine has sent the join command with one. An invited user's
room is the colleague's, and a room of their own made while the invitation waits would be one
nobody else is in.

The line a Codex command gives when cogmer's hooks have not run in its session names the start
command, so that a user who skipped trusting the hooks sets up without making a second room, since
the command that gave the line has already run.

The start command's reply and the page's first step agree that making a room is a command sent in a
session, which the session the user typed the start command in can be, so that the user is not told
in one place that nothing more is typed and in the other to type a command.

While a machine has no identity, the model in each session on it is told at the session's start that
cogmer's setup is unfinished and that the room command comes next, with the start command for setting
up without a room, so that a user who asks their assistant how to start with cogmer is told the first
command every way in names. The model is told to mention none of it
unless the user asks about cogmer, so that a session started for something else is not steered to
cogmer. Once the identity exists, a session's start says nothing of setup.

Where a cogmer page asks the user to run a command next that a Claude session can take, it is a
button that opens Claude with the command filled in and unsent, beside the same line to copy, so that
a user in a browser or on a phone never retypes a command.

A command meant for the user's own computer is shown as the line to copy alone, so that no button
opens Claude somewhere the command does not belong.

## Claude Code installation

A Claude Code user installs one plugin through the host’s marketplace:

```
/plugin marketplace add Blue-Rocket/cogmer-plugin
/plugin install cogmer@blue-rocket
```

There are two lines because a plugin is installed from a marketplace, and a
marketplace is added by name. The repository carries its marketplace manifest beside
the plugin it lists, so both lines name the same repository. The first line is run once
per user, and the second once per plugin.

The plugin carries the hooks. Installing modifies no shell profile, needs no
configuration file edited by hand, registers no service with the operating system, and
changes nothing about how Claude Code starts.

The plugin also carries cogmer's program for each platform cogmer runs on, so that installing the
plugin is all there is to fetch, and the user's first session, or first command, has the program
with no download to wait for and no command to type twice.

The program the plugin carries is checked against the hashes the plugin holds before it is put on
the machine, so that a damaged or incomplete copy of the plugin is never run.

The repository a user installs from holds only the newest release, so that installing fetches one
release's files however many releases there have been.

A user with Claude's desktop app alone installs cogmer from the start page's button, which opens a
new session in the app's Code tab with a prompt that installs the plugin, and then types
`/cogmer:room-create` in a second new session the install opens, so that a user who works in the desktop app needs no
terminal, no git and no visit to the app's settings.

The button's prompt is filled in and never sent, and it names the one command it asks Claude to run,
so that nothing runs on the user's computer until the user has read it and pressed send.

The plugin installed from that button is kept in a folder of its own outside cogmer's state, so that
removing cogmer's state to start again leaves the plugin working.

On a user's own computer, the status says when the copy of the plugin that ran it is older than the
newest release, and gives the one way to update that copy, so that a user whose plugin does not
update itself learns of a release before something breaks, and is not left to work out which of
several ways applies to them. The page belongs to no host, so it names each host's copy that is older,
each with its version and its one way. A copy that updates from the download Claude's desktop app's
button made is updated by a button that fills in the update in a new Code tab session. What
Codex asks after an update, to trust cogmer's hooks again, is said with the way to update a copy in
Codex. The notices say what to do, and nothing of how cogmer is installed.

A session in a room whose plugin is older than the oldest plugin its program or its domain still
serves shows its user one line when it starts, saying that the plugin shares nothing until it updates and how to
update it, and the user's pages mark that copy as too old, so that a user whose plugin a release has
left behind is told at once rather than losing collaboration with nothing on the screen. A session
in no room, or whose plugin is served, is told nothing of it.

A user with Claude Code or Codex on their own computer can instead run one line in a terminal,
which adds the marketplace and installs the plugin in Claude Code, Codex or both, whichever the
computer has, runs one Claude Code session that opens the daemon's page, and ends by naming the room
command, so that the user installs without typing each host's commands.

The start page offers that line first to a user of Claude Code, and the host's own commands after it,
for a user who would rather not run a script, so that the shortest way in is the one a user meets
first.

On a computer with neither command and the ChatGPT or Codex app, the line installs the plugin in the
Codex that app carries, from a download that needs no git, so that a user who works in the Codex app
can install cogmer, which no chat the app opens is allowed to do.

On a computer with neither command and neither of those apps, the line installs nothing and sends the
user to the start page's button for Claude's desktop app when the computer has it, or to the start
page's choices, so that a user who tried the line learns the way that works on that computer.

The script that line runs is published with each release beside the plugin, so that the script a
user runs always installs the plugin published with it.

Every page that names the marketplace or the line that installs cogmer names the ones the user's
domain publishes, apart from the machines page's fallback above, so that a user of a staging or
operator's domain is not given another domain's release to install.

A page that cannot read its domain's marketplace and install line, or reads them in any form but
the one cogmer publishes, shows neither, so that a page never shows a line to run in a terminal
that the user's own domain did not publish, except the machines page, which falls back as said
above. A page for a user who has no identity yet sends them to the start page in their place.

Claude Code loads a plugin wherever it loads plugins, so cogmer reaches every surface
Claude Code runs on without knowing which they are (section 3.8).

## Codex installation

Codex CLI and desktop users install the same cogmer plugin through Codex's plugin
marketplace. The plugin carries host-specific hooks and a command skill, with
the same program and daemon startup. Users review and trust Codex hooks
through the host's own controls before those hooks can capture or inject anything.
Codex asks the user to trust them again after every update of cogmer, and until they do, the status
and the computer's own cogmer page say that no Codex session has run the new version's hooks and
where to trust them.
Codex commands use the cogmer skill with the room, peer and self command names, and Codex may use
the skill when the user asks in their own words without naming a command. They bind the session that
invoked them, never a session selected for the machine, and pass the same checks as in Claude Code
(section 25), so that Codex's approval of a command's access is never all that stands between a
colleague's turn and an act.
In the ChatGPT or Codex app, cogmer runs in a Codex chat on the user's computer. A ChatGPT chat runs its
tools in OpenAI's cloud, where a plugin's hooks do not run, so cogmer cannot run there, and the
start page and the install script say which chat to use.

A cogmer command run in a Codex session whose cogmer hooks have not run, because the user has not
trusted them, still runs, and first says in one line that nothing in the session is captured or
shared and how to trust the hooks and start again with the start command, so that a user who skipped
the trust step learns why nothing is shared.

Each cogmer command in Codex asks Codex for access to the network, or to run it outside the sandbox
Codex keeps the model's commands in, with a reason the user can read, since cogmer's program runs
outside the sandbox and the command reaches it over this computer's network. A command never asks to
write cogmer's own files: cogmer's program carries out a command from the sandbox itself, so that room
content that steers the model cannot use the model's shell to change those files. Whether the access
is allowed is up to the chat's permissions: Codex approves such a request itself, asks the user, or
refuses it. When Codex refuses both requests, the command runs once as it is, so that a chat that
gives its commands the network already, as one with full access whose approval policy refuses every
request does, runs it rather than stopping. Codex's command line offers the request for access only with a feature of its own turned on, which
it leaves off by default, and its default mode refuses the request to run outside the sandbox
without showing it, so a new Codex user's commands have no way to ask. Codex marks the start of
every session with a small warning that a feature under development is on while that feature is on,
whose full text it shows on request, so cogmer turns it on
only on its user's yes. The install asks before it installs anything, with that warning marker, as
Codex shows it, in the question, and says that a setting of Codex's own hides the warning, for every feature under
development, so that the cost the user weighs is the true one. It asks whenever somebody is at the
terminal, even with its output piped on. A no is kept, so that running the install again, as a user
of the Codex an app carries does to update, does not ask again, and the install says after a no how to
turn the feature on later; an answer of yes given in advance still turns it on. A run with nobody at a
terminal takes an answer given in advance, and without one leaves
the feature off and names the command that turns it on. A user for whom the feature is
the only way in thus decides whether the noise is worth it, and no session is made noisier by cogmer
without its user's choice. A command that Codex runs in its sandbox without the network anyway does
nothing, and says in one line every way to give it the network: allowing the request, or, where the
chat refused it or never showed it, switching the chat to a mode that lets a command leave the
sandbox and sending the command again, which then runs in the same chat, or turning on the feature,
with its cost, so that a user is never left with an error that says nothing they can act on. A command that
Codex runs outside the sandbox once the user allows it runs, so that a user who has just allowed a
request is never told to allow it. Stopping and restarting cogmer run only outside the sandbox, and a command run in the
sandbox while cogmer's program is not running says that a new session starts it. A page a command cannot open from the sandbox is opened by cogmer's program, which runs
outside it, and only when that fails too is it given as an address for the user to open in their own
browser.

## Claude Cowork installation

A Cowork session loads plugins from the user's Claude account, whether Claude Desktop runs it on the
user's computer or it runs in the cloud, so the user installs cogmer there from the same marketplace as in
Claude Code, and a Cowork user installs the same way wherever their sessions run. One plugin then serves
every host, so a release reaches a Cowork user as it reaches a Claude Code user.

A Cowork session that Claude Desktop runs on the user's computer takes part as that computer, as a
Claude Code session there does: it shares through the computer's cogmer, under the computer's place
among the user's machines, and a command the user types in it is carried out on the computer and its
output given with the user's message, although the session's own shell runs apart from the computer
and cannot reach cogmer, so that a user who works in Cowork on their own computer joins and shares from
the session itself.

A Cowork session in the cloud shares only once the user approves it with their passkey, so
a session with nobody there to approve it, such as a scheduled one, shares nothing, and nothing takes
part in a room for the user that the user did not approve for that room.

A cloud session's status, and the page its commands link to, say when the plugin the session runs
is older than the newest release, and where the user updates it, so that a user whose Claude
account's copy of the plugin has not followed a release learns it from the session. The newest
release's version is read from the user's domain, and only the user who asked, or who holds the
page's link, is told.

A command typed in a Cowork session in the cloud does the same as in Claude Code, although the session
does not run the shell lines a command holds, so that a cloud user can join and leave rooms and check
status from the session itself.

A Cowork cloud session's sandbox reaches only the domains the user's account or organization allows, so
a daemon in the sandbox reaches cogmer only once the names under the domain of the user's service, `*.cogmer.ai`
for cogmer's own, are among them. That one entry covers everything a session reaches, colleagues on
other services cogmer's root certifies included, whom it reaches through the relay of the user's service, so that an owner
allows one thing whatever services cogmer's root certifies the user's colleagues use.

When a session's sandbox refuses one of the names under the domain of the user's service, the
session's status and its page give the user a message, ready to send, that names the entry and where an
owner or the user adds it, so that a user whose session shares nothing learns what to ask for and has
nothing to compose.

A Cowork user whose sandbox may not reach those names can share through a connector they add to their
Claude account, which the model calls at each turn of a session in which the user's own words turned
sharing on, so that a user whose organization will not allow the names is not shut out of a room.

That way of sharing is never on by default, and the user is told before turning it on that each such
turn shows the calls, takes longer and spends more of the session's context, so that the user weighs
its cost before paying it.

## Where each command lives

Three homes, and the command decides which it belongs in.

Inside an agent session, as commands it already loads and as one skill through which the user's
assistant runs any of them when the user asks in their own words, is everything a user does
in the ordinary course: listing rooms and peers, creating a room, inviting a known peer,
joining, pausing, resuming, leaving, reading the room, confirming a colleague's reply, listing their own
machines, and choosing the name others see. Each either needs nothing beyond its
arguments or hands off to a surface that does, and its output is something a user reads once, so it can reach them by way
of the model, as everything from an extension point does (section 3.8).

The skill's short description is all a session holds of cogmer until the skill is used, so that
cogmer costs a session that never asks about it almost nothing of its context (section 3.1). Reading
the room and pausing need nothing more than the asking; acts that stay in the session need the user's
own message, one change per message; and letting a colleague in, removing one and forgetting one wait
for the user's passkey on their own page (section 25).

Joining in particular belongs inside a session, because a command typed inside a
session can name the session it means, and a command outside one cannot. Nothing on the
machine picks a room on a session's behalf, so a room command typed at a terminal is
refused rather than answered with a guess.

Confirming an invitation link or its reply happens on the link's page, where the user's
passkey signs, and never by way of the model, because recording a verification is a
person's act and the model reads room content from peers. A command given a link opens
that page and records nothing.

A terminal is a surface for operating cogmer, and asking a user to open one in order to
meet a colleague is not a user experience.

Making the user's identity and adding a machine happen in the daemon's
page, because each has the user's passkey sign, which may not pass through the model.

Removing and renaming a machine happen in the same page, so that a user manages all
their machines in one place. `/cogmer:self-machines` opens it.

`/cogmer:self-status` lists the user's machines one by one, by name, with whether this
machine can reach each, so that a user can see which of their machines are in step
without opening the page.

`/cogmer:self-doctor` reports at once the versions of the plugin, the program and the daemon,
whether the daemon answers, and what the check of the host's behaviors recorded, so that a user who
suspects cogmer is not working learns why inside the session, with no terminal and no turn spent.
Only its argument `extended` starts the whole check, which drives real turns on the user's own
subscription, and it starts it in the background so that the session is never held while it runs.

A user who runs `/cogmer:self-status` or `/cogmer:self-doctor` is told the one step to take next on
the way to a first shared room: to create or join a room, to invite a colleague, to open the reply
link an invited colleague sends back, or to wait for a colleague whose invitation they accepted to let
them in. A user is told the step the daemon's page shows open. A
user whose room already has a colleague in it is
told nothing, so that a fresh install never leaves a user guessing what comes next, and a user past
it is never nagged.

At a terminal, as a separate program, is what operates cogmer rather than what a user
does: diagnostics that must work when the plugin path is broken, the daemon's own
lifecycle, this machine's own state, and testing.

## Command names

A command's prefix names what it acts on: `peer-` acts on somebody else, `room-` on a
room, and `self-` on you and your machines. The prefix names the target, not the
activity, so the command that confirms a colleague's reply is `peer-`, however much it is about a room.

Commands are prefixed at all because a plugin shares one namespace with every other
plugin a user has installed, and an unprefixed `create` or `status` would collide.

## Starting the daemon

A user never has to start the daemon, notice that it has stopped, or know that it
exists. The session-start hook starts it when it is not already running, so installing
is the whole of setup. In a Cowork session in a sandbox where
no session is in a room the hook unpacks and starts nothing, since a daemon there speaks
for nobody until the user types a command, which starts it.

A Cowork session in a sandbox where a session is in a room, or where the user's approval of a
session is under way, starts the daemon, so that a session the user approved shares its turns when
the user returns to it, and a session waiting for its approval answers its page once a message wakes it.

A command typed while no daemon is running starts one and is carried out by it, the first time it is
sent, so that a user never sends a command twice because cogmer was stopped. A command that is still
not carried out says so and tells the user to send it again only once cogmer is running, and
otherwise names the command that starts cogmer and says why it could not.

When cogmer's first install has finished, the user is told once, in one line, that cogmer is installed
and what to run next, the room command on a machine with no identity and the start command on one
that has it, so that a user knows the install worked and what to type. After that line, a session
shows nothing of cogmer unless something needs repair.

A command typed in a session whose machine has no program of the plugin's version, such as the
first of a cloud session, which starts without one, puts the plugin's program in place and then
answers, so that no command is typed twice.

Starting the daemon never delays the session. The hook returns without waiting for the daemon,
and the daemon becomes useful when it is ready, so a session that begins before the daemon is
listening simply has nothing to inject yet. The one wait is putting a new version's program in
place, once, which takes under a second.

A prompt sent in the first seconds after a daemon is started is kept for it when nothing is
listening yet, and the daemon records it in the room once it is up, although that prompt is
given nothing from the room. A prompt of a session in a room that finds no daemon running, as after
a cloud session's sandbox slept, starts one and is kept for it the same way, so that the prompt
reaches the room. A command is never kept, and a prompt of a session in no room starts nothing and
is not recorded.

A session in a room whose prompt reaches a daemon that started moments ago, and has not yet heard
from every colleague's machine in the room, or is kept for a daemon that is starting, is told so with
the prompt, so that its assistant never
tells the user that nothing new came from a colleague when the colleague's turns have not arrived yet.

A daemon already running is the ordinary case, not an error. Several sessions often
begin at once on one machine, each tries to start the daemon, at most one succeeds, and
none reports a problem.

A daemon that fails to start is recorded by the daemon and shown to the user in one line at
the start of the session. It means no collaboration, and the session continues as it would
have without cogmer.

The daemon outlives the session that started it, because a room may have members in
several sessions, and starting it repeatedly is worse than leaving it running. So the
user whose machine it runs on can find it and stop it.

Stopping the daemon is a command, `/cogmer:self-stop` in a session or `stop` run from
the binary in a terminal. It stops whichever cogmer daemon holds the addresses this
installation uses, not only the one this installation started, because a daemon left
running from another state directory or an earlier version blocks this one just as an
unrelated program would. It signals only a process it has identified as a cogmer
daemon. Anything else holding an address is named, with its process, and left alone.

Stopping the daemon does not start it again, because a user who stops it may want it
stopped. Nothing is captured or shared until a daemon runs, a new session starts one,
and the command says so.

A user can restart the daemon without a new session. The restart stops the daemon and
starts it again, and says whether it is answering, and when it is not, why.

After an update, the first session runs the new version. A daemon of a different
version holding this installation's addresses is stopped and replaced in the
background, so the session is not delayed, and a fix reaches the user without their
having to find and stop a process.

A user can ask which version of the plugin, the binary and the daemon they are
running, and is told when they disagree and what resolves it, so that whether an
update has landed is a question with an answer.

A daemon that cannot bind says which of these holds its address, and when it is a
cogmer daemon, gives the command that clears it.

A user never has to copy transcripts, summarize what their assistant found, paste a colleague's
conversation, manage synchronization, find missing events, or resolve routine
conflicts. Collaboration is ambient.

---

# 32\. Explicit Non-Goals

cogmer has none of these:

- a central cloud conversation service;
- a cloud transcript database;
- a proxy for a model provider’s API;
- centralized model inference;
- retrieval-augmented generation, embeddings or a vector database;
- automatic summaries;
- an organizational knowledge base;
- a Slack integration;
- a shared agent session;
- a CRDT framework;
- libp2p networking.

---

# 33\. Transports

Networking sits behind a transport, which finds machines and moves bytes, and does
nothing else. Replication sees only the transport. A transport never interprets an
event, never decides membership and never admits anyone: it finds candidates, and the
room's guest list decides who may enter.

The event model and synchronization are the same whichever transport carries them.

---

# 37\. The name

The product, the plugin and the repository are `cogmer`. The name reaches the module
path, the binary, the plugin manifest, the state directory and the release path, and
nowhere else.

No signing namespace carries the name. Signing uses a namespace that is arbitrary on
purpose and never changes, because a namespace carrying a product name would make every
signature ever produced depend on a naming decision. A signature scheme is added beside
the current one and never edited, so a signature outlives every later change to what an
event carries, and a rename after real events existed would mean carrying the old
namespace for ever. A tag that protects only a live exchange can carry the name, since
nothing signed under it outlives the exchange. A signed record can carry the project's
domain as data, where a passkey is bound to its site or a record says where a machine or
a page is reached.

The state directory is `~/.cogmer`, the one place the name reaches the filesystem, and
nothing derives state from any other name.

The plugin manifest's name is the namespace of the slash commands. Claude Code prefixes
every command a plugin provides with it, and offers no form without it, so the manifest
name is what a user types before the colon, and changing it changes every command at
once.
