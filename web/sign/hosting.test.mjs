// Run by TestTheSigningPageReturnsToAHostedPageOnlyWhenTheUsersChainCertifiesIt with node: node
// hosting.test.mjs '<json>', where the JSON holds what the copy at cogmer.ai filed under a
// credential, the passkey's assertion and its hash, the root keys, the time, and host names with
// whether the page may return to each. It prints nothing and exits 0 when all agree.
import { certifiedFor, ROOT_KEYS } from "./hosting.js";
import { unb64u } from "./record.js";

const c = JSON.parse(process.argv[2]);
let failed = 0;
const hash = unb64u(c.hash);
for (const [host, want] of c.hosts) {
  const got = await certifiedFor(c.filed, c.assertion, hash, host, c.roots, c.now);
  if (got !== want) { console.log(`return to ${host}: ${got}, want ${want}`); failed++; }
}
// The test's root is none of cogmer's, so under the page's own root keys nothing it signed counts.
if (await certifiedFor(c.filed, c.assertion, hash, c.hosts[0][0], ROOT_KEYS, c.now) !== false) {
  console.log("the page's own root keys certified a name a test root signed"); failed++;
}
console.log(JSON.stringify({ rootKeys: ROOT_KEYS }));
process.exit(failed ? 1 : 0);
