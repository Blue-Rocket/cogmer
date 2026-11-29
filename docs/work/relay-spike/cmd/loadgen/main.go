// Command loadgen holds idle page connections open through a relay and samples the relay process's
// memory and CPU, for spike 2's measurement. In the mode "relayed" one stand-in machine registers and
// each page completes the Noise handshake, reads one answer and then idles, so the relay holds two
// WebSockets for each page. In the mode "held" no machine registers, so the relay holds each page's
// WebSocket alone, as it would while the machine is stopped; at the end the machine registers and every
// held page has to complete its handshake.
//
// It stops before sampling when the relay does not hold the connections it should, or when the memory
// for each page is not a few kilobytes, and at the end it fails unless every page still answers.
package main

import (
	"bufio"
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"relayspike/noise"
	"relayspike/relayclient"
	"relayspike/standin"
)

type page struct {
	c     *websocket.Conn
	in    chan []byte
	send  *noise.CipherState
	recv  *noise.CipherState
	ready chan error
}

func main() {
	relay := flag.String("relay", "ws://127.0.0.1:18291", "relay base address")
	pid := flag.Int("pid", 0, "the relay's process id")
	n := flag.Int("pages", 1, "page connections to hold")
	mode := flag.String("mode", "relayed", "relayed or held")
	dur := flag.Duration("for", 10*time.Minute, "how long to sample once every page is connected")
	every := flag.Duration("every", 10*time.Second, "how often to sample")
	flag.Parse()
	ctx := context.Background()

	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	static, _ := noise.StaticFromEd25519(priv)
	pub, _ := noise.PublicFromEd25519(priv.Public().(ed25519.PublicKey))
	key := relayclient.Key(priv.Public().(ed25519.PublicKey))
	room := standin.SampleRoom()
	var machineUp atomic.Bool
	startMachine := func() {
		go func() {
			machineUp.Store(true)
			err := relayclient.Serve(ctx, *relay, priv, func(c *websocket.Conn) {
				standin.Session(ctx, c, static, "spike", room)
			})
			log.Fatalf("the stand-in machine's registration ended: %v", err)
		}()
	}

	baseRSS, baseCPU := sample(*pid)
	log.Printf("relay before any connection: rss %d KB, cpu %.2fs", baseRSS, baseCPU)
	if *mode == "relayed" {
		startMachine()
		waitStats(*relay, func(s map[string]int) bool { return s["machines"] == 1 }, "the machine to register")
	}

	pages := make([]*page, *n)
	start := time.Now()
	var wg sync.WaitGroup
	var failed atomic.Int64
	sem := make(chan struct{}, 50)
	for i := range pages {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int) {
			defer wg.Done()
			defer func() { <-sem }()
			p, err := dial(ctx, *relay, key, pub, *mode == "held")
			if err != nil {
				failed.Add(1)
				log.Printf("page %d: %v", i, err)
				return
			}
			pages[i] = p
		}(i)
	}
	wg.Wait()
	if failed.Load() > 0 {
		log.Fatalf("%d of %d pages did not connect", failed.Load(), *n)
	}
	if *mode == "relayed" {
		for i, p := range pages {
			if err := p.ping(ctx); err != nil {
				log.Fatalf("page %d did not answer before sampling: %v", i, err)
			}
		}
	}
	log.Printf("%d pages connected in %s", *n, time.Since(start).Round(time.Millisecond))

	want := map[string]int{"held": *n, "relayed": 0, "conns": *n}
	if *mode == "relayed" {
		want = map[string]int{"held": 0, "relayed": *n, "conns": 2**n + 1}
	}
	s := waitStats(*relay, func(s map[string]int) bool {
		return s["held"] == want["held"] && s["relayed"] == want["relayed"] && s["conns"] == want["conns"]
	}, fmt.Sprintf("the relay to hold %v", want))
	log.Printf("relay holds %v", s)

	time.Sleep(5 * time.Second)
	rss0, cpu0 := sample(*pid)
	perPage := float64(rss0-baseRSS) / float64(*n)
	log.Printf("connected: rss %d KB, %.1f KB more for each page", rss0, perPage)
	if *n >= 100 && (perPage > 1024 || perPage <= 0) {
		log.Fatalf("each page costs %.1f KB, which is not a few kilobytes; stopping", perPage)
	}

	type point struct {
		T   float64 `json:"t"`
		RSS int     `json:"rssKB"`
		CPU float64 `json:"cpuS"`
	}
	var points []point
	t0 := time.Now()
	maxRSS := rss0
	for time.Since(t0) < *dur {
		time.Sleep(*every)
		rss, cpu := sample(*pid)
		maxRSS = max(maxRSS, rss)
		points = append(points, point{time.Since(t0).Seconds(), rss, cpu - cpu0})
		st := stats(*relay)
		if st["conns"] != want["conns"] {
			log.Fatalf("the relay holds %v during sampling, not %v", st, want)
		}
	}
	rss1, cpu1 := sample(*pid)
	secs := time.Since(t0).Seconds()

	// Every page still answers: a relayed page through its idle session, a held page by completing its
	// handshake once the machine registers.
	if *mode == "held" {
		startMachine()
	}
	var dead atomic.Int64
	for i, p := range pages {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, p *page) {
			defer wg.Done()
			defer func() { <-sem }()
			cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			if *mode == "held" {
				select {
				case err := <-p.ready:
					if err != nil {
						dead.Add(1)
						return
					}
				case <-cctx.Done():
					dead.Add(1)
					return
				}
			}
			if err := p.ping(cctx); err != nil {
				dead.Add(1)
			}
		}(i, p)
	}
	wg.Wait()
	out := map[string]any{
		"mode": *mode, "pages": *n, "seconds": secs, "pingEvery": "relay flag",
		"baseRSSKB": baseRSS, "connectedRSSKB": rss0, "endRSSKB": rss1, "maxRSSKB": maxRSS,
		"perPageKB":   perPage,
		"cpuSeconds":  cpu1 - cpu0,
		"cpuPerHourS": (cpu1 - cpu0) / secs * 3600,
		"deadAtEnd":   dead.Load(),
		"points":      points,
	}
	b, _ := json.Marshal(out)
	fmt.Println(string(b))
	if dead.Load() > 0 {
		log.Fatalf("%d of %d pages did not answer at the end", dead.Load(), *n)
	}
}

