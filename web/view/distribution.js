// The distribution the user's domain publishes in its release document beside the newest release's
// version: the repository its users add as their marketplace, and the address of the install script
// at that repository's root (D-468, each domain publishes the distribution its users install from
// beside the newest release's version; D-427, the install script is published at the root of the
// distribution repository with each release). The pages that name the marketplace or the install
// line are the same files at every domain, so each reads them from its own domain at run time: the
// invitation's page and the cloud session's page from the document their own origin serves, and a
// hosted machine's page from its machine, which reads its domain's document as every daemon does.
// A page shows the installer as a line its user runs in a terminal, so a value is taken only in the
// one form a distribution has, as the daemon takes it, and a page that has none links the start page.

// REPO is a GitHub repository written as owner/name.
const REPO = /^[A-Za-z0-9-]{1,39}\/[A-Za-z0-9._-]{1,100}$/;

// checkDistribution is {marketplace, installer} from doc when its marketplace is a GitHub repository,
// whose name is not dots alone, and its installer is the install script at the root of that
// repository's main branch on GitHub's raw file host, and otherwise null.
export function checkDistribution(doc) {
  if (!doc || typeof doc !== 'object') return null;
  const { marketplace, installer } = doc;
  if (typeof marketplace !== 'string' || typeof installer !== 'string' || !REPO.test(marketplace)) return null;
  const name = marketplace.slice(marketplace.indexOf('/') + 1);
  if (name === '.' || name === '..') return null;
  if (installer !== 'https://raw.githubusercontent.com/' + marketplace + '/main/install.sh') return null;
  return { marketplace, installer };
}

// readDistribution is the distribution the release document at this page's own origin names, or
// null when the document cannot be read within a few seconds or names none it takes. It sends no
// cookie and keeps no copy.
export async function readDistribution() {
  try {
    const res = await fetch('/release.json', { cache: 'no-store', credentials: 'omit', signal: AbortSignal.timeout(5000) });
    if (!res.ok) return null;
    return checkDistribution(await res.json());
  } catch {
    return null;
  }
}

// copyButton is a button that copies text and says so, or says to select it where the clipboard
// refuses.
export function copyButton(text) {
  const b = Object.assign(document.createElement('button'), { type: 'button', textContent: 'Copy' });
  b.addEventListener('click', () => navigator.clipboard.writeText(text).then(
    () => { b.textContent = 'Copied'; },
    () => { b.textContent = 'Select it to copy it'; }));
  return b;
}

// addCogmerStep fills p with the step that adds cogmer to a Claude account in Claude's plugin
// settings: with the marketplace named and a button that copies it, when dist names one, and
// otherwise with a link to the start page at start, which names it.
export function addCogmerStep(p, dist, start) {
  p.textContent = '';
  p.append('In Claude, open Settings, then Customize, then Plugins. ');
  if (dist) {
    const name = Object.assign(document.createElement('code'), { className: 'marketplace', textContent: dist.marketplace });
    p.append('Add cogmer’s marketplace, ', name, ' ', copyButton(dist.marketplace), ', then add Cogmer from it.');
    return;
  }
  const link = Object.assign(document.createElement('a'), { textContent: 'the start page', href: start, target: '_blank', rel: 'noopener' });
  p.append('Add cogmer’s marketplace, which ', link, ' names, then add Cogmer from it.');
}

// networkStep fills p with the step that lets a Claude session reach the user's domain: the one entry,
// *.<domain>, which covers every name cogmer reaches there, and where each host takes it. Claude Code
// on the web takes it in the settings of the environment the session uses. Cowork takes it among the
// allowed domains, which a Pro or Max plan sets in Cowork's network settings and an owner of a Team or
// Enterprise plan under Organization settings, Capabilities, for every member, in the words of the
// README for Cowork.
export function networkStep(p, domain) {
  p.textContent = '';
  p.append('Allow ', Object.assign(document.createElement('code'), { textContent: '*.' + domain }),
    ', one entry for everything cogmer reaches. In Claude Code on the web, allow it in the network access of the environment the session uses. ' +
    'In Cowork, add it to your account’s allowed domains in Cowork’s network settings, or, on a Team or Enterprise plan, an owner allows it under Organization settings, Capabilities.');
}
