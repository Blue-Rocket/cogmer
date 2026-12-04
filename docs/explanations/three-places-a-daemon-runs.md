# How a daemon behaves in a cloud session, on the user's computer and on a hosted machine

The same program runs in all three places. What differs is where its identity comes from,
how long its state lasts, how the user reaches its page, what it gives other machines, and
which rooms will hold it.

Written 2026-12-02 against cogmer 0.11.0.

## The three at a glance

| | A cloud session's daemon | A machine on the user's computer | A hosted machine |
|---|---|---|---|
| Runs in | a sandbox: a Claude Code cloud session's, or any Cowork task's, on the user's computer or in the cloud | a computer the user controls | an operator's server |
| Its identity | a key of its own, which the user's passkey approves with one tap, or an uploaded token or value vouches for | its own machine key, which the user's identity certifies | its own machine key, made on its page the first time the user opens it |
| Where it says it runs | in the cloud | on a computer the user controls | on a computer the operator's domain holds |
| Its state lasts | as long as the sandbox | until the user removes it | as long as the operator keeps the machine |
| The user's page | a link the session's commands print | an address on that computer | an address of the user's own under the operator's domain |
| The user's lists | fetched from the user's machines, never sent back | exchanged with the user's other machines | exchanged with the user's other machines |
| Answers the user's other pages and sessions | no | yes | yes |
| In an enclave | always admitted | always admitted | admitted only if the enclave allows its operator |

Each row is a section below.

## Where the program comes from

The program is inside the plugin, built for each platform and compressed. The first hook of
a session, or the first cogmer command, unpacks the one for its machine and checks it against
the hashes the plugin carries, in under a second, so nothing is downloaded and no command is
typed twice. This is the same in all three places: a sandbox gets the plugin from the user's
Claude account, a computer from the plugin installed there, and a hosted machine from its
operator, who installs the same release.

## Where its identity comes from

A machine on the user's computer makes the user's identity on its own page the first
time the user needs one. The user makes a passkey on the signing page of the domain their
plugin names, which is cogmer.ai for cogmer's own, and the passkey signs that the machine
runs on a computer the user controls. That is the answer for every computer the user runs
cogmer on themselves, whether it is their own, a server they rent or their employer's, and
nobody is asked who holds it. One tap makes the passkey and one more signs the identity's
first records together. A user who already has
an identity adds this machine instead with their passkey alone: the passkey signs where the
new machine runs, and the new machine dials one of the user's machines, which adds it.

A hosted machine is made by its operator before its user has any identity. The operator
sends the browser that signed up to the machine's new page with a one-time token, and only
the page that holds the token can make the machine's identity, once. The user makes their
passkey there, so they become a user of the operator's domain. The machine's answer to
where it runs is always "hosted", which means hosted by the operator of the user's own
domain, and the user confirms it with their passkey. Every colleague's machine then refuses
the machine whenever it comes without the operator's certificates and none were kept from
before. The operator then gives the machine a
certificate saying it hosts that machine, which cogmer's root vouches for, and a room's
guest list shows "hosted by" and the operator's name beside the user.

A cloud session's daemon never makes an identity, and one of three things speaks for it.

Most often the user approves it. A cogmer command in the session prints a link, and on the
page it opens the user's passkey certifies the session's own key for three days and approves
it for the room the command creates or joins, with one tap. When the command joins a room by
its name and the browser remembers one of the user's machines, the page finds the room there
first, so the same tap covers it. A user with no passkey yet makes one from that page, and the
tap that signs their first records approves the session too. The user's machines then renew
the approval while the session runs.

A session with nobody there to tap, such as a scheduled task, presents a token the user
uploaded once as a personal plugin, and one of the user's machines approves it in the rooms
the token names, waking the machine first if it is hosted.

The third way is a cloud value. The user adds a cloud environment on the machines page of
one of their machines, signs with their passkey that they made it, and gets one value, which
they paste into the environment or upload once as a personal plugin. The value holds a cloud
key. The daemon makes a session key of its own and has the cloud key certify it for a day, and
replaces it with a new key about two hours before that day ends. A user has one cloud value at
a time, and the machine that made it keeps no copy of the key.

A daemon on one of the user's own machines that finds a cloud value ignores it and stays
the machine it is.

## Where its state lives, and for how long

A machine on the user's computer keeps its state in a directory in the user's account,
and keeps it until the user removes the machine.

A hosted machine keeps its state in a directory on the operator's server, under an
account of the user's own that no other user's account can enter. It is stopped while
nothing needs it, and started when something does. It keeps a note of whether any other
machine still lacks something it holds, so that whatever stops it lets a colleague's next
poll start it again. What it counts, such as how many sessions each token approved in the
last day, is kept in that directory too, so a stop does not reset the count. An operator can cap how much of each room a machine keeps, and the
machine then deletes its oldest turns itself. Any machine given that setting does the same,
hosted or not.

A cloud session's daemon keeps its state inside the sandbox, and loses it when the
sandbox goes. It sleeps when the session's task sleeps. A resumed task keeps its key and
its approval. A new session starts with nothing
and fetches each room's history from the machines that hold it. A turn the session sent
survives on every machine that fetched it before the sandbox went.

## What a sandbox lets it reach

Every Cowork task runs in a sandbox, whether Claude Desktop runs it on the user's computer
or it runs in the cloud, so a Cowork task's daemon is always a cloud session's. Nothing joins
it to a daemon on the user's computer, even when the task runs there.

