package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// --- giving a restored machine a new key ---
//
// A machine restored from a copy taken while it ran may lack events its key signed after
// the copy, so under that key it would issue again sequence numbers its colleagues hold
// for other events (D-249, each key that signs in a room counts its own sequence from 1).
// `cogmer rekey`, run by the operator on the stopped state directory before the daemon's
// first start, gives the machine a new key that the copied shared key certifies under the
// machine's own name and kind, and retires the old key with every event it signed still
// counting (D-367, a machine restored from a copy taken while it ran is given a new key,
// and its old key is retired with every event it signed still counting). A passkey user's
// machine then waits for the passkey to sign where its new key runs (restored.go), in a custody
// record that takes the next serial of the counter the copied identity.json holds (D-445, a
// machine's certificate is the custody record its user's passkey signs). The new key's
// certificate and the retirement go into the user's records here, and the daemon sends them to the user's other machines
// and to colleagues at its first start, as it sends any record it holds. The new key
// numbers its own events from 1, since a count kept for another key starts again for a
// new one (ReserveSequence).

// rekeyNew is the suffix of the files a re-key writes before it puts them in place, so
// that a re-key that stopped part way is finished by the next one with the same key.
const rekeyNew = ".rekey"

// rekeyResult is what a re-key did: the key it retired and the key it made.
type rekeyResult struct {
	Old, New string
}

