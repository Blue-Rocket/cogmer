# D-120 — The manifest version is the release version, and `release.sh` writes it

**Date:** 2026-09-22 · **Status:** active · **Areas:** release

**Decision.** A release has one version. `release.sh` writes it into both plugin manifests from the same argument it writes `plugin/VERSION` and `plugin/checksums.txt` from, and refuses and does not guess if a manifest holds more than one `version` field. A `version` in `plugin.json` pins an installed plugin to that string, a user receives an update only when it moves, and the manifest's value wins over a marketplace entry's (`f288913:docs/decisions/D-120-the-manifest-version-is-the-release-version-and-release-sh.md`). Everything the plugin carries rides on that delivery, the commands, the hooks and the programs with their hashes, so a stale manifest is a release nobody receives, with nothing reporting it. `TestTheManifestVersionIsTheReleasedVersion` compares each manifest with `plugin/VERSION`, which catches a version moved by hand in one file.

**Rejected.**
- *Deleting the field.* Updates would flow without anybody bumping anything, which removes the gate and not the drift, and the plugin people receive would carry no version while its programs report one, so nothing could say which plugin goes with which program.
- *Two numbers, one for the commands and hooks and one for the program.* They cannot move independently, because the plugin carries the programs, so a change to either ships a new plugin, and the most a second number buys is a skipped build.
- *Having `release.sh` refuse unless the manifest names the version.* That makes a hand edit mandatory at the point where it was forgotten.

**Limits.** No registry check covers it, since update delivery happens in the plugin manager before any session exists. Unlike the registry's entries, the behavior is documented.

**Revisit when** the plugin gains a marketplace entry that declares its own version, since the manifest's wins and the marketplace's number is then decoration, or Claude Code changes where a plugin's version comes from.
