# D-231 — A user's machines are managed from one command that opens the view

**Date:** 2026-10-24 · **Status:** active · **Areas:** commands, view, identity

**Decision.** `/cogmer:self-machines` opens the daemon's page, where the user adds, removes and renames machines, renaming a machine makes a new custody record with the new name and the machine's next serial, which the machine signs with its own key and the passkey signs (D-445, a machine's certificate is the custody record its user's passkey signs, and a user has no shared key), and `/cogmer:self-status` also lists the user's machines and whether each can be reached from this machine. A machine is added, renamed or removed by the passkey's signature on the signing page of the user's domain, to which the page sends the user (D-309, a user's master key is a passkey for their domain's site; D-398, a machine is added with the user's passkey alone), so every act on the user's machines happens where a person sees it without the model (D-086, the terminal is not a user experience, and the view is the surface).

**Rejected.**
- *A command for each act, under `self-`.* Each would only open the same page, so the plugin would list several commands that do one thing.
- *A `machine-` prefix.* A prefix names what a command is about (D-096, a command prefix names its target, and `/self-status` is where you are), and a user's machines are the user's, which `self-` names.

**Limits.** A machine renamed while it is not answering keeps its old name until it takes the rename, which the page shows as not confirmed yet (D-447, a machine renamed from another machine's page signs its new custody record at that machine's signed request), since a custody record counts only with the signature of the machine it names (D-445, a machine's certificate is the custody record its user's passkey signs, and a user has no shared key). A rename whose serial that machine has recorded since the page prepared it is refused by the machine, which answers with its next serial, and a page the user is still on asks the passkey to sign the rename again with that serial.

**Revisit when** an act on the user's machines is found that needs neither the master key nor a comparison and that users want without opening the page.
