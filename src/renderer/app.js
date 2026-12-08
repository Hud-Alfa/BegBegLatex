import { createHttpApi } from './api/client.js';
import { bootSession, forgetSession } from './api/auth.js';
import { Dashboard } from './dashboard.js';
import { Workspace } from './workspace.js';
import { settingsDialog, shortcutsDialog } from './panels/dialogs.js';
import { stateView, toastError, confirmDialog, actionToast, closeMenus } from './ui/overlay.js';
import { closePopover } from './panels/compile-ui.js';
import { h, clear, errorMessage } from './ui/dom.js';
import { migrateLegacyPrefs } from './lib/legacy-prefs.js';

const APP_NAME = 'BegBegLatex';
const DEFAULT_PREFS = {
  theme: 'light', fontSize: 14, keymap: 'default', wrap: true, autoCompile: true,
  compileDelayMs: 800, fullPassIdleMs: 3000, compileTimeoutSec: 0, spellcheck: false, pdfDarkMode: false,
};
// Kept per browser. authorName moved to the server prefs (git needs it); a name saved only in
// this browser by an older version is still read as a fallback.
const LOCAL_PREFS = [];
const LEGACY_LOCAL_PREFS = ['authorName', 'authorEmail'];

const app = {
  api: null,
  root: document.getElementById('app'),
  prefs: { ...DEFAULT_PREFS },
  info: { engines: {}, git: true },
  platform: 'darwin',
  workspace: null,
  dashboard: null,
  connection: null,
  // False until a compile finishes in this tab; the first one may download packages for minutes.
  compiledOnce: false,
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
  for (const k of [...LOCAL_PREFS, ...LEGACY_LOCAL_PREFS]) {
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
    if (app.workspace && !(await app.workspace.saveAll())) {
      toastError('Could not quit', { message: 'Some edits are not saved yet. Try again once they are.' });
      return;
    }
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

// Leaving a project needs its edits on disk. If a save fails the project stays open and the
// user picks Retry or Discard; nothing is dropped silently.
async function leaveWorkspace(retry) {
  const ws = app.workspace;
  if (!ws) return true;
  if (await ws.dispose()) {
    if (app.workspace === ws) app.workspace = null;
    return true;
  }
  const files = ws.dirtyPaths();
  actionToast(`Could not save ${files.length === 1 ? files[0] : `${files.length} files`}. The project stays open so no edit is lost.`, [
    { label: 'Retry', onSelect: retry },
    {
      label: 'Discard',
      onSelect: async () => {
        const ok = await confirmDialog({
          title: 'Discard unsaved edits?',
          message: `Unsaved edits to ${files.join(', ')} will be lost. This cannot be undone.`,
          confirmText: 'Discard', danger: true,
        });
        if (!ok) return;
        ws.discardUnsaved();
        retry();
      },
    },
  ]);
  return false;
}

// Menus and popovers are attached to document.body, so they outlive the view that opened them.
function closeTransient() {
  closeMenus();
  closePopover();
}

async function showDashboard() {
  closeTransient();
  if (!(await leaveWorkspace(() => showDashboard()))) return;
  if (app.unauthorized) return;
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
  closeTransient();
  if (!(await leaveWorkspace(() => openProject(id)))) return;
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

function authScreen() {
  return h('main', { class: 'quit-screen' },
    h('h1', { class: 'brand' }, APP_NAME),
    h('p', {}, `Open ${APP_NAME} from the app to continue.`),
    h('p', { class: 'muted' }, 'This tab has no valid session. Starting the app opens a new tab that is signed in.'));
}

// The token stopped working (the app restarted or the session ended). Open buffers are kept on
// screen when they hold unsaved edits, so their text can still be copied out.
function onUnauthorized() {
  if (app.unauthorized) return;
  app.unauthorized = true;
  forgetSession(sessionStorage);
  document.title = APP_NAME;
  document.querySelector('.connection-banner')?.remove();
  if (app.workspace?.hasUnsaved()) {
    const n = app.workspace.dirtyPaths().length;
    document.body.append(h('div', { class: 'connection-banner', role: 'alert' },
      `Session ended. Open ${APP_NAME} from the app to continue. ${n} file${n === 1 ? ' has' : 's have'} unsaved edits that stay in this tab: copy them before closing it.`));
    return;
  }
  clear(app.root).append(authScreen());
}

async function createApi() {
  const params = new URLSearchParams(location.search);
  if (params.get('mock') === '1') {
    const { createMockApi } = await import('./dev/mock-api.js');
    // compileMs lets a UI test reproduce a slow first compile.
    return createMockApi({ compileMs: Number(params.get('compileMs')) || undefined });
  }
  const token = await bootSession({ location, history, storage: sessionStorage, fetchImpl: (...a) => fetch(...a) });
  if (!token) return null;
  return createHttpApi({ getToken: () => token, onUnauthorized });
}

async function boot() {
  try {
    app.api = await createApi();
    if (!app.api) {
      clear(app.root).append(authScreen());
      return;
    }
    if (app.api.kind === 'mock') window.__begbeg = app;
    const [prefs, info] = await Promise.all([
      app.api.app.getPrefs().catch(() => ({})),
      app.api.app.info().catch(() => null),
    ]);
    if (app.unauthorized) return;
    app.prefs = { ...DEFAULT_PREFS, ...(prefs || {}) };
    // Only when the prefs request succeeded; a failed one returns {} and would look empty.
    if (prefs) {
      const moved = await migrateLegacyPrefs({
        keys: LEGACY_LOCAL_PREFS, serverPrefs: prefs, storage: localStorage, save: (p) => app.api.app.setPrefs(p),
      });
      Object.assign(app.prefs, moved);
    }
    for (const [k, v] of Object.entries(loadLocalPrefs())) if (LOCAL_PREFS.includes(k) || !app.prefs[k]) app.prefs[k] = v;
    app.info = info || app.info;
    app.platform = info?.os || (/mac/i.test(navigator.platform) ? 'darwin' : 'windows');
    document.documentElement.dataset.platform = app.platform;
    applyTheme();
    watchConnection();
    // Drops outside the file tree must not navigate the tab to the file.
    window.addEventListener('dragover', (e) => e.preventDefault());
    window.addEventListener('drop', (e) => e.preventDefault());
    window.addEventListener('beforeunload', (e) => {
      const ws = app.workspace;
      if (!ws?.hasUnsaved()) return;
      ws.flushForUnload();
      // Small buffers usually make it out via keepalive, but only the prompt guarantees nothing is lost.
      e.preventDefault();
      e.returnValue = '';
    });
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
