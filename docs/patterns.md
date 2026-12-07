# Patterns

The patterns this project has selected, from those generally available, as the most
suitable for this project. Each one changes what a maintainer would do by default. The
standard practices this project also follows are kept in a document of their own, for
consultation.

## Scope and change

Design for the case you have, and never build a ceiling you cannot remove. Work
that grows with the number of participants is a cost and is acceptable. A format that
cannot carry more than the present number is permanent once records exist in it, so
it has to be argued for.

For example, a shared shopping list built for one household stores each item's author
as a list of account identifiers, even though every list has two members today. A
field that holds two authors and no more would need every stored list rewritten
before a third member could join.

Do not abstract for a consumer that does not exist. An interface written for a
second consumer nobody has examined encodes guesses about it, and the guesses are
most likely wrong where the two consumers differ most. This is often called "you
aren't gonna need it".

For example, a web shop that ships only through one carrier calls that carrier's API
directly. A general shipping interface written before a second carrier is chosen would
assume the second one quotes prices the same way, and is likely to be rewritten when
it arrives.

Add complexity only when a test shows the need. A mechanism kept for a problem
nobody has observed costs its full price now for a benefit that may never arrive.
This is often called economy of mechanism.

For example, a notes app adds a cache in front of its database only once a load test
shows the database is the slow step. Before that test, the cache would add a way for
a user to see an old note, for a speed-up nobody had measured.

Keep centralized components few. Each is a place where the system can fail, be
observed, or be controlled by whoever operates it.

For example, a file-sync tool that lets two laptops on one network exchange files
directly keeps working when its vendor's server is down. A design that routes every
file through that server stops both laptops at once and lets its operator read what
they share.

Count a check as protection only once a test shows it failing. Write a test that
breaks the condition the check guards and confirms that the check reports it. A
check that cannot fail passes forever, and reads as protection while it gives none.

For example, a payroll system that checks every payslip's total against the sum of
its lines has a test that feeds it a payslip whose total is wrong and expects the
check to refuse it. A refactor that stops the check from ever running then fails that
test.

## Extensions and untrusted input

Never let an extension break its host. When a plugin fails, leave the host behaving
as it would without it: no error shown, no output added, no delay, no lost context.
Otherwise installing the extension leaves its user worse off than not installing it.

For example, a spell-check plugin for a text editor that cannot reach its dictionary
server returns no suggestions, at once and without a dialog. The user goes on typing
as if the plugin were not installed.

Wrap untrusted text in a boundary its writer cannot forge. Mark where it starts and
ends with a value that does not occur anywhere in the text, such as a random value
checked against it. A marker that the text contains ends the wrapper early, so that
whatever follows is read as if it came from outside.

For example, a support tool that asks a language model to summarize customer emails
places each email between markers that carry a random value made for that request. An
email containing a fake end marker and new instructions cannot close the wrapper,
because the email's writer could not know the value.

Do not trust a request because it comes from the same machine. Any web page open in
that machine's browser can send requests to a service listening there, so a local
service that accepts requests unchecked will act for, and answer, any site its user
visits. Require every request to carry a combination of things that an external page
cannot supply.

For example, a desktop backup tool with a local settings page on a port of its own
requires a custom header and a token on every request. A malicious page the user
visits can send a request to that port but cannot add the header without the
browser's permission, and does not hold the token.

## Secrets and identity

Keep a secret in a file of its own, apart from any file that gets printed or shared,
and test that the secret never appears in a file that does. A file that is shown to
people is eventually shown whole.

For example, a deployment tool keeps its API key in a file of its own beside its
configuration file, and its test suite fails if the key ever appears in the
configuration file, which users paste into bug reports.

Answer authentication, authorization and verification of identity separately.
Proving that a party holds a key, finding the key on a list, and confirming that the
key belongs to the intended person are three checks. A key substituted in transit
passes the first two, and only the third catches it.

For example, an encrypted messenger confirms each message's signature, checks that
the signing key is a member of the conversation, and has two contacts compare a
safety number in person. Only the comparison reveals a key that a server swapped
when the contact was added.

Identify a party by something only that party can prove it holds, such as a key
pair, never by a name it gives. Anyone can give any name, so a name lets one party
pass as another.

For example, a fleet of sensors identifies each device by the public key it was
provisioned with. A device that reports under another device's serial number cannot
sign as that device, and its readings are refused.

## Records and formats

Key a record on an identifier that never changes, and keep anything that can change,
such as a name, as a field of the record. When a key changes, records keyed on the
old value point at nothing, or at whatever takes that value next.

For example, a customer database keys accounts on a generated number and keeps the
email address as a field. A customer who changes their address keeps their order
history, and the next person to take the old address gets none of it.

Never derive the next identifier from the records it numbers when those records can
be lost while their issuer carries on. Keep the counter where it survives that loss,
and record each number before using it. A counter derived from the records restarts
when they are lost, and reissues identifiers that others already hold for different
things.

For example, an invoicing app that numbers invoices by counting those on the device
would reissue invoice 1 after the device is restored from an old backup. Keeping the
counter in the account, and recording each number before using it, means a restored
device continues from the last number issued.

Keep the code for every format a record has ever been written in, each paired with a
version number that every record carries. When the structure of a record changes,
add a new format under a new version, and never edit or remove an older one. Records
that others hold cannot be rewritten, so each can be read, or its signature or hash
checked, only with the format its version names.

For example, a document editor that adds comments to its file format writes new files
as version 3 and keeps the readers for versions 1 and 2. A file saved years ago still
opens, and a signed version 1 file still verifies.

When you change a stored format, migrate every store that already exists. A
statement that creates a table only when it is missing leaves an older table
unchanged, so a column added later is absent from every store created before it, and
the failure appears at the first query that names the column rather than when the
store opens.

For example, a to-do app that adds a due-date column runs a migration that adds the
column to each user's existing database on open, rather than only creating it in new
databases.

Record a choice a user makes as data, and never infer it from other state. Store
whether a setting was chosen as well as its value. A setting inferred from a
default cannot be told apart from one the user picked, so a later change of default
overrides what the user chose.

For example, a music app records that a user chose to turn shuffle off, rather than
reading the absence of a shuffle setting as off. When the app's default changes to
on, that user's choice stays.

Persist anything before publishing it. Otherwise a restart can lose what was
announced, and the system then contradicts its own announcement. This is often
called a transactional outbox.

For example, an order service writes the order to its database before telling the
warehouse about it. A crash between the two steps then leaves an order that is resent
to the warehouse, never a warehouse shipping an order the shop has no record of.

## Delivery

Treat something as delivered only once the receiver has said it has it, whether by
acknowledging it or by asking for what comes after it. A message can be lost after it
is sent, and a sender that records delivery at send time never sends that message
again.

For example, a mobile banking app keeps a transfer in its outbox until the server
answers that it recorded the transfer, and sends it again after a dropped connection.

## Privacy

Keep totals rather than records of individual people, where totals answer the
question. Count what happened and how often, with no address, name or time of any one
event. A record of each person's activity can be read, leaked or demanded later, and
a total tells nothing about any one person. This is often called data minimization.

For example, a video site that wants to know how many streams fail keeps an hourly
count of failures by region, and no log of which viewer's stream failed.
