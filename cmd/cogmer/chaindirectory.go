package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// The copy of each passkey user's chain that the user's domain keeps (D-309, a user's master key is a
// passkey for their domain's site), reached over HTTPS. A machine files its user's chain with
// POST /chains/<credential> and a body of the user, the chain from version 1 to its head, the
// certificates of the user's hosted machines, the user's stamp and the machine's own certificate
// and custody record (D-402, every machine's certificate and custody record is filed with the
// domain's copy of chains), and a lookup is GET /chains/<credential>, which
// answers every chain filed under the credential as filedChain encodes it, or 404 when there is
// none. The copy answers a refusal with {"error": <why>}.

// chainsTimeout bounds one filing or lookup. A filing is made while the user waits for a
// certificate to be made, so a copy that does not answer delays the user by at most this.
const chainsTimeout = 10 * time.Second

// maxChainsBody bounds a lookup's answer, which at the most chains and certificates the copy
// keeps under a credential is well under 4MB.
const maxChainsBody = 4 << 20

// chainsURL is the copy this daemon files with and looks up in: the one at id.<domain>, its
// user's domain's (D-368, a user's identifier names the domain their passkey belongs to; D-401, a
// daemon reaches its user's domain only at names under it), or another that COGMER_CHAINS_URL
// names, which a test sets.
func chainsURL(domain string) string {
	if v := strings.TrimSpace(os.Getenv("COGMER_CHAINS_URL")); v != "" {
		return strings.TrimRight(v, "/")
	}
	return idBase(domain)
}

// httpDirectory is the chainDirectory at base.
type httpDirectory struct {
	base   string
	client *http.Client
}

func newHTTPDirectory(base string) *httpDirectory {
	return &httpDirectory{base: strings.TrimRight(base, "/"), client: egressClient(chainsTimeout)}
}

// publishBody is what a filing sends.
type publishBody struct {
	User     string          `json:"user"`
	Chain    []SharedKeyCert `json:"chain"`
	Hosting  []Hosting       `json:"hosting,omitempty"`
	Stamp    *UserStamp      `json:"stamp,omitempty"`
	Machines []FiledMachine  `json:"machines,omitempty"`
}

func (h *httpDirectory) address(credential string) string {
	return h.base + "/chains/" + url.PathEscape(credential)
}

// copyRefusal is the copy's reason for an answer other than success, from its {"error"} body.
func copyRefusal(resp *http.Response) error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &e) == nil && e.Error != "" {
		return fmt.Errorf("the copy at %s answered %d: %s", resp.Request.URL.Host, resp.StatusCode, e.Error)
	}
	return fmt.Errorf("the copy at %s answered %d", resp.Request.URL.Host, resp.StatusCode)
}

func (h *httpDirectory) Publish(user, credential string, chain []SharedKeyCert, hosting []Hosting, stamp *UserStamp, machine *FiledMachine) error {
	pb := publishBody{User: user, Chain: chain, Hosting: hosting, Stamp: stamp}
	if machine != nil {
		pb.Machines = []FiledMachine{*machine}
	}
	body, err := json.Marshal(pb)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), chainsTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.address(credential), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := h.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return copyRefusal(resp)
	}
	return nil
}

// errNoFiling is a lookup of a credential under which the copy holds no chain.
var errNoFiling = errors.New("the copy holds no chain for that passkey")

func (h *httpDirectory) Lookup(credential string) ([]filedChain, error) {
	ctx, cancel := context.WithTimeout(context.Background(), chainsTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.address(credential), nil)
	if err != nil {
		return nil, err
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, errNoFiling
	case resp.StatusCode != http.StatusOK:
		return nil, copyRefusal(resp)
	}
	var filed []filedChain
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxChainsBody)).Decode(&filed); err != nil {
		return nil, fmt.Errorf("the copy's answer does not read: %w", err)
	}
	if len(filed) == 0 {
		return nil, errNoFiling
	}
	return filed, nil
}
