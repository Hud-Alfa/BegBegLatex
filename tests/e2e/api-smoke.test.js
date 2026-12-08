import { describe, it, expect } from 'vitest';
import { newComment } from '../../src/renderer/lib/review-items.js';

// Live-server smoke test. Skipped unless BEGBEG_URL (e.g. http://127.0.0.1:8090) and
// BEGBEG_TOKEN (session token from POST /api/session) are set.
const base = process.env.BEGBEG_URL;
const token = process.env.BEGBEG_TOKEN;
const live = base && token ? describe : describe.skip;

const call = (method, path, body, auth = true) =>
  fetch(base + '/api' + path, {
    method,
    headers: { ...(auth ? { 'X-BegBeg-Token': token } : {}), ...(body ? { 'Content-Type': 'application/json' } : {}) },
    body: body ? JSON.stringify(body) : undefined,
  });

live('api smoke', () => {
  it('rejects requests without the token', async () => {
    expect((await call('GET', '/projects', null, false)).status).toBe(401);
  });

  it('accepts a comment shaped like the UI sends it', async () => {
    const p = await (await call('POST', '/projects', { name: 'e2e-comments', template: 'blank' })).json();
    // The same builder workspace.js addComment() uses.
    const item = newComment({ id: 'c1', file: 'main.tex', from: 0, to: 4, quote: 'word', text: 'hi', author: 'You' });
    const r = await call('PUT', `/projects/${p.id}/comments`, [item]);
    expect(r.status).toBe(200);
    await call('DELETE', `/projects/${p.id}`);
  });

  it('forward SyncTeX resolves a body paragraph line', async () => {
    const p = await (await call('POST', '/projects', { name: 'e2e-synctex', template: 'blank' })).json();
    const src = '\documentclass{article}\n\begin{document}\n\section{A}\nBody text line.\n\n\end{document}\n';
    await fetch(`${base}/api/projects/${p.id}/file?path=main.tex`, { method: 'PUT', headers: { 'X-BegBeg-Token': token }, body: src });
    await call('POST', `/projects/${p.id}/compile`, { full: true });
    await new Promise((r) => setTimeout(r, 8000));
    const r = await call('GET', `/projects/${p.id}/synctex/forward?file=main.tex&line=4&col=1`);
    expect(r.status).toBe(200);
    await call('DELETE', `/projects/${p.id}`);
  }, 20000);
});
