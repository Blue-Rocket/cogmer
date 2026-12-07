# Standard patterns

The standard practices this project has selected and follows. A maintainer would
follow most of them without being told, so they are kept here for consultation when
designing a change, rather than loaded into every session.

## Failure and load

Give every call to another process or machine a time limit. Set a deadline for
connecting, for reading and for the whole exchange, and treat a call that passes it
as failed. A call with no limit waits as long as the other side does nothing, and
holds whatever it occupies while it waits. This is often called timeouts.

For example, a checkout page that asks a fraud-scoring service about each order
gives up after two seconds and falls back to manual review. Without that limit, a
stalled scoring service would leave every checkout spinning.

Retry a failed call after a wait that doubles with each attempt, up to a cap, and
take a random part of each wait. Start again from the shortest wait once a call has
held. Clients that retry on a fixed schedule all return at the same moment and knock
over a service that has just come back. This is often called exponential backoff
with jitter.

For example, a fleet of delivery-tracking phones that lose their server during an
outage reconnect over the following minute, each at a random point, rather than all
in the first second after the server restarts.

Detect a dead connection by sending a small message at a fixed interval and expecting
an answer within a deadline. Close the connection and open a new one when the answer
does not come. A connection can stop carrying anything while both ends still hold it
open, and only traffic shows that it works. This is often called a heartbeat.

For example, a chat app's phone client pings its server every 20 seconds over its
open connection and reconnects when a ping goes unanswered for 10 seconds. A
connection silently dropped by a mobile network is then replaced within a minute,
instead of staying open with no messages arriving.

Limit the size of everything read from outside the program before reading it. Cap a
request body, a file, an image's dimensions or a list's length at a bound the
program can afford, and refuse what exceeds it. An unbounded read lets any sender
decide how much memory or disk the program uses.

For example, a photo-sharing site refuses an upload larger than 20MB, and refuses a
small file whose header claims a 100,000 by 100,000 pixel image, before decoding
either.

Bound every answer, and let the asker ask again for more. Return at most a fixed
number of records or bytes, say whether more were left out, and take the place to
continue from in the next request. A query whose answer grows with the data
eventually returns more than either side can hold. This is often called pagination.

For example, an email client syncing a mailbox of a million messages receives them a
few hundred at a time, each page naming where the next one starts.

Bound everything that grows while the program runs. Give a log, a history or a set
of backups a size or age limit, and discard the oldest past it. Anything that only
grows fills its disk eventually, and the program fails at a time nobody chose. This is
often called steady state.

For example, a home security camera keeps the last 30 days of footage and deletes
older clips as new ones arrive, so a camera left alone for a year still records.

Limit the requests each client may make in a period, and refuse the excess with an
answer that says to slow down. A service that accepts everything can be exhausted by
one client, and every other client then pays. This is often called rate limiting.

For example, a public weather API answers each address at most 60 times a minute and
returns 429 beyond that, so one misconfigured script cannot slow it down for every
other user.

Identify the client behind a proxy by the address that your own proxy reports, never
by one the client supplies. Take the entry your proxy appended to the forwarding
header, and only when the request came from that proxy. A client can write any
address into a header it sends, so a limit keyed on that header can be avoided by
changing it at each request.

For example, a ticketing site behind a load balancer counts sign-in attempts by the
last address in the forwarding header, which the load balancer sets. An attacker who
sends a forged header with a new address each time is still counted as one client.

## Untrusted input

Pass untrusted text as data in a field of its own, never joined into text that
carries instructions or structure. Encode it in a structured format, such as JSON,
whose escaping keeps it inside its field. Text joined into a template can change the
template's meaning, and escaping applied by hand misses a case sooner or later. This
is often called output encoding.

For example, a ticketing system that sends a report to an automation step puts the
customer's message in a JSON string field rather than in the sentence that tells the
automation what to do with it.

Send every database query with its values as parameters, never written into the
query text. The database then reads each value as a value, whatever it contains.
A value written into the query text can end the query and start another. This is
often called parameterized queries.

For example, a library catalog searches by title with a query that has a placeholder
for the title, so a title containing a quote mark and a second statement is searched
for as text.

Serve every page with a policy that lets it load scripts, styles and connections only
from the places it needs, and that forbids other sites from framing it. A browser
then refuses injected code and a page that tries to show yours inside its own. A
mistake that lets text in as markup becomes a refused load instead of a running
script. This is often called a content security policy.

For example, a banking site's statement page allows only scripts from its own origin
and forbids framing, so a comment field that slips a script tag through still runs
nothing, and no other site can overlay the page to capture clicks.

Put a secret that a link carries in the link's fragment, the part after `#`, and
send pages a policy of no referrer. A browser never sends the fragment to the server
that serves the page, and with no referrer it does not send the address to the next
site. A secret in the path or the query reaches server logs, proxies and the site of
any link the page holds. This is often called a capability URL.

For example, a document-sharing service gives each share link its decryption key in
the fragment. The page reads the key in the browser and clears it from the address
bar, and the service's own servers never see it.

## Secrets and access

Store a hash of a token rather than the token itself, and compare a presented token
by hashing it. Whoever reads the stored hash cannot use it to sign in. A token stored
as it was issued is usable by anyone who reads the database, a backup or a log of
it.

For example, a password-reset service stores the SHA-256 of each reset token it
emails. A leaked copy of its database gives no working reset links.

Compare secrets in time that does not depend on where they first differ. An ordinary
comparison stops at the first different byte, so its timing tells an attacker how
much of a guess was right.

For example, a webhook receiver checks each request's signature with a constant-time
comparison, so an attacker cannot recover a valid signature byte by byte from
response times.

