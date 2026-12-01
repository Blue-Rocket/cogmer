// Run by TestTheSigningPageEncodesARecordAsTheDaemonDoes with node: node record.test.mjs
// '<json>', where the JSON holds records, the hash the daemon gives each, and addresses
// with whether the page may return to each from the signing page of the site the JSON names, and sign-ins with whether the page may sign each. It prints nothing and exits 0 when all agree.
import { b64u, recordHash, describe, returnAllowed, signInAllowed } from "./record.js";

const cases = JSON.parse(process.argv[2]);
let failed = 0;
for (const c of cases.records) {
  const got = Buffer.from(await recordHash(c.record)).toString("hex");
  if (got !== c.hash) { console.log(`${c.name}: hashes to ${got}, the daemon to ${c.hash}`); failed++; }
  const lines = await describe(c.record, c.disowned || null);
  const text = lines.map(([k, v]) => `${k}: ${v}`).join("\n");
  for (const want of c.shows || []) {
    if (!text.includes(want)) { console.log(`${c.name}: shows\n${text}\nwithout ${want}`); failed++; }
  }
}
for (const [address, handle, want] of cases.returns) {
  if (returnAllowed(address, handle, cases.site) !== want) { console.log(`return to ${address} for handle ${handle}: ${!want}, want ${want}`); failed++; }
}
for (const [record, address, want] of cases.signIns || []) {
  if (signInAllowed(record, address) !== want) { console.log(`sign-in for ${record.page} returning to ${address}: ${!want}, want ${want}`); failed++; }
}
if (b64u(new Uint8Array([251, 255])) !== "-_8") { console.log("b64u is not base64url"); failed++; }
process.exit(failed ? 1 : 0);
