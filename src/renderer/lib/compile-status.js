// Pure state for the continuous compile UI, driven by SSE compile events:
// {type:'compile', projectId, state:'queued'|'running'|'done'|'error', phase, buildId, durationMs, counts}.

export const HISTORY_SIZE = 20;

export function initialCompileState() {
  return { state: 'idle', phase: null, buildId: null, lastGoodBuildId: null, durationMs: null, counts: null, history: [], failed: false };
}

export function reduceCompile(s, ev) {
  if (!ev || ev.type !== 'compile') return s;
  const next = { ...s, state: ev.state, phase: ev.phase || s.phase };
  if (ev.lastGoodBuildId) next.lastGoodBuildId = ev.lastGoodBuildId;
  if (ev.state === 'queued' || ev.state === 'running') return next;
  if (ev.state !== 'done' && ev.state !== 'error') return s;
  next.counts = ev.counts || null;
  next.durationMs = typeof ev.durationMs === 'number' ? ev.durationMs : null;
  next.failed = ev.state === 'error';
  if (ev.buildId) next.buildId = ev.buildId;
  if (ev.state === 'done' && ev.buildId) next.lastGoodBuildId = ev.buildId;
  if (next.durationMs != null) {
    next.history = [...s.history, { ms: next.durationMs, phase: ev.phase || null, ok: ev.state === 'done' && !errorCount(next) }].slice(-HISTORY_SIZE);
  }
  return next;
}

export const errorCount = (s) => (s.counts ? s.counts.errors || 0 : 0);

export function formatDuration(ms) {
  if (ms == null) return '';
  if (ms < 1000) return `${Math.round(ms)} ms`;
  if (ms < 60000) return `${(ms / 1000).toFixed(1)} s`;
  const m = Math.floor(ms / 60000);
  return `${m} min ${Math.round((ms % 60000) / 1000)} s`;
}

// Short label and tone for the status pill next to Recompile.
export function statusLabel(s) {
  if (s.state === 'queued') return { text: 'Queued', tone: 'busy' };
  if (s.state === 'running') return { text: s.phase ? `Compiling (${s.phase})` : 'Compiling', tone: 'busy' };
  if (s.state === 'idle') return { text: 'Not compiled', tone: 'muted' };
  const errs = errorCount(s);
  if (s.failed) return { text: errs ? `${errs} error${errs === 1 ? '' : 's'}` : 'Compile failed', tone: 'error' };
  if (errs) return { text: `${errs} error${errs === 1 ? '' : 's'}`, tone: 'error' };
  return { text: 'Up to date', tone: 'ok' };
}

// SVG polyline points for a duration sparkline, scaled to max so a slow outlier stays visible.
export function sparklinePoints(values, width, height, pad = 2) {
  if (!values.length) return '';
  const max = Math.max(...values, 1);
  const step = values.length > 1 ? (width - pad * 2) / (values.length - 1) : 0;
  return values.map((v, i) => {
    const x = values.length > 1 ? pad + i * step : width / 2;
    const y = height - pad - (v / max) * (height - pad * 2);
    return `${x.toFixed(1)},${y.toFixed(1)}`;
  }).join(' ');
}

export const FIRST_USE_NOTICE_MS = 5000;
export const FIRST_USE_NOTICE = 'Downloading LaTeX packages on first use — this can take a couple of minutes';

// Tectonic fetches packages during the first compile and reports no progress meanwhile, so a long
// first compile gets an explanation. fresh: no compile has finished since the session or engine started.
export function compileNotice(s, { runningForMs, fresh }) {
  if (s.state !== 'running' || !fresh || runningForMs < FIRST_USE_NOTICE_MS) return null;
  return FIRST_USE_NOTICE;
}