Spend a single-use token with one conditional update that changes it only if it is
still unspent, and count the token as used only when that update reports a change.
Reading the token and then marking it in a second step lets two requests both read it
as unspent. This is often called compare-and-set.

For example, a gift-card service redeems a code with an update that marks it redeemed
only where it is not yet redeemed, and treats an update that changed no row as an
already-used code. Two checkouts racing with the same code cannot both succeed.

Give each component only the access its job needs. Run it under an account of its
own, with the permissions, files and network destinations of that job and no more. A
compromised component can then do only what it could already do, rather than
anything the machine could. This is often called least privilege.

For example, a photo service runs its thumbnail generator under an account that can
read uploads and write thumbnails, and cannot open the user database or start other
programs. A flaw in an image decoder then exposes no passwords.

Check authority at every access, never once for a whole connection or a cached
answer. Ask the source of truth each time, or check again before each use. Access
that was granted once outlives a revocation for as long as the earlier answer is
believed. This is often called complete mediation.

For example, a file server checks a user's permission on each file read, so removing
a user from a project stops their open client at its next read rather than at its
next login.

When a check that grants access or trust cannot be completed, refuse. Treat a
missing record, an unreadable rule or an unknown version as a denial, and say so.
A check that allows by default lets through anything that makes the check fail. This
is often called fail-safe defaults.

For example, a door-access system that cannot read its permission list keeps doors
locked and shows an error, rather than opening for every badge.

Issue credentials that expire after a short period, and renew them before they do. A
credential that expires stops working by itself when nobody is left to renew it,
while a credential that never expires stays usable after a loss nobody noticed. This is
often called a lease.

For example, a fleet of build machines receives cloud credentials valid for one hour,
renewed by an agent every 45 minutes. A credential copied from a decommissioned
machine is useless within the hour.

## Identity and signatures

Sign a record where it is made, and verify it at every receiver. Every copy is then
checked against its author, whichever path it took. Trust placed in the servers that
carry a record is lost as soon as any of them is compromised. This is often called
end-to-end integrity.

For example, a package registry requires each release to be signed by its author,
and installers verify the signature themselves, so a compromised mirror cannot serve
an altered package.

Begin the bytes of every signature with a tag that names the kind of record and its
purpose. A signature made for one kind of record then never verifies as another kind.
A key that signs two kinds of record over the same bytes lets an attacker present
one as the other. This is often called domain separation.

For example, a wallet signs payment requests over "payment-v1" followed by the
fields, and sign-in challenges over "login-v1" followed by the challenge. A site
that asks the wallet to sign a crafted login challenge cannot reuse the signature as
a payment.

Encode the fields a signature or a hash covers so that each field's boundaries are
fixed, such as by writing each field's length before it. Joined fields with no
boundaries can be split another way, so two different records give the same bytes
and the same signature.

For example, a voting system signs a ballot as the length of the voter's identifier,
the identifier, the length of the choice and the choice. The voter "ab" choosing "c"
then signs different bytes from the voter "a" choosing "bc".

## Records and formats

Read a range of format versions, write the newest one every receiver can read, and
refuse a version newer than any you know. Upgrading then needs no moment when every
party changes at once. A program that guesses at a newer format misreads it.

For example, a smart-home hub accepts messages from sensors speaking protocol
versions 2 to 4, and a sensor updated to version 5 is told plainly that the hub
needs an update.

Accept a replacement for a record that supersedes itself only when it is newer than
the one you hold. Compare a version number the record carries, and
keep the one you have otherwise. Accepting an older copy lets anyone who kept one
undo a revocation or roll back an upgrade. This is often called rollback protection.

For example, a laptop's updater installs firmware only when its version is higher
than the installed one, so a signed but vulnerable older firmware cannot be pushed
back onto it.

Replace a file by writing the new content to a temporary file in the same directory,
flushing it to disk, and renaming it over the old one. A reader then finds the old
file or the new one, never a partial file. Writing in place leaves a half-written
file when the program stops partway. This is often called atomic replace.

For example, a password manager saves its vault to a temporary file and renames it
into place, so a laptop that loses power while saving keeps the previous vault
rather than a corrupt one.

Check a whole input before applying any of it, and refuse it whole when any part is
bad. A program that applies the good parts and skips the bad leaves a state nobody
wrote, which the next reader takes as intended.

For example, a payroll import validates every line of a file before paying anyone,
so a file with one malformed line pays nobody rather than paying everyone but one
person.

## Delivery

Make receiving a message twice have the same effect as receiving it once. Give each
message an identifier that never repeats, and have the receiver ignore an identifier
it already holds. A sender that resends until it hears an acknowledgment sends some
messages twice. This is often called an idempotent receiver.

For example, a payment processor records each payment request's identifier, and a
retry of a request it already processed returns the first result instead of charging
the card again.

## Builds and releases

Authorize code to run only by a hash computed from the code's own bytes and recorded
where the code's author published it. Compare the hash of what was downloaded with
that record before running it. A download location can serve something else, and only
a hash computed from the bytes tells the two apart.

For example, a package manager checks each downloaded package against the SHA-256
in the index its maintainers signed, and refuses to install a package whose hash
differs, whichever mirror served it.

Make a build reproducible, so that building the same source twice gives the same
bytes, and publish the hashes of what was built. Anyone can then rebuild the source
and compare. A build that differs each time cannot be checked against its source, so
users must trust whoever built it.

For example, a messaging app's web client is built with pinned tools and fixed
timestamps, and its release notes list the hash of every file, so a security
researcher can confirm that the files the server sends match the published source.
