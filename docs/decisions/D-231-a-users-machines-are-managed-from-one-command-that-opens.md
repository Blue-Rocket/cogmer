# D-231 — A user's machines are managed from one command that opens the view

**Date:** 2026-10-24 · **Status:** active · **Areas:** commands, view, identity

**Decision.** `/cogmer:self-machines` opens the daemon's page, where the user adds, removes and renames machines and recovers, renaming a machine certifies it again under its key with the new name, and `/cogmer:self-status` also lists the user's machines and whether each can be reached from this machine. A user recovers by having the passkey answer on the signing page of the user's domain, to which the page sends the user (D-309, a user's master key is a passkey for their domain's site), and a machine is added by the passkey's signature there (D-398, a machine is added with the user's passkey alone), so every act on the user's machines happens where a person sees it without the model (D-086, the terminal is not a user experience, and the view is the surface).

**Rejected.**
- *A command for each act, under `self-`.* Each would only open the same page, so the plugin would list several commands that do one thing.
- *A `machine-` prefix.* A prefix names what a command is about (D-096, a command prefix names its target, and `/self-status` is where you are), and a user's machines are the user's, which `self-` names.

**Limits.** Recovering and adding a machine with the passkey rest on D-309 (a user's master key is a passkey for their domain's site), which is not built.

**Revisit when** an act on the user's machines is found that needs neither the master key nor a comparison and that users want without opening the page.
