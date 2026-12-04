# cogmer move release

This release of cogmer is for a user who used cogmer before 0.11: a machine of release 0.10.5,
which has no cogmer identity, or a machine whose identity was made from a recovery phrase. It brings
that machine to the identity cogmer 0.11 runs, a passkey identity, and keeps your rooms and your
colleagues. Every such user installs it, keeps it installed until everyone has moved, and only then
installs the general plugin.

The release reaches you as a file, `cogmer-move-0.10.9.zip`, from the person who maintains cogmer.
It is published in no marketplace. The file holds the plugin and its program for each platform, so
installing it downloads nothing.

## Install it in place of the plugin you have

The move release and the general plugin are both named cogmer, so remove the plugin you have from
every host on the computer first, then install the file in the host you use.

Unzip the file somewhere it can stay until everyone has moved, such as your home folder. That gives
a folder named `cogmer-move-0.10.9`.

In Claude Code, run these commands inside a session, one at a time, with the folder's full path in
the second:

```
/plugin uninstall cogmer@blue-rocket
```

```
/plugin marketplace add /full/path/to/cogmer-move-0.10.9
```

```
/plugin install cogmer@cogmer-move
```

In Codex, run these in a terminal:

```sh
codex plugin remove cogmer@blue-rocket
codex plugin marketplace add /full/path/to/cogmer-move-0.10.9
codex plugin add cogmer@cogmer-move
```

Then start a new session. Its start unpacks the program the file carries, checked against the
hashes in the plugin, and starts it in place of the one that was running, whatever version that
was. Run `/cogmer:self-status` in Claude Code, or `$cogmer self-status` in Codex, which says which
of the two steps below is yours.

## If your machine ran cogmer 0.10.5: make your passkey identity

Run `/cogmer:self-machines`, or `$cogmer self-machines` in Codex, which opens this machine's page
in your browser, and continue with your passkey. The page sends you to `sign.cogmer.ai`, where your
device makes a passkey for `cogmer.ai` and signs your first key and where this machine runs. The
identity is made on this machine's own key, so a colleague who verified this machine before knows
you without pairing again, and your rooms carry on.

## If your identity was made from a recovery phrase: move to a passkey

Run `/cogmer:self-machines`, or `$cogmer self-machines` in Codex, and choose "Move to a passkey".
The page makes your passkey identity, through `sign.cogmer.ai` as above, and invites it into each
of your rooms. Your earlier identity stays in each room as a colleague under the name the page asks
you for, so its turns stay readable. Until you move, this release shares nothing for the identity
made from your phrase in any room.

The move finishes once a machine of another guest of each room holds the new identity's invitation,
and the page says so. Each colleague then pairs with you again and compares the two words, as when
you first paired, and your new identity receives each room's history from them. A colleague who
already calls your earlier identity by your name gives it another name first, since cogmer keeps one
name for one identity. If you have more than one machine, move on one of them: the page on each
other machine then offers to start afresh, and that machine is then added to your passkey identity
with your passkey.

## Keep this release until everyone has moved

Keep the move release installed after your own step, until the person who maintains cogmer tells
you that every user of a release before 0.11 has moved. The general plugin takes no part with a
colleague who has not moved yet, so a colleague who moves after you reaches you only while you run
this release.

## Then install the general plugin

When you are told that everyone has moved, put the general plugin in place of this one. The general
plugin is released from the repository `Blue-Rocket/cogmer-plugin`, not from `Blue-Rocket/cogmer`, so
remove the marketplace you added from `Blue-Rocket/cogmer` and add the new one. Both are named
`blue-rocket`, so the old one has to go before the new one is added.

In Claude Code:

```
/plugin uninstall cogmer@cogmer-move
```

```
/plugin marketplace remove cogmer-move
```

```
/plugin marketplace remove blue-rocket
```

```
/plugin marketplace add Blue-Rocket/cogmer-plugin
```

```
/plugin install cogmer@blue-rocket
```

In Codex:

```sh
codex plugin remove cogmer@cogmer-move
codex plugin marketplace remove cogmer-move
codex plugin marketplace remove blue-rocket
codex plugin marketplace add Blue-Rocket/cogmer-plugin
codex plugin add cogmer@blue-rocket
```

If you use Cowork, do the same on claude.ai under Settings, Customize, Plugins: remove the
marketplace `Blue-Rocket/cogmer`, add `Blue-Rocket/cogmer-plugin`, and add Cogmer from it.

Start a new session, and you can delete the unzipped folder. The general plugin unpacks its newer
program, which runs your passkey identity.
