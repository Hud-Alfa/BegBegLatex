import { describe, it, expect, vi } from 'vitest';
import { createHttpApi, toApiError, isTextResponse } from '../../src/renderer/api/client.js';

const res = (status, body, headers = {}) => new Response(body, { status, statusText: status === 500 ? 'Internal Server Error' : '', headers });

describe('toApiError', () => {
  it('reads {error:{code,message}}', async () => {
    const e = await toApiError(res(400, JSON.stringify({ error: { code: 'EINVAL', message: 'bad path' } })));
    expect(e).toEqual({ code: 'EINVAL', message: 'bad path', status: 400 });
  });

  it('reads flat {code,message}', async () => {
    const e = await toApiError(res(409, JSON.stringify({ code: 'ENOREPO', message: 'Not a git repository' })));
    expect(e).toMatchObject({ code: 'ENOREPO', message: 'Not a git repository' });
  });

  it('reads {error:"text"} and falls back to HTTP_<status>', async () => {
    const e = await toApiError(res(403, JSON.stringify({ error: 'forbidden' })));
    expect(e).toEqual({ code: 'HTTP_403', message: 'forbidden', status: 403 });
  });

  it('uses a plain text body as the message', async () => {
    const e = await toApiError(res(500, 'boom\n'));
    expect(e).toMatchObject({ code: 'HTTP_500', message: 'boom' });
  });

  it('falls back to statusText for an empty body', async () => {
    const e = await toApiError(res(500, ''));
    expect(e.message).toBe('Internal Server Error');
  });
});

describe('createHttpApi', () => {
  it('sends same-origin credentials and JSON bodies', async () => {
    const fetchImpl = vi.fn(async () => res(200, JSON.stringify({ id: 'p1' })));
    const api = createHttpApi({ fetchImpl });
    expect(await api.projects.create({ name: 'A', template: 'article' })).toEqual({ id: 'p1' });
    const [url, init] = fetchImpl.mock.calls[0];
    expect(url).toBe('/api/projects');
    expect(init.method).toBe('POST');
    expect(init.credentials).toBe('same-origin');
    expect(JSON.parse(init.body)).toEqual({ name: 'A', template: 'article' });
  });

  it('maps a network failure to ENETWORK', async () => {
    const api = createHttpApi({ fetchImpl: async () => { throw new TypeError('Failed to fetch'); } });
    await expect(api.projects.list()).rejects.toMatchObject({ code: 'ENETWORK' });
  });

  it('maps a server error to {code,message}', async () => {
    const api = createHttpApi({ fetchImpl: async () => res(404, JSON.stringify({ error: { code: 'ENOENT', message: 'no such file' } })) });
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

  it('uploads files as multipart form data', async () => {
    const fetchImpl = vi.fn(async () => res(200, '[]'));
    const api = createHttpApi({ fetchImpl });
    await api.files.upload('p1', 'images', [new File(['x'], 'a.png')]);
    const [url, init] = fetchImpl.mock.calls[0];
    expect(url).toBe('/api/projects/p1/upload?dir=images');
    expect(init.body).toBeInstanceOf(FormData);
    expect(init.headers['Content-Type']).toBeUndefined();
  });

  it('shares one EventSource and parses JSON events', () => {
    const instances = [];
    class FakeES {
      constructor(url) { this.url = url; this.closed = false; instances.push(this); }
      addEventListener() {}
      close() { this.closed = true; }
    }
    const api = createHttpApi({ fetchImpl: vi.fn(), EventSourceImpl: FakeES });
    const got = [];
    const off1 = api.events.on((e) => got.push(e));
    const off2 = api.events.on(() => {});
    expect(instances).toHaveLength(1);
    expect(instances[0].url).toBe('/api/events');
    instances[0].onmessage({ data: JSON.stringify({ type: 'compile', state: 'queued' }) });
    instances[0].onmessage({ data: 'not json' });
    expect(got).toEqual([{ type: 'compile', state: 'queued' }]);
    off1();
    expect(instances[0].closed).toBe(false);
    off2();
    expect(instances[0].closed).toBe(true);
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
