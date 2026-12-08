import { describe, it, expect, vi } from 'vitest';
import { lastGoodOf, fetchLastGoodPdf } from '../../src/renderer/lib/build-sync.js';

const pdf = (buildId) => Object.assign(new Uint8Array([37, 80, 68, 70]), { buildId });

describe('lastGoodOf', () => {
  it('prefers lastGoodBuildId over the latest attempt while running or after an error', () => {
    expect(lastGoodOf({ state: 'running', buildId: 'b9', lastGoodBuildId: 'b8' })).toBe('b8');
    expect(lastGoodOf({ state: 'error', buildId: 'b9', lastGoodBuildId: 'b8' })).toBe('b8');
  });

  it('falls back to buildId only when an older server reports a finished build', () => {
    expect(lastGoodOf({ state: 'done', buildId: 'b9' })).toBe('b9');
    expect(lastGoodOf({ state: 'running', buildId: 'b9' })).toBeNull();
    expect(lastGoodOf({ state: 'error', buildId: 'b9' })).toBeNull();
    expect(lastGoodOf(null)).toBeNull();
  });
});

describe('fetchLastGoodPdf', () => {
  it('asks for the last good build, never the running one', async () => {
    const fetchPdf = vi.fn(async () => pdf('b8'));
    const r = await fetchLastGoodPdf(fetchPdf, { state: 'running', buildId: 'b9', lastGoodBuildId: 'b8' });
    expect(fetchPdf).toHaveBeenCalledWith('b8');
    expect(r.buildId).toBe('b8');
  });

  it('refetches the current PDF when the requested build is no longer retained', async () => {
    const fetchPdf = vi.fn(async (v) => (v ? null : pdf('b10')));
    const r = await fetchLastGoodPdf(fetchPdf, { state: 'error', buildId: 'b9', lastGoodBuildId: 'b8' });
    expect(fetchPdf.mock.calls).toEqual([['b8'], [undefined]]);
    expect(r.buildId).toBe('b10');
  });

  it('uses X-BegBeg-Build when status has no lastGoodBuildId', async () => {
    const r = await fetchLastGoodPdf(async () => pdf('b7'), { state: 'running', buildId: 'b9' });
    expect(r.buildId).toBe('b7');
  });

  it('reports an unknown build for an old server mid-compile, so the next done event reloads', async () => {
    const r = await fetchLastGoodPdf(async () => pdf(null), { state: 'running', buildId: 'b9' });
    expect(r.bytes).not.toBeNull();
    expect(r.buildId).toBeNull();
  });

  it('returns no bytes when there is no PDF', async () => {
    expect(await fetchLastGoodPdf(async () => null, { state: 'idle' })).toEqual({ bytes: null, buildId: null });
  });
});
