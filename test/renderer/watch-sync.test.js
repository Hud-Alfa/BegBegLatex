import { describe, it, expect, vi } from 'vitest';
import { createRewatcher } from '../../src/renderer/lib/watch-sync.js';

describe('createRewatcher', () => {
  it('watches on the first hello without reloading', () => {
    const watch = vi.fn();
    const reload = vi.fn();
    createRewatcher({ watch, reload })('c1');
    expect(watch).toHaveBeenCalledOnce();
    expect(reload).not.toHaveBeenCalled();
  });

  it('re-watches and reloads after a reconnect with a new client id', () => {
    const watch = vi.fn();
    const reload = vi.fn();
    const onHello = createRewatcher({ watch, reload });
    onHello('c1');
    onHello('c2');
    expect(watch).toHaveBeenCalledTimes(2);
    expect(reload).toHaveBeenCalledOnce();
  });

  it('keeps the counted watch on a reconnect with the same id but still reloads', () => {
    const watch = vi.fn();
    const reload = vi.fn();
    const onHello = createRewatcher({ watch, reload });
    onHello('c1');
    onHello('c1');
    expect(watch).toHaveBeenCalledOnce();
    expect(reload).toHaveBeenCalledOnce();
  });
});
