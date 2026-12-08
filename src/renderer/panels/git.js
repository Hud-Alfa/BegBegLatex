import { h, button, clear, formatDate, errorMessage, nextId } from '../ui/dom.js';
import { stateView, promptDialog, toast } from '../ui/overlay.js';

// The contract leaves git return shapes open, so every result is rendered defensively:
// objects with known fields get structure, anything else is shown as text.
function asText(v) {
  if (v == null) return '';
  if (typeof v === 'string') return v;
  if (typeof v.output === 'string') return v.output;
  return JSON.stringify(v, null, 2);
}

// Git's own wording for a missing user.name / user.email is not actionable inside the app.
export function gitErrorMessage(e) {
  const msg = errorMessage(e);
  if (/author identity unknown|please tell me who you are|unable to auto-detect email/i.test(msg)) {
    return 'Git needs your name and email. Set Author name and Author email in Settings, then commit again.';
  }
  return msg;
}

export class GitPanel {
  constructor({ api, projectId, gitAvailable, beforeCommit }) {
    this.api = api;
    this.id = projectId;
    this.available = gitAvailable;
    this.beforeCommit = beforeCommit;
    this.busy = false;
    this.output = h('pre', { class: 'git-output', role: 'log', 'aria-live': 'polite', hidden: true });
    this.content = h('div', { class: 'git-content' });
    this.el = h('section', { class: 'side-panel git-panel', 'aria-label': 'Git' },
      h('div', { class: 'panel-header' }, h('h2', { class: 'panel-title' }, 'Git'),
        h('div', { class: 'panel-actions' }, button('Refresh', () => this.refresh(), { variant: 'ghost', class: 'btn-sm' }))),
      this.content,
      this.output,
    );
  }

  log(text, isError = false) {
    this.output.hidden = !text;
    this.output.textContent = text;
    this.output.classList.toggle('is-error', isError);
  }

  async run(label, fn) {
    if (this.busy) return;
    this.busy = true;
    this.el.setAttribute('aria-busy', 'true');
    this.log(`${label}…`);
    try {
      const res = await fn();
      this.log(asText(res) || `${label}: done`);
      return res;
    } catch (e) {
      this.log(`${label} failed: ${gitErrorMessage(e)}`, true);
      return undefined;
    } finally {
      this.busy = false;
      this.el.removeAttribute('aria-busy');
      this.refresh(false);
    }
  }

  async refresh(clearOutput = true) {
    if (clearOutput) this.log('');
    if (!this.available) {
      clear(this.content).append(stateView('empty', 'Git was not found on this computer. Install Git (on macOS: xcode-select --install) and restart BegBegLatex.'));
      return;
    }
    clear(this.content).append(stateView('loading', 'Reading repository status'));
    let status;
    try {
      status = await this.api.git.status(this.id);
    } catch (e) {
      clear(this.content).append(stateView('error', `Could not read git status: ${errorMessage(e)}`, button('Retry', () => this.refresh())));
      return;
    }
    const isRepo = status && typeof status === 'object' ? status.isRepo !== false : !!status;
    clear(this.content);
    if (!isRepo) {
      this.content.append(stateView('empty', 'This project is not a git repository yet.',
        button('Initialize repository', () => this.run('git init', () => this.api.git.init(this.id)), { variant: 'primary' })));
      return;
    }
    this.renderStatus(status);
    this.renderCommitForm();
    this.renderRemote(status);
    await this.renderLog();
  }

  renderStatus(status) {
    const files = Array.isArray(status?.files) ? status.files : null;
    this.content.append(h('h3', { class: 'review-section-title' }, status?.branch ? `Branch ${status.branch}` : 'Working tree'));
    if (files) {
      this.content.append(files.length
        ? h('ul', { class: 'git-files' }, files.map((f) => h('li', {}, h('code', { class: 'git-status' }, f.status || f.index || '?'), h('span', {}, f.path || f.file || asText(f)))))
        : h('p', { class: 'muted' }, 'No changes since the last commit.'));
    } else if (typeof status === 'string') {
      this.content.append(h('pre', { class: 'git-output' }, status));
    }
  }

  renderCommitForm() {
    const id = nextId('commit-msg');
    const ta = h('textarea', { id, class: 'input textarea', rows: '2', placeholder: 'Describe your changes' });
    const submit = async () => {
      const msg = ta.value.trim();
      if (!msg) { ta.focus(); return; }
      await this.beforeCommit?.();
      const res = await this.run('git commit', () => this.api.git.commit(this.id, msg));
      if (res !== undefined) toast('Committed', 'success');
    };
    this.content.append(h('form', { class: 'git-commit', onsubmit: (e) => { e.preventDefault(); submit(); } },
      h('label', { for: id, class: 'field-label' }, 'Commit message'),
      ta,
      h('div', { class: 'form-actions' },
        button('Pull', () => this.run('git pull', () => this.api.git.pull(this.id)), { variant: 'ghost', class: 'btn-sm' }),
        button('Push', () => this.run('git push', () => this.api.git.push(this.id)), { variant: 'ghost', class: 'btn-sm' }),
        button('Commit all', submit, { variant: 'primary', class: 'btn-sm' }))));
  }

  renderRemote(status) {
    const remote = status?.remote || '';
    this.content.append(h('div', { class: 'git-remote' },
      h('span', { class: 'muted' }, remote ? `Remote: ${remote}` : 'No remote configured.'),
      button(remote ? 'Change remote' : 'Set remote', async () => {
        const url = await promptDialog({
          title: 'Set remote', label: 'Remote URL (origin)', value: remote, placeholder: 'https://github.com/user/repo.git',
          validate: (v) => (/^(https:\/\/|git@|ssh:\/\/)/.test(v) ? null : 'Use an https://, ssh:// or git@ URL.'),
        });
        if (url) this.run('git remote', () => this.api.git.setRemote(this.id, url));
      }, { variant: 'ghost', class: 'btn-sm' })));
  }

  async renderLog() {
    const wrap = h('div', { class: 'git-log' }, h('h3', { class: 'review-section-title' }, 'History'));
    this.content.append(wrap);
    try {
      const log = await this.api.git.log(this.id);
      if (Array.isArray(log)) {
        wrap.append(log.length
          ? h('ul', { class: 'git-commits' }, log.map((c) => h('li', {},
            h('span', { class: 'git-commit-msg' }, c.message || c.subject || asText(c)),
            h('span', { class: 'review-meta' }, [c.hash?.slice(0, 7), c.author, c.date ? formatDate(c.date) : ''].filter(Boolean).join(' · ')))))
          : h('p', { class: 'muted' }, 'No commits yet.'));
      } else {
        wrap.append(h('pre', { class: 'git-output' }, asText(log) || 'No commits yet.'));
      }
    } catch (e) {
      wrap.append(h('p', { class: 'field-error' }, `Could not read log: ${errorMessage(e)}`));
    }
  }
}
