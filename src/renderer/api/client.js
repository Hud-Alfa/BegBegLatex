// HTTP/SSE client for the BegBegLatex server (docs/CONTRACT.md).
// The session token lives in an HttpOnly cookie, so requests only need same-origin credentials.
// Every failure is normalised to {code, message}.
import { isTextPath } from '../lib/paths.js';

const NETWORK_ERROR = { code: 'ENETWORK', message: 'Cannot reach BegBegLatex. Is the app still running?' };

export async function toApiError(res) {
  let text = '';
  try { text = await res.text(); } catch { /* body already gone */ }
  let body = null;
  try { body = text ? JSON.parse(text) : null; } catch { /* plain text body */ }
  const src = body && typeof body.error === 'object' && body.error ? body.error : body;
  const code = (src && typeof src.code === 'string' && src.code) || `HTTP_${res.status}`;
  const message = (src && typeof src.message === 'string' && src.message)
    || (body && typeof body.error === 'string' && body.error)
    || (text && !body ? text.trim().slice(0, 300) : '')
    || res.statusText || `Request failed (${res.status})`;
  return { code, message, status: res.status };
}

// Text vs binary is decided by content type; extension is the fallback for generic types.
export function isTextResponse(contentType, path) {
  const ct = (contentType || '').toLowerCase();
  if (/^text\/|charset=utf-8|^application\/(json|xml|x-tex|x-latex|x-bibtex|javascript)/.test(ct)) return true;
  if (!ct || ct.startsWith('application/octet-stream')) return isTextPath(path);
  return false;
}

const query = (params) => {
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries(params || {})) if (v !== undefined && v !== null) q.set(k, String(v));
  const s = q.toString();
  return s ? `?${s}` : '';
};

