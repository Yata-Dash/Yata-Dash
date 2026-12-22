// components/directClients.ts — connecting to the torrent clients Yata reads
// directly (Settings → Integrations)
import type { AppSettings, DirectClientID } from '../types';
import * as api from '../api';
import { appSettings } from '../state';
import { registerActions } from '../utils/actions';
import type { ToastType } from './toast';

/** The clients, in the order their bars are in. The Settings fields of each
 *  are `s-<id>-…`, and its settings `<id>_…`. */
export const DIRECT_CLIENTS: { id: DirectClientID; name: string }[] = [
  { id: 'qbittorrent', name: 'qBittorrent' },
  { id: 'deluge', name: 'Deluge' },
];
const nameOf = (id: DirectClientID) => DIRECT_CLIENTS.find(c => c.id === id)!.name;

/** What went wrong and what to do about it, by the server's code. */
const CONNECT_PROBLEM: Record<string, string> = {
  connection_error: 'Nothing answers at that address.',
  redirected: 'That address sends Yata on to another one. Enter the one your browser ends up at.',
  bad_certificate: 'Yata’s machine doesn’t trust its HTTPS certificate. Use its http:// address, or a certificate the machine trusts.',
  bad_reply: 'Its answer couldn’t be read.',
  password_needed: 'This is a different address, so enter its password again.',
};
const CLIENT_PROBLEM: Record<DirectClientID, Record<string, string>> = {
  qbittorrent: {
    connection_error: 'Nothing answers at that address. Is the Web UI switched on in qBittorrent’s options?',
    login_refused: 'qBittorrent didn’t accept this username and password. After five wrong tries it blocks Yata’s address for an hour.',
    login_blocked: 'qBittorrent has blocked Yata’s address after too many wrong logins. That ends by itself, normally within an hour.',
    key_refused: 'qBittorrent didn’t accept this API key. Before version 5.2 it takes only a username and password.',
    login_needed: 'qBittorrent wants a username and a password.',
    not_qbittorrent: 'Something answers there, but it isn’t qBittorrent’s Web UI.',
    http_401: 'qBittorrent refused the request. If you set “Server domains” in its Web UI options, add the address Yata uses.',
  },
  deluge: {
    connection_error: 'Nothing answers at that address. Is Deluge’s Web UI running? It is a program or plugin of its own.',
    login_refused: 'Deluge didn’t accept this password. It is the one for its Web UI.',
    not_deluge: 'Something answers there, but it isn’t Deluge’s Web UI.',
    daemon_offline: 'Deluge’s Web UI answers, but the daemon behind it doesn’t. Is deluged running?',
    daemon_not_chosen: 'Deluge’s Web UI isn’t connected to a daemon. Open it, and choose one in its Connection Manager.',
  },
};

export const connectProblem = (id: DirectClientID, code: string): string =>
  CLIENT_PROBLEM[id][code] ?? CONNECT_PROBLEM[code] ?? `Couldn’t connect: ${code}`;

export interface DirectClientDeps {
  toast: (msg: string, type?: ToastType) => void;
  /** False when they couldn't be read. */
  loadSettings: () => Promise<boolean>;
  /** Disconnecting is a settings change like any other. */
  patchSettings: (changes: Partial<AppSettings>) => Promise<{ ok: boolean }>;
  /** Redraw the bars, and read them. */
  refreshBars: () => void;
}
let _deps: DirectClientDeps;

type Field = 'url' | 'username' | 'password';
const FIELDS: Field[] = ['url', 'username', 'password'];
/** Null where a client has no such field: Deluge has no username. */
const input = (id: DirectClientID, field: Field) => document.getElementById(`s-${id}-${field}`) as HTMLInputElement | null;

function status(id: DirectClientID, text: string, colour: string): void {
  const el = document.getElementById(`s-${id}-status`);
  if (el) { el.textContent = text; el.style.color = colour ? `var(--${colour})` : ''; }
}

/** Show the stored connection in the form. The password is the mask, which
 *  stands for the stored one. */
