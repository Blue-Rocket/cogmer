// Command responder stands in for a daemon in the relay spikes. It registers its Ed25519 key with the
// relay, proving it holds the key, and answers each dial with the Noise NK handshake under that key's
// X25519 form and then D-301's lines, serving one sample room.
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"flag"
	"log"
	"os"
	"time"

	"github.com/coder/websocket"
	"relayspike/noise"
	"relayspike/relayclient"
	"relayspike/standin"
)

func main() {
	relay := flag.String("relay", "ws://127.0.0.1:8091", "relay base address")
	keyFile := flag.String("key", "responder.key", "file holding the Ed25519 seed")
	flag.Parse()
	priv := loadKey(*keyFile)
	static, err := noise.StaticFromEd25519(priv)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("responder key %s", relayclient.Key(priv.Public().(ed25519.PublicKey)))
	room := standin.SampleRoom()
	for {
		err := relayclient.Serve(context.Background(), *relay, priv, func(c *websocket.Conn) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			defer cancel()
			standin.Session(ctx, c, static, "spike", room)
		})
		log.Printf("serve ended: %v", err)
		time.Sleep(2 * time.Second)
	}
}

func loadKey(path string) ed25519.PrivateKey {
	if b, err := os.ReadFile(path); err == nil && len(b) == ed25519.SeedSize {
		return ed25519.NewKeyFromSeed(b)
	}
	_, k, _ := ed25519.GenerateKey(rand.Reader)
	if err := os.WriteFile(path, k.Seed(), 0o600); err != nil {
		log.Fatal(err)
	}
	return k
}
