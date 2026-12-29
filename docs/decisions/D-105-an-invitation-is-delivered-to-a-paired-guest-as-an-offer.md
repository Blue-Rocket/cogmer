# D-105 — An invitation is delivered to a paired guest as an offer over the paired channel

**Date:** 2026-09-21 · **Status:** active · **Areas:** admission, pairing, transport

**Decision.** The host's daemon delivers an invitation to a paired guest as an offer, a message
telling the guest that they have been admitted to a room, over the connection pairing set up.
The offer is addressed to the guest, a user, and is sent to every machine of the guest that the
host's daemon knows. A machine that receives it enters the room in the list of rooms the user's
machines share, marked as offered (D-228, a user's colleagues, verifications, labels and rooms
belong to the user and are copied between the user's machines), so a session on any of the
guest's machines joins the room by name, including a machine the host never heard of. The host is
given a string to send by hand only when the daemon reaches none of the guest's machines.

**Support.**
- Delivering an offer is not pushing an admission. The invitation on the room's guest list
  is the admission, and whom to admit is the inviting guest's judgment, so an offer tells the guest that the row
  exists, joining remains the guest's own act and reading anything still requires
  that the guest accept whoever wrote it. D-024 (admission is a guest list), D-054 (verification gates synchronization
  and injection).
- An offer that arrives is data being stored and not a turn being taken. §3.7 (a remote event
  never drives an interactive session), `cmd/cogmer/offer.go`, `handleOffer`.
- A host who cannot reach the guest is told at the moment of inviting and handed the string to
  send, where a string as the only path means nobody learns whether it was needed.
  `cmd/cogmer/offer.go`.
- Recovery from an address change is an outlier and forming a room is an everyday act, and a
  machine's relay address is its machine key, the same at every start and on every network,
  so a host fails to reach a guest only when the guest's machines or their relay cannot be
  reached. D-335 (a machine's relay address is its machine key, and cogmer's relay serves it
  unless the address names another), D-342 (a machine is reached through its domain's relay
  or at a hosted machine's certified public name).

**Rejected.**
- *The guest polling for offers.* It requires every pair of paired users to keep contact
  indefinitely, whether or not they share a room, which is standing traffic and standing
  metadata for something that happens rarely, where a push fails at once and visibly and costs
  nothing between invitations.

**Limits.** The only remaining manual exchange is between people who have never paired, whom an invitation link and its reply pair as the invitation is made (D-404, an invitation link and its reply verify two colleagues over a channel they trust, with no call), and between strangers. D-051
(stranger pairing is not a supported case).

**Revisit when** paired users acquire a standing reason to poll each other, since pull then
costs nothing extra and is the better shape.
