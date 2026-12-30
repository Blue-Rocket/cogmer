// Run by TestTheSigningPageEncodesARecordAsTheDaemonDoes with node: node record.test.mjs
// '<json>', where the JSON holds records, the hash the daemon gives each and text its card shows or leaves out, and addresses
// with whether the page signs each by the time it carries, addresses with whether the page may return to each from the signing page of the site the JSON names, sign-ins with whether the page may sign each, records with whether the page refuses each in mode=sign, the custody record and retirement of restores with the restore record the daemon builds of each or none, records the page refuses to encode, and client data with whether the page reads each, and checks which new passkeys the page warns cannot leave the computer. It prints nothing and exits 0 when all agree.
import { b64u, unb64u, recordHash, describe, timeAllowed, returnAllowed, signInAllowed, signedElsewhere, parseClientData, userFromSPKI, completeTemplate, restore, boundToThisComputer } from "./record.js";

const cases = JSON.parse(process.argv[2]);
let failed = 0;
// A record whose shown fields were changed after the daemon made it must not hash as the daemon's.
for (const c of cases.tampered || []) {
  const got = Buffer.from(await recordHash(c.record)).toString("hex");
  if (got === c.hash) { console.log(`${c.name}: hashes as the daemon's record, though what the page shows was changed`); failed++; }
}
// A forgetting's approval is signed only while the time the machine put on it is near the page's clock.
for (const c of cases.timed || []) {
  if (timeAllowed(c.record) !== c.allowed) { console.log(`${c.name}: the page ${c.allowed ? "refuses" : "signs"} it`); failed++; }
}
for (const c of cases.records) {
  const got = Buffer.from(await recordHash(c.record)).toString("hex");
  if (got !== c.hash) { console.log(`${c.name}: hashes to ${got}, the daemon to ${c.hash}`); failed++; }
  const lines = await describe(c.record);
  const text = lines.map(([k, v]) => `${k}: ${v}`).join("\n");
  for (const want of c.shows || []) {
    if (!text.includes(want)) { console.log(`${c.name}: shows\n${text}\nwithout ${want}`); failed++; }
  }
  for (const unwanted of c.hides || []) {
    if (text.includes(unwanted)) { console.log(`${c.name}: shows\n${text}\nwith ${unwanted}`); failed++; }
  }
  // A card's own rows name only what a user recognizes: every key, the expiry and the room's
  // identifier are technical rows, which the page keeps behind one closed control (D-459, a signing
  // card names only what the user recognizes, with every key behind one closed control).
  const hidden = [c.record.room, c.record.expires, c.record.user, c.record.machine, c.record.session].filter(Boolean);
  for (const [k, v, technical] of lines) {
    if (technical) continue;
    const plain = `${k}: ${v}`;
    if (/[A-Za-z0-9_-]{32,}/.test(plain) || hidden.some((h) => plain.includes(h))) {
      console.log(`${c.name}: the card's own row ${plain} shows a key, an expiry or an identifier`); failed++;
    }
  }
}
for (const r of cases.unsignable || []) {
  let encoded = true;
  try { await recordHash(r); } catch { encoded = false; }
  if (encoded) { console.log(`a record under scheme ${r.scheme} that no passkey signs was encoded`); failed++; }
}
for (const [address, handle, want] of cases.returns) {
  if (returnAllowed(address, handle, cases.site) !== want) { console.log(`return to ${address} for handle ${handle}: ${!want}, want ${want}`); failed++; }
}
for (const [record, address, want] of cases.signIns || []) {
  if (signInAllowed(record, address) !== want) { console.log(`sign-in for ${record.page} returning to ${address}: ${!want}, want ${want}`); failed++; }
}
for (const [record, want] of cases.elsewhere || []) {
  if ((signedElsewhere(record) !== "") !== want) { console.log(`a record under scheme ${record.scheme} is signed elsewhere: ${!want}, want ${want}`); failed++; }
}
for (const [custody, retirement, want] of cases.restores || []) {
  let got = null;
  try { got = Buffer.from(await recordHash(await restore(custody, retirement))).toString("hex"); } catch { got = null; }
  if (got !== want) { console.log(`a restore of ${custody.machine} retiring ${retirement.machine} gives ${got}, the daemon ${want}`); failed++; }
}
for (const [text, want] of cases.clientData || []) {
  let got = true;
  try { parseClientData(text); } catch { got = false; }
  if (got !== want) { console.log(`client data ${text} read: ${got}, want ${want}`); failed++; }
}
if (b64u(new Uint8Array([251, 255])) !== "-_8") { console.log("b64u is not base64url"); failed++; }
if (cases.templates) {
  const tc = cases.templates;
  const user = userFromSPKI(unb64u(tc.spki), tc.site);
  if (user !== tc.user) { console.log(`a new passkey's key makes the user ${user}, the daemon ${tc.user}`); failed++; }
  for (const f of tc.fills) {
    const got = Buffer.from(await recordHash(completeTemplate(f.template, user))).toString("hex");
    if (got !== f.hash) { console.log(`a filled-in record under scheme ${f.template.scheme} hashes to ${got}, the daemon to ${f.hash}`); failed++; }
  }
  for (const r of tc.refuses) {
    try { completeTemplate(r, user); console.log(`a record under scheme ${r.scheme}, version ${r.version}, was filled in`); failed++; } catch { /* refused */ }
  }
}
// A new passkey's authenticator data is the site's 32-byte hash, then the flags, in which bit 3
// (0x08) says the passkey can be backed up and bit 4 (0x10) that it is.
const made = (flags) => { const a = new Uint8Array(37); a[32] = flags; return a; };
for (const [why, authData, transports, want] of [
  ["a passkey that syncs, backed up", made(0x5d), ["internal", "hybrid"], false],
  ["a passkey that syncs, not yet backed up", made(0x4d), ["internal"], false],
  ["a passkey that syncs, with no transports", made(0x5d), [], false],
  ["a passkey of this computer alone", made(0x45), ["internal"], true],
  ["a passkey of this computer alone, with no transports", made(0x45), [], true],
  ["a passkey of this computer alone, with transports unread", made(0x45), null, true],
  ["a security key over USB", made(0x45), ["usb"], false],
  ["a security key over NFC", made(0x45), ["nfc", "usb"], false],
  ["a security key over Bluetooth", made(0x45), ["ble"], false],
  ["a smart card", made(0x45), ["smart-card"], false],
  ["a phone's passkey made through the hybrid transport", made(0x45), ["hybrid", "internal"], false],
  ["authenticator data too short to hold the flags", new Uint8Array(32), ["internal"], false],
  ["no authenticator data", null, ["internal"], false],
]) {
  if (boundToThisComputer(authData, transports) !== want) { console.log(`${why}: warned ${!want}, want ${want}`); failed++; }
}
process.exit(failed ? 1 : 0);