func runRekey(args []string) {
	if len(args) != 0 {
		fmt.Fprintln(os.Stderr, "usage: cogmer rekey   (on a stopped state directory, named by COGMER_HOME)")
		os.Exit(2)
	}
	r, err := rekeyStateDirectory(homeDir())
	if err != nil {
		fmt.Fprintf(os.Stderr, "cogmer rekey: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("retired %s and certified %s in its place\n", r.Old, r.New)
}

// rekeyStateDirectory gives the machine whose state directory is dir a new key, as
// `cogmer rekey` says. It refuses while a daemon answers at the addresses this process
// would serve, for a machine that speaks for no user, which makes a key of its own at its
// first start, and when the directory's shared key is not the user's current one, since
// only the current shared key certifies a machine and retires a key (D-220, a removal is a notice, and each room's cutoff is an event the user's machines post).
func rekeyStateDirectory(dir string) (rekeyResult, error) {
	if where, ok := daemonAnswers(); ok {
		return rekeyResult{}, fmt.Errorf("a daemon answers at %s; stop it before giving its machine a new key", where)
	}
	idPath := filepath.Join(dir, "identity.json")
	keyFile := filepath.Join(dir, "identity.key")
	// A re-key that put its key in place and stopped before the identity file is
	// finished by putting the file in place, since its records are already kept.
	if pending, err := os.ReadFile(idPath + rekeyNew); err == nil {
		if _, err := os.Stat(keyFile + rekeyNew); os.IsNotExist(err) {
			return finishRekey(idPath, keyFile, pending)
		}
	}
	raw, err := os.ReadFile(idPath)
	if err != nil {
		return rekeyResult{}, err
	}
	var id Identity
	if err := json.Unmarshal(raw, &id); err != nil {
		return rekeyResult{}, fmt.Errorf("parse %s: %w", idPath, err)
	}
	if !id.HasUser() {
		return rekeyResult{}, errors.New("this machine speaks for no user, so its daemon makes a key of its own at its first start")
	}
	if id.Chain.IsTask() {
		return rekeyResult{}, errors.New("this is a cloud session, whose daemon makes a session key of its own")
	}
	shared, version, held, err := loadSharedKeyIn(dir)
	if err != nil {
		return rekeyResult{}, err
	}
	if !held {
		return rekeyResult{}, errors.New("this machine holds no shared key, so it cannot certify a new key of its own")
	}
	members, err := OpenMembership()
	if err != nil {
		return rekeyResult{}, err
	}
	defer members.Close()
	if err := members.StoreChain(*id.Chain); err != nil {
		return rekeyResult{}, err
	}
	if current := members.UserState(id.User, nil).Current; current != version {
		return rekeyResult{}, fmt.Errorf("this machine holds shared key version %d and the user's current one is %d, so it cannot certify a key", version, current)
	}
	old := id.Chain.Machine.Machine

	priv, err := pendingKey(keyFile)
	if err != nil {
		return rekeyResult{}, err
	}
	key := PeerIDFromPublic(priv.Public().(ed25519.PublicKey))
	if key == old {
		return rekeyResult{}, errors.New("the new key is the old one")
	}
	if certs, _ := members.displayCerts(id.User); certs[key].Machine != key {
		kind := id.Chain.Machine.Kind
		if kind == "" {
			kind = KindMachine
		}
		if _, err := certifyMachineIn(dir, members, id.User, key, id.Chain.Machine.Name, kind); err != nil {
			return rekeyResult{}, err
		}
	}
	retire, err := SignRetirement(shared, version, id.User, old)
	if err != nil {
		return rekeyResult{}, err
	}
	body, err := json.Marshal(retire)
	if err != nil {
		return rekeyResult{}, err
	}
	if _, _, err := members.PutIdentityRecord(RecordRemoval, id.User, body); err != nil {
		return rekeyResult{}, err
	}
	chain, ok := chainFromRecords(members, id.User, key)
	if !ok {
		return rekeyResult{}, errors.New("the new key's certificate does not make a chain that verifies")
	}
	next := id
	next.PeerID = key
	next.Chain = &chain
	next.MachineID = chain.MachineName()
	next.Chain.Hosting = nil
	buf, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return rekeyResult{}, err
	}
	if err := writeSynced(idPath+rekeyNew, buf); err != nil {
		return rekeyResult{}, err
	}
	// A passkey user's machine is refused until the passkey signs where the new key runs, and the
	// mark has its status, its page and the start of each Claude Code session say so (restored.go). A mark
	// left by a re-key that stops before the identity file is in place says nothing, since the
	// old chain carries its custody record.
	if IsP256ID(id.User) {
		if err := markRestored(dir); err != nil {
			return rekeyResult{}, err
		}
	}
	// The key goes in place first: a re-key that stops between the two renames leaves
	// the pending identity file and no pending key, and the next re-key puts the file in
	// place (finishRekey).
	if err := os.Rename(keyFile+rekeyNew, keyFile); err != nil {
		return rekeyResult{}, err
	}
	if err := os.Rename(idPath+rekeyNew, idPath); err != nil {
		return rekeyResult{}, err
	}
	return rekeyResult{Old: old, New: key}, nil
}

// finishRekey puts in place the identity file a re-key wrote, once the key it names is
// the one identity.key holds.
func finishRekey(idPath, keyFile string, pending []byte) (rekeyResult, error) {
	var next, prev Identity
	if err := json.Unmarshal(pending, &next); err != nil {
		return rekeyResult{}, fmt.Errorf("parse %s: %w", idPath+rekeyNew, err)
	}
	raw, err := os.ReadFile(keyFile)
	if err != nil {
		return rekeyResult{}, err
	}
	key, err := base64.RawStdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(key) != ed25519.PrivateKeySize {
		return rekeyResult{}, fmt.Errorf("%s is not a key", keyFile)
	}
	if held := PeerIDFromPublic(ed25519.PrivateKey(key).Public().(ed25519.PublicKey)); held != next.PeerID {
		return rekeyResult{}, fmt.Errorf("%s names %s and identity.key holds %s", idPath+rekeyNew, next.PeerID, held)
	}
	if cur, err := os.ReadFile(idPath); err == nil {
		_ = json.Unmarshal(cur, &prev)
	}
	if IsP256ID(next.User) {
		if err := markRestored(filepath.Dir(idPath)); err != nil {
			return rekeyResult{}, err
		}
	}
	if err := os.Rename(idPath+rekeyNew, idPath); err != nil {
		return rekeyResult{}, err
	}
	r := rekeyResult{New: next.PeerID}
	if prev.Chain != nil {
		r.Old = prev.Chain.Machine.Machine
	}
	return r, nil
}

// pendingKey is the new key of a re-key: the one an earlier re-key wrote beside keyFile and did
// not put in place, or else a new one, written beside identity.key before any record
// names it, so that every key a record certifies is one the directory holds.
func pendingKey(keyFile string) (ed25519.PrivateKey, error) {
	path := keyFile + rekeyNew
	if raw, err := os.ReadFile(path); err == nil {
		key, err := base64.RawStdEncoding.DecodeString(strings.TrimSpace(string(raw)))
		if err != nil || len(key) != ed25519.PrivateKeySize {
			return nil, fmt.Errorf("%s is not a key", path)
		}
		return ed25519.PrivateKey(key), nil
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		return nil, err
	}
	if err := writeSynced(path, []byte(base64.RawStdEncoding.EncodeToString(priv)+"\n")); err != nil {
		return nil, err
	}
	return priv, nil
}

// writeSynced writes data to path with mode 0600 and flushes it to the disk before it
// returns, so that a rename that follows never puts an empty file in place.
func writeSynced(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// daemonAnswers reports whether something accepts a connection where a daemon of this
// state directory would serve: the socket COGMER_SOCKET names, for a hosted machine, and
// otherwise the local and peer addresses.
func daemonAnswers() (string, bool) {
	if path := localSocketPath(); path != "" {
		if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
			c.Close()
			return path, true
		}
		return "", false
	}
	for _, a := range []string{addr(), peerAddr()} {
		if c, err := net.DialTimeout("tcp", a, time.Second); err == nil {
			c.Close()
			return a, true
		}
	}
	return "", false
}
