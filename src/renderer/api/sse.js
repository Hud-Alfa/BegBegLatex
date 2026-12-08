// Server-sent events over fetch, because EventSource cannot send the X-BegBeg-Token header.
import { retryDelay } from '../lib/autosave.js';

// Incremental parser for the text/event-stream format. Feed decoded text chunks in any split;
// onMessage receives {event, data, id} for every complete event. Comment lines (heartbeats) are dropped.
export function createSseParser(onMessage) {
  let buf = '';
  let skipLF = false;
  let data = [];
  let event = '';
  let lastId = '';

  function line(l) {
    if (l === '') {
      if (data.length) onMessage({ event: event || 'message', data: data.join('\n'), id: lastId });
      data = [];
      event = '';
      return;
    }
    if (l[0] === ':') return;
    const i = l.indexOf(':');
    const field = i < 0 ? l : l.slice(0, i);
    let value = i < 0 ? '' : l.slice(i + 1);
    if (value[0] === ' ') value = value.slice(1);
    if (field === 'data') data.push(value);
    else if (field === 'event') event = value;
    else if (field === 'id') lastId = value;
  }

  return {
    push(chunk) {
      let s = chunk;
      // A CRLF split across two chunks: the CR already ended the line.
      if (skipLF && s[0] === '\n') s = s.slice(1);
      skipLF = false;
      buf += s;
      let start = 0;
      for (let i = 0; i < buf.length; i++) {
        const c = buf[i];
        if (c !== '\n' && c !== '\r') continue;
        line(buf.slice(start, i));
        if (c === '\r') {
          if (i + 1 === buf.length) skipLF = true;
          else if (buf[i + 1] === '\n') i++;
        }
        start = i + 1;
      }
      buf = buf.slice(start);
    },
  };
}

// Keeps one stream open and reconnects with backoff. onStatus(true) after every successful
// (re)connect, onStatus(false) when the stream drops. A 401 stops reconnecting.
// The server's first event is a hello carrying this client's ID. It goes to onHello, not onMessage,
// and is sent back as Last-Event-ID on reconnect so the server keeps the client's watches.
export function openEventStream({ url, fetchImpl, headers = () => ({}), onMessage, onHello = () => {}, onStatus = () => {}, onUnauthorized = () => {}, timers = globalThis }) {
  let clientId = '';
  let closed = false;
  let ctrl = null;
  let timer = null;
  let attempt = 0;
  let up = null;

  const setUp = (v) => {
    if (v === up) return;
    up = v;
    onStatus(v);
  };

  async function run() {
    ctrl = new AbortController();
    try {
      const reqHeaders = { ...headers(), Accept: 'text/event-stream' };
      if (clientId) reqHeaders['Last-Event-ID'] = clientId;
      const res = await fetchImpl(url, { headers: reqHeaders, signal: ctrl.signal, cache: 'no-store' });
      if (res.status === 401) {
        closed = true;
        setUp(false);
        onUnauthorized();
        return;
      }
      if (!res.ok || !res.body) throw new Error(`HTTP ${res.status}`);
      attempt = 0;
      setUp(true);
      const parser = createSseParser((m) => {
        let ev;
        try { ev = JSON.parse(m.data); } catch { return; }
        if (!ev || typeof ev !== 'object') return;
        if (ev.type === 'hello') {
          // The server expects the client ID itself back, not the id of the latest event.
          const id = typeof ev.clientId === 'string' ? ev.clientId : '';
          if (id) { clientId = id; onHello(id); }
          return;
        }
        onMessage(ev);
      });
      const reader = res.body.getReader();
      const dec = new TextDecoder();
      for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        parser.push(dec.decode(value, { stream: true }));
      }
    } catch {
      // Dropped or refused; reconnect below.
    }
    if (closed) return;
    setUp(false);
    timer = timers.setTimeout(run, retryDelay(attempt++));
  }

  run();
  return {
    close() {
      closed = true;
      timers.clearTimeout(timer);
      ctrl?.abort();
    },
  };
}
