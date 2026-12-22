// components/tokensTab.ts — Settings → Integrations → API access.
// Integration tokens: list / create (plaintext shown ONCE) / choose what each
// may do / revoke. docs/API.md lists what a token can be allowed.
import * as api from '../api';
import type { ApiTokenInfo } from '../types';
import { esc } from '../utils/format';
import { toast } from './toast';
import { OneAtATime } from '../utils/inflight';
import { idOf, registerActions } from '../utils/actions';

function el(id: string): HTMLElement | null { return document.getElementById(id); }

/** What a token can be allowed, in the server's order (internal/api/tokens.go). */
const ACCESS = [
  { key: 'summary', label: 'Summary', hint: "Totals and each tracker's stats." },
  { key: 'highlights', label: 'Highlights', hint: 'The targets and pathways you are closest to.' },
  { key: 'history', label: 'History', hint: 'The data behind the charts.' },
  { key: 'standing', label: 'Standing', hint: 'For apps that help you download: your ratio, rank perks and the rules on each tracker.' },
  { key: 'logins', label: 'Record logins', hint: 'Tell Yata you are logged in to a tracker. Only for a script that checks you really are: a wrong one hides a login warning.' },
];
/** Ticked for a new token: everything that only reads. */
const NEW_ACCESS = ['summary', 'highlights', 'history', 'standing'];

function accessBoxes(ticked: string[]): string {
  return ACCESS.map(a => `<label class="token-access-opt" title="${esc(a.hint)}"><input type="checkbox" value="${a.key}"${ticked.includes(a.key) ? ' checked' : ''}/> ${esc(a.label)}</label>`).join('');
}

/** The ticked permissions inside a container; null, with a message, if none. */
function tickedAccess(box: Element | null): string[] | null {
  const ticked = [...(box?.querySelectorAll<HTMLInputElement>('input:checked') ?? [])].map(i => i.value);
  if (ticked.length) return ticked;
  toast('Tick at least one thing this token may use', 'error');
  return null;
}

/** The token whose permissions are open for editing, and the list as last read. */
let _editing = '';
let _tokens: ApiTokenInfo[] = [];

function fmtDate(unixSec: number): string {
  return new Date(unixSec * 1000).toLocaleDateString();
}

function fmtLastUsed(unixSec: number): string {
  if (!unixSec) return 'never used';
  const mins = Math.floor((Date.now() / 1000 - unixSec) / 60);
  if (mins < 2) return 'used just now';
  if (mins < 60) return `used ${mins} min ago`;
  if (mins < 48 * 60) return `used ${Math.floor(mins / 60)} h ago`;
  return `used ${fmtDate(unixSec)}`;
}

/** Load + render the token list. Called when the Integrations tab opens. */
export async function loadApiTokens(): Promise<void> {
  const list = el('s-token-list');
  if (!list) return;
  const create = el('s-token-access');
  if (create && !create.childElementCount) create.innerHTML = accessBoxes(NEW_ACCESS);
  const { ok, data } = await api.fetchApiTokens();
  if (!ok) {
    list.innerHTML = '<span style="font-size:12px;color:var(--text3);font-style:italic">Could not load tokens.</span>';
    return;
  }
  renderList(data);
}

function renderList(tokens: ApiTokenInfo[]) {
  _tokens = tokens;
  const list = el('s-token-list');
  if (!list) return;
  if (!tokens.length) {
    list.innerHTML = '<span style="font-size:12px;color:var(--text3);font-style:italic">No tokens yet.</span>';
    return;
  }
  list.innerHTML = tokens.map(t => `
    <div class="token-row" data-token-id="${esc(t.id)}">
      <div class="token-row-main">
        <span class="token-row-name">${esc(t.name)}</span>
        <code class="token-row-prefix">${esc(t.prefix)}</code>
      </div>
      <span class="token-row-meta">created ${esc(fmtDate(t.created_at))} · ${esc(fmtLastUsed(t.last_used_at))}</span>
      <button type="button" class="btn btn-ghost btn-sm" data-token-edit aria-expanded="${t.id === _editing}" data-click="editApiTokenAccess" data-id="${esc(t.id)}">Change access</button>
      <button type="button" class="btn btn-danger btn-sm" data-click="revokeApiToken" data-id="${esc(t.id)}">Revoke</button>
      <div class="token-row-access">${t.id === _editing
        ? `${accessBoxes(t.access)}<button type="button" class="btn btn-primary btn-sm" data-click="saveApiTokenAccess" data-id="${esc(t.id)}">Save</button>`
        : `Can use: ${esc(ACCESS.filter(a => t.access.includes(a.key)).map(a => a.label).join(', '))}`}</div>
    </div>`).join('');
}

/** A token's row, found by walking: an ID is data, not a selector. */
function rowOf(id: string): HTMLElement | undefined {
  return [...document.querySelectorAll<HTMLElement>('#s-token-list .token-row')].find(r => r.dataset.tokenId === id);
}

/** "Change access" — open a token's permissions, or close them unsaved. */
export function editApiTokenAccess(id: string): void {
  _editing = _editing === id ? '' : id;
  renderList(_tokens);
  rowOf(id)?.querySelector<HTMLElement>(_editing ? '.token-row-access input' : '[data-token-edit]')?.focus();
}

