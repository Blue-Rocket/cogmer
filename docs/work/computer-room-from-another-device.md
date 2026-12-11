# Reading a computer's rooms from another device

A user whose machines are all computers of their own cannot read their rooms from a
phone today, and this proposes that a computer's daemon answer a passkey sign-in from a
page on the user's domain, through the relay, so that any browser the user signs in
reads the rooms that computer holds. The recommendation is to build it for reading only,
with an enclave shown on the page only when the enclave allows the user's own domain,
and to leave actions on the page for a later decision. Nothing here is decided: it is a
proposal for the user to accept, change or refuse, and no decision or section of the
specification has been edited.

Everything said about the code was read from the tree at `e9d458a` on 2026-12-06 and not
run. The hosting side's edge serves `GET /chains/` and the relay prefix `/.cogmer/relay`
at `sign.<domain>`, read in the hosting side's code on 2026-12-06.

## What exists today

A computer's view is served only on loopback, at `127.0.0.1`, so a browser on any other
device reaches none of it. §17 (shared conversation UI) says the view reads only from a
daemon of the user's own, "such as the one on the computer the browser runs on, or the
user's hosted machine".

Three other kinds of page reach a machine from another device, and each goes through the
relay of the user's domain with the Noise handshake of D-341 (a page uses the same relay
and dial, with a Noise handshake to the machine key's X25519 form):

- A hosted user's page at `https://<id>.<domain>` signs in with the user's passkey,
  which admits a key the page keeps (D-345, a hosted page gets its authority from its
  session with the machine and a passkey sign-in that admits a key the page keeps). It
  reaches its machine at that public name through the operator's edge proxy, or through
  the relay.
- A cloud session's page at `https://sign.<domain>/sign/cloud.html` opens with the token
  of D-301 (a cloud session's daemon serves its room through the relay, in lines, with a
  token made from its key) and reads nothing until the user's passkey signs that
  browser in (D-422, a cloud session's page reads nothing until the user's passkey signs
  in that browser, which admits a key the page keeps).
