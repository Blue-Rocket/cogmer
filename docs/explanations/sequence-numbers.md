# Why a machine can never reuse a sequence number

A sequence number names one event forever, so a machine that gives the same number
to a second event leaves the room with two events under one name, and no receiver
can tell which is the real one.

Written 2026-11-30 against cogmer 0.11.0.

## How numbers are given and used

Every event a key signs carries a number: 1 for the key's first event in the room,
2 for its second, and so on. Each key keeps its own count, and no other key's events
move it.

A receiver stores each event under two things together: the key that signed it and
its number. When it syncs with a colleague's machine, it says, for each key, the
highest number it holds without a gap from 1, and asks for what comes after. The
colleague's machine sends only those events.

So the key and the number together are the event's name. Every machine assumes that
a name, once given, always means the same event.

## What happens when a number is reused

Say a machine signs event A as number 7, and its colleagues' machines receive it.
Later the machine loses track of its count, and signs a different event, B, also as
number 7.

A receiver that already holds A has already said it holds 7, so it never asks for
B. If B reaches it anyway, it finds A in that place, sees that B is different, and
sets B aside as a conflict. It keeps B only as evidence that something went wrong.
Either way, that machine never shows B's turn.

A receiver that held neither keeps whichever of A and B reaches it first, and sets
the other aside. One colleague's machine now shows A and another shows B, under the
same name.

Nothing can repair this. Sync compares names, and the two machines hold the same
names, so each believes it holds everything the other has. Neither event can be
renumbered, because the number is part of what the key signed, and changing it
would make a new event that no other machine holds. And neither can be chosen over
the other, because nothing in either event says which one the machine meant.

## Why a new key is the clean escape

A new key starts its own count at 1. Its events have names no machine has ever held,
because the key is part of every name, so nothing it signs can collide with what the
old key signed. A machine that cannot be sure of its count can stop signing with its
old key and sign with a new one, and every receiver takes the new key's events as
new.
