// Package web holds the scripts the daemon serves to its own page beside cmd/cogmer/ui.html, which
// the hosted page's build copies from the same files, so that both pages run the same code.
package web

import "embed"

// View is the view's scripts that the daemon's own page loads to read a room another machine of the
// user's holds (D-375, a user's page reads each ordinary room of theirs from a machine of theirs that
// holds it).
//
//go:embed view/poll.js view/relay-client.js view/elsewhere.js view/elsewhere-page.js
var View embed.FS

// Fonts is the brand's typefaces, which the daemon serves at /font/ to its identity page and its room
// page from its own origin, as each domain serves the same files beside the signing page (D-430,
// pages load the brand's typefaces from their own origin).
//
//go:embed sign/fonts/quicksand.ttf sign/fonts/inter-latin.woff2
var Fonts embed.FS
