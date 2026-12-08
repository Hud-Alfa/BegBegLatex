import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { createAutosave, reloadIfClean, retryDelay } from '../../src/renderer/lib/autosave.js';

// A server whose writes complete only when the test says so, in any order.
function slowServer() {
  const pending = [];
  const disk = {};
  const order = [];
  const write = vi.fn((path, text) => new Promise((resolve, reject) => {
    pending.push({
      path, text,
      ok: () => { disk[path] = text; order.push(text); resolve(); },
      fail: (e = { code: 'ENETWORK', message: 'down' }) => reject(e),
    });
  }));
  return { pending, disk, order, write };
}

const flush = () => new Promise((r) => setImmediate(r));

describe('autosave', () => {
  beforeEach(() => vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'] }));
  afterEach(() => vi.useRealTimers());

  it('keeps one write in flight per path and sends the latest text last', async () => {
    const srv = slowServer();
    const buf = { 'main.tex': 'a' };
    const saver = createAutosave({ write: srv.write, getText: (p) => buf[p] });

    saver.touch('main.tex');
    const first = saver.save('main.tex');
    buf['main.tex'] = 'ab';
    saver.touch('main.tex');
    const second = saver.save('main.tex');
    buf['main.tex'] = 'abc';
    saver.touch('main.tex');
    const third = saver.save('main.tex');

    await flush();
    expect(srv.write).toHaveBeenCalledTimes(1);
    expect(saver.status('main.tex').state).toBe('saving');
    srv.pending[0].ok();
    await expect(first).resolves.toBe(true);
    await flush();
    // The two queued saves were coalesced into one write of the newest text.
    expect(srv.write).toHaveBeenCalledTimes(2);
    expect(srv.pending[1].text).toBe('abc');
    srv.pending[1].ok();
    await expect(Promise.all([second, third])).resolves.toEqual([true, true]);
    expect(srv.order).toEqual(['a', 'abc']);
    expect(srv.disk['main.tex']).toBe('abc');
    expect(saver.isDirty('main.tex')).toBe(false);
  });

  it('debounces edits into one write', async () => {
    const srv = slowServer();
    const buf = { 'a.tex': '' };
    const saver = createAutosave({ write: srv.write, getText: (p) => buf[p], delayMs: 300 });
    for (const t of ['x', 'xy', 'xyz']) { buf['a.tex'] = t; saver.touch('a.tex'); vi.advanceTimersByTime(100); }
    expect(srv.write).not.toHaveBeenCalled();
    vi.advanceTimersByTime(300);
    await flush();
    expect(srv.write).toHaveBeenCalledOnce();
    expect(srv.pending[0].text).toBe('xyz');
  });

  it('keeps the buffer dirty after a failed save and retries with backoff', async () => {
    const srv = slowServer();
    const buf = { 'main.tex': 'draft' };
    const onError = vi.fn();
    const saver = createAutosave({ write: srv.write, getText: (p) => buf[p], onError });

    saver.touch('main.tex');
    const res = saver.save('main.tex');
    await flush();
    srv.pending[0].fail();
    await expect(res).resolves.toBe(false);
    expect(saver.isDirty('main.tex')).toBe(true);
    expect(saver.hasUnsaved()).toBe(true);
    expect(saver.status('main.tex')).toMatchObject({ state: 'retrying', attempt: 1 });
    expect(onError).toHaveBeenCalledWith('main.tex', expect.anything(), 1);

    vi.advanceTimersByTime(999);
    await flush();
    expect(srv.write).toHaveBeenCalledTimes(1);
    vi.advanceTimersByTime(1);
    await flush();
    expect(srv.write).toHaveBeenCalledTimes(2);
    srv.pending[1].fail();
    await flush();
    expect(saver.status('main.tex')).toMatchObject({ state: 'retrying', attempt: 2 });
    vi.advanceTimersByTime(1999);
    await flush();
    expect(srv.write).toHaveBeenCalledTimes(2);
    vi.advanceTimersByTime(1);
    await flush();
    expect(srv.write).toHaveBeenCalledTimes(3);
    srv.pending[2].ok();
    await flush();
    expect(srv.disk['main.tex']).toBe('draft');
    expect(saver.status('main.tex').state).toBe('saved');
  });

  it('caps the retry delay at 30 s', () => {
    expect([0, 1, 2, 3, 4, 5, 6, 10].map(retryDelay)).toEqual([1000, 2000, 4000, 8000, 16000, 30000, 30000, 30000]);
  });

  it('passes keepalive through to the write', async () => {
    const srv = slowServer();
    const saver = createAutosave({ write: srv.write, getText: () => 'x' });
    saver.touch('a.tex');
    saver.save('a.tex', { keepalive: true });
    await flush();
    expect(srv.write).toHaveBeenCalledWith('a.tex', 'x', { keepalive: true });
  });

  it('discard drops the edits and stops retrying', async () => {
    const srv = slowServer();
    const saver = createAutosave({ write: srv.write, getText: () => 'x' });
    saver.touch('a.tex');
    saver.save('a.tex');
    await flush();
    srv.pending[0].fail();
    await flush();
    saver.discard('a.tex');
    expect(saver.hasUnsaved()).toBe(false);
    vi.advanceTimersByTime(60000);
    await flush();
    expect(srv.write).toHaveBeenCalledOnce();
  });
});

describe('autosave during a rename', () => {
  beforeEach(() => vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'] }));
  afterEach(() => vi.useRealTimers());

  it('holds edits typed while a move is in flight and saves them to the new path', async () => {
    const srv = slowServer();
    const buf = { 'old.tex': 'a' };
    const saver = createAutosave({ write: srv.write, getText: (p) => buf[p] ?? null, delayMs: 300 });

    saver.hold('old.tex');
    buf['old.tex'] = 'ab';
    saver.touch('old.tex');
    vi.advanceTimersByTime(300);
    const pending = saver.save('old.tex');
    await flush();
    expect(srv.write).not.toHaveBeenCalled();
    expect(saver.status('old.tex').state).toBe('unsaved');

    // The rename landed: the editor buffer now lives under the new path.
    buf['new.tex'] = buf['old.tex'];
    delete buf['old.tex'];
    saver.rename('old.tex', 'new.tex');
    saver.release('old.tex');
    await flush();
    expect(srv.write).toHaveBeenCalledOnce();
    expect(srv.pending[0].path).toBe('new.tex');
    expect(srv.pending[0].text).toBe('ab');
    srv.pending[0].ok();
    await expect(pending).resolves.toBe(true);
    expect(saver.hasUnsaved()).toBe(false);
    expect(srv.disk['old.tex']).toBeUndefined();
  });

  it('re-keys every path under a moved folder', async () => {
    const srv = slowServer();
    const buf = { 'ch/a.tex': 'x' };
    const saver = createAutosave({ write: srv.write, getText: (p) => buf[p] ?? null, delayMs: 300 });
    saver.hold('ch');
    saver.touch('ch/a.tex');
    vi.advanceTimersByTime(300);
    buf['parts/a.tex'] = 'x';
    delete buf['ch/a.tex'];
    saver.rename('ch', 'parts');
    saver.release('ch');
    await flush();
    expect(srv.pending.map((w) => w.path)).toEqual(['parts/a.tex']);
    expect(saver.dirtyPaths()).toEqual(['parts/a.tex']);
  });

  it('saves to the old path when the move failed', async () => {
    const srv = slowServer();
    const buf = { 'old.tex': 'a' };
    const saver = createAutosave({ write: srv.write, getText: (p) => buf[p] ?? null, delayMs: 300 });
    saver.hold('old.tex');
    saver.touch('old.tex');
    vi.advanceTimersByTime(300);
    saver.release('old.tex');
    await flush();
    expect(srv.pending.map((w) => w.path)).toEqual(['old.tex']);
  });

  it('never reports a missing buffer as saved', async () => {
    const srv = slowServer();
    const saver = createAutosave({ write: srv.write, getText: () => null });
    saver.touch('gone.tex');
    await expect(saver.save('gone.tex')).resolves.toBe(false);
    expect(srv.write).not.toHaveBeenCalled();
    expect(saver.isDirty('gone.tex')).toBe(true);
    expect(saver.status('gone.tex').state).not.toBe('saved');
  });
});

describe('reloadIfClean', () => {
  it('skips the disk version when the buffer was edited during the read', async () => {
    const saver = createAutosave({ write: async () => {}, getText: () => 'typed', delayMs: 10_000 });
    let finishRead;
    const read = () => new Promise((r) => { finishRead = r; });
    const apply = vi.fn(() => true);
    const run = reloadIfClean(saver, 'main.tex', read, apply);
    saver.touch('main.tex');
    finishRead({ encoding: 'utf8', text: 'from disk' });
    await expect(run).resolves.toBe(false);
    expect(apply).not.toHaveBeenCalled();
    saver.dispose();
  });

  it('skips a dirty buffer without reading, and applies to a clean one', async () => {
    const saver = createAutosave({ write: async () => {}, getText: () => 'x', delayMs: 10_000 });
    const read = vi.fn(async () => ({ encoding: 'utf8', text: 'disk' }));
    const apply = vi.fn(() => true);
    await expect(reloadIfClean(saver, 'clean.tex', read, apply)).resolves.toBe(true);
    expect(apply).toHaveBeenCalledWith({ encoding: 'utf8', text: 'disk' });
    saver.touch('dirty.tex');
    await expect(reloadIfClean(saver, 'dirty.tex', read, apply)).resolves.toBe(false);
    expect(read).toHaveBeenCalledOnce();
    saver.dispose();
  });
});