The sandbox sends every connection through an egress proxy, which refuses any host outside
the allowed domains of the user's account or organization. Everything a cloud session's daemon
reaches is a name under the user's domain: the relay, the name `id.` that serves the records
saying who the user is and which machines are theirs, the wake service, and the hosted
machines. So one entry, `*.` and the domain, `*.cogmer.ai` for cogmer's own, is all the
sandbox needs. When the proxy refuses one of those names, the session's status and its page
give the user a message to send whoever sets the allowed domains, naming that entry.

The signing page and the page a session's link opens are at the domain itself, which only the
user's browser opens, so the sandbox never needs it.

## How the user sees its page

A machine on the user's computer serves its page at an address only that computer can
reach. The page lists every room on the user's room list. A room this machine has not
joined is read from one of the user's machines that has, through the relay, so this machine
keeps and passes on none of it. An enclave is shown only where the machine serving the page
holds it, and elsewhere the page names the user's machines that can show it.

A hosted machine serves the user's page at an address under the operator's domain that
says nothing about who the user is. Any browser, a phone's among them, can open it. The page
asks its own server which machine it belongs to, never a link, and opens a session that ends
at the machine's own key, so the operator's server carries the page's traffic but cannot read
what it carries. The user signs in with their passkey once in each browser. On the page the user pairs,
verifies, names colleagues, changes a room's guests and sends offers. The page reads other rooms
the way the page on the user's computer does. A page left open does not keep the machine
running. It shows what it last had and says the machine is asleep, and a request the user
makes wakes it.

A cloud session's page is opened from a link that the session's commands print.
The link opens a page on the user's domain, beside the signing page, and carries a token
that lets the page reach the session's daemon. The token alone reads nothing: the daemon
shows a room only once the user's passkey signs the page in, which admits a key the browser
keeps, so that browser signs in by itself on later visits and anyone else who holds the
link sees nothing of the rooms. The page lists only the rooms the
session holds, never the rest of the user's room list. Every link to the page in the
session's turns is replaced with "[link to this session's page]" before the turn enters the
room, so no colleague ever holds it.

The same page is where the user approves the session, with the one tap described above,
and where a session that speaks through a cloud value is approved for each room it joins. The
page tells the user to approve only a link their own session printed. A user with no passkey
is shown a machine cogmer hosts for them as the main button, and beneath it a smaller link to
use a computer of their own instead, which says that no operator then holds their rooms and
that their sessions share only while that computer is on.

## Whom it syncs with

Every daemon exchanges a room's turns with the machines of that room's guests, the user's
own other machines among them. The differences are in the user's lists and in how the
daemon is reached.

The user's lists, which hold their colleagues, verifications, names for colleagues and
room list, are exchanged both ways between a machine on the user's computer and a hosted
machine, so that a change made on either reaches the other. A cloud session's daemon only
fetches them, from whichever of the user's machines answers first, and asks again every
three minutes. It sends no change back, since no machine takes one from it, so it never
adds itself to the room list. When a command in the session has to change the lists, such
as accepting an invitation link, the daemon sends the request to one of the user's machines,
which makes the change. Its page says which machine its lists came from and how old
they are.

Every machine is reached through the relay of its user's domain, by its key. A hosted machine is also tried first at the public name its operator gave it, and a
machine sending it a turn, an offer, a request for the user's lists or a token first asks the
operator's wake service to start it. A poll never wakes it. A cloud session's daemon is
reached only through the relay, and only while its sandbox is awake.

## What it gives others

A machine on the user's computer and a hosted machine both answer a cloud session's request
for the user's lists, both renew a session's approval, and both answer a page of the user's
that reads one ordinary room through them, asks the identifier of a room by its name, or
confirms an invitation link with the user's passkey. Each answers only a few room-name
questions a minute and an hour. That is how a session in the cloud gets its lists while the user's laptop is
shut, if the user has a hosted machine.

A cloud session's daemon answers none of these. It serves a room's turns to colleagues' machines
in that room, and serves its page to whoever holds the link, and nothing else.

## What each refuses

A cloud session's daemon never makes an identity, never adds a machine or a cloud
environment, and never asks another machine to erase its
keys. It signs no request to read a room through another machine, and answers none. When
every machine of the user's refuses it, which is what happens once its approval runs out with
no machine to renew it, or once the cloud environment is removed, its page says that its turns are not being shared, and so does the notice it gives
the assistant at the next prompt, for the assistant to tell the user.

A hosted machine runs no sessions, so it has no hooks and serves nothing on its
server's local addresses, which every account there could reach. Its page answers nothing
before the user signs in.

Every other machine refuses a hosted machine whose operator cogmer has revoked, or whose
operator's certificate has ended. Every other machine, the user's own as well as
colleagues', refuses a cloud session in a room until the user has approved that session
for that room, and leaves its turns waiting until then.

## In an enclave

An enclave is a room whose creator fixed, when making it, that its turns are kept only on
computers its guests control, on machines hosted by operators the enclave names, and in
cloud sessions.

A machine on the user's computer is admitted when the user said, with their passkey,
that they control the computer.

A hosted machine is admitted only if the enclave names its operator. Otherwise it holds
none of the enclave, and its page says so and why.

A cloud session's daemon is always admitted, because whoever runs the model already
receives every turn put into the session. That is how a hosted user takes part in an
enclave that does not allow their operator. Their cloud session sends its turns to, and
fetches the enclave's history from, the machines the enclave admits, and never their hosted
machine. A new session therefore sees earlier turns only while one of those machines is on,
and the user is told so before they join and again in the session's view of the enclave.

## What is not built yet

A hosted machine does not yet join the rooms its user's sessions join by itself, a user
who already has an identity cannot yet add a hosted machine to it, and a hosted machine's
page cannot yet make a cloud value. No hosted machine runs for any user until the hosting
service does, and no cloud session reaches a relay until the domain's relay runs.
