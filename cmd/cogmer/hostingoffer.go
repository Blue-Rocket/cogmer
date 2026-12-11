package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
)

// A user with an identity is offered a hosted machine on their identity page only when the hosting
// service of their domain says it offers hosting (D-439, a user with an identity gets a hosted
// machine through the account service). The daemon reads that from a small document at id.<domain>,
// beside the revocation list it fetches once a day, and the page offers nothing while the document
// is missing or says no, so that a domain whose operator hosts no machines never shows the button.

// hostingOfferURL is where the domain says whether it offers hosting.
func hostingOfferURL(domain string) string { return idBase(domain) + "/hosting" }

// accountPage is the account service's page that adds a hosted machine to an existing identity.
func accountPage(domain string) string { return "https://account." + domain + "/#add" }

// hostingOffer is the document: offered is true when the domain's operator makes hosted machines,
// and waitlist is true while it puts the users who ask for one on its waitlist.
type hostingOffer struct {
	Offered  bool `json:"offered"`
	Waitlist bool `json:"waitlist,omitempty"`
}

// fetchHostingOffer fetches the document once and records whether the domain offers hosting. A
// fetch that fails, an answer other than 200 and a document that does not read each record that it
// does not, so that a domain that stops offering hosting stops showing the button within a day.
func (d *Daemon) fetchHostingOffer(ctx context.Context, client *http.Client, url string) {
	offered, waitlist := false, false
	defer func() { d.hostingOffered.Store(offered); d.hostingWaitlist.Store(offered && waitlist) }()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("hosting: whether %s offers hosting is not known: %v", url, err)
		}
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	var o hostingOffer
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<12)).Decode(&o) == nil {
		offered, waitlist = o.Offered, o.Waitlist
	}
}

// offersHosted reports whether the identity page offers a hosted machine: to a passkey user, on a
// machine that is not a cloud session, none of whose machines is hosted, of a domain that offers
// hosting.
func (d *Daemon) offersHosted(st identityState) bool {
	return st.Passkey && !st.Cloud && d.hostingOffered.Load() && !d.userHasHosted()
}
