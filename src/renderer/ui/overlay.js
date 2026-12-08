import { h, icon, iconButton, button, nextId, errorMessage } from './dom.js';

// Native <dialog> gives focus trapping, Escape handling and an inert background for free.
export function openDialog({ title, body, actions = [], size = 'md', onClose, initialFocus } = {}) {
  const titleId = nextId('dlg-title');
  const content = h('div', { class: 'dialog-body' }, body);
  const footer = actions.length ? h('div', { class: 'dialog-footer' }, actions) : null;
  const dlg = h('dialog', { class: `dialog dialog-${size}`, 'aria-labelledby': titleId },
    h('header', { class: 'dialog-header' },
      h('h2', { id: titleId, class: 'dialog-title' }, title),
      iconButton('close', 'Close dialog', () => close()),
    ),
    content,
    footer,
  );
  const previous = document.activeElement;
  let closed = false;
  function close(result) {
    if (closed) return;
    closed = true;
    dlg.close();
    dlg.remove();
    if (previous && previous.focus) previous.focus();
    onClose?.(result);
  }
  dlg.addEventListener('cancel', (e) => { e.preventDefault(); close(); });
  dlg.addEventListener('mousedown', (e) => { if (e.target === dlg) close(); });
  document.body.append(dlg);
  dlg.showModal();
  const focusTarget = initialFocus?.() || dlg.querySelector('[autofocus], input, select, textarea, .dialog-footer .btn-primary');
  focusTarget?.focus();
  return { el: dlg, body: content, close };
}

export function confirmDialog({ title, message, confirmText = 'Confirm', danger = false }) {
  return new Promise((resolve) => {
    let result = false;
    const d = openDialog({
      title,
      size: 'sm',
      body: h('p', {}, message),
      actions: [
        button('Cancel', () => d.close()),
        button(confirmText, () => { result = true; d.close(); }, { variant: danger ? 'danger' : 'primary' }),
      ],
      onClose: () => resolve(result),
    });
  });
}

// Resolves with the entered string, or null when cancelled.
export function promptDialog({ title, label, value = '', placeholder = '', confirmText = 'Save', validate }) {
  return new Promise((resolve) => {
    let result = null;
    const inputId = nextId('prompt');
    const errId = nextId('prompt-err');
    const input = h('input', { id: inputId, type: 'text', class: 'input', value, placeholder, 'aria-describedby': errId, autocomplete: 'off', spellcheck: 'false' });
    const err = h('p', { id: errId, class: 'field-error', role: 'alert' });
    const submit = () => {
      const v = input.value.trim();
      const problem = !v ? 'This field is required.' : validate?.(v);
      if (problem) {
        err.textContent = problem;
        input.setAttribute('aria-invalid', 'true');
        input.focus();
        return;
      }
      result = v;
      d.close();
    };
    const form = h('form', { onsubmit: (e) => { e.preventDefault(); submit(); } },
      h('label', { for: inputId, class: 'field-label' }, label),
      input,
      err,
    );
    const d = openDialog({
      title,
      size: 'sm',
      body: form,
      actions: [button('Cancel', () => d.close()), button(confirmText, submit, { variant: 'primary' })],
      onClose: () => resolve(result),
      initialFocus: () => input,
    });
    // Select the base name so renaming "chapter.tex" starts on "chapter".
    const dot = value.lastIndexOf('.');
    input.setSelectionRange(0, dot > 0 ? dot : value.length);
  });
}

export function toast(message, kind = 'info', timeout = 4000) {
  const host = document.getElementById('toasts');
  if (!host) return;
  const t = h('div', { class: `toast toast-${kind}` },
    icon(kind === 'error' ? 'error' : kind === 'success' ? 'check' : 'info'),
    h('span', {}, message),
    iconButton('close', 'Dismiss notification', () => t.remove()),
  );
  host.append(t);
  if (timeout) setTimeout(() => t.remove(), timeout);
}

