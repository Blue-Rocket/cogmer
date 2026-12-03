# D-417 — A daemon waits a random part of a doubling wait between registrations, which starts again after a registration that held

**Date:** 2026-12-03 · **Status:** active · **Areas:** transport, daemon

**Decision.** A daemon waits between registrations with its relay a random time between half and the whole of a wait that starts at a second, doubles after each attempt up to 30 seconds, and starts at a second again after a registration that held for a minute. A relay that drains or restarts then does not bring back every daemon it held at one moment, and a daemon whose registration held for a minute before it was lost registers again within a second.

**Rejected.**
- *A wait between registrations that doubles from a second to 30 seconds and never starts again, with no randomness.* A daemon that had lost five registrations waited 30 seconds after every later loss, and every daemon a relay closed at one moment registered again at one moment, at 1, 2, 4, 8, 16 or 30 seconds by its history, which for a relay draining thousands of registrations for a deploy is a wave of them at each step.
