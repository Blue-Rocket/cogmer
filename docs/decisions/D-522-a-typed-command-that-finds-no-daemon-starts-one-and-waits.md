# D-522 — A typed command that finds no daemon starts one and waits for it to hear the command

**Date:** 2027-01-02 · **Status:** active · **Areas:** commands, daemon, hosts

**Decision.** When a user types a cogmer command and no daemon is listening, the prompt hook puts the plugin's program in place if the machine has none, starts the daemon unless one is being started, and hands it the command once it listens, within a bound, before the host runs the command's own line, which takes what the user typed from the daemon (D-511, a typed command's arguments reach the program from what its prompt hook heard, and never through a shell). The command is then carried out the first time it is sent, wherever the daemon was stopped: a Cowork cloud session in no room, whose session start starts nothing (D-286, a Cowork cloud session in no room starts nothing unless its user's approval is under way), a sandbox that slept and stopped its daemon, or a computer whose daemon was ended. A command that the daemon still did not hear starts one and says to send the command again only once a daemon answers, and otherwise names the command that starts cogmer and says why it could not, since a command sent again to no daemon fails the same way. This is an exception, for a typed command, to D-294 (a prompt that finds no daemon listening just after one was started is held for it), which does not wait in the prompt hook: the command's own line waits on the daemon in any case, so waiting in the hook costs the user nothing the command would not, and the command's text, which can hold an invitation, is never written to the disk.

**Why a decision.** It governs the prompt hook in every host, the plugin's hook script, every typed command and every message a command gives when cogmer is not running, and every later place that could start the daemon for a user's request. A maintainer changing one of them would otherwise restore a command that tells the user to resend without anything having started cogmer, and no test at one command, the hook or the script could hold the others.

**Rejected.**
- *A command that does nothing and tells the user to send it again once cogmer is running.* Nothing starts a daemon in a Cowork cloud session in no room or after its sandbox slept, so the same command sent again fails the same way, and the user is told to repeat something that cannot work.
- *Holding the typed command on disk for the daemon, as an ordinary prompt is held while a daemon starts.* A command's text can hold an invitation, which then sits on the disk, and a held command would run whenever a daemon next started, perhaps long after the user sent it.
- *Starting the daemon at the start of every Cowork cloud session in no room, so that a command always finds one.* Every such session would pay for a daemon that speaks for nobody, for the sake of the few in which the user types a command.

**Limits.** A command typed with the host's hooks off is not heard, and still starts nothing from the hook.

**Revisit when** a host passes a command's arguments to it without a shell reading them, or runs a prompt hook only once the daemon its session start began is listening.
