import { describe, it, expect, vi } from 'vitest';
import { createHttpApi, toApiError, isTextResponse } from '../../src/renderer/api/client.js';

const res = (status, body, headers = {}) => new Response(body, { status, statusText: status === 500 ? 'Internal Server Error' : '', headers });

describe('toApiError', () => {
  it('reads {code,message}', async () => {
    const e = await toApiError(res(409, JSON.stringify({ code: 'ENOREPO', message: 'Not a git repository' })));
    expect(e).toEqual({ code: 'ENOREPO', message: 'Not a git repository', status: 409 });
  });

  it('falls back to HTTP_<status> and statusText for a non-JSON body', async () => {
    const e = await toApiError(res(500, 'boom'));
    expect(e).toEqual({ code: 'HTTP_500', message: 'Internal Server Error', status: 500 });
  });
});

describe('createHttpApi', () => {
  it('sends the session token header and JSON bodies, never a token in the URL', async () => {
    const fetchImpl = vi.fn(async () => res(200, JSON.stringify({ id: 'p1' })));
    const api = createHttpApi({ fetchImpl, getToken: () => 'tok' });
    expect(await api.projects.create({ name: 'A', template: 'article' })).toEqual({ id: 'p1' });
    const [url, init] = fetchImpl.mock.calls[0];
    expect(url).toBe('/api/projects');
    expect(init.method).toBe('POST');
    expect(init.headers['X-BegBeg-Token']).toBe('tok');
    expect(init.credentials).toBeUndefined();
    expect(JSON.parse(init.body)).toEqual({ name: 'A', template: 'article' });
  });

  it('reports a 401 to onUnauthorized', async () => {
    const onUnauthorized = vi.fn();
    const api = createHttpApi({ fetchImpl: async () => res(401, JSON.stringify({ code: 'EAUTH', message: 'no' })), onUnauthorized });
    await expect(api.app.info()).rejects.toMatchObject({ code: 'EAUTH', status: 401 });
    expect(onUnauthorized).toHaveBeenCalledOnce();
  });

  it('marks writes as keepalive only when asked', async () => {
    const fetchImpl = vi.fn(async () => res(204, null));
    const api = createHttpApi({ fetchImpl, getToken: () => 't' });
    await api.files.write('p1', 'main.tex', 'x');
    await api.files.write('p1', 'main.tex', 'y', { keepalive: true });
    expect(fetchImpl.mock.calls[0][1].keepalive).toBeUndefined();
    expect(fetchImpl.mock.calls[1][1]).toMatchObject({ method: 'PUT', keepalive: true, body: 'y' });
  });

  it('downloads the PDF and export zip through fetch with the header', async () => {
    const fetchImpl = vi.fn(async (url) => (url.includes('/pdf')
      ? res(200, new Uint8Array([37, 80, 68, 70]), { 'content-type': 'application/pdf' })
      : res(200, new Uint8Array([80, 75]), { 'content-type': 'application/zip' })));
    const api = createHttpApi({ fetchImpl, getToken: () => 'tok' });
    expect([...await api.compile.pdf('p1', 'b7')]).toEqual([37, 80, 68, 70]);
    const zip = await api.projects.exportZip('p1');
    expect(zip.size).toBe(2);
    expect(fetchImpl.mock.calls.map(([u]) => u)).toEqual(['/api/projects/p1/pdf?v=b7', '/api/projects/p1/export']);
    for (const [, init] of fetchImpl.mock.calls) expect(init.headers['X-BegBeg-Token']).toBe('tok');
  });

  it('returns the files map of a snapshot', async () => {
    const api = createHttpApi({ fetchImpl: async () => res(200, JSON.stringify({ files: { 'main.tex': 'x' } })) });
    expect(await api.history.files('p1', 's1')).toEqual({ 'main.tex': 'x' });
  });

  it('maps a network failure to ENETWORK', async () => {
    const api = createHttpApi({ fetchImpl: async () => { throw new TypeError('Failed to fetch'); } });
    await expect(api.projects.list()).rejects.toMatchObject({ code: 'ENETWORK' });
  });

  it('maps a server error to {code,message}', async () => {
    const api = createHttpApi({ fetchImpl: async () => res(404, JSON.stringify({ code: 'ENOENT', message: 'no such file' })) });
    await expect(api.files.tree('p1')).rejects.toEqual({ code: 'ENOENT', message: 'no such file', status: 404 });
  });

  it('rejects unreadable JSON with EBADRESPONSE', async () => {
    const api = createHttpApi({ fetchImpl: async () => res(200, '<html>') });
    await expect(api.app.info()).rejects.toMatchObject({ code: 'EBADRESPONSE' });
  });

  it('reads text files as text and others as bytes', async () => {
    const fetchImpl = vi.fn(async (url) => (url.includes('main.tex')
      ? res(200, '\\documentclass{article}', { 'content-type': 'text/x-tex; charset=utf-8' })
      : res(200, new Uint8Array([137, 80, 78, 71]), { 'content-type': 'image/png' })));
    const api = createHttpApi({ fetchImpl });
    expect(await api.files.read('p1', 'main.tex')).toEqual({ encoding: 'utf8', text: '\\documentclass{article}' });
    const img = await api.files.read('p1', 'a b/plot.png');
    expect(img.encoding).toBe('binary');
    expect([...img.data]).toEqual([137, 80, 78, 71]);
    expect(fetchImpl.mock.calls[1][0]).toBe('/api/projects/p1/file?path=a+b%2Fplot.png');
  });

  it('returns null for a missing PDF instead of throwing', async () => {
    const api = createHttpApi({ fetchImpl: async () => res(404, '') });
    expect(await api.compile.pdf('p1', 'b1')).toBeNull();
  });

  it('posts watch and unwatch for a project', async () => {
    const fetchImpl = vi.fn(async () => res(204, null));
    const api = createHttpApi({ fetchImpl });
    await api.projects.watch('p 1');
    await api.projects.unwatch('p 1');
    expect(fetchImpl.mock.calls.map(([u, i]) => `${i.method} ${u}`)).toEqual(['POST /api/projects/p%201/watch', 'POST /api/projects/p%201/unwatch']);
  });

  it('sends X-BegBeg-Client on watch and unwatch once the stream said hello', async () => {
    const enc = new TextEncoder();
    const body = new ReadableStream({
      start(c) { c.enqueue(enc.encode('id: c9\nevent: hello\ndata: {"type":"hello","clientId":"c9"}\n\n')); },
    });
    const fetchImpl = vi.fn(async (u) => (u === '/api/events'
      ? new Response(body, { status: 200 })
      : res(204, null)));
    const api = createHttpApi({ fetchImpl });
    const hold = [];
    const off = api.events.on((e) => hold.push(e));
    await vi.waitFor(async () => {
      await api.projects.watch('p1');
      expect(fetchImpl.mock.calls.at(-1)[1].headers['X-BegBeg-Client']).toBe('c9');
    });
    await api.projects.unwatch('p1');
    expect(fetchImpl.mock.calls.at(-1)[1].headers['X-BegBeg-Client']).toBe('c9');
    expect(hold).toEqual([]);
    off();
  });

  it('omits X-BegBeg-Client before a client ID is known', async () => {
    const fetchImpl = vi.fn(async () => res(204, null));
    const api = createHttpApi({ fetchImpl });
    await api.projects.watch('p1');
    expect(fetchImpl.mock.calls[0][1].headers['X-BegBeg-Client']).toBeUndefined();
  });

  it('uploads files as multipart form data', async () => {
    const fetchImpl = vi.fn(async () => res(200, '[]'));
    const api = createHttpApi({ fetchImpl });
    await api.files.upload('p1', 'images', [new File(['x'], 'a.png')]);
    const [url, init] = fetchImpl.mock.calls[0];
    expect(url).toBe('/api/projects/p1/upload?dir=images');
    expect(init.body).toBeInstanceOf(FormData);
    expect(init.headers['Content-Type']).toBeUndefined();
  });

  it('shares one event stream, sends the header and parses JSON events', async () => {
    const enc = new TextEncoder();
    let push;
    const body = new ReadableStream({ start(c) { push = c; } });
    const fetchImpl = vi.fn(async () => new Response(body, { status: 200, headers: { 'content-type': 'text/event-stream' } }));
    const api = createHttpApi({ fetchImpl, getToken: () => 'tok' });
    const got = [];
    const up = [];
    const off1 = api.events.on((e) => got.push(e));
    const off2 = api.events.onConnection((v) => up.push(v));
    expect(fetchImpl).toHaveBeenCalledOnce();
    const [url, init] = fetchImpl.mock.calls[0];
    expect(url).toBe('/api/events');
    expect(init.headers['X-BegBeg-Token']).toBe('tok');
    push.enqueue(enc.encode('data: {"type":"compile","state":"queued"}\n\ndata: not json\n\n'));
    await vi.waitFor(() => expect(got).toEqual([{ type: 'compile', state: 'queued' }]));
    expect(up).toEqual([true]);
    off1();
    expect(init.signal.aborted).toBe(false);
    off2();
    expect(init.signal.aborted).toBe(true);
  });
});