export function toastError(prefix, err) {
  toast(`${prefix}: ${errorMessage(err)}`, 'error', 7000);
}

// Sticky error toast with buttons; stays until an action runs or it is dismissed. Returns a close function.
// actions: [{label, onSelect, variant?}]
export function actionToast(message, actions) {
  const host = document.getElementById('toasts');
  if (!host) return () => {};
  const close = () => t.remove();
  const t = h('div', { class: 'toast toast-error', role: 'alert' },
    icon('error'),
    h('span', {}, message),
    h('span', { class: 'toast-actions' }, actions.map((a) => h('button', {
      type: 'button', class: 'btn btn-sm toast-action', onclick: () => { close(); a.onSelect(); },
    }, a.label))),
    iconButton('close', 'Dismiss notification', close));
  host.append(t);
  return close;
}

// Dropdown menu with arrow key navigation. items: [{label, onSelect, checked?, disabled?, shortcut?} | 'separator' | {heading}]
export function openMenu(anchor, items, { align = 'start' } = {}) {
  closeMenus();
  const menu = h('div', { class: 'menu', role: 'menu' });
  const entries = [];
  for (const it of items) {
    if (it === 'separator') { menu.append(h('div', { class: 'menu-sep', role: 'separator' })); continue; }
    if (it.heading) { menu.append(h('div', { class: 'menu-heading' }, it.heading)); continue; }
    const role = it.checked === undefined ? 'menuitem' : (it.radio ? 'menuitemradio' : 'menuitemcheckbox');
    const el = h('button', {
      type: 'button', class: 'menu-item', role, tabindex: '-1', disabled: it.disabled,
      'aria-checked': it.checked === undefined ? null : String(!!it.checked),
      onclick: () => { closeMenus(); it.onSelect?.(); },
    },
    h('span', { class: 'menu-check' }, it.checked ? icon('check', 14) : null),
    h('span', { class: 'menu-label' }, it.label),
    it.shortcut ? h('kbd', { class: 'menu-shortcut' }, it.shortcut) : null);
    menu.append(el);
    if (!it.disabled) entries.push(el);
  }
  document.body.append(menu);
  const r = anchor.getBoundingClientRect();
  const mw = menu.offsetWidth;
  const left = align === 'end' ? Math.max(8, r.right - mw) : Math.min(r.left, window.innerWidth - mw - 8);
  menu.style.left = `${left}px`;
  const top = r.bottom + 4;
  menu.style.top = `${Math.min(top, window.innerHeight - menu.offsetHeight - 8)}px`;
  anchor.setAttribute('aria-expanded', 'true');
  let idx = 0;
  entries[0]?.focus();
  menu.addEventListener('keydown', (e) => {
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      idx = (idx + (e.key === 'ArrowDown' ? 1 : -1) + entries.length) % entries.length;
      entries[idx].focus();
    } else if (e.key === 'Home') { idx = 0; entries[0].focus(); } else if (e.key === 'End') {
      idx = entries.length - 1; entries[idx].focus();
    } else if (e.key === 'Escape' || e.key === 'Tab') {
      e.preventDefault();
      closeMenus();
      anchor.focus();
    }
  });
  menu._anchor = anchor;
  setTimeout(() => document.addEventListener('mousedown', outside, true), 0);
  function outside(e) {
    if (!menu.contains(e.target)) { document.removeEventListener('mousedown', outside, true); closeMenus(); }
  }
  return menu;
}

export function closeMenus() {
  for (const m of document.querySelectorAll('.menu')) {
    m._anchor?.setAttribute('aria-expanded', 'false');
    m.remove();
  }
}

export function stateView(kind, message, action) {
  return h('div', { class: `state state-${kind}`, role: kind === 'error' ? 'alert' : null },
    kind === 'loading' ? h('span', { class: 'spinner', 'aria-hidden': 'true' }) : icon(kind === 'error' ? 'error' : 'info', 20),
    h('p', {}, message),
    action || null,
  );
}
