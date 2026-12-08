import { describe, it, expect, vi } from 'vitest';
import { bootSession, takeNonce, TOKEN_KEY } from '../../src/renderer/api/auth.js';
import { createHttpApi } from '../../src/renderer/api/client.js';

function memoryStorage(init = {}) {
  const m = new Map(Object.entries(init));
  return { getItem: (k) => (m.has(k) ? m.get(k) : null), setItem: (k, v) => m.set(k, String(v)), removeItem: (k) => m.delete(k) };
}

const fakeLocation = (hash) => ({ pathname: '/', search: '', hash });

describe('auth boot', () => {
  it('trades the hash nonce for a token, strips the hash and sends the token on every request', async () => {
    const loc = fakeLocation('#n=abc123');
    const hist = { replaceState: vi.fn() };
    const storage = memoryStorage();
    const fetchImpl = vi.fn(async (url, init) => {
      if (url === '/api/session') return new Response(JSON.stringify({ token: 'tok-1' }), { status: 200 });
      return new Response(JSON.stringify({ version: '1' }), { status: 200 });
    });

    const token = await bootSession({ location: loc, history: hist, storage, fetchImpl });
    expect(token).toBe('tok-1');
    expect(hist.replaceState).toHaveBeenCalledWith(null, '', '/');
    // The nonce is gone from the URL before the session request goes out.
    expect(hist.replaceState.mock.invocationCallOrder[0]).toBeLessThan(fetchImpl.mock.invocationCallOrder[0]);
    const [url, init] = fetchImpl.mock.calls[0];
    expect(url).toBe('/api/session');
    expect(init.method).toBe('POST');
    expect(JSON.parse(init.body)).toEqual({ nonce: 'abc123' });
    expect(storage.getItem(TOKEN_KEY)).toBe('tok-1');

    const api = createHttpApi({ fetchImpl, getToken: () => token });
    await api.app.info();
    const [infoUrl, infoInit] = fetchImpl.mock.calls[1];
    expect(infoUrl).toBe('/api/info');
    expect(infoInit.headers['X-BegBeg-Token']).toBe('tok-1');
    expect(infoUrl).not.toContain('tok-1');
  });

  it('reuses the stored token on reload without a nonce', async () => {
    const fetchImpl = vi.fn();
    const hist = { replaceState: vi.fn() };
    const token = await bootSession({ location: fakeLocation(''), history: hist, storage: memoryStorage({ [TOKEN_KEY]: 'old' }), fetchImpl });
    expect(token).toBe('old');
    expect(fetchImpl).not.toHaveBeenCalled();
    expect(hist.replaceState).not.toHaveBeenCalled();
  });

  it('returns null without a nonce or a stored token', async () => {
    const token = await bootSession({ location: fakeLocation(''), history: { replaceState() {} }, storage: memoryStorage(), fetchImpl: vi.fn() });
    expect(token).toBeNull();
  });

  it('falls back to the stored token when the nonce is spent', async () => {
    const fetchImpl = vi.fn(async () => new Response(JSON.stringify({ code: 'ENONCE', message: 'used' }), { status: 401 }));
    const token = await bootSession({ location: fakeLocation('#n=used'), history: { replaceState() {} }, storage: memoryStorage({ [TOKEN_KEY]: 'kept' }), fetchImpl });
    expect(token).toBe('kept');
  });

  it('keeps other fragment parameters', () => {
    const hist = { replaceState: vi.fn() };
    expect(takeNonce({ pathname: '/x', search: '?a=1', hash: '#n=1&p=2' }, hist)).toBe('1');
    expect(hist.replaceState).toHaveBeenCalledWith(null, '', '/x?a=1#p=2');
  });
});
