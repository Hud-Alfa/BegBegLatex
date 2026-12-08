import { describe, it, expect } from 'vitest';
import {
  initialCompileState, reduceCompile, statusLabel, formatDuration, sparklinePoints, HISTORY_SIZE, compileNotice, FIRST_USE_NOTICE,
} from '../../src/renderer/lib/compile-status.js';

const ev = (state, extra = {}) => ({ type: 'compile', projectId: 'p1', state, ...extra });
const run = (events) => events.reduce(reduceCompile, initialCompileState());

describe('reduceCompile', () => {
  it('ignores non-compile events', () => {
    const s = initialCompileState();
    expect(reduceCompile(s, { type: 'fs', paths: ['a'] })).toBe(s);
    expect(reduceCompile(s, null)).toBe(s);
  });

  it('walks queued -> running -> done and records the build', () => {
    const s = run([ev('queued', { phase: 'fast' }), ev('running', { phase: 'fast' }), ev('done', { phase: 'fast', buildId: 'b1', durationMs: 420, counts: { errors: 0, warnings: 1 } })]);
    expect(s).toMatchObject({ state: 'done', phase: 'fast', buildId: 'b1', lastGoodBuildId: 'b1', durationMs: 420, failed: false });
    expect(s.history).toEqual([{ ms: 420, phase: 'fast', ok: true }]);
    expect(statusLabel(s)).toEqual({ text: 'Up to date', tone: 'ok' });
  });

  it('keeps the last good build when a compile fails', () => {
    const s = run([ev('done', { buildId: 'b1', durationMs: 300 }), ev('running', { phase: 'full' }), ev('error', { phase: 'full', durationMs: 900, counts: { errors: 2 } })]);
    expect(s.lastGoodBuildId).toBe('b1');
    expect(s.failed).toBe(true);
    expect(statusLabel(s)).toEqual({ text: '2 errors', tone: 'error' });
    expect(s.history.map((h) => h.ok)).toEqual([true, false]);
  });

  it('a done build with error counts is shown as errors, not up to date', () => {
    const s = run([ev('done', { buildId: 'b2', durationMs: 100, counts: { errors: 1 } })]);
    expect(s.lastGoodBuildId).toBe('b2');
    expect(statusLabel(s)).toEqual({ text: '1 error', tone: 'error' });
    expect(s.history[0].ok).toBe(false);
  });

  it('labels queued and running with the phase', () => {
    expect(statusLabel(run([ev('queued')]))).toEqual({ text: 'Queued', tone: 'busy' });
    expect(statusLabel(run([ev('running', { phase: 'full' })]))).toEqual({ text: 'Compiling (full)', tone: 'busy' });
    expect(statusLabel(initialCompileState())).toEqual({ text: 'Not compiled', tone: 'muted' });
  });

  it('ignores unknown states', () => {
    const s = run([ev('done', { buildId: 'b1', durationMs: 1 })]);
    expect(reduceCompile(s, ev('weird'))).toBe(s);
  });

  it('caps the duration history', () => {
    const events = Array.from({ length: HISTORY_SIZE + 5 }, (_, i) => ev('done', { buildId: `b${i}`, durationMs: i }));
    const s = run(events);
    expect(s.history).toHaveLength(HISTORY_SIZE);
    expect(s.history[0].ms).toBe(5);
  });
});

describe('formatting helpers', () => {
  it('formats durations', () => {
    expect(formatDuration(null)).toBe('');
    expect(formatDuration(420)).toBe('420 ms');
    expect(formatDuration(1530)).toBe('1.5 s');
    expect(formatDuration(125000)).toBe('2 min 5 s');
  });

  it('builds sparkline points inside the box', () => {
    expect(sparklinePoints([], 100, 20)).toBe('');
    const pts = sparklinePoints([0, 10], 100, 20).split(' ').map((p) => p.split(',').map(Number));
    expect(pts).toEqual([[2, 18], [98, 2]]);
  });
});

describe('compileNotice', () => {
  const running = { ...initialCompileState(), state: 'running' };
  it('explains a long first compile only', () => {
    expect(compileNotice(running, { runningForMs: 4999, fresh: true })).toBeNull();
    expect(compileNotice(running, { runningForMs: 5000, fresh: true })).toBe(FIRST_USE_NOTICE);
    expect(compileNotice(running, { runningForMs: 60000, fresh: false })).toBeNull();
    expect(compileNotice({ ...running, state: 'done' }, { runningForMs: 60000, fresh: true })).toBeNull();
  });
});
