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
