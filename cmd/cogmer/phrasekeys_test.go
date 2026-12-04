package main

import (
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
)

// A user made from a recovery phrase has an Ed25519 master key, which the general release never
// makes and still verifies, since colleagues' rooms hold records it signed and a moved identity
// takes the old one as a colleague (D-372, a state directory from a release before passkey identities
// runs only in the move release, which moves it to a passkey identity). Tests make such users from 16 bytes,
// derived as the move release derives them.

const masterKeyInfo = protocolNamespace + "/master-key/v1"

// Phrase is the 16 bytes a recovery phrase encodes.
type Phrase [16]byte

func NewPhrase() (Phrase, error) {
	var p Phrase
	_, err := rand.Read(p[:])
	return p, err
}

// MasterKey is the master key the move release derives from the phrase.
func (p Phrase) MasterKey() ed25519.PrivateKey {
	seed, err := hkdf.Key(sha256.New, p[:], nil, masterKeyInfo, ed25519.SeedSize)
	if err != nil {
		panic(err)
	}
	return ed25519.NewKeyFromSeed(seed)
}

// UserID is the master key's public half, written as a peer identifier is.
func (p Phrase) UserID() string {
	return PeerIDFromPublic(p.MasterKey().Public().(ed25519.PublicKey))
}