describe('build-aware PDF and hello', () => {
  it('reads X-BegBeg-Build from the PDF response', async () => {
    const fetchImpl = vi.fn(async () => res(200, new Uint8Array([37, 80]), { 'content-type': 'application/pdf', 'X-BegBeg-Build': 'b8' }));
    const api = createHttpApi({ fetchImpl, getToken: () => 'tok' });
    const bytes = await api.compile.pdf('p1');
    expect([...bytes]).toEqual([37, 80]);
    expect(bytes.buildId).toBe('b8');
  });

  it('reports each hello so the workspace can re-watch with the new client id', async () => {
    const enc = new TextEncoder();
    let push;
    const body = new ReadableStream({ start(c) { push = c; } });
    const fetchImpl = vi.fn(async (u, init) => (u === '/api/events'
      ? new Response(body, { status: 200, headers: { 'content-type': 'text/event-stream' } })
      : res(204, null)));
    const api = createHttpApi({ fetchImpl, getToken: () => 'tok' });
    const ids = [];
    const off = api.events.onHello((id) => ids.push(id));
    push.enqueue(enc.encode('event: hello\nid: c1\ndata: {"type":"hello","clientId":"c1"}\n\n'));
    await vi.waitFor(() => expect(ids).toEqual(['c1']));
    await api.projects.watch('p1');
    const watchCall = fetchImpl.mock.calls.find(([u]) => u.endsWith('/watch'));
    expect(Object.values(watchCall[1].headers)).toContain('c1');
    off();
  });
});

describe('isTextResponse', () => {
  it('trusts text content types and falls back to the extension', () => {
    expect(isTextResponse('text/plain; charset=utf-8', 'x.png')).toBe(true);
    expect(isTextResponse('application/octet-stream', 'refs.bib')).toBe(true);
    expect(isTextResponse('application/octet-stream', 'font.otf')).toBe(false);
    expect(isTextResponse('image/png', 'plot.png')).toBe(false);
  });
});
