// components/qbittorrent.ts — connecting to a qBittorrent read directly
// (Settings → Integrations)
import type { AppSettings } from '../types';
import * as api from '../api';
import { appSettings } from '../state';
import { registerActions } from '../utils/actions';
import type { ToastType } from './toast';

/** What went wrong and what to do about it, by the server's code. */
const CONNECT_PROBLEM: Record<string, string> = {
  connection_error: 'Nothing answers at that address. Is the Web UI switched on in qBittorrent’s options?',
  redirected: 'That address sends Yata on to another one. Enter the one your browser ends up at.',
  bad_certificate: 'Yata’s machine doesn’t trust its HTTPS certificate. Use its http:// address, or a certificate the machine trusts.',
  login_refused: 'qBittorrent didn’t accept this username and password. After five wrong tries it blocks Yata’s address for an hour.',
  login_blocked: 'qBittorrent has blocked Yata’s address after too many wrong logins. That ends by itself, normally within an hour.',
  key_refused: 'qBittorrent didn’t accept this API key. Before version 5.2 it takes only a username and password.',
  login_needed: 'qBittorrent wants a username and a password.',
  not_qbittorrent: 'Something answers there, but it isn’t qBittorrent’s Web UI.',
  bad_reply: 'qBittorrent’s answer couldn’t be read.',
  password_needed: 'This is a different address, so enter its password again.',
  http_401: 'qBittorrent refused the request. If you set “Server domains” in its Web UI options, add the address Yata uses.',
};

export const connectProblem = (code: string): string => CONNECT_PROBLEM[code] ?? `Couldn’t connect: ${code}`;

export interface QBittorrentDeps {
  toast: (msg: string, type?: ToastType) => void;
  loadSettings: () => Promise<void>;
  /** Disconnecting is a settings change like any other. */
  patchSettings: (changes: Partial<AppSettings>) => Promise<{ ok: boolean }>;
  /** Redraw the bars, and read them. */
  refreshBars: () => void;
}
let _deps: QBittorrentDeps;

const input = (id: string) => document.getElementById(id) as HTMLInputElement | null;

function status(text: string, colour: string): void {
  const el = document.getElementById('s-qbit-status');
  if (el) { el.textContent = text; el.style.color = colour ? `var(--${colour})` : ''; }
}

/** Show the stored connection in the form. */
export function fillQBittorrentForm(settings: AppSettings): void {
  const set = (id: string, value: string | undefined) => { const el = input(id); if (el) el.value = value ?? ''; };
  set('s-qbit-url', settings.qbittorrent_url);
  set('s-qbit-user', settings.qbittorrent_username);
  set('s-qbit-pass', settings.qbittorrent_password); // the mask, which stands for the stored one
  const connected = !!settings.qbittorrent_url;
  const connect = document.getElementById('s-qbit-connect');
  if (connect) connect.textContent = connected ? 'Reconnect' : 'Connect';
  const disconnect = document.getElementById('s-qbit-disconnect');
  if (disconnect) disconnect.style.display = connected ? '' : 'none';
  status('', '');
}

/** Say whether the stored connection works. A login that was refused isn't
 *  tried again for this: the server remembers it. */
export async function checkQBittorrent(settings: AppSettings): Promise<void> {
  if (!settings.qbittorrent_url) return;
  const { ok, data } = await api.fetchQBittorrentStats();
  if (connecting || !ok) return; // Connect has the later word
  const err = data?.['error'];
  status(err ? connectProblem(String(err)) : 'Connected', err ? 'red' : 'green');
}

let connecting = false;

/** One login per press: a second try while the first is out would count too. */
export async function connectQBittorrent(): Promise<void> {
  if (connecting) return;
  const url = input('s-qbit-url')?.value.trim() ?? '';
  if (!url) { status('Enter its address first.', 'amber'); return; }
  const btn = document.getElementById('s-qbit-connect') as HTMLButtonElement | null;
  connecting = true;
  if (btn) btn.disabled = true;
  status('Connecting…', '');
  try {
    const { ok, data } = await api.connectQBittorrent(url, input('s-qbit-user')?.value ?? '', input('s-qbit-pass')?.value ?? '');
    if (!ok) { status(connectProblem(data?.error ?? 'connection_error'), 'red'); return; }
    await _deps.loadSettings();
    fillQBittorrentForm(appSettings);
    status(`Connected to qBittorrent ${data.version ?? ''}`.trim(), 'green');
    _deps.refreshBars();
  } finally {
    connecting = false;
    if (btn) btn.disabled = false;
  }
}

export async function disconnectQBittorrent(): Promise<void> {
  const { ok } = await _deps.patchSettings({ qbittorrent_url: '', qbittorrent_username: '', qbittorrent_password: '' });
  if (!ok) { _deps.toast('Could not disconnect qBittorrent', 'error'); return; }
  fillQBittorrentForm(appSettings);
  _deps.refreshBars();
}

export function initQBittorrent(deps: QBittorrentDeps): void {
  _deps = deps;
  registerActions('click', {
    connectQBittorrent: () => { void connectQBittorrent(); },
    disconnectQBittorrent: () => { void disconnectQBittorrent(); },
  });
  registerActions('keydown', {
    connectQBittorrentOnEnter: (_el, e) => { if ((e as KeyboardEvent).key === 'Enter') void connectQBittorrent(); },
  });
}
