import { describe, it, expect, vi } from 'vitest';
import { createSseParser, openEventStream } from '../../src/renderer/api/sse.js';

const collect = () => {
  const got = [];
  return { got, parser: createSseParser((m) => got.push(m)) };
};

describe('createSseParser', () => {
  it('handles events split at any byte', () => {
    const stream = 'data: {"type":"compile","state":"running"}\n\nevent: fs\ndata: {"type":"fs","paths":["a.tex"]}\n\n';
    for (let cut = 1; cut < stream.length; cut++) {
      const { got, parser } = collect();
      parser.push(stream.slice(0, cut));
      parser.push(stream.slice(cut));
      expect(got.map((m) => JSON.parse(m.data))).toEqual([
        { type: 'compile', state: 'running' },
        { type: 'fs', paths: ['a.tex'] },
      ]);
      expect(got[1].event).toBe('fs');
    }
  });

  it('ignores heartbeat comments and dispatches nothing for them', () => {
    const { got, parser } = collect();
    parser.push(': ping\n\n:\n\n');
    parser.push('data: 1\n');
    parser.push(': keep-alive in the middle\n');
    parser.push('\n');
    expect(got.map((m) => m.data)).toEqual(['1']);
  });

  it('joins multi-line data and accepts CRLF and CR line endings, also split across chunks', () => {
    const { got, parser } = collect();
    parser.push('data: a\r');
    parser.push('\ndata: b\r\n\r');
    parser.push('\ndata:c\r\r');
    expect(got.map((m) => m.data)).toEqual(['a\nb', 'c']);
  });

  it('keeps an incomplete event until its blank line arrives', () => {
    const { got, parser } = collect();
    parser.push('data: {"x":1}\n');
    expect(got).toEqual([]);
    parser.push('\n');
    expect(got).toHaveLength(1);
  });
});

describe('openEventStream', () => {
  const streamOf = (...chunks) => new ReadableStream({
    start(c) {
      const enc = new TextEncoder();
      for (const ch of chunks) c.enqueue(enc.encode(ch));
      c.close();
    },
  });

  it('reconnects with backoff after the stream ends and reports status', async () => {
    const delays = [];
    const queued = [];
    const timers = { setTimeout: (fn, ms) => { delays.push(ms); queued.push(fn); return queued.length; }, clearTimeout() {} };
    const fetchImpl = vi.fn()
      .mockResolvedValueOnce(new Response(streamOf(': hi\n\ndata: {"type":"compile","state":"done"}\n\n'),{ status: 200 }))
      .mockRejectedValueOnce(new TypeError('Failed to fetch'))
      .mockResolvedValue(new Response(new ReadableStream(), { status: 200 }));
    const got = [];
    const status = [];
    const s = openEventStream({ url: '/api/events', fetchImpl, timers, headers: () => ({ 'X-BegBeg-Token': 't' }), onMessage: (e) => got.push(e), onStatus: (u) => status.push(u) });
    await vi.waitFor(() => expect(status).toEqual([true, false]));
    expect(got).toEqual([{ type: 'compile', state: 'done' }]);
    expect(fetchImpl.mock.calls[0][1].headers).toMatchObject({ 'X-BegBeg-Token': 't', Accept: 'text/event-stream' });
    expect(delays).toEqual([1000]);
    queued.shift()();
    // A failure right after the drop waits twice as long.
    await vi.waitFor(() => expect(delays).toEqual([1000, 2000]));
    queued.shift()();
    await vi.waitFor(() => expect(status).toEqual([true, false, true]));
    expect(fetchImpl).toHaveBeenCalledTimes(3);
    s.close();
  });

  it('keeps the hello out of onMessage and sends its client ID as Last-Event-ID on reconnect', async () => {
    const queued = [];
    const timers = { setTimeout: (fn) => { queued.push(fn); return queued.length; }, clearTimeout() {} };
    const hello = 'retry: 2000\nid: c1\nevent: hello\ndata: {"type":"hello","clientId":"c1"}\n\n';
    const fetchImpl = vi.fn()
      .mockResolvedValueOnce(new Response(streamOf(hello, 'id: 7\ndata: {"type":"fs"}\n\n'), { status: 200 }))
      .mockResolvedValue(new Response(new ReadableStream(), { status: 200 }));
    const got = [];
    const hellos = [];
    const status = [];
    const s = openEventStream({ url: '/api/events', fetchImpl, timers, onMessage: (e) => got.push(e), onHello: (id) => hellos.push(id), onStatus: (u) => status.push(u) });
    await vi.waitFor(() => expect(status).toEqual([true, false]));
    expect(got).toEqual([{ type: 'fs' }]);
    expect(hellos).toEqual(['c1']);
    expect(fetchImpl.mock.calls[0][1].headers['Last-Event-ID']).toBeUndefined();
    queued.shift()();
    await vi.waitFor(() => expect(fetchImpl).toHaveBeenCalledTimes(2));
    expect(fetchImpl.mock.calls[1][1].headers['Last-Event-ID']).toBe('c1');
    s.close();
  });

  it('stops on 401 and reports it', async () => {
    const onUnauthorized = vi.fn();
    const fetchImpl = vi.fn(async () => new Response('', { status: 401 }));
    openEventStream({ url: '/api/events', fetchImpl, onMessage: () => {}, onUnauthorized });
    await vi.waitFor(() => expect(onUnauthorized).toHaveBeenCalledOnce());
    expect(fetchImpl).toHaveBeenCalledOnce();
  });
});
