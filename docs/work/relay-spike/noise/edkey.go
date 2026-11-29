package noise

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/sha512"

	"filippo.io/edwards25519"
)

// A machine is addressed by its Ed25519 key alone, so the static key a page's handshake names is that
// key's X25519 form: the private scalar is the first half of SHA-512 of the Ed25519 seed, which is the
// scalar Ed25519 signs with, and the public key is the Montgomery form of the Edwards point. A page
// converts the public key the link carries, and needs no second key.

// StaticFromEd25519 returns the X25519 private key that corresponds to an Ed25519 private key.
func StaticFromEd25519(priv ed25519.PrivateKey) (*ecdh.PrivateKey, error) {
	h := sha512.Sum512(priv.Seed())
	return ecdh.X25519().NewPrivateKey(h[:32]) // X25519 clamps the scalar itself
}

// PublicFromEd25519 returns the X25519 public key that corresponds to an Ed25519 public key.
func PublicFromEd25519(pub ed25519.PublicKey) (*ecdh.PublicKey, error) {
	p, err := new(edwards25519.Point).SetBytes(pub)
	if err != nil {
		return nil, err
	}
	return ecdh.X25519().NewPublicKey(p.BytesMontgomery())
}