func dial(ctx context.Context, relay, key string, rs *ecdh.PublicKey, held bool) (*page, error) {
	dctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(dctx, relay+"/dial?hold=1&key="+key, nil)
	if err != nil {
		return nil, err
	}
	c.SetReadLimit(1 << 20)
	p := &page{c: c, in: make(chan []byte, 4), ready: make(chan error, 1)}
	// One reader for the page's life, which also answers the relay's pings.
	go func() {
		defer close(p.in)
		for {
			typ, m, err := c.Read(ctx)
			if err != nil {
				return
			}
			if typ == websocket.MessageText {
				continue
			}
			p.in <- m
		}
	}()
	in := noise.NewInitiator(rs)
	m1, err := in.First()
	if err != nil {
		return nil, err
	}
	if err := c.Write(dctx, websocket.MessageBinary, m1); err != nil {
		return nil, err
	}
	finish := func() error {
		m2, ok := <-p.in
		if !ok {
			return errors.New("closed before the handshake's answer")
		}
		send, recv, err := in.Second(m2)
		if err != nil {
			return err
		}
		p.send, p.recv = send, recv
		return c.Write(ctx, websocket.MessageBinary, send.Seal([]byte("spike\n")))
	}
	if held {
		go func() { p.ready <- finish() }()
		return p, nil
	}
	if err := finish(); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *page) ping(ctx context.Context) error {
	if err := p.c.Write(ctx, websocket.MessageBinary, p.send.Seal([]byte("/ping\n"))); err != nil {
		return err
	}
	var got [][]byte
	for len(got) < 2 {
		select {
		case m, ok := <-p.in:
			if !ok {
				return errors.New("closed")
			}
			pl, err := p.recv.Open(m)
			if err != nil {
				return err
			}
			got = append(got, pl)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if string(got[1]) != "pong\n" {
		return fmt.Errorf("answered %q", got[1])
	}
	return nil
}

// sample reads the relay process's resident memory in KB and its CPU time in seconds.
func sample(pid int) (int, float64) {
	f, err := os.Open(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	rss := 0
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "VmRSS:"); ok {
			rss, _ = strconv.Atoi(strings.Fields(v)[0])
		}
	}
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		log.Fatal(err)
	}
	fields := strings.Fields(string(b[strings.LastIndexByte(string(b), ')')+2:]))
	ut, _ := strconv.ParseFloat(fields[11], 64)
	st, _ := strconv.ParseFloat(fields[12], 64)
	return rss, (ut + st) / 100 // clock ticks; 100 a second on Linux
}

func stats(relay string) map[string]int {
	resp, err := http.Get("http" + strings.TrimPrefix(relay, "ws") + "/stats")
	if err != nil {
		log.Fatal(err)
	}
	defer resp.Body.Close()
	var s map[string]int
	json.NewDecoder(resp.Body).Decode(&s)
	return s
}

func waitStats(relay string, ok func(map[string]int) bool, what string) map[string]int {
	var s map[string]int
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if s = stats(relay); ok(s) {
			return s
		}
	}
	log.Fatalf("waited 30s for %s; the relay holds %v", what, s)
	return nil
}
