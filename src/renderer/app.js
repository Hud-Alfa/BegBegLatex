import { createApi } from './api/client.js';
import { Dashboard } from './dashboard.js';
import { Workspace } from './workspace.js';
import { settingsDialog, shortcutsDialog } from './panels/dialogs.js';
import { stateView, toastError, confirmDialog } from './ui/overlay.js';
import { h, clear, errorMessage } from './ui/dom.js';

const APP_NAME = 'BegBegLatex';
const DEFAULT_PREFS = {
  theme: 'light', fontSize: 14, keymap: 'default', wrap: true, autoCompile: true,
  compileDelayMs: 800, fullPassIdleMs: 3000, compileTimeoutSec: 0, spellcheck: false, pdfDarkMode: false,
};
// Not part of the server prefs contract; kept per browser.
const LOCAL_PREFS = ['authorName'];

const app = {
  api: null,
  root: document.getElementById('app'),
  prefs: { ...DEFAULT_PREFS },
  info: { engines: {}, git: true },
  platform: 'darwin',
  workspace: null,
  dashboard: null,
  connection: null,
};

const darkQuery = window.matchMedia('(prefers-color-scheme: dark)');

function applyTheme() {
  const t = app.prefs.theme === 'system' ? (darkQuery.matches ? 'dark' : 'light') : app.prefs.theme;
  document.documentElement.dataset.theme = t === 'dark' ? 'dark' : 'light';
  return t;
}

darkQuery.addEventListener('change', () => {
  if (app.prefs.theme !== 'system') return;
  const t = applyTheme();
  app.workspace?.setPrefs({ ...app.prefs, theme: t });
});

function loadLocalPrefs() {
  const out = {};
  for (const k of LOCAL_PREFS) {
    const v = localStorage.getItem(`pref.${k}`);
    if (v !== null) out[k] = v;
  }
  return out;
}

async function setPrefs(partial) {
  const local = {};
  const remote = {};
  for (const [k, v] of Object.entries(partial)) (LOCAL_PREFS.includes(k) ? local : remote)[k] = v;
  for (const [k, v] of Object.entries(local)) localStorage.setItem(`pref.${k}`, v);
  if (Object.keys(remote).length) {
    const serverPrefs = Object.fromEntries(Object.entries({ ...app.prefs, ...remote }).filter(([k]) => !LOCAL_PREFS.includes(k)));
    const res = await app.api.app.setPrefs(serverPrefs);
    app.prefs = { ...app.prefs, ...remote, ...(res && typeof res === 'object' ? res : {}) };
  }
  app.prefs = { ...app.prefs, ...local };
  const t = applyTheme();
  return { ...app.prefs, theme: t };
}

async function quit() {
  const ok = await confirmDialog({
    title: `Quit ${APP_NAME}?`,
    message: 'Unsaved edits are saved first. Compiles in progress are stopped.',
    confirmText: 'Quit',
  });
  if (!ok) return;
  try {
    await app.workspace?.saveAll();
    await app.api.app.quit();
  } catch (e) {
    // A dropped connection here usually means the server already exited.
    if (e?.code !== 'ENETWORK') { toastError('Could not quit', e); return; }
  }
  app.workspace?.disposers.forEach((d) => d());
  app.workspace = null;
  document.querySelector('.connection-banner')?.remove();
  document.title = `${APP_NAME} has quit`;
  clear(app.root).append(h('main', { class: 'quit-screen' },
    h('h1', { class: 'brand' }, APP_NAME),
    h('p', {}, `${APP_NAME} has stopped. You can close this tab.`),
    h('p', { class: 'muted' }, `Open ${APP_NAME} again to continue working.`)));
}

async function showDashboard() {
  if (app.workspace) {
    await app.workspace.dispose();
    app.workspace = null;
  }
  document.title = APP_NAME;
  app.dashboard ||= new Dashboard({
    api: app.api,
    onOpen: (id) => openProject(id),
    onQuit: () => quit(),
    onSettings: () => settingsDialog({
      prefs: app.prefs, project: null, info: app.info, texFiles: [],
      onPrefs: (p) => setPrefs(p).catch((e) => toastError('Could not save preferences', e)),
      onProject: () => {},
    }),
  });
  clear(app.root).append(app.dashboard.el);
  await app.dashboard.refresh();
}

async function openProject(id) {
  if (app.workspace) await app.workspace.dispose();
  const ws = new Workspace({
    api: app.api, app, projectId: id,
    prefs: { ...app.prefs, theme: applyTheme() },
    info: app.info,
    platform: app.platform,
    onExit: () => showDashboard(),
    onPrefs: setPrefs,
    onQuit: () => quit(),
  });
  app.workspace = ws;
  await ws.mount(app.root);
  if (ws.project) document.title = `${ws.project.name} - ${APP_NAME}`;
}

function watchConnection() {
  const banner = h('div', { class: 'connection-banner', role: 'alert', hidden: true },
    `Lost the connection to ${APP_NAME}. Retrying. If you quit the app, open it again.`);
  document.body.append(banner);
  let timer = null;
  app.api.events.onConnection((up) => {
    clearTimeout(timer);
    // Brief reconnects are normal for SSE; only report an outage that lasts.
    if (up) banner.hidden = true;
    else timer = setTimeout(() => { banner.hidden = false; }, 3000);
  });
}

async function boot() {
  try {
    // The startup URL carries the session token; the server has turned it into a cookie by now.
    const url = new URL(location.href);
    if (url.searchParams.has('t')) {
      url.searchParams.delete('t');
      history.replaceState(null, '', url.pathname + url.search + url.hash);
    }
    app.api = await createApi();
    if (app.api.kind === 'mock') window.__begbeg = app;
    const [prefs, info] = await Promise.all([
      app.api.app.getPrefs().catch(() => ({})),
      app.api.app.info().catch(() => null),
    ]);
    app.prefs = { ...DEFAULT_PREFS, ...(prefs || {}), ...loadLocalPrefs() };
    app.info = info || app.info;
    app.platform = info?.os || (/mac/i.test(navigator.platform) ? 'darwin' : 'windows');
    document.documentElement.dataset.platform = app.platform;
    applyTheme();
    watchConnection();
    // Drops outside the file tree must not navigate the tab to the file.
    window.addEventListener('dragover', (e) => e.preventDefault());
    window.addEventListener('drop', (e) => e.preventDefault());
    window.addEventListener('beforeunload', () => { app.workspace?.saveAll(); });
    window.addEventListener('keydown', (e) => {
      if (app.workspace || e.defaultPrevented) return;
      const mod = app.platform === 'darwin' ? e.metaKey : e.ctrlKey;
      if (mod && e.shiftKey && (e.key === '/' || e.key === '?')) { e.preventDefault(); shortcutsDialog(app.platform === 'darwin' ? 'Cmd' : 'Ctrl'); }
    });
    await showDashboard();
  } catch (e) {
    clear(app.root).append(h('div', { class: 'workspace-loading' }, stateView('error', `${APP_NAME} could not start: ${errorMessage(e)}`)));
  }
}

boot();
