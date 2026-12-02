// What this browser remembers on the user's domain of the user's passkey and machines, so that a
// cloud task's page can name them to the task it approves (D-386, a cloud task with no cloud value
// is certified by one passkey assertion that also approves it for its first room). The signing
// page remembers each machine whose place it signs and the passkey that signed, and the cloud
// task's page the user a passkey turned out to be. Everything kept is public: identifiers, keys
// and a credential's identifier. A browser that keeps nothing, such as a private window, gives the
// task only what the domain's copy of chains holds.

const KEY = "cogmer.known";

function read() {
  try { return JSON.parse(localStorage.getItem(KEY) || "null") || {}; } catch { return {}; }
}

function write(v) {
  try { localStorage.setItem(KEY, JSON.stringify(v)); } catch { /* the page then remembers nothing */ }
}

// known is what this browser remembers: the user, the passkey's credential and the user's machines.
export function known() {
  const v = read();
  return { user: v.user || "", credential: v.credential || "", machines: Array.isArray(v.machines) ? v.machines : [] };
}

// remember keeps the user and credential, and adds machine to the user's machines. A different user
// starts a new memory, since a browser remembers one user's.
export function remember(user, credential, machine) {
  if (!user) return;
  const v = read();
  const same = v.user === user;
  const machines = same && Array.isArray(v.machines) ? v.machines : [];
  if (machine && !machines.includes(machine)) machines.push(machine);
  write({ user, credential: credential || (same ? v.credential : "") || "", machines: machines.slice(-32) });
}

// pending is the fragment of a cloud task's link kept while the user sets an identity up elsewhere,
// which the page opened at #resume takes back.
export const pending = {
  get() { try { return localStorage.getItem("cogmer.pendingTask") || ""; } catch { return ""; } },
  set(v) { try { localStorage.setItem("cogmer.pendingTask", v); } catch { /* the user opens the link again */ } },
  clear() { try { localStorage.removeItem("cogmer.pendingTask"); } catch { /* nothing kept */ } },
};

// stored is a value kept as JSON under one name in this browser's storage at the domain.
function stored(name) {
  return {
    get() { try { return JSON.parse(localStorage.getItem(name) || "null"); } catch { return null; } },
    set(v) { try { localStorage.setItem(name, JSON.stringify(v)); } catch { /* the user approves on return */ } },
    clear() { try { localStorage.removeItem(name); } catch { /* nothing kept */ } },
  };
}

// pendingTaskRecord is the certificate a cloud task asked the passkey to sign, kept while the user
// makes their identity elsewhere, so that the signing page signs it with the first run's records
// (D-397, a first run's records are signed by one passkey assertion over a record that names each of
// their hashes), and pendingApproval is that certificate signed, which the task's page opened at
// #resume sends the task with no further tap. Both are public: a task's key and the passkey's answer.
export const pendingTaskRecord = stored("cogmer.pendingTaskRecord");
export const pendingApproval = stored("cogmer.pendingApproval");

// pendingLink is the fragment of an invitation link kept while its opener, new to cogmer, sets an
// identity up elsewhere; pendingAccept is the acceptance of it the signing page signs with the first
// run's records, and pendingAccepted that acceptance signed, which the link's page opened at
// #resume sends to the new machine (D-404, an invitation link and its reply verify two colleagues
// over a channel they trust; D-397). All are public: a link and the passkey's answer.
export const pendingLink = stored("cogmer.pendingLink");
export const pendingAccept = stored("cogmer.pendingAccept");
export const pendingAccepted = stored("cogmer.pendingAccepted");