export async function saveApiTokenAccess(id: string, btn: HTMLButtonElement): Promise<void> {
  const access = tickedAccess(btn.parentElement);
  if (!access) return;
  btn.disabled = true;
  const { ok, data } = await api.setApiTokenAccess(id, access);
  if (!ok) {
    btn.disabled = false;
    toast(`Could not change access: ${(data as { error?: string }).error ?? 'unknown error'}`, 'error');
    return;
  }
  toast('Access changed', 'success');
  if (_editing === id) _editing = '';
  await loadApiTokens();
  rowOf(id)?.querySelector<HTMLElement>('[data-token-edit]')?.focus();
}

/** A token being created: a second click or Enter meanwhile would make a
 *  second token, and its reveal would replace the first one's. */
const _creating = new OneAtATime();

/** "Create token" button — POSTs the name, reveals the plaintext once. */
export async function createApiToken(): Promise<void> {
  await _creating.run(createToken);
}

async function createToken(): Promise<void> {
  const input = el('s-token-name') as HTMLInputElement | null;
  const name = input?.value.trim() ?? '';
  if (!name) {
    toast('Give the token a name first (e.g. "Homepage widget")', 'error');
    input?.focus();
    return;
  }
  const access = tickedAccess(el('s-token-access'));
  if (!access) return;
  const { ok, data } = await api.createApiToken(name, access);
  if (!ok || !data.token) {
    toast(`Could not create token: ${(data as { error?: string }).error ?? 'unknown error'}`, 'error');
    return;
  }
  if (input) input.value = '';
  showNewToken(data.token, data.info.name);
  await loadApiTokens();
}

/** One-time plaintext reveal with a copy button. */
function showNewToken(token: string, name: string) {
  const box = el('s-token-new');
  if (!box) return;
  box.style.display = '';
  box.innerHTML = `
    <div class="token-new-box">
      <div class="token-new-head">
        <i class="fas fa-key" style="color:var(--amber)"></i>
        <span>Token for <strong>${esc(name)}</strong> — copy it now, it won't be shown again.</span>
        <button type="button" class="modal-close" style="margin-left:auto" aria-label="Dismiss" data-click="dismissNewApiToken">&times;</button>
      </div>
      <div class="token-new-value">
        <code id="s-token-new-value">${esc(token)}</code>
        <button type="button" class="btn btn-primary btn-sm" data-click="copyNewApiToken">Copy</button>
      </div>
    </div>`;
}

export function dismissNewApiToken(): void {
  const box = el('s-token-new');
  if (box) { box.style.display = 'none'; box.innerHTML = ''; }
}

/** Put text on the clipboard, tolerating a non-secure origin.
 *
 *  navigator.clipboard only exists in a secure context — https:// or
 *  localhost — so anyone reaching Yata over http://<lan-ip> never had it and
 *  fell straight through to "press Ctrl+C". document.execCommand('copy') is
 *  deprecated but still works there, so it's the fallback rather than asking
 *  the user to do it by hand. Returns false only if both refuse. */
async function copyText(value: string): Promise<boolean> {
  if (navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(value);
      return true;
    } catch { /* denied by permissions policy — try the textarea below */ }
  }
  // execCommand copies the current selection, so the text has to be in a real,
  // selectable element: off-screen rather than hidden (display:none and
  // visibility:hidden both make select() a no-op).
  const ta = document.createElement('textarea');
  ta.value = value;
  ta.setAttribute('readonly', '');
  ta.style.cssText = 'position:fixed;top:0;left:-9999px;opacity:0';
  document.body.appendChild(ta);
  try {
    ta.select();
    return document.execCommand('copy');
  } catch {
    return false;
  } finally {
    ta.remove();
  }
}

export async function copyNewApiToken(btn: HTMLButtonElement): Promise<void> {
  const value = el('s-token-new-value')?.textContent ?? '';
  if (!value) return;
  if (await copyText(value)) {
    btn.textContent = 'Copied!';
    setTimeout(() => { btn.textContent = 'Copy'; }, 1500);
    toast('Copied to clipboard');
    return;
  }
  // Both routes refused (locked-down browser). Select the token so it's still
  // one keystroke away — this is the only case that asks for Ctrl+C.
  const node = el('s-token-new-value');
  if (node) {
    const range = document.createRange();
    range.selectNodeContents(node);
    const sel = window.getSelection();
    sel?.removeAllRanges();
    sel?.addRange(range);
  }
  toast('Could not copy automatically — press Ctrl+C', 'error');
}

export async function revokeApiToken(id: string, btn?: HTMLButtonElement): Promise<void> {
  if (!confirm('Revoke this token?\n\nAnything using it (dashboard widgets, scripts) stops working immediately.')) return;
  if (btn) btn.disabled = true;
  const { ok, data } = await api.revokeApiToken(id);
  if (!ok) {
    if (btn) btn.disabled = false;
    toast(`Could not revoke token: ${(data as { error?: string }).error ?? 'unknown error'}`, 'error');
    return;
  }
  toast('Token revoked', 'success');
  await loadApiTokens();
}

// The actions this tab's markup names (utils/actions.ts).
registerActions('click', {
  copyNewApiToken: el => { void copyNewApiToken(el as HTMLButtonElement); },
  dismissNewApiToken: () => dismissNewApiToken(),
  editApiTokenAccess: el => editApiTokenAccess(idOf(el)),
  revokeApiToken: el => { void revokeApiToken(idOf(el), el as HTMLButtonElement); },
  saveApiTokenAccess: el => { void saveApiTokenAccess(idOf(el), el as HTMLButtonElement); },
});