export function createHttpApi({ fetchImpl, EventSourceImpl, base = '' } = {}) {
  const doFetch = fetchImpl || ((...a) => fetch(...a));
  const ES = EventSourceImpl || (typeof EventSource !== 'undefined' ? EventSource : null);

  async function request(method, path, { json, body, params, as = 'json' } = {}) {
    const init = { method, credentials: 'same-origin', headers: {} };
    if (json !== undefined) {
      init.headers['Content-Type'] = 'application/json';
      init.body = JSON.stringify(json);
    } else if (body !== undefined) {
      init.body = body;
      if (typeof body === 'string') init.headers['Content-Type'] = 'text/plain; charset=utf-8';
    }
    let res;
    try {
      res = await doFetch(base + path + query(params), init);
    } catch {
      throw { ...NETWORK_ERROR };
    }
    if (!res.ok) throw await toApiError(res);
    if (as === 'response') return res;
    if (as === 'none' || res.status === 204) return null;
    if (as === 'bytes') return new Uint8Array(await res.arrayBuffer());
    const text = await res.text();
    if (as === 'text') return text;
    if (!text) return null;
    try { return JSON.parse(text); } catch { throw { code: 'EBADRESPONSE', message: 'The server sent an unreadable response.' }; }
  }

  const P = (id) => `/api/projects/${encodeURIComponent(id)}`;
  const get = (path, opts) => request('GET', path, opts);
  const post = (path, json, opts = {}) => request('POST', path, { json: json ?? {}, ...opts });
  const put = (path, json) => request('PUT', path, { json });

  // One shared EventSource; panels subscribe and unsubscribe without reconnecting.
  const listeners = new Set();
  const connListeners = new Set();
  let es = null;
  const dispatch = (msg) => {
    let data;
    try { data = JSON.parse(msg.data); } catch { return; }
    if (!data || typeof data !== 'object') return;
    for (const fn of [...listeners]) fn(data);
  };
  function ensureStream() {
    if (es || !ES) return;
    es = new ES(`${base}/api/events`);
    es.onmessage = dispatch;
    // Accept named events too, whichever form the server uses.
    for (const t of ['compile', 'fs', 'engine']) es.addEventListener(t, dispatch);
    es.onopen = () => connListeners.forEach((fn) => fn(true));
    es.onerror = () => connListeners.forEach((fn) => fn(false));
  }
  function maybeClose() {
    if (es && !listeners.size && !connListeners.size) { es.close(); es = null; }
  }

  return {
    kind: 'http',
    app: {
      info: () => get('/api/info'),
      getPrefs: () => get('/api/prefs'),
      setPrefs: (prefs) => put('/api/prefs', prefs),
      quit: () => post('/api/quit', {}, { as: 'none' }),
    },
    projects: {
      list: () => get('/api/projects'),
      create: ({ name, template }) => post('/api/projects', { name, template }),
      rename: (id, name) => post(`${P(id)}/rename`, { name }),
      duplicate: (id) => post(`${P(id)}/duplicate`),
      remove: (id) => request('DELETE', P(id), { as: 'none' }),
      openFolder: (path) => post('/api/projects/open-folder', { path }),
      importZip: (file) => {
        const form = new FormData();
        form.append('file', file, file.name);
        return request('POST', '/api/projects/import', { body: form });
      },
      exportUrl: (id) => `${base}${P(id)}/export`,
      // The server only polls the disk of watched projects; the open workspace watches its own.
      watch: (id) => post(`${P(id)}/watch`, {}, { as: 'none' }),
      unwatch: (id) => post(`${P(id)}/unwatch`, {}, { as: 'none' }),
      getSettings: (id) => get(`${P(id)}/settings`),
      setSettings: (id, settings) => put(`${P(id)}/settings`, settings),
    },
    files: {
      tree: (id) => get(`${P(id)}/tree`),
      async read(id, path) {
        const res = await request('GET', `${P(id)}/file`, { params: { path }, as: 'response' });
        const type = res.headers.get('content-type') || '';
        if (isTextResponse(type, path)) return { encoding: 'utf8', text: await res.text() };
        return { encoding: 'binary', data: new Uint8Array(await res.arrayBuffer()), mime: type.split(';')[0].trim() };
      },
      write: (id, path, content) => request('PUT', `${P(id)}/file`, { params: { path }, body: content, as: 'none' }),
      // The contract has no separate create; an empty PUT makes the file.
      create: (id, path, content = '') => request('PUT', `${P(id)}/file`, { params: { path }, body: content, as: 'none' }),
      mkdir: (id, path) => post(`${P(id)}/file/mkdir`, { path }, { as: 'none' }),
      rename: (id, path, to) => post(`${P(id)}/file/rename`, { path, to }, { as: 'none' }),
      remove: (id, path) => post(`${P(id)}/file/delete`, { path }, { as: 'none' }),
      upload: (id, dir, files) => {
        const form = new FormData();
        for (const f of files) form.append('files', f, f.name);
        return request('POST', `${P(id)}/upload`, { params: { dir: dir || '' }, body: form });
      },
    },
    compile: {
      run: (id, { full = false } = {}) => post(`${P(id)}/compile`, { full }, { as: 'none' }),
      stop: (id) => post(`${P(id)}/compile/stop`, {}, { as: 'none' }),
      pdfUrl: (id, buildId) => `${base}${P(id)}/pdf${query({ v: buildId })}`,
      async pdf(id, buildId) {
        try {
          return await request('GET', `${P(id)}/pdf`, { params: { v: buildId }, as: 'bytes' });
        } catch (e) {
          if (e.status === 404) return null;
          throw e;
        }
      },
      async log(id) {
        try {
          return await get(`${P(id)}/log`);
        } catch (e) {
          if (e.status === 404) return null;
          throw e;
        }
      },
    },
    synctex: {
      forward: (id, file, line, col = 0) => get(`${P(id)}/synctex/forward`, { params: { file, line, col } }),
      inverse: (id, page, x, y) => get(`${P(id)}/synctex/inverse`, { params: { page, x: x.toFixed(2), y: y.toFixed(2) } }),
    },
    history: {
      list: (id) => get(`${P(id)}/history`),
      snapshot: (id, label) => post(`${P(id)}/history`, { label }),
      async files(id, snap) {
        const res = await get(`${P(id)}/history/${encodeURIComponent(snap)}`);
        return res && typeof res.files === 'object' && res.files ? res.files : (res || {});
      },
      restore: (id, snap) => post(`${P(id)}/history/${encodeURIComponent(snap)}/restore`, {}, { as: 'none' }),
    },
    comments: {
      list: (id) => get(`${P(id)}/comments`),
      save: (id, list) => request('PUT', `${P(id)}/comments`, { json: list, as: 'none' }),
    },
    git: {
      status: (id) => get(`${P(id)}/git/status`),
      log: (id) => get(`${P(id)}/git/log`),
      init: (id) => post(`${P(id)}/git/init`),
      commit: (id, message) => post(`${P(id)}/git/commit`, { message }),
      setRemote: (id, url) => post(`${P(id)}/git/remote`, { url }),
      push: (id) => post(`${P(id)}/git/push`),
      pull: (id) => post(`${P(id)}/git/pull`),
    },
    events: {
      on(fn) {
        listeners.add(fn);
        ensureStream();
        return () => { listeners.delete(fn); maybeClose(); };
      },
      onConnection(fn) {
        connListeners.add(fn);
        ensureStream();
        return () => { connListeners.delete(fn); maybeClose(); };
      },
    },
  };
}

// `?mock=1` swaps in the in-memory API for UI tests; everything else talks to the server.
export async function createApi(search = (typeof location !== 'undefined' ? location.search : '')) {
  if (new URLSearchParams(search).get('mock') === '1') {
    const { createMockApi } = await import('../dev/mock-api.js');
    return createMockApi();
  }
  return createHttpApi();
}

// Navigates to an API URL with the download attribute so the browser saves it instead of opening it.
export function downloadUrl(url, filename = '') {
  const a = document.createElement('a');
  a.href = url;
  a.download = filename;
  a.rel = 'noopener';
  a.hidden = true;
  document.body.append(a);
  a.click();
  a.remove();
}
