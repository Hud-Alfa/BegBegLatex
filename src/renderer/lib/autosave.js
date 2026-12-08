// Per-file autosave: at most one write in flight per path, later edits coalesced into one
// follow-up write with the latest text, failed writes retried with backoff until they land.

export const SAVE_DELAY_MS = 300;
const MAX_RETRY_MS = 30000;

// 1 s, 2 s, 4 s ... capped at 30 s. attempt counts from 0.
export function retryDelay(attempt) {
  return Math.min(1000 * 2 ** Math.max(0, attempt), MAX_RETRY_MS);
}

// write(path, text, {keepalive}) -> Promise; getText(path) -> string | null (null: buffer gone).
// onChange(path) fires whenever a path's save state changes.
export function createAutosave({ write, getText, onChange = () => {}, onError = () => {}, delayMs = SAVE_DELAY_MS, timers = globalThis }) {
  const files = new Map();

  const st = (path) => {
    let s = files.get(path);
    if (!s) {
      s = { version: 0, saved: 0, inflight: null, inflightVersion: 0, pending: false, keepalive: false, debounce: null, retry: null, attempt: 0, error: null, retryAt: 0, waiters: [] };
      files.set(path, s);
    }
    return s;
  };

  const isDirty = (s) => s.version !== s.saved || !!s.inflight;

  function settle(s, ok) {
    const keep = [];
    for (const w of s.waiters) {
      if (!ok) w.resolve(false);
      else if (w.version <= s.saved) w.resolve(true);
      else keep.push(w);
    }
    s.waiters = keep;
  }

  async function pump(path, s) {
    for (;;) {
      s.pending = false;
      const text = getText(path);
      const version = s.version;
      if (text == null) {
        s.saved = version;
        break;
      }
      const keepalive = s.keepalive;
      s.keepalive = false;
      s.inflightVersion = version;
      s.inflight = Promise.resolve().then(() => write(path, text, { keepalive }));
      onChange(path);
      try {
        await s.inflight;
      } catch (e) {
        s.inflight = null;
        s.error = e;
        s.attempt += 1;
        const delay = retryDelay(s.attempt - 1);
        s.retryAt = Date.now() + delay;
        timers.clearTimeout(s.retry);
        s.retry = timers.setTimeout(() => { s.retry = null; save(path); }, delay);
        settle(s, false);
        onChange(path);
        onError(path, e, s.attempt);
        return;
      }
      s.inflight = null;
      s.saved = Math.max(s.saved, version);
      s.error = null;
      s.attempt = 0;
      settle(s, true);
      if (!s.pending) break;
    }
    onChange(path);
  }

  // Resolves true once the text as of this call is on the server, false if the write failed
  // (a retry is already scheduled in that case).
  function save(path, { keepalive = false } = {}) {
    const s = files.get(path);
    if (!s) return Promise.resolve(true);
    timers.clearTimeout(s.debounce);
    s.debounce = null;
    if (!isDirty(s)) return Promise.resolve(true);
    if (keepalive) s.keepalive = true;
    const done = new Promise((resolve) => s.waiters.push({ version: s.version, resolve }));
    if (s.inflight) {
      if (s.inflightVersion < s.version) s.pending = true;
    } else {
      timers.clearTimeout(s.retry);
      s.retry = null;
      pump(path, s);
    }
    return done;
  }

  return {
    // Called on every edit.
    touch(path) {
      const s = st(path);
      s.version += 1;
      timers.clearTimeout(s.debounce);
      s.debounce = timers.setTimeout(() => { s.debounce = null; save(path); }, delayMs);
      onChange(path);
    },
    save,
    async saveAll() {
      const results = await Promise.all([...files.keys()].map((p) => save(p)));
      return results.every(Boolean);
    },
    version: (path) => files.get(path)?.version ?? 0,
    isDirty: (path) => { const s = files.get(path); return !!s && isDirty(s); },
    hasUnsaved: () => [...files.values()].some(isDirty),
    dirtyPaths: () => [...files].filter(([, s]) => isDirty(s)).map(([p]) => p),
    // {state: 'saved'|'unsaved'|'saving'|'retrying', attempt?, error?, retryAt?}
    status(path) {
      const s = files.get(path);
      if (!s || !isDirty(s)) return { state: 'saved' };
      if (s.inflight) return { state: 'saving' };
      if (s.error) return { state: 'retrying', attempt: s.attempt, error: s.error, retryAt: s.retryAt };
      return { state: 'unsaved' };
    },
    // Drops unsaved edits of a path (user chose Discard, or the file was deleted).
    discard(path) {
      const s = files.get(path);
      if (!s) return;
      timers.clearTimeout(s.debounce);
      timers.clearTimeout(s.retry);
      for (const w of s.waiters) w.resolve(true);
      files.delete(path);
      onChange(path);
    },
    rename(from, to) {
      const s = files.get(from);
      if (!s || from === to) return;
      files.delete(from);
      files.set(to, s);
    },
    dispose() {
      for (const s of files.values()) {
        timers.clearTimeout(s.debounce);
        timers.clearTimeout(s.retry);
      }
      files.clear();
    },
  };
}

// Replaces a buffer with the disk version only if nobody typed into it while the read was in
// flight; returns whether it applied.
export async function reloadIfClean(saver, path, read, apply) {
  if (saver.isDirty(path)) return false;
  const version = saver.version(path);
  const res = await read(path);
  if (saver.isDirty(path) || saver.version(path) !== version) return false;
  return apply(res);
}
