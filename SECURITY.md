# Security

Report a vulnerability in cogmer privately, through GitHub's private vulnerability reporting: open
the Security tab of this repository and choose "Report a vulnerability". Do not open a public issue
for it. Say what is affected, how to reproduce it, and what it lets someone do.

## Known limitations

One gap in cogmer is known and not yet fixed. It is tracked in [`docs/open.md`](docs/open.md),
which also says what would close it.

Another account on the same computer can read your rooms through your daemon, the cogmer program
that runs in the background on your computer, and that account's cogmer can mistake your daemon for
its own. On 2026-10-28, on a Linux computer with two accounts, one account fetched the transcript of
a room belonging to the other, without any password or key, from the local address the daemon serves
your rooms page on. Your daemon's identity page answered that account as well. The requests that
change something require only a header that any account can send, so another account can also act
through your daemon. That was read from the code and not tried across accounts. With the default
addresses, the other account's daemon finds yours already serving the address and exits, and that
account's cogmer commands then reach your daemon. This affects any computer with more than one
account, such as a shared workstation or a build server.