export function fillClientForm(id: DirectClientID, settings: AppSettings): void {
  const stored = settings as unknown as Record<string, string | undefined>;
  for (const f of FIELDS) { const el = input(id, f); if (el) el.value = stored[`${id}_${f}`] ?? ''; }
  const connected = !!stored[`${id}_url`];
  const connect = document.getElementById(`s-${id}-connect`);
  if (connect) connect.textContent = connected ? 'Reconnect' : 'Connect';
  const disconnect = document.getElementById(`s-${id}-disconnect`);
  if (disconnect) disconnect.style.display = connected ? '' : 'none';
  status(id, '', '');
}

/** Clients being connected or disconnected. One at a time: whichever finished
 *  last would win, and a slow Connect save again what Disconnect removed. */
const busy = new Set<DirectClientID>();
/** Counts those, so an answer about an earlier connection can be told. */
const changes: Partial<Record<DirectClientID, number>> = {};

async function changing(id: DirectClientID, change: () => Promise<void>): Promise<void> {
  if (busy.has(id)) return;
  const buttons = ['connect', 'disconnect'].map(b => document.getElementById(`s-${id}-${b}`) as HTMLButtonElement | null);
  busy.add(id);
  changes[id] = (changes[id] ?? 0) + 1;
  buttons.forEach(b => { if (b) b.disabled = true; });
  try { await change(); } finally {
    busy.delete(id);
    buttons.forEach(b => { if (b) b.disabled = false; });
  }
}

/** Say whether the stored connection works. A login that was refused isn't
 *  tried again for this: the server remembers it. */
export async function checkClient(id: DirectClientID, settings: AppSettings): Promise<void> {
  if (!settings[`${id}_url`]) return;
  const before = changes[id];
  const { ok, data } = await api.fetchClientStats(id);
  if (changes[id] !== before || busy.has(id) || !ok) return; // Connect has the later word
  const err = data?.['error'];
  status(id, err ? connectProblem(id, String(err)) : 'Connected', err ? 'red' : 'green');
}

/** One login per press: a second try while the first is out would count too. */
export async function connectClient(id: DirectClientID): Promise<void> {
  if (busy.has(id)) return;
  const typed = (f: Field) => input(id, f)?.value ?? '';
  const url = typed('url').trim();
  if (!url) { status(id, 'Enter its address first.', 'amber'); return; }
  await changing(id, async () => {
    status(id, 'Connecting…', '');
    const { ok, data } = await api.connectClient(id, url, typed('username'), typed('password'));
    if (!ok) { status(id, connectProblem(id, data?.error ?? 'connection_error'), 'red'); return; }
    if (!await _deps.loadSettings()) {
      status(id, `Connected to ${nameOf(id)}. Yata couldn’t read its settings back, so reload the page.`, 'amber');
      return;
    }
    fillClientForm(id, appSettings);
    status(id, `Connected to ${nameOf(id)} ${data.version ?? ''}`.trim(), 'green');
    _deps.refreshBars();
  });
}

export async function disconnectClient(id: DirectClientID): Promise<void> {
  await changing(id, async () => {
    const cleared = FIELDS.filter(f => input(id, f)).map(f => [`${id}_${f}`, '']);
    const { ok } = await _deps.patchSettings(Object.fromEntries(cleared));
    if (!ok) { _deps.toast(`Could not disconnect ${nameOf(id)}`, 'error'); return; }
    fillClientForm(id, appSettings);
    _deps.refreshBars();
  });
}

export function initDirectClients(deps: DirectClientDeps): void {
  _deps = deps;
  const idOf = (el: Element) => (el as HTMLElement).dataset['client'] as DirectClientID;
  registerActions('click', {
    connectClient: el => { void connectClient(idOf(el)); },
    disconnectClient: el => { void disconnectClient(idOf(el)); },
  });
  registerActions('keydown', {
    connectClientOnEnter: (el, e) => { if ((e as KeyboardEvent).key === 'Enter') void connectClient(idOf(el)); },
  });
}
