# How the line about where a newcomer's machine runs is worked out

Before a user's passkey admits somebody to a room, the page shows one line about where that
person's machine runs. Before somebody accepts an invitation, the invitation's page shows the
same line about the inviting user's machine. This walks through what each line rests on, and
why the two kinds of line deserve different amounts of trust.

Written 2026-12-31 against the code on the branch that added the line.

## The lines

| Line | What it rests on |
|---|---|
| Hosted by `<operator's domain>` | a certificate chain: cogmer's root certified the operator, and the operator's key certified this machine |
| Self-hosted | the newcomer's passkey signed a record saying the machine runs on a computer they control |
| Host unknown | nothing that verifies says either, or the passkey's record says hosted and no operator certificate came with it |

## A certificate

An operator runs servers that hold machines for its users. Cogmer's root key signs a
certificate naming the operator's domain and key, for a period. The operator's key then
signs a certificate for each machine it holds, naming the user, the machine's key and the
machine's public name under the operator's domain.

When a reply or an invitation carries both certificates, the inviting user's machine checks that the root
signed the first, that the operator's key signed the second, that both name the same domain,
that the newcomer is a user of that domain, that the operator's period has started and not
ended, and that cogmer has not revoked the operator's key. Only then does the page say
"Hosted by" that domain.

Nobody but the operator can make the second certificate, and nobody but cogmer's root can
make the first. So "Hosted by" from a certificate is a statement two parties other than the
newcomer stand behind.

## The newcomer's own word

Every machine of a passkey user carries a custody record: the user's passkey signs it, and
so does the machine's own key. It names the machine and says one of two things: the machine
runs on a computer the user controls, or it runs on one the operator of the user's domain
hosts.

The passkey lives with the user, in their phone, laptop or security key. An operator never
holds it, so an operator cannot sign a custody record by itself. That is why the record is
the user's word and not the operator's.

The record is still only the user's word. An operator can leave its certificate off a machine
it holds, and a user can say they control a computer that is really a rented server or their
employer's. "Self-hosted" means "the newcomer says, with their passkey, that they control the
computer". It does not mean anybody else checked.

A record that says "hosted" but comes with no certificate is shown as "Host unknown".
Every colleague's daemon refuses a machine whose record says hosted until its operator's
certificate arrives, so naming a host there would name one the room never reaches. This
happens to a brand-new hosted user: the operator can certify the machine only once the user
exists, which is after the reply is made.

## Why a broken certificate makes the whole line unknown

A reply could carry a valid custody record that says "controlled" next to an operator
certificate that does not verify. Somebody altered that reply, since an unaltered program
carries only certificates its operator gave it. The custody record says nothing about what was
changed, so the line falls back to "Host unknown" rather than trusting the half that still
verifies.

A reply with no custody record at all also shows "Host unknown". Every passkey user's machine
has one, so its absence means altered software, and showing nothing would look like a machine
that is not hosted.

## Which machine the line describes

A user's default machine joins every ordinary room they are in and keeps its turns. If the
newcomer replies from a laptop but their default machine is hosted, the room's turns will
reach the operator's server anyway, so the reply carries the default machine's records, and
the line describes that machine.

For a colleague the user already knows, invited to another room without a link, the line comes
from what the user's machines already keep about the colleague: a current operator
certificate for any of their machines first, then their custody records.

## Where the line appears

The reply's page and the invitation's page, before the passkey's button. The identity page
that accepts an invitation a newcomer carried in. The card on the user's own page and the signing
page, when the user invites a colleague they already know. The output of the command a session
runs with a reply link, and what a session is told once a known colleague is added.

The page never explains any of this. It states where the machine runs, and this document is
where the difference between the two kinds of line is written down.

## Invitations carry the same records

An invitation carries the inviting user's custody record, and their operator's certificates
when they have them, in the same form as a reply. Somebody new to cogmer opens the invitation
with no machine of their own, so the invitation's page checks the records itself, in the
browser: the passkey's signature on the custody record, the machine's signature, and the two
certificates. It cannot check whether cogmer revoked an operator, because that list lives with
machines. Once the newcomer has a machine, the machine checks the records again, revocation
included, before it shows the line.
