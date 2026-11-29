# Running hosted users' daemons under systemd

`cogmer@.service` runs one hosted user's daemon under an account of that user's own, in a
systemd sandbox. A server runs one instance for each user it hosts, named by the account:
`cogmer@alice.service` runs as `alice`.

## What each daemon gets

The state directory is `/var/lib/cogmer/<account>`, which systemd makes with mode 0700 and
which `COGMER_HOME` names. Nothing else on the server is writable to the daemon except the
socket's directory and a `/tmp` of its own.

The daemon listens on `/run/cogmer/<account>/daemon.sock`, which `COGMER_SOCKET` names, and
on no loopback port for its page and its local API. Every account on a server can connect
to every loopback port on it, and a socket is reached only by those the directory admits.
The unit makes the directory before each start, owned by the account, with the group
`cogmer-proxy` and mode 0750, so that the account and the proxy can open the socket and no
other account can. The daemon refuses to start when the directory belongs to another
account, when any account outside the group can enter it, or when the group can write it.

The proxy relays bytes to the socket and is never the user. A connection gets no authority
from reaching the socket: the user's page makes a session with the daemon end to end at
`/session`, through the proxy, and signs in inside it, so that the proxy cannot read the
user's rooms or act as the user. The socket answers `GET /healthz` with whether the daemon is
running and its version, takes the page's WebSocket at `/session`, and answers 503 to
everything else. Put nothing in the group but the proxy.

The daemon also listens on `commands.sock` in its state directory, which only the account
can enter, and serves there what a daemon on a user's own computer serves on loopback. A
`cogmer` command run as the account with the account's `COGMER_HOME` reaches the daemon
through it, such as
`sudo -u <account> env COGMER_HOME=/var/lib/cogmer/<account> cogmer health`. A connection
there has the user's authority, so the state directory admits no group. The socket stays
when the daemon stops, so that a command then finds nothing answering and never another
account's daemon on loopback.

The sandbox gives each daemon:

- the memory and CPU limits `MemoryMax` and `CPUQuota`, which are placeholders to set for
  the size of the server's users, in the unit or in a drop-in such as
  `/etc/systemd/system/cogmer@.service.d/limits.conf`;
- a private `/tmp`, no devices, and a read-only system with `/home` and `/root` hidden;
- no view of other processes, through `ProtectProc=invisible` and `ProcSubset=pid`;
- sockets of four families only: `AF_UNIX`, `AF_INET` and `AF_INET6` for the socket, the
  peer listener, the overlay and the relay, and `AF_NETLINK`, through which the overlay
  reads the server's interfaces and routes, and without which the overlay does not start
  and the daemon is reachable only at its peer address;
- the system calls of `@system-service`, no new privileges or capabilities, no namespaces,
  and no memory that is both writable and executable, none of which the daemon uses.

## Serving the user's page

The proxy serves each user's page at `https://<id>.cogmer.ai` and relays that name's
`/session` WebSocket to the user's socket, without reading it. The page is the files
`scripts/build-hosted.sh` builds from the release's commit, which `scripts/check-page.sh`
checks against the release's `plugin/page-checksums.txt`. Serve them unchanged, with the
release's `web/hosted/policy.txt` as the `Content-Security-Policy` header of every response.
The header carries `frame-ancestors 'none'`, so that no other page can frame the user's,
which the policy in the page's own meta tag cannot say.

## Before starting one

1. Install the program at `/usr/local/bin/cogmer`, or change `ExecStart`.
2. Make the group `cogmer-proxy` and put the proxy's account in it, or change the group in
   `ExecStartPre`.
3. Make an account for each user, with no login shell. Its home directory is hidden from
   the daemon, which keeps everything in the state directory.
4. Give each user's daemon a peer address of its own. The default, `127.0.0.1:4783`, can
   be held by one daemon on a server, so a second fails to start. Put
   `COGMER_PEER_ADDR=127.0.0.1:<port>` in `/etc/cogmer/<account>.env`, which the unit reads.
5. Copy the unit to `/etc/systemd/system/`, then run `systemctl daemon-reload` and
   `systemctl enable --now cogmer@<account>.service`.

A daemon whose chain carries its operator's certificates writes `owed` in its state
directory: `0` and a newline when no machine lacks anything it holds, and `1` and a newline
when one does. It writes the file whenever the answer changes and as it stops. Whatever
stops the daemon reads it then, as root or as the account, since the state directory admits no
other, and treats a file that is missing, unreadable or holds
anything else as `1`, which means a poll should wake the daemon.

The daemon writes its log to its standard error, which systemd keeps in the journal:
`journalctl -u cogmer@<account>.service`.

`cmd/cogmer/packaging_test.go` parses the unit with `systemd-analyze verify` where
systemd is installed.
