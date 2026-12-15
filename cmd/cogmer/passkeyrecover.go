package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The copy of each passkey user's records that the user's domain keeps (D-309, a user's master key
// is a passkey for their domain's site). Each machine files its own custody record there (D-402,
// every machine's custody record is filed with the domain's copy of chains), with the passkey's
// credential, so that a new machine finds the user and the user's machines from the passkey alone
// (D-398, a machine is added with the user's passkey alone), and a cloud task approved from a
// browser that never signed for the user's computer reaches it (D-389, a task finds its user and the
// user's machines from the domain's copy of chains). The copy holds only records the passkey and the
// machine signed, which it can withhold or serve stale and cannot forge.

// chainDirectory is the copy of each passkey user's records that the user's domain keeps. A machine
// files its own custody record under the passkey's credential, and a machine looks up every user
// filed under the credential the passkey answered with. The copy files a custody record only when
// the user's passkey and the machine key it names both signed it. WebAuthn signs no credential's
// identifier, so nothing proves to the copy that the credential is that user's: a machine takes the
// user whose key verifies the assertion the passkey gave it, and a user filed under another's
// credential is passed over. A filing carries the certificates of the filing machine when an
// operator hosts it, which the copy files only when they verify and name the user, so that the
// signing page returns a signature to a hosted machine's page for a passkey made elsewhere (D-309, a user's master key is a passkey for their domain's site),
// and the user's stamp, which the copy files only when it stamps the user, so that a machine that
// goes on with none of the user's machines answering takes it from the copy (D-370, a passkey user
// counts only with a stamp from cogmer's stamp service). A filing may instead carry removal notices
// the filing machine made, retirements included, which the copy files only when each verifies
// under the user's key, and after which it leaves the machine each removes out of every lookup.
//
// The copy keeps at most 64 machines under a user, the custody record of each machine key with the
// highest serial (D-224, a conflict between identity records goes to the higher serial, then to the
// lowest hash), drops no machine a filing leaves out, and answers a lookup with every machine it
// holds. A reader keeps only the machines whose custody record verifies (machineKeys).
type chainDirectory interface {
	Publish(user, credential string, hosting []Hosting, stamp *UserStamp, machine *FiledMachine, removals []Removal) error
	Lookup(credential string) ([]filedChain, error)
}

// FiledMachine is a machine's custody record as the copy files it.
type FiledMachine struct {
	Custody MachineCustody `json:"custody"`
}

// filedChain is what the copy holds of one user under a credential: the certificates of the user's
// hosted machines, the user's stamp and each machine's custody record.
type filedChain struct {
	User     string         `json:"user"`
	Hosting  []Hosting      `json:"hosting,omitempty"`
	Stamp    *UserStamp     `json:"stamp,omitempty"`
	Machines []FiledMachine `json:"machines,omitempty"`
}

// custodies are the custody records f files that the user's passkey and the machine each names
// signed, one for each machine, so that the copy can leave a machine out and cannot add one.
func (f filedChain) custodies() []MachineCustody {
	var out []MachineCustody
	seen := map[string]bool{}
	for _, m := range f.Machines {
		c := m.Custody
		if seen[c.Machine] || c.VerifyFor(f.User, c.Machine) != nil {
			continue
		}
		seen[c.Machine] = true
		out = append(out, c)
	}
	return out
}

// machineKeys are the keys of the machines f files whose custody record verifies.
func (f filedChain) machineKeys() []string {
	var out []string
	for _, c := range f.custodies() {
		out = append(out, c.Machine)
	}
	return out
}

// assertionChallenge is the challenge an assertion's client data names, so that an
// assertion over a challenge the signing page chose can be checked against a key.
func assertionChallenge(a Assertion) ([32]byte, error) {
	var h [32]byte
	cdj, err := b64Strict.DecodeString(a.ClientDataJSON)
	if err != nil {
		return h, err
	}
	var cd clientData
	if err := json.Unmarshal(cdj, &cd); err != nil {
		return h, err
	}
	raw, err := b64Strict.DecodeString(cd.Challenge)
	if err != nil || len(raw) != 32 {
		return h, errors.New("the assertion's challenge is not 32 bytes")
	}
	copy(h[:], raw)
	return h, nil
}

// publishChain files this machine's custody record with the copy, when there is one. A failure is
// logged and changes nothing here, and the machine files again at its next daily check
// (fileIfChanged).
func (d *Daemon) publishChain() {
	if d.directory == nil || !d.id.HasUser() || !IsP256ID(d.id.User) || d.id.Passkey == "" {
		return
	}
	machine := d.ownFiling()
	if machine == nil {
		return
	}
	own := Chain{}
	d.withStamp(&own)
	// A machine files only its own records, since one that has not heard of another machine's
	// newer custody record would file a stale one for it (D-402, every machine's custody record is filed with the domain's copy of chains): a hosted machine files its
	// operator's certificates of itself, and any other machine files none.
	var hosting []Hosting
	if h := d.id.Chain.Hosting; h != nil {
		hosting = []Hosting{*h}
	}
	if err := d.directory.Publish(d.id.User, d.id.Passkey, hosting, own.Stamp, machine, nil); err != nil {
		log.Printf("identity: the copy of your keys at %s was not updated: %v", d.domain(), err)
		return
	}
	d.markFiled(machine)
}

// oweFiling records that the removal notice with hash h, which this machine made, is owed to the
// domain's copy of chains, so that the operator of the user's domain learns that the machine is
// removed and leaves it out of every lookup (D-402, every machine's custody record is filed with
// the domain's copy of chains). The notice is sent at the intervals, and for no more than the week
// of failed attempts, that bound every record (D-268, a record is owed to no removed machine and
// for no more than a week of failed attempts). A machine that files nothing, having no copy or no
// passkey's credential, owes nothing.
func (d *Daemon) oweFiling(h [32]byte) error {
	if d.directory == nil || !d.id.HasUser() || !IsP256ID(d.id.User) || d.id.Passkey == "" {
		return nil
	}
	if _, err := d.members.db.Exec(`INSERT OR IGNORE INTO identity_push (hash, kind, target, target_kind)
		VALUES (?, ?, ?, ?)`, hex.EncodeToString(h[:]), RecordRemoval, d.domain(), pushToCopy); err != nil {
		return err
	}
	return d.members.stampQueued(time.Now())
}

// fileNotice files the removal notice p owes with the domain's copy of chains, and reports whether
// the copy took it, which a 2xx answer says.
func (d *Daemon) fileNotice(p owedPush) bool {
	if d.directory == nil || !d.id.HasUser() || d.id.Passkey == "" {
		return false
	}
	var h [32]byte
	b, err := hex.DecodeString(p.Hash)
	if err != nil || len(b) != 32 {
		return false
	}
	copy(h[:], b)
	_, body, ok, err := d.members.IdentityRecordByHash(h)
	var notice Removal
	if err != nil || !ok || json.Unmarshal(body, &notice) != nil {
		return false
	}
	return d.directory.Publish(d.id.User, d.id.Passkey, nil, nil, nil, []Removal{notice}) == nil
}

// ownFiling is this machine's custody record, or nil for a cloud session or a machine whose chain
// carries none.
func (d *Daemon) ownFiling() *FiledMachine {
	c := d.id.Chain
	// A task is never filed.
	if c == nil || c.IsTask() || c.Custody == nil || c.Custody.Machine != d.id.PeerID {
		return nil
	}
	return &FiledMachine{Custody: *c.Custody}
}

// filedMachineFile holds the hash of this machine's custody record as last filed, so that a machine
// whose record changed files it again at its next daily check.
const filedMachineFile = "filed-machine"

func filingHash(m *FiledMachine) string {
	if m == nil {
		return ""
	}
	raw, _ := json.Marshal(m)
	return HashString(sha256.Sum256(raw))
}

func (d *Daemon) markFiled(m *FiledMachine) {
	if m == nil {
		return
	}
	_ = os.WriteFile(filepath.Join(d.homeDirectory(), filedMachineFile), []byte(filingHash(m)+"\n"), 0o600)
}

// fileIfChanged files this machine's custody record when it differs from what it last filed, as
// after a renaming.
func (d *Daemon) fileIfChanged() {
	if d.directory == nil || !d.id.HasUser() || !IsP256ID(d.id.User) || d.id.Passkey == "" {
		return
	}
	m := d.ownFiling()
	if m == nil {
		return
	}
	raw, _ := os.ReadFile(filepath.Join(d.homeDirectory(), filedMachineFile))
	if strings.TrimSpace(string(raw)) == filingHash(m) {
		return
	}
	d.publishChain()
}

// --- going on with none of the user's machines answering (D-398, a machine is added with the user's passkey alone) ---

// pendingAlone is a machine whose custody record the user's passkey and the machine signed, which
// none of the user's machines added, with what the copy files for the user.
type pendingAlone struct {
	created    time.Time
	user       string
	custody    MachineCustody
	credential string
	filed      []filedChain
}

// aloneRequest is the name colleagues will see, which the page asks again, since no machine of the
// user's answered with it (D-426, the signing page asks whether the user is new to cogmer before it
// asks for a passkey).
type aloneRequest struct {
	DisplayName string `json:"displayName"`
}

// handlePasskeyAlone makes this machine the user's by its custody record alone, when none of the
// user's machines answered it: it takes from the domain's copy the custody records of the user's
// machines, their hosted machines' certificates and the user's stamp, and records where to reach
// each of those machines at the relay of the user's domain, so that it exchanges the user's records
// with the first that answers later (D-398, a machine is added with the user's passkey alone; D-222,
// a machine tells every machine it knows of each machine it adds, until each has acknowledged). This
// is how a user who has lost every machine goes on (D-309, a user's master key is a passkey for
// their domain's site).
func (d *Daemon) handlePasskeyAlone(w http.ResponseWriter, r *http.Request) {
	var req aloneRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	d.flows.mu.Lock()
	pa := d.flows.passkeyAlone
	d.flows.mu.Unlock()
	if pa == nil || time.Since(pa.created) > passkeyTTL || d.id.HasUser() {
		writeJSON(w, identityResult{Error: "Nothing here was waiting to go on. Start again from this page."})
		return
	}
	display := sanitizeName(req.DisplayName)
	if display == "" {
		writeJSON(w, identityResult{Error: "Give the name your colleagues will see."})
		return
	}
	user := pa.user
	chain := Chain{}.withCustody(user, pa.custody)
	for _, f := range pa.filed {
		if f.User != user {
			continue
		}
		if chain.Stamp == nil && f.Stamp != nil && f.Stamp.VerifyFor(user) == nil && !d.members.stampKeyWithdrawn(f.Stamp.KeyCert.Key) {
			s := *f.Stamp
			chain.Stamp = &s
		}
		for _, c := range f.custodies() {
			if c.Machine == d.id.PeerID {
				continue
			}
			if raw, err := json.Marshal(c); err == nil {
				_, _, _ = d.members.PutIdentityRecord(RecordCustody, user, raw)
			}
			if pub, err := PublicFromPeerID(c.Machine); err == nil {
				if err := d.members.SetMachineEndpoint(c.Machine, user, relayEndpoint(pub, d.domain())); err != nil {
					log.Printf("identity: could not record where %s listens: %v", PeerName(c.Machine), err)
				}
			}
		}
		for _, h := range f.Hosting {
			if _, err := h.Verify(user, h.Machine.Machine); err == nil {
				_ = d.members.StoreHosting(user, h)
			}
		}
	}
	// A colleague that already holds a stamp of the user accepts the user without one, and the
	// stamp service is asked only when the copy has none (D-370, a passkey user counts only with a stamp from cogmer's stamp service).
	if chain.Stamp == nil {
		if s, err := requestStamp(r.Context(), user); err == nil {
			chain.Stamp = &s
		} else {
			log.Printf("identity: no stamp for %.24s: %v", user, err)
		}
	}
	if err := d.becomeUser(user, display, chain); err != nil {
		writeJSON(w, identityResult{Error: err.Error()})
		return
	}
	if err := d.setPasskey(pa.credential); err != nil {
		writeJSON(w, identityResult{Error: err.Error()})
		return
	}
	d.flows.mu.Lock()
	d.flows.passkeyAlone, d.flows.passkeyCreate = nil, nil
	d.flows.mu.Unlock()
	// With none of the user's machines answering, this machine holds no designation of the
	// default and takes itself, which any designation the user recorded outranks once one of
	// their machines answers (D-443, the user's first machine is their default machine until the
	// user designates another).
	d.settleDefault()
	d.publishChain()
	log.Printf("identity: this machine went on as %.24s's with none of the user's machines answering", user)
	d.notify()
	writeJSON(w, identityResult{Status: "created", User: user})
}