- A page of the user's view reads an ordinary room its own machine does not hold from
  another machine of the user's, on a request its own machine signs for that one session
  (D-375, a user's page reads each ordinary room of theirs from a machine of theirs that
  holds it, and an enclave only where the page's machine holds it).

A computer's daemon already answers a page's dial through the relay. In
`cmd/cogmer/main.go`, a daemon that serves neither a hosted page nor a cloud session's
page runs `ServeReads` in `cmd/cogmer/readelsewhere.go` on the relay's page listener.
`ServeReads` answers a session whose first line is `read` (D-375, a user's page reads an
ordinary room from a machine of theirs that holds it), `room` (D-403, a task's page that
joins a room by its name reads the room's identifier from one of the user's machines
before the tap), or `link` and `accepted` (D-404, an invitation link and its reply
verify two colleagues over a channel they trust, with no call), and refuses any other
with "this machine serves no page".

D-301 (a cloud session's daemon serves its room through the relay, in lines) rejects
"Serving these lines in every daemon", because "A computer's daemon that holds no cloud
key has its page on loopback, and the lines would be open to every user", and names as
its condition to revisit "a user on a computer should read their room from a phone". The
reason assumes that holding the link admits a page to the lines. Under D-422 (a cloud
session's page reads nothing until the user's passkey signs in that browser) a cloud
session's lines show a room only on a connection the user's passkey signed in, and under
D-345 (a hosted page's passkey sign-in admits a key the page keeps) a hosted machine's
do the same, so a sign-in, and not a token, can decide who reads.

## What the user would do

The user opens one page on their own domain, `https://sign.<domain>/sign/rooms.html`
(the name is a placeholder), on the phone. Nothing on the phone needs a link from the
computer, though a link makes the first visit one tap shorter.

The phone finds the page from the domain's start page, which links to it, or from a
bookmark, and the domain itself serves no page that has the passkey sign (D-411, a
passkey's assertion counts only when made at `sign.` under the user's domain), so the
start page only links there.

The page finds the user's machines in one of three ways, the cheapest first:

1. The browser remembers the user, their passkey's credential and machines at the
   signing origin (D-389, a task finds its user and the user's machines from the
   domain's copy of chains and from what the browser on the domain remembers). The page
   reads the domain's copy of chains under that credential with no tap, keeps the
   machines that verify, and dials them.
2. The user opened a link the computer's view gives, which carries the computer's
   machine key and the passkey's credential in its fragment, as the cloud session's link
   carries its key. The page dials that computer at once.
3. The browser remembers nothing, as on a phone that never signed for the user. The page
   asks the passkey for an assertion over a random value it made, which tells it the
   credential, reads the copy under that credential, and takes the chain whose user's
   key verifies the assertion, as `userOfCredential` in `web/sign/hosting.js` does for
   the signing page. Every machine of the user files its certificate and custody record
   there (D-402, every machine's certificate and custody record is filed with the
   domain's copy of chains), so the page learns each machine's key, its name and whether
   it runs on a computer the user controls or is hosted.

The page then dials each computer it found at the same time, lists which answered, and
signs in to the one the user picks, or to the only one. Signing in is one passkey tap on
the record of scheme 5 that D-345 (a hosted page's passkey sign-in admits a key the page
keeps) defines, naming the user, that computer's key, the page's address, a key the page
keeps and the computer's challenge. A hosted machine in the list is a link to its own
page and is not signed in to here.

| how the page found the computer | first visit in a browser | later visits |
|---|---|---|
| the browser remembers the user | 1 tap: the sign-in | none |
| a link from the computer's view | 1 tap: the sign-in | none |
| nothing remembered and no link | 2 taps: finding the user, then the sign-in | none |

Each further computer of the user's that the page signs in to costs one more tap, once
in each browser. A later visit signs in with the key the page kept, as a cloud session's
page does, and the page remembers each computer it signed in to, so a phone that has
found the computer once never asks again.

Once signed in, the user sees the view as the cloud session's page draws it (D-302, a
page that reads a room through the daemon's lines is the daemon's own view with a
polling script): the rooms pane, each room's newest turns with a button for earlier ones
(D-308, the static page is sent a page of a room's turns and asks for the earlier ones),
and the images pasted into turns. An ordinary room on the user's room list that the
computer does not hold is read from a machine of the user's that holds it, through the
computer's signed request of D-375 (a user's page reads each ordinary room of theirs
from a machine of theirs that holds it), as the hosted page reads one. The page offers
no export, as D-308 (the static page is sent a page of a room's turns and asks for the
earlier ones) says for the static page, and takes no action (see "Actions on the page"
under the open questions). Reading on the phone never makes a session on the computer
take a turn, since the page sends nothing into a session (§3.7, a remote event never
drives an interactive session).

When no computer answers, the page says that the user's computer may be off or asleep,
names the computers it tried, and keeps trying, as the cloud session's page says that a
session may be asleep.

## The mechanism

The path is the one the cloud session's page uses. The phone's browser opens a WebSocket
to `wss://sign.<domain>/.cogmer/relay`, which the domain's edge proxy forwards to the
relay at `relay.<domain>` (D-382, a passkey user's cloud session's link opens a page on
their domain that reads the room and signs the session's joining). The relay joins it to
the connection the computer's daemon keeps registered at its machine key (D-342, a
machine is reached through its domain's relay or at a hosted machine's certified public
name). The computer has no public name, so the edge never reaches it directly, and every
byte between the phone and the computer passes the relay sealed by the Noise session,
which neither the edge nor the relay can open. The computer and the page are on the same
domain, so no relay forwards the dial to another domain's relay (D-408, a daemon reaches
a machine on another domain through its own domain's relay, which forwards to that
domain's relay).

What a computer's daemon newly does:

- `ServeReads` takes three more first lines, `challenge`, `signin` and `key`, which
  `hostedSignIn` in `cmd/cogmer/hostedpage.go` already handles for a hosted machine. The
  computer answers a challenge only to a session that names the user's passkey's
  credential, so that a dialer who knows only the machine key does not learn which user
  the computer belongs to.
- The daemon checks a sign-in with `checkSignIn`, the function the cloud session's
  daemon uses, taking only a record whose page address is the new page's, and admits the
  page key into the store in its state directory that D-345 (a hosted page's passkey
  sign-in admits a key the page keeps) and D-422 (a cloud session's page reads nothing
  until the user's passkey signs in that browser) use, which holds at most 16 keys and
  drops a key unused for 30 days.
- A signed-in session reads `/snapshot`, `/rooms` and `/image/`, as `hostedMux` reads
  them, and `/room/read`, which signs a request of D-375 (a user's page reads an
  ordinary room from a machine of theirs that holds it) for a room the computer does not
  hold. It serves no route that changes anything.
- The daemon refuses an enclave's reads on that session unless the enclave's custodian
  list names the user's own domain, and lists such an enclave with the computers that
  can show it, as D-375 (a user's page reads an enclave only where the page's machine
  holds it) lists an enclave held elsewhere.
- The computer's view gains the link of way 2 above and, as an option, a list of the
  browsers signed in with a way to end each.

What the page newly does:

- It is a new file built by `scripts/build-sign.sh` beside `cloud.html`, the view with
  `poll.js` and a script of its own, under the hosted page's policy, so markup in a turn
  can neither run nor reach the passkey (D-348, a hosted user's page is the view built
  as static files whose policy runs only the page's own scripts).
- It finds the user and their machines from what the browser remembers, the link's
  fragment or one assertion and the copy, as "What the user would do" lists.
- It verifies what the copy gives before dialing: that the head of the user's chain
  certified each machine, and that the user's passkey signed each custody record, as
  `machineKeys` in `cmd/cogmer/passkeyrecover.go` does, so the copy can leave a machine
  out and cannot add one, as D-402 (every machine's certificate and custody record is
  filed with the domain's copy of chains) says. No page script verifies a chain of
  shared-key certificates today, so this is new JavaScript.
- It connects, signs in and polls with the code of `web/sign/cloud.js`,
  `web/sign/cloud-signin.js` and `web/view/poll.js`, without the token.

The page carries no token of D-301 (a cloud session's daemon serves its room through the
relay, in lines, with a token made from its key). A computer holds no task's key to make one from, and the
sign-in decides who reads, so a token would add a secret to a link and admit nothing
that the sign-in does not.

## Security

Anyone who knows a computer's machine key can dial it through the relay, since the relay
admits any dialer (D-157, the relay listener admits any dialer). That listener is
already open on every computer for D-375 (a user's page reads each ordinary room of
theirs from a machine of theirs that holds it), D-403 (a task's page reads a room's
identifier from one of the user's machines) and D-404 (an invitation link and its reply
verify two colleagues), so the proposal adds verbs to it and opens no new listener or
port. A machine key is in the user's pairing strings, invitations and sync requests, and
in the domain's copy of chains.

A dialer who has not signed in reaches the challenge, and only by naming the user's
credential, which D-403 (a task's page reads a room's identifier from one of the user's
machines) calls public, so it learns nothing it did not bring. Everything that shows a
room needs a connection the user's passkey signed in, or one a key the passkey admitted
signs in over that connection's handshake hash, so a proof cannot be replayed by the
relay or the edge, as D-345 (a hosted page's passkey sign-in admits a key the page
keeps) says.

A leaked link or address of the page gives the computer's machine key and the passkey's
credential, both public, and no token, so it reaches the sign-in and nothing more. That
is less than a cloud session's link reaches without a sign-in, which D-422 (a cloud
session's page reads nothing until the user's passkey signs in that browser) lists.

The reason D-301 (a cloud session's daemon serves its room through the relay, in lines)
gives against serving the lines in every daemon, that they would be open to every user,
does not hold for this design. The lines it rejected were admitted by possession of a
link, and the session here is admitted by the user's passkey. Three things remain of the
concern:

- A browser on a lost phone reads the computer's rooms until its key goes unused for 30
  days or a seventeenth key pushes it out, as D-345 (a hosted page's passkey sign-in
  admits a key the page keeps) and D-422 (a cloud session's page reads nothing until the
  user's passkey signs in that browser) say for their pages. The list of signed-in
  browsers in the computer's view, with a way to end each, would close that for a
  computer, since its user sits at it. D-345 (a hosted page's passkey sign-in admits a
  key the page keeps) names that need as its condition to revisit.
- The page's script is served by the operator of the user's domain, which is cogmer for
  a user of `cogmer.ai`. A hostile or faulty script on that page reads every ordinary
  room the computer shows it once the user signs in. Today a computer's rooms reach no
  script the operator serves. The operator's script on the signing page can already have
  the passkey sign a shared key of its choosing, as the Limits of D-309 (a user's master
  key is a passkey for their domain's site) say, so a hostile operator can already speak
  for the user. What is new is that it can read the rooms without making any record that
  a colleague's machine would receive.
- The computer verifies passkey sign-ins it never did before, so a fault in that code is
  reachable by anyone who dials the key. It is the same code a hosted machine and a
  cloud session run, `checkSignIn`.

A phone's browser does not count as a machine for an enclave (D-374, an enclave is a
room type fixed at creation, which admits only machines on computers their users control
or hosted by operators it allows). It holds no machine key and no custody record, and
once the page closes the browser keeps none of the room's turns, only how many turns the
user has seen in each room, under the room's name, in its storage at the signing origin,
as `cmd/cogmer/ui.html` keeps them. Who serves the page's script decides whether an
enclave's turns may appear on the page. An enclave whose custodian list names the user's
domain already trusts that domain's operator with its turns, on the operator's hosted
machines. The guests of an enclave whose list does not name it joined trusting that the
operator would not see its turns. The recommendation follows from that: show an enclave
on the page only when its list names the user's own domain, and otherwise list it with
the computers that can show it. The alternatives are never to show an enclave there,
which is simpler and costs the user the enclaves they allowed their own domain into, or
always to show one, which shows guests' turns to a script from an operator the guests
did not admit.

The cloud session's page reads an enclave the session holds: `handleSnapshot` in
`cmd/cogmer/viewer.go` has no enclave check, read on 2026-12-06. Whether that is right
is outside this proposal, and the rule above would apply to it as well if the user wants
one rule for every page on `sign.<domain>`.

The operator of the domain learns:

- the network address of whoever opens the page, at every load, from the edge that
  serves it, as the Limits of D-382 (a passkey user's cloud session's link opens a page
  on their domain) say of the cloud session's page;
- from the relay, that a page dialed the computer's machine key, from that address,
  when, for how long and how many bytes passed (D-340, cogmer's relay sees which network
  addresses connect to which machine keys, when and how much);
- on a first visit in way 3, the passkey's credential with that address, from the lookup
  in the copy of chains.

The copy already ties the credential to the computer's key, by D-402 (every machine's
certificate and custody record is filed with the domain's copy of chains), so the
operator can tell when the user reads their rooms away from the computer and from which
network address. It learns nothing of what the page reads, since that is sealed end to
end. D-115 (a centralized component must trace to a disclosed tradeoff that benefits the
users it affects) asks that `README.md` and `plugin/README.md` say so, and the benefit
is the user's: their rooms on a phone without a hosted machine.

The relay carries what a cloud session's page costs it, which it carries already: one
relayed connection for each open page, a request every 3 seconds, answered with a few
bytes while the room is unchanged (D-307, a page that holds a room's state is answered
that it is unchanged) and with up to 300 KB when it changes, by D-308 (the static page
is sent a page of a room's turns and asks for the earlier ones). A phone's browser
freezes a page it does not show, so such a page costs the relay nothing until it is
shown again, as D-302 (a page that reads a room through the daemon's lines is the
daemon's own view with a polling script) says. The bytes count against the computer's
key's allowance of 2GB a UTC day, shared with its sync (D-339, the relay limits
connections, new connections, dials to one key, message size and bytes). How much this
adds to the relay's total is not measured.

## Limits

The computer has to be on, awake, online and running its daemon. A hosted machine is
woken by a request through its operator's wake host (D-350, a sender wakes a hosted
machine before a request that must reach it, and never before a poll), and nothing can
wake a computer that sleeps, since the relay reaches only a daemon that keeps a
connection open. The session-start hook starts the daemon (D-150, the session-start hook
starts the daemon, and never delays the session) and the daemon outlives its session
(D-151, the daemon outlives its session, and can be found and stopped). No code in the
tree starts it at login, by a search on 2026-12-06 for launchd, systemd and LaunchAgent,
so after a restart the page reaches nothing until the user opens a session. A laptop
with its lid closed is usually asleep.

The sign-in rests on D-309 (a user's master key is a passkey for their domain's site),
which is not built, as the sign-in of D-422 (a cloud session's page reads nothing until
the user's passkey signs in that browser) rests on it. The copy of chains that way 3
reads rests on D-309 as well. A copy that withholds the computer's filing leaves way 3
with nothing to dial, and ways 1 and 2 still work.

The domain has to serve the new page at `sign.<domain>`. The page reads `/chains/` and
dials `/.cogmer/relay` there, which the domain's edge serves for the signing page and the
cloud session's page.

Each computer is a separate sign-in, and a room held only on a computer that is asleep
cannot be read from the phone. The page shows the newest 20 turns of a room and earlier
ones on request, and offers no export, by D-308 (the static page is sent a page of a
room's turns and asks for the earlier ones). The page polls, so a turn appears up to 3
seconds after the computer has it, where the loopback view is pushed each event (§16,
propagation).

## What it changes

One new decision, under the template, with a title such as "A computer's daemon serves a
page on its user's domain through the relay once the user's passkey signs that browser
in". It states that a computer's page listener takes the sign-in of D-345 (a hosted
page's passkey sign-in admits a key the page keeps) for the new page's address and then
serves only reads, how the page finds the computer, and the enclave rule. It is an
exception, for a narrower case, to these entries, which stay as they are (W-38 in
`docs/writing.md`, a partial change rewrites the earlier entry, and an exception for a
narrower case leaves it as it is):

- D-375 (a user's page reads each ordinary room of theirs from a machine of theirs that
  holds it), whose last paragraph refuses every session that does not open with a signed
  read request, a room lookup or a link's confirmation;
- D-212 (the room page's security policy allows only the daemon's own images and
  requests), D-289 (every page of the view lists every room in a pane beside the room it
  shows) and D-077 (every room has its own address in the view), in the ways the cloud
  session's page is;
- the one signing page at the signing origin of D-309 (a user's master key is a passkey
  for their domain's site), as D-382 (a passkey user's cloud session's link opens a page
  on their domain) is: a third page there has the passkey sign, and only a sign-in or
  the assertion that finds the user.

The rejected entry "Serving these lines in every daemon" of D-301 (a cloud session's
daemon serves its room through the relay, in lines) and its condition to revisit need a
decision of their own. The new decision does not serve D-301's lines, since there is no
token, but it meets the condition D-301 names. Either D-301's entry is rewritten to say
that a computer has no task's key to make the token from and its page is admitted by the
passkey sign-in instead, with a new condition to revisit, or the entry is left and the
new decision says why it does not apply. The first keeps a reader of D-301 from
proposing the token again for a computer.

D-402 (every machine's certificate and custody record is filed with the domain's copy of
chains) gains a use, a page finding the user's computers, which the new decision cites,
and its entry need not change. The browser memory of D-389 (a task finds its user's
machines from the copy of chains and what the browser remembers) gains the computers the
page signs in to. D-349 (each release publishes the hashes of a hosted user's page and
of the signing pages) covers the new page once `scripts/build-sign.sh` builds it. If
actions are added later, they are an exception to D-087 (the local API requires a header
that a web page cannot send), as the actions of D-345 (a hosted page's passkey sign-in
admits a key the page keeps) are.

The specification changes in the same commit, under W-85 (a change to what the user
experiences changes the specification with it):

- §17 (shared conversation UI), "Watching": the view reads from the user's own computer
  in any browser the user's passkey signs in, through the page on their domain, as well
  as on that computer and on a hosted machine.
- §6 (identity): a requirement beside the hosted user's page, that a user with a
  computer reads their rooms from any browser, a phone's among them, while the computer
  is on, and the requirement for enclaves on that page.
- §25 (security): that the operator of the user's domain serves the page's script, and
  sees the network address of the browser that opens it.

`README.md` and `plugin/README.md` say what the operator learns, as for the cloud
session's page.

The code, estimated from reading it and not counted:

| part | where | rough size |
|---|---|---|
| sign-in verbs and a read-only session on a computer's page listener, the credential check on the challenge, the enclave filter | `cmd/cogmer/readelsewhere.go`, reusing `hostedpage.go` and `viewer.go` | 150 to 250 lines of Go, and about as much again in tests |
| the link of way 2 and the list of signed-in browsers in the computer's view | `cmd/cogmer/ui.html` and a route or two | 100 to 200 lines |
| the page: finding the user, verifying the copy's chain and custody records, connecting, signing in, polling | `web/sign/rooms.js`, sharing code with `cloud.js` | 300 to 500 lines of JavaScript with Node tests |
| a headless Chrome test with a virtual authenticator, as for the cloud session's page | `cmd/cogmer/` | about 200 lines |
| serving the new file at `sign.<domain>`, beside `cloud.html` | the hosting side's edge | a route and a deploy, unconfirmed |

A QR code for the link in the computer's view would need a QR encoder, which the tree
does not have, so the link is shown as text unless the user wants the code.

## Alternatives

Leave it as it is. A user reads their rooms only on a computer that runs cogmer, or on a
hosted machine's page. Nothing new is exposed, nothing is built, and the operator of the
domain learns nothing of when a computer's user reads. A user away from their computer
asks their own cloud session about the room, if they have one, or waits.

Build this proposal. The user reads a computer's rooms on any browser after one or two
taps, once in each browser, and the cost is the code above, a sign-in surface on every
computer that anyone with the machine key can reach, and the operator's script reading
the rooms the user opens there.

Give the user a hosted machine to read through. A hosted machine's page already reads an
ordinary room held on the user's computer through D-375 (a user's page reads each
ordinary room of theirs from a machine of theirs that holds it), so a user with a
computer and a hosted machine (D-287, a user with a computer of their own can also have
a machine hosted) reads their computer's rooms from a phone today, with no new code. The
page is on the operator's machine and its script is the operator's, as in this proposal.
The hosted machine holds the user's lists and costs the operator a machine. A page that
only watches does not wake its hosted machine, and a request the user makes on it does
(D-347, a hosted page that only watches never wakes its machine, and a request the user
makes sends a wake ping first), and the computer still has to be awake to answer the
read. An enclave held on the computer is not shown on that page, by D-375 (a user's page
reads an enclave only where the page's machine holds it).

Serve the computer's view on its local network. A phone on the same Wi-Fi would open the
computer's address. The view would have no TLS that a phone trusts and would answer
every device on that network, which binding to loopback keeps out today (§25, security),
and the phone would read nothing away from that network. D-342 (a machine is reached
through its domain's relay or at a hosted machine's certified public name) rejects
advertising a local address for colleagues for related reasons.

Give the computer's page the token lines of D-301 (a cloud session's daemon serves its
room through the relay, in lines) without a sign-in. A link would read the rooms, and a
copy of it would read them for anyone, which D-422 (a cloud session's page reads nothing
until the user's passkey signs in that browser) rejects for cloud sessions because
colleagues can neither see nor withdraw such a link.

Have the user's machines share admitted page keys through the user's lists (D-228, a
user's colleagues, verifications, labels and rooms belong to the user and are copied
between the user's machines), so that one sign-in admits a browser on every computer. It
saves one tap for each further computer, and an admitted key then reaches every machine
of the user's, including ones the user never opened in that browser. It can be added
later on top of this proposal.

The recommendation is to build this proposal for reading only, with ways 1, 2 and 3 to
find the computer, the credential check on the challenge, the enclave rule above and the
list of signed-in browsers in the computer's view. It reuses the sign-in, the page and
the relay path that the cloud session's page and the hosted page have, adds no
component, record format or listener, and gives a computer's user what a hosted user and
a cloud session's user already have. The hosted machine is the alternative with no code,
for a user who has or wants one.

## Open questions for the user

- Should every computer of a passkey user answer the sign-in by default, or only after
  the user turns it on in the computer's view? Default on means no step before the first
  use. Off by default means a user who never reads on another device has no sign-in
  surface on their computer, and the user has to find the setting first.
- Enclaves on the page: shown only when the enclave allows the user's own domain, never
  shown, or always shown, with the trade-offs in "Security". The same rule could cover
  the cloud session's page, which shows an enclave its session holds today.
- Actions on the page: reading only, or also the actions a hosted page takes, such as
  creating a room, changing its guests and naming a colleague. Actions are an exception
  to D-087 (the local API requires a header that a web page cannot send) and let the
  operator's script act as well as read.
- Whether the computer's view should list the signed-in browsers with a way to end each,
  which is in the recommendation and adds code.
- Whether the start page of `cogmer.ai` should link to the new page, which is the
  hosting side's choice.
