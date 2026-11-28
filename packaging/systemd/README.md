# Running hosted users' daemons under systemd

`cogmer@.service` runs one hosted user's daemon under an account of that user's own, in a
systemd sandbox. A server runs one instance for each user it hosts, named by the account:
`cogmer@alice.service` runs as `alice`.

## What each daemon gets

The state directory is `/var/lib/cogmer/<account>`, which systemd makes with mode 0700 and
which `COGMER_HOME` names. Nothing else on the server is writable to the daemon except the
socket's directory.

The daemon serves its page and its local API on `/run/cogmer/<account>/daemon.sock`, which
`COGMER_SOCKET` names, and on no loopback port. Every account on a server can reach every
loopback port on it, and a socket is reached only by those the directory admits. The unit
makes the directory before each start, owned by the account, with the group `cogmer-proxy`
and mode 0750, so that the account and the proxy can open the socket and no other account
can. The daemon refuses to start when the directory belongs to another account, when any
account outside the group can enter it, or when the group can write it.

The proxy is the only thing in the group. Whatever reaches the socket acts as the user:
it can read the user's rooms and publish into them, so the proxy has to have signed the
user in before it passes a request on. The proxy also has to send each request to the
socket of the account whose name the request was sent to, and pass the request's `Host`
through unchanged, since the daemon refuses a request whose `Origin` names another host.

A daemon on a hosted machine runs no sessions, so no hook reaches it, and a `cogmer`
command run on the server does not reach it either.

The sandbox gives each daemon:

- the memory and CPU limits `MemoryMax` and `CPUQuota`, which are placeholders to set for
  the size of the server's users, in the unit or in a drop-in such as
  `/etc/systemd/system/cogmer@.service.d/limits.conf`;
- a private `/tmp`, no devices, and a read-only system with `/home` and `/root` hidden;
- no view of other processes, through `ProtectProc=invisible` and `ProcSubset=pid`;
- sockets of four families only: `AF_UNIX`, `AF_INET` and `AF_INET6` for the socket, the
  peer listener, the overlay and the relay, and `AF_NETLINK`, through which the overlay
  reads the server's interfaces and routes, and without which the daemon crashes at its
  first start;
- the system calls of `@system-service`, no new privileges or capabilities, no namespaces,
  and no memory that is both writable and executable, none of which the daemon uses.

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

The daemon writes its log to its standard error, which systemd keeps in the journal:
`journalctl -u cogmer@<account>.service`.

`cmd/cogmer/packaging_test.go` parses the unit with `systemd-analyze verify` where
systemd is installed.
