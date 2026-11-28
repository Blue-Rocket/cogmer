# D-326 — A turn records how many tool calls it made, never the names of the tools

**Date:** 2026-11-28 · **Status:** active · **Areas:** capture, view

**Decision.** An assistant turn's event records how many tool calls the turn made, and never the names of the tools, their arguments or their results, so that a colleague does not learn which services a user has connected or what the session did with them, which a connector's tool name such as `mcp__claude_ai_Gmail__send_message` tells (§27, tool activity). The view and the export show the count and nothing else about a turn's tools, the injected block shows nothing about them, and an event whose metadata carries tool names is shown and exported by its count alone, with the names never sent to the page. The signature covers the metadata as the bytes it was written with, so such an event verifies as it is and needs no new format version.

**Rejected.**
- *Publishing each tool's name, and listing the names under a turn's count in the view.* A connector's name tells every colleague in the room which services the user has connected and what the session did with them, whether or not the user meant to share either.
- *Publishing the names of built-in tools and collapsing every connector's tool into one name.* It needs a rule for which names are safe to publish. The built-in tools change with each host version and a user's own tool server can take any name, so a name the rule did not foresee is published.

**Limits.** An event signed with tool names carries them for as long as it exists. A colleague's machine holds it as it was written and sends it on to the room's other machines, and the daemon's local route that serves a room's stored events serves it as it is stored, so only what cogmer shows a person leaves the names out.

**Revisit when** users ask to see what a colleague's session did with its tools.
