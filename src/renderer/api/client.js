// HTTP client for the BegBegLatex server (docs/CONTRACT.md). Every request carries the session
// token header; nothing puts the token in a URL. Failures are normalised to {code, message, status}.
import { isTextPath } from '../lib/paths.js';
import { TOKEN_HEADER } from './auth.js';
import { openEventStream } from './sse.js';

const CLIENT_HEADER = 'X-BegBeg-Client';

const NETWORK_ERROR = { code: 'ENETWORK', message: 'Cannot reach BegBegLatex. Is the app still running?' };

export async function toApiError(res) {
  const body = await res.json().catch(() => null);
  return {
    code: typeof body?.code === 'string' && body.code ? body.code : `HTTP_${res.status}`,
    message: typeof body?.message === 'string' && body.message ? body.message : res.statusText || `Request failed (${res.status})`,
    status: res.status,
  };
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

export function createHttpApi({ fetchImpl, base = '', getToken = () => '', onUnauthorized = () => {} } = {}) {
  const doFetch = fetchImpl || ((...a) => fetch(...a));
  const authHeaders = () => ({ [TOKEN_HEADER]: getToken() || '' });

  async function request(method, path, { json, body, params, as = 'json', keepalive = false, headers } = {}) {
    const init = { method, headers: { ...authHeaders(), ...headers }, cache: 'no-store' };
    if (keepalive) init.keepalive = true;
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
    if (res.status === 401) onUnauthorized();
    if (!res.ok) throw await toApiError(res);
    if (as === 'response') return res;
    if (as === 'none' || res.status === 204) return null;
    if (as === 'bytes') return new Uint8Array(await res.arrayBuffer());
    if (as === 'blob') return res.blob();
    const text = await res.text();
    if (!text) return null;
    try { return JSON.parse(text); } catch { throw { code: 'EBADRESPONSE', message: 'The server sent an unreadable response.' }; }
  }

  const P = (id) => `/api/projects/${encodeURIComponent(id)}`;
  const get = (path, opts) => request('GET', path, opts);
  const post = (path, json, opts = {}) => request('POST', path, { json: json ?? {}, ...opts });
  const put = (path, json) => request('PUT', path, { json });
  const orNullOn404 = (p) => p.catch((e) => { if (e.status === 404) return null; throw e; });

  // One shared stream; panels subscribe and unsubscribe without reconnecting.
  const listeners = new Set();
  const connListeners = new Set();
  const helloListeners = new Set();
  let stream = null;
  let connected = null;
  let clientId = '';
  // Ties a watch to this tab's stream so the server can release it if the tab vanishes.
  const clientHeaders = () => (clientId ? { [CLIENT_HEADER]: clientId } : undefined);
  function ensureStream() {
    if (stream) return;
    stream = openEventStream({
      url: `${base}/api/events`,
      fetchImpl: doFetch,
      headers: authHeaders,
      onMessage: (ev) => { for (const fn of [...listeners]) fn(ev); },
      onHello: (id) => { clientId = id; for (const fn of [...helloListeners]) fn(id); },
      onStatus: (up) => { connected = up; for (const fn of [...connListeners]) fn(up); },
      onUnauthorized,
    });
  }
  function maybeClose() {
    if (stream && !listeners.size && !connListeners.size && !helloListeners.size) { stream.close(); stream = null; connected = null; clientId = ''; }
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
      exportZip: (id) => get(`${P(id)}/export`, { as: 'blob' }),
      // The server only polls the disk of watched projects; the open workspace watches its own.
      watch: (id) => post(`${P(id)}/watch`, {}, { as: 'none', headers: clientHeaders() }),
      unwatch: (id) => post(`${P(id)}/unwatch`, {}, { as: 'none', headers: clientHeaders() }),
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
      // keepalive lets the write outlive the page (beforeunload); browsers cap such bodies at 64 KB.
      write: (id, path, content, { keepalive = false } = {}) => request('PUT', `${P(id)}/file`, { params: { path }, body: content, as: 'none', keepalive }),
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
      status: (id) => get(`${P(id)}/status`),
      // Bytes carry .buildId from X-BegBeg-Build when the server sends it. With buildId, a 404
      // means that build is no longer retained.
      pdf: (id, buildId) => orNullOn404(get(`${P(id)}/pdf`, { params: { v: buildId }, as: 'response' }).then(async (res) => {
        const bytes = new Uint8Array(await res.arrayBuffer());
        bytes.buildId = res.headers.get('X-BegBeg-Build') || null;
        return bytes;
      })),
      log: (id) => orNullOn404(get(`${P(id)}/log`)),
    },
    synctex: {
      forward: (id, file, line, col = 0) => get(`${P(id)}/synctex/forward`, { params: { file, line, col } }),
      inverse: (id, page, x, y) => get(`${P(id)}/synctex/inverse`, { params: { page, x: x.toFixed(2), y: y.toFixed(2) } }),
    },
    history: {
      list: (id) => get(`${P(id)}/history`),
      snapshot: (id, label) => post(`${P(id)}/history`, { label }),
      files: async (id, snap) => (await get(`${P(id)}/history/${encodeURIComponent(snap)}`)).files,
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
      // Late subscribers learn the current state right away.
      onConnection(fn) {
        connListeners.add(fn);
        ensureStream();
        if (connected !== null) queueMicrotask(() => { if (connListeners.has(fn)) fn(connected); });
        return () => { connListeners.delete(fn); maybeClose(); };
      },
      // fn(clientId) after every (re)connect's hello; a late subscriber gets the current ID.
      onHello(fn) {
        helloListeners.add(fn);
        ensureStream();
        if (clientId) { const id = clientId; queueMicrotask(() => { if (helloListeners.has(fn)) fn(id); }); }
        return () => { helloListeners.delete(fn); maybeClose(); };
      },
    },
  };
}

// Saves a Blob through a temporary object URL, so downloads need no token in a URL.
export function downloadBlob(blob, filename) {
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = filename;
  a.rel = 'noopener';
  a.hidden = true;
  document.body.append(a);
  a.click();
  a.remove();
  // Revoked late: some browsers read the URL asynchronously after the click.
  setTimeout(() => URL.revokeObjectURL(url), 10000);
}
