# How a machine with a retention setting decides what it keeps

A machine with a retention setting keeps the newest turns of each room up to a fixed
size, deletes the older ones, and tells the user which colleagues still hold what it
deleted.

Written 2026-11-30 against cogmer 0.11.0.

## Where the size comes from

The machine's operator writes a configuration file, and the file sets one size, such
as 64MB. That size applies to each room on the machine separately. A machine whose
operator has written no such file keeps everything.

## What counts toward the size

The machine walks a room's turns from the newest back, adding up each one's size,
and keeps turns until the total would pass the limit. The newest turn is always
kept.

A turn's size is the bytes of its text, its metadata and the certificate chain that
shows who signed it. If the turn names an image, the image's size is added too. An
image named by several turns is counted once, with the newest turn that names it, so
a screenshot pasted into many turns is not counted many times.

## What is deleted

Every turn older than the ones kept is deleted. An image that no kept turn names is
deleted with them.

Two kinds of event are never deleted, however old. Changes to the room's guest list
are kept, because the guest list is worked out from them. And each signer's first
event is kept when it was signed in the older format from before user identities,
because that event is how every machine works out who founded the room.

## Not fetching it again

Once the machine has deleted a turn, it does not want it back. When it syncs with a
colleague's machine, it says how much it keeps, and the colleague's machine sends
only what falls inside that size. The machine never asks for what it would delete.

## What the page says

When the user scrolls back to the oldest turn the machine still holds, the page says
that earlier turns are not kept on this machine and how much of each room it keeps.
It also names the colleagues whose machines said, when they last synced with this
one, that they hold the earlier turns, or says that none has.
