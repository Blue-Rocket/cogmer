# D-498 — A colleague is verified on the user's lists while a verification the passkey confirmed stands that no forgetting names

**Date:** 2026-12-29 · **Status:** active · **Areas:** pairing, trust, sync, identity

**Decision.** Whether a colleague is verified on the user's machines is settled from every verification of them that the user's lists hold, each carrying the user's passkey's confirmation of a link the colleague sent, and every forgetting of them, each carrying the passkey's approval of forgetting that colleague and naming each verification it undoes: the colleague is verified while one verification stands that no forgetting names, whatever order the records arrived in. A forgetting forgets the colleague on every machine of the user unless a verification it does not name stands, and only such a verification makes them verified again, so a verification made afterwards on any machine stands, a later change that only records the colleague again brings them back unverified, and a copy of an old record, posted again, changes nothing. A verification or a forgetting counts by the passkey's record it carries, whichever of the user's machines carried it and whether or not that machine still counts, an exception for that narrower case to D-458 (a removed machine's changes to the user's lists are signed again by the user's other machines), since a record only the passkey makes needs no machine to stand behind it and removing the machine that carried a forgetting must not undo it. A machine takes a verification away only for a forgetting the passkey approved, and then even where a later change records the colleague again.

**Why a decision.** It governs every machine that applies the user's lists, every way a verification or a forgetting is recorded, and any later change to how list entries settle, which a maintainer would otherwise settle under the counter as every other entry is (D-228, a user's colleagues, verifications, labels and rooms belong to the user and are copied between the user's machines). It spans the lists, the link exchange and the forget act, so no test, code or comment at one place could hold it.

**The maintainer's words.** On 2026-12-29, answering "should room membership changes need your passkey's signature, not just the machine key's?": "yes".

**Rejected.**
- *Settling verified and forgotten by the counter, as every other field is.* A copied machine key could write, under a higher counter, a copy of an earlier record the user had since overruled: a forgetting that undoes a verification made after it, or a verification a forgetting undid.
- *A forgetting undone, verification and all, by any later change to the colleague.* Such a change needs no passkey, so a copied machine key could bring back a colleague the user forgot with the verification the forgetting took away.
- *Taking a verification away with the machine that carried it.* Removing a machine whose key was copied, the user's answer to the theft, would undo the forgettings it carried and give back the verifications they undid.
- *Forgetting winning over every verification, before and after it.* A colleague forgotten by mistake, or whose key changed, could never be verified again.

**Limits.** A colleague forgotten by mistake is verified again by a new invitation link and its reply, since nothing else restores a verification a forgetting undid.

**Revisit when** users are found to forget a colleague by mistake often enough that verifying them again by link is a burden.
