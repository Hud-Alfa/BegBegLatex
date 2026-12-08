// Session boot (docs/CONTRACT.md, "Auth"): the app opens /#n=<nonce>; the nonce is traded
// once for the session token, which lives in sessionStorage for reloads of this tab.
export const TOKEN_KEY = 'begbeg.token';
export const TOKEN_HEADER = 'X-BegBeg-Token';

// Removes n from the fragment right away so it never lingers in history or a bookmark.
export function takeNonce(loc, hist) {
  const params = new URLSearchParams((loc.hash || '').replace(/^#/, ''));
  const nonce = params.get('n');
  if (nonce === null) return null;
  params.delete('n');
  const rest = params.toString();
  hist.replaceState(null, '', loc.pathname + loc.search + (rest ? `#${rest}` : ''));
  return nonce || null;
}

// Returns the token, or null when the tab has no way to get one. Network failures throw.
export async function bootSession({ location: loc, history: hist, storage, fetchImpl, base = '' }) {
  const nonce = takeNonce(loc, hist);
  if (nonce) {
    let res;
    try {
      res = await fetchImpl(`${base}/api/session`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ nonce }),
        cache: 'no-store',
      });
    } catch {
      throw { code: 'ENETWORK', message: 'Cannot reach BegBegLatex. Is the app still running?' };
    }
    if (res.ok) {
      const body = await res.json().catch(() => null);
      if (body && typeof body.token === 'string' && body.token) {
        storage.setItem(TOKEN_KEY, body.token);
        return body.token;
      }
    }
    // A spent or expired nonce (e.g. the launch URL reopened): a stored token may still work.
  }
  return storage.getItem(TOKEN_KEY) || null;
}

export function forgetSession(storage) {
  storage.removeItem(TOKEN_KEY);
}
