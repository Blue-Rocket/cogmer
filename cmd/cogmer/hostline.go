package main

import (
	"time"
)

// The line a user is shown, before their passkey admits a colleague to a room, of where the machine
// that keeps the colleague's copy of the room runs (D-506, a colleague is shown where a newcomer's
// machine runs before admitting them). It is one of three, each as short as an operator's domain.
const (
	// hostSelf is a machine whose custody record, signed by its user's passkey, says the user controls
	// the computer it runs on (D-373, the user's passkey attests where each of their machines runs).
	hostSelf = "Self-hosted"
	// hostUnknown is a machine for which nothing that verifies says where it runs: no custody record,
	// one the colleague's passkey did not sign, or an operator's certificate that does not verify or
	// does not count now.
	hostUnknown = "Host unknown"
)

// hostedByLine is a machine an operator hosts, named by the operator's domain.
func hostedByLine(domain string) string { return "Hosted by " + domain }

// linkRuns is what a reply carries of where the machine that keeps its sender's copy of the room
// runs: that machine's custody record, which the sender's passkey and the machine both signed, and,
// for a machine an operator certifies, the operator's certificate and the operator's certificate of
// the machine (D-357, a hosted machine is marked by a certificate from its operator's key). The
// receiver verifies both before it shows anything from them.
type linkRuns struct {
	Custody *MachineCustody `json:"c,omitempty"`
	Hosting *Hosting        `json:"o,omitempty"`
}

// hostLine is the line shown of user's machine that r describes, the operator's domain when the
// machine is hosted, by its certificate or by the passkey's word alone, and the operator's
// certificates when they verified and count now, which the receiver keeps once the user confirms.
// The line says "Hosted by" only for certificates that verify and count now. A certificate that is
// carried and does not verify, or does not count now, makes the line hostUnknown with no domain
// whatever the custody record says, since a carried certificate that fails is a reply someone altered.
func (m *Membership) hostLine(user string, r *linkRuns, now time.Time) (line, hostedBy string, pair *Hosting) {
	if r == nil || r.Custody == nil {
		return hostUnknown, "", nil
	}
	c := *r.Custody
	if c.VerifyFor(user, c.Machine) != nil {
		return hostUnknown, "", nil
	}
	if r.Hosting != nil {
		link, err := r.Hosting.Verify(user, c.Machine)
		if err != nil || link.LiveAt(now) != nil || m.checkOperator(&link) != nil {
			return hostUnknown, "", nil
		}
		h := *r.Hosting
		return hostedByLine(link.Domain), link.Domain, &h
	}
	if c.Where == CustodyHosted {
		// The passkey's word that the machine is hosted, with no operator's certificate, shows
		// hostUnknown, since every colleague's daemon refuses that machine (D-412, a machine whose
		// record says hosted and whose chain carries no operator's certificate is refused). hostedBy
		// is still the user's own domain, since an operator hosts only its own domain's users (D-357),
		// so that the room's pages can say later that nothing certifies the machine (D-465).
		_, domain, err := splitUserID(user)
		if err != nil {
			return hostUnknown, "", nil
		}
		return hostUnknown, domain, nil
	}
	return hostSelf, "", nil
}

// ownRuns is what a reply of this machine's carries of where its user's copy of the room is kept: the
// user's default machine's records when the default is another machine and hosted, since the default
// joins every ordinary room the user is in and keeps its turns (D-443, the user's first machine is
// their default machine, which joins every ordinary room and keeps its turns until the user designates
// another), and this machine's own otherwise. It is nil for a machine with no custody record.
//
// The operator's hosting file is read first when it changed, rather than at the next periodic read, so
// that a new hosted machine whose user accepts an invitation moments after the operator certified it
// carries the certificates in its reply, and the inviting user reads "Hosted by" the operator rather
// than "Host unknown" before admitting them (D-506).
func (d *Daemon) ownRuns() *linkRuns {
	d.reloadHosting(false)
	id := d.id
	if !id.HasUser() || id.Chain == nil {
		return nil
	}
	if def := d.members.defaultMachine(id.User); def != "" && def != id.PeerID {
		if c, ok := d.members.countingMachines(id.User)[def]; ok && c.Where == CustodyHosted {
			return &linkRuns{Custody: &c, Hosting: d.members.latestHosting(id.User, def)}
		}
	}
	if id.Chain.Custody == nil {
		return nil
	}
	c := *id.Chain.Custody
	return &linkRuns{Custody: &c, Hosting: id.Chain.Hosting}
}

// latestHosting is the pair of certificates kept for user's machine that verifies and ends last, or
// nil when none is kept.
func (m *Membership) latestHosting(user, machine string) *Hosting {
	var best *Hosting
	var until time.Time
	for _, h := range m.HostingOf(user) {
		link, err := h.Verify(user, machine)
		if err != nil {
			continue
		}
		if best == nil || link.NotAfter.After(until) {
			h := h
			best, until = &h, link.NotAfter
		}
	}
	return best
}

// colleagueHostLine is the line shown of known colleague user's machines before the passkey admits them
// to a room, from what this machine keeps of them: the operator of a machine of theirs whose
// certificate counts now, else hostSelf when every machine of theirs this machine knows says the user
// controls it, and hostUnknown otherwise, a machine their passkey alone says is hosted among it, since
// every colleague's daemon refuses that machine (D-506; D-412).
func (m *Membership) colleagueHostLine(user string, now time.Time) string {
	for _, h := range m.HostedBy(user, now) {
		if h.Refused == "" {
			return hostedByLine(h.Operator)
		}
	}
	machines := m.countingMachines(user)
	if len(machines) == 0 {
		return hostUnknown
	}
	for _, c := range machines {
		if c.Where == CustodyHosted {
			return hostUnknown
		}
	}
	return hostSelf
}

// inviterHostLine is the line shown, to a user let in to the room roomID by inviter, of where the
// inviter's machine runs: from the records the invitation carried when the user accepted it by link on
// this machine, which this machine verifies again now, and otherwise from what this machine keeps of
// the inviter (D-506, a colleague is shown where a newcomer's machine runs before admitting them).
func (d *Daemon) inviterHostLine(roomID, inviter string, now time.Time) string {
	if a, ok := d.acceptedInvitation(roomID, inviter, now); ok && a.Runs != nil {
		line, _, _ := d.members.hostLine(inviter, a.Runs, now)
		return line
	}
	return d.members.colleagueHostLine(inviter, now)
}
