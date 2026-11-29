# D-327 — A hosted daemon serves its user's commands on a socket only the user's account can open

**Date:** 2026-11-29 · **Status:** active · **Areas:** daemon, commands, trust

**Decision.** A daemon given `COGMER_SOCKET` also listens on `commands.sock` in its state directory, and a connection there has the user's own authority, as a connection to the loopback address has on a computer the user runs cogmer on. The authority comes from the account and from nothing the connection presents: the daemon serves the socket only in a state directory that the user's account owns with mode 0700, so the kernel refuses every other account at each connection, the proxy's group among them, before the daemon reads a byte. The socket serves the routes the loopback listener serves, behind the same guard (D-087, the local API requires a header that a web page cannot send). A command and the hook client send a request for the loopback address to this socket instead whenever the state directory holds one, so that a command run as the user's account with the user's `COGMER_HOME` reaches the user's daemon on a server where D-325 (a hosted daemon listens on a Unix socket that gives a connection no authority) leaves it no loopback port. The daemon leaves the socket file in place when it stops, so that a command run while the daemon is down finds nothing answering, and never reaches whatever answers on the loopback address of a server that many accounts share. A daemon that cannot serve the socket logs why and serves its user's colleagues without it. The socket carries the hooks' routes off the loopback address, which is an exception to §25 (security), whose interface for hooks binds to loopback, and to D-030 (two listeners: hooks on loopback, peer sync separately) for the listener that carries them.

**Rejected.**
- *Serving the user's routes on the proxy's socket.* The proxy's group can open that socket, and the proxy is not the user.
- *A variable naming the socket.* An operator who runs a command as the user's account would have to set it besides `COGMER_HOME`, and a command run without it would try the loopback address, where another account's daemon may answer.
- *A loopback port for commands beside the proxy's socket.* Every account on the server can connect to it.
- *Falling back to the loopback address when the socket does not answer.* On a shared server the loopback address may be another account's daemon, which the command would then read and drive as the user's.

**Limits.** The plugin's shell scripts check the daemon's health at the loopback address. A hosted machine runs no sessions, so nothing runs them there. A state directory whose path leaves the socket longer than 103 bytes has no command socket.

**Revisit when** a hosted machine runs its user's sessions, whose plugin scripts would need the socket, or commands on a computer the user runs cogmer on move off the loopback address.
