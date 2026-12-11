package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A hosted machine whose user has not confirmed their email address holds and serves no images, and
// stops serving once its operator's date passes, as the file its operator writes into its state
// directory says (D-440, a machine whose operator's file says its user's address is unconfirmed
// holds no images and pauses after a date).

// writeAddress writes the operator's file into d's state directory, as the host agent does.
func writeAddress(t *testing.T, d *Daemon, body string) {
	t.Helper()
	if err := os.MkdirAll(d.homeDirectory(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d.homeDirectory(), operatorAddressFile), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func unconfirmedUntil(at time.Time) string {
	raw, _ := json.Marshal(operatorAddress{Address: "ann@example.test", Confirmed: false, PausesAt: at.UTC().Format(time.RFC3339)})
	return string(raw)
}

const confirmedAddress = `{"address":"ann@example.test","confirmed":true}`

// While the address is unconfirmed the machine fetches no image a turn names and serves none it
// holds, and a turn arrives without its image; once the address is confirmed the image the room
// still wants is fetched and served as any other.
func TestAnUnconfirmedAddressWithholdsImagesUntilItIsConfirmed(t *testing.T) {
	a, b := imagePair(t)
	img := pngBytes(t, 13)
	ref := a.shareImage(t, img, nil)
	if n, err := b.d.pullFrom(a.addr); err != nil || n != 1 {
		t.Fatalf("pull: %d, %v", n, err)
	}
	later := unconfirmedUntil(time.Now().Add(14 * 24 * time.Hour))
	writeAddress(t, a.d, later)
	writeAddress(t, b.d, later)
	b.askOnly(a)
	if n := b.d.fetchWanted(); n != 0 {
		t.Errorf("a machine whose address is unconfirmed fetched %d images", n)
	}
	if row, _, _ := b.store.ImageRow(ref.SHA256); row.State != imageWanted {
		t.Errorf("the room no longer wants the image it did not fetch: %+v", row)
	}
	if w := blobAs(t, a.d, b.d.id, imageRoom, ref.SHA256, 0); w.Code != http.StatusNotFound {
		t.Errorf("a machine whose address is unconfirmed served an image it holds: %d", w.Code)
	}

	writeAddress(t, a.d, confirmedAddress)
	writeAddress(t, b.d, confirmedAddress)
	if n := b.d.fetchWanted(); n != 1 {
		t.Fatalf("once confirmed, the machine fetched %d images", n)
	}
	if w := blobAs(t, a.d, b.d.id, imageRoom, ref.SHA256, 0); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), img) {
		t.Errorf("once confirmed, the machine served the image with %d", w.Code)
	}
}

// Past the operator's date, a machine whose address is still unconfirmed answers its peer routes with
// nothing but its health, and serves them again once the address is confirmed. Before the date, and
// with no file at all, it serves them as any machine does. A file that does not read holds no images
// and pauses nothing.
func TestAnUnconfirmedAddressPausesThePeerRoutesPastItsDate(t *testing.T) {
	m := newMachine(t)
	routes := m.d.PeerRoutes()
	status := func(path string) int {
		w := httptest.NewRecorder()
		routes.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, bytes.NewReader([]byte("{}"))))
		return w.Code
	}
	if status("/sync") == http.StatusServiceUnavailable || m.d.withholdsFiles() {
		t.Fatal("a machine with no operator's file was paused or held back images")
	}
	writeAddress(t, m.d, unconfirmedUntil(time.Now().Add(time.Hour)))
	if status("/sync") == http.StatusServiceUnavailable || !m.d.withholdsFiles() {
		t.Error("before its date an unconfirmed machine was paused, or held images")
	}
	writeAddress(t, m.d, unconfirmedUntil(time.Now().Add(-time.Hour)))
	for _, path := range []string{"/sync", "/nudge", "/blob", "/identity/push", "/self/join"} {
		if got := status(path); got != http.StatusServiceUnavailable {
			t.Errorf("past its date an unconfirmed machine answered %s with %d", path, got)
		}
	}
	if got := status("/healthz"); got == http.StatusServiceUnavailable {
		t.Error("a paused machine did not answer its health")
	}
	writeAddress(t, m.d, confirmedAddress)
	if status("/sync") == http.StatusServiceUnavailable || m.d.withholdsFiles() {
		t.Error("a confirmed machine stayed paused or held back images")
	}
	writeAddress(t, m.d, "not json")
	if status("/sync") == http.StatusServiceUnavailable || !m.d.withholdsFiles() {
		t.Error("a file that does not read paused the machine, or let it hold images")
	}
}

// The hosted page is told the address and whether it is confirmed, and whether the machine is paused,
// so that it shows the user what to do.
func TestTheHostedChainSaysWhetherTheAddressIsConfirmed(t *testing.T) {
	m, p := newMachine(t), newSoftPasskey(t)
	makePasskeyUser(t, m, p)
	read := func() hostedChain {
		w := httptest.NewRecorder()
		m.d.handleHostedChain(w, httptest.NewRequest(http.MethodGet, "/hosted/chain", nil))
		var c hostedChain
		if err := json.Unmarshal(w.Body.Bytes(), &c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	if c := read(); c.Address != nil {
		t.Errorf("a machine with no operator's file named an address: %+v", c.Address)
	}
	writeAddress(t, m.d, unconfirmedUntil(time.Now().Add(-time.Hour)))
	if c := read(); c.Address == nil || c.Address.Address != "ann@example.test" || c.Address.Confirmed || !c.Address.Paused {
		t.Errorf("a paused machine told its page %+v", c.Address)
	}
	writeAddress(t, m.d, confirmedAddress)
	if c := read(); c.Address == nil || !c.Address.Confirmed || c.Address.Paused {
		t.Errorf("a confirmed machine told its page %+v", c.Address)
	}
}
