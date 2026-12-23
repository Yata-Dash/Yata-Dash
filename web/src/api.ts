// api.ts — all HTTP calls to the Go backend
// To add a new endpoint: add a typed function here. Nothing else needs changing.
import type {
  AlertRule, AlertsResponse, ApiTokenInfo, AppSettings, AuthStatus, BackupsResponse, DefsPayload, DefsReloadResult,
  ClientKind, DetectTypeResponse, DryRunResult,
  HistorySeriesResponse,
  LogsResponse, NotificationConfig, NotificationsPatch, NotifyDestination, OptOutEntry, PathwayFromResponse, PathwayPathsResponse, PathwayPinnedResponse,
  PathwayTargetsResponse, ProwlarrIndexer, QUIInstance,
  ScrapeStatusMap, StatsMap, TestStatusMap, ThemeInfo, TorrentClient, Tracker, TrackerGroupMap,
  TrackerPayload, TrackerStatsResponse, TrackerTestOverrides, TrackerTestResult, UpdateStatus,
} from './types';
import type { HostEdits } from './utils/hostList';

const JSON_HEADERS = { 'Content-Type': 'application/json' };

export type ApiResult<T> = { ok: boolean; status: number; data: T };

// Fired when a protected endpoint returns 401 (session expired / not logged in).
// main.ts registers a handler that shows the login gate. Auth endpoints are
// exempt so a failed login doesn't recurse into the gate.
let onUnauthorized: (() => void) | null = null;
export function setUnauthorizedHandler(fn: () => void) { onUnauthorized = fn; }

/** timeoutMs bounds response and body read; past it the call settles as status 0.
 *  Pollers skip ticks while a request is in flight, so a hung one would stop polling. */
type CallOpts = RequestInit & { timeoutMs?: number };

async function call<T>(path: string, opts: CallOpts = {}): Promise<ApiResult<T>> {
  const { timeoutMs, ...init } = opts;
  const ctrl = timeoutMs ? new AbortController() : null;
  const timer = ctrl ? setTimeout(() => ctrl.abort(), timeoutMs) : undefined;
  try {
    const res = await fetch(path, { headers: JSON_HEADERS, ...init, ...(ctrl ? { signal: ctrl.signal } : {}) });
    const data = await res.json().catch(() => ({}) as T);
    if (ctrl?.signal.aborted) return { ok: false, status: 0, data: {} as T }; // body read cut short
    // Only Yata's own auth middleware (body {"error":"unauthorized"}) means
    // the session expired — a 401 relayed from a tracker or integration
    // (e.g. an expired TRACKER cookie during a profile scrape) must not
    // re-show the login gate.
    if (res.status === 401 && !path.startsWith('/api/auth/') &&
        (data as { error?: string })?.error === 'unauthorized') onUnauthorized?.();
    return { ok: res.ok, status: res.status, data: data as T };
  } catch {
    // Network failure or timeout — callers must keep cached data.
    return { ok: false, status: 0, data: {} as T };
  } finally {
    clearTimeout(timer);
  }
}

// Bulk stats waits on every tracker server-side (30 s each, eight at a time), so it gets the most room.
const STATS_TIMEOUT_MS = 5 * 60_000;
const POLL_TIMEOUT_MS  = 60_000;

// ── Auth (single-user basic auth) ──────────────────────────────────────────
export type AuthResult = {
  ok: boolean; username?: string; error?: string; retry_after?: number;
  /** Returned once at enrolment/regeneration and never again — only hashes are kept. */
  recovery_codes?: string[];
};

/** Enrolment payload: the QR to scan plus the same secret in typeable form. */
export type TOTPStart = {
  secret: string;          // grouped for reading off the screen
  secret_compact: string;  // ungrouped, for copy-to-clipboard
  uri: string;
  qr_svg: string;
  error?: string;
};

export const fetchAuthStatus = () => call<AuthStatus>('/api/auth/status');

/** `code` is the second factor — a six-digit authenticator code or a recovery
 *  code. Omitted on the first leg; the server replies `totp_required` when the
 *  account has 2FA on and the login form then asks for it. */
export const authLogin = (username: string, password: string, code?: string) =>
  call<AuthResult>('/api/auth/login', { method: 'POST', body: JSON.stringify({ username, password, code }) });

export const authTOTPStart = (password: string) =>
  call<TOTPStart>('/api/auth/totp/start', { method: 'POST', body: JSON.stringify({ password }) });

export const authTOTPEnable = (code: string) =>
  call<AuthResult>('/api/auth/totp/enable', { method: 'POST', body: JSON.stringify({ code }) });

export const authTOTPDisable = (password: string, code: string) =>
  call<AuthResult>('/api/auth/totp/disable', { method: 'POST', body: JSON.stringify({ password, code }) });

export const authTOTPRegenerateRecovery = (password: string, code: string) =>
  call<AuthResult>('/api/auth/totp/recovery', { method: 'POST', body: JSON.stringify({ password, code }) });

export const authSetup = (username: string, password: string) =>
  call<AuthResult>('/api/auth/setup', { method: 'POST', body: JSON.stringify({ username, password }) });

export const authLogout = () =>
  call<AuthResult>('/api/auth/logout', { method: 'POST' });

export const authChangePassword = (password: string, new_password: string) =>
  call<AuthResult>('/api/auth/password', { method: 'POST', body: JSON.stringify({ password, new_password }) });

/** `code` is required when 2FA is on: removing the account removes it too. */
export const authDisable = (password: string, code?: string) =>
  call<AuthResult>('/api/auth/disable', { method: 'POST', body: JSON.stringify({ password, code }) });

// There is no reset endpoint. Recovery is a 2FA recovery code, or running the
// binary with -reset-auth on the host — see internal/api/auth.go.

// ── Logs (rolling logger) ───────────────────────────────────────────────────
export const fetchLogs = (limit = 500) =>
  call<LogsResponse>(`/api/logs?limit=${limit}`);

export const clearLogs = () =>
  call<{ ok: boolean }>('/api/logs', { method: 'DELETE' });

/** Download URL for the full rotating log file. */
export const logsDownloadUrl = () => '/api/logs/download';

// ── Config import/export + backups ──────────────────────────────────────────
export const historyCsvUrl = () => '/api/history/export.csv';

export type ConfigExportResult =
  | { ok: true; blob: Blob }
  | { ok: false; status: number; error?: string; retryAfter?: number };

/**
 * POST /api/config/export — the config backup, re-authenticated.
 *
 * A POST returning a blob rather than a link the browser navigates to. As a
 * GET this was reachable by cross-site navigation (safe methods skip the
 * cross-site check, and a SameSite=Lax cookie still travels on a top-level
 * navigation), so any page the user visited could make their credentials
 * download themselves. It also has nowhere to put the password.
 *
 * `code` is only read when the account has 2FA enabled.
 */
export async function exportConfigFile(password: string, code = ''): Promise<ConfigExportResult> {
  try {
    const res = await fetch('/api/config/export', {
      method: 'POST', headers: JSON_HEADERS, body: JSON.stringify({ password, code }),
    });
    if (!res.ok) {
      const data = await res.json().catch(() => ({}) as Record<string, unknown>);
      return {
        ok: false, status: res.status,
        error: typeof data['error'] === 'string' ? data['error'] : undefined,
        retryAfter: typeof data['retry_after'] === 'number' ? data['retry_after'] : undefined,
      };
    }
    return { ok: true, blob: await res.blob() };
  } catch {
    return { ok: false, status: 0 };
  }
}

/** Import a full config (raw JSON text). Backend backs up the current one first. */
export const importConfig = (json: string) =>
  call<{ ok: boolean; error?: string; opt_out?: OptOutEntry }>('/api/config/import', { method: 'POST', body: json });

export const fetchBackups = () => call<BackupsResponse>('/api/backups');
export const createBackup = () => call<{ ok: boolean }>('/api/backups', { method: 'POST' });

// ── Alerts & notifications ──────────────────────────────────────────────────
export const fetchNotifications = () => call<NotificationConfig>('/api/notifications');
/** Replaces everything: import only. The editor saves with patchNotifications. */
export const saveNotifications = (n: NotificationConfig) =>
  call<NotificationConfig>('/api/notifications', { method: 'PUT', body: JSON.stringify(n) });
export const patchNotifications = (p: NotificationsPatch) =>
  call<NotificationConfig>('/api/notifications', { method: 'PATCH', body: JSON.stringify(p) });
export const testNotification = (dest: NotifyDestination) =>
  call<{ ok: boolean; error?: string }>('/api/notifications/test', { method: 'POST', body: JSON.stringify(dest) });
export const dryRunRule = (rule: AlertRule) =>
  call<{ results: DryRunResult[]; error?: string }>('/api/notifications/dryrun', { method: 'POST', body: JSON.stringify(rule) });
export const notificationsExportUrl = () => '/api/notifications/export';

/** Builds the weekly digest text without sending or mutating any state. */
export const fetchDigestPreview = () => call<{ text: string }>('/api/notifications/digest/preview');

/** Builds and sends the digest right now, independent of the schedule. */
export const sendDigestNow = () =>
  call<{ ok: boolean; sent_to: number; error?: string }>('/api/notifications/digest/send', { method: 'POST' });

// ── Trackers ──────────────────────────────────────────────────────────────

export const fetchTrackers = () => call<Tracker[]>('/api/trackers');

export const addTracker = (payload: TrackerPayload) =>
  call<Tracker>('/api/trackers', { method: 'POST', body: JSON.stringify(payload) });

export const updateTracker = (id: string, payload: TrackerPayload) =>
  call<Tracker>(`/api/trackers/${id}`, { method: 'PUT', body: JSON.stringify(payload) });

/** Removes the tracker and its stored history, or neither. history_pending:
 *  the tracker is removed, and Yata deletes its history later. */
export const deleteTracker = (id: string) =>
  call<{ ok: boolean; history_pending?: boolean }>(`/api/trackers/${id}`, { method: 'DELETE' });

/** Actively test a tracker's API + profile scrape (real requests). Optional
 *  overrides test the CURRENT edit-panel form values (e.g. an unsaved
 *  cookie) instead of only what's saved — omit to test the stored values. */
export const testTracker = (id: string, overrides?: TrackerTestOverrides) =>
  call<TrackerTestResult>(`/api/trackers/${id}/test`, {
    method: 'POST',
    ...(overrides ? { body: JSON.stringify(overrides) } : {}),
  });

/** Record that the user logged in to a tracker, feeding the inactivity
 *  countdown. No body records "now"; passing at:'' clears a mistaken record.
 *  Yata never observes a login — this only ever stores what the user says. */
export const recordTrackerLogin = (id: string, at?: string) =>
  call<Tracker>(`/api/trackers/${encodeURIComponent(id)}/logged-in`, {
    method: 'POST',
    ...(at !== undefined ? { body: JSON.stringify({ at }) } : {}),
  });

/** Probe candidate tracker types with the stored API key, adopting the first
 *  that returns stats. Only valid for trackers with no definition. */
export const detectTrackerType = (id: string) =>
  call<DetectTypeResponse>(`/api/trackers/${encodeURIComponent(id)}/detect`, { method: 'POST' });

/** Ad-hoc connectivity test for a tracker that hasn't been added yet
 *  (Add-mode Test button). Body is the same shape as addTracker's payload.
 *  Never persisted — the modal shows the result directly. */
export const testTrackerAdhoc = (payload: TrackerPayload) =>
  call<TrackerTestResult>('/api/trackers/test-adhoc', { method: 'POST', body: JSON.stringify(payload) });

/** Cached last-test results for all trackers (absent = not tested yet). */
export const fetchTestStatus = () =>
  call<TestStatusMap>('/api/trackers/test-status');

// ── Stats (unified merged view) ───────────────────────────────────────────

/** What Yata has stored for every tracker, with each one's last outcome. Contacts no tracker. */
export const fetchBulkStats = () =>
  call<StatsMap>('/api/stats', { timeoutMs: POLL_TIMEOUT_MS });

/** Contacts every enabled tracker now, then answers like fetchBulkStats. */
export const refreshBulkStats = () =>
  call<StatsMap>('/api/stats/refresh', { method: 'POST', timeoutMs: STATS_TIMEOUT_MS });

export const fetchSingleStats = (id: string) =>
  call<TrackerStatsResponse>(`/api/stats/${id}`);

/** Contacts one tracker now, then answers like fetchSingleStats. */
export const refreshSingleStats = (id: string) =>
  call<TrackerStatsResponse>(`/api/stats/${id}/refresh`, { method: 'POST' });

// ── Profile scraping ──────────────────────────────────────────────────────

/** Run a profile scrape. 200 → fresh TrackerStatsResponse; 429 → ScrapeBlocked. */
export const runScrape = (id: string) =>
  call<TrackerStatsResponse>(`/api/scrape/${id}`, { method: 'POST' });

export const fetchScrapeStatus = () =>
  call<ScrapeStatusMap>('/api/scrape-status', { timeoutMs: POLL_TIMEOUT_MS });

// ── History ───────────────────────────────────────────────────────────────

/** History-view data feed. Omitted trackers/fields = all recorded. */
export const fetchPathwaysFrom = (trackerId: string) =>
  call<PathwayFromResponse>(`/api/pathways/from?tracker=${encodeURIComponent(trackerId)}`);

export const fetchHistorySeries = (opts: { trackers?: string[]; fields?: string[]; range?: string; granularity?: string }) => {
  const qs = new URLSearchParams();
  if (opts.trackers?.length) qs.set('trackers', opts.trackers.join(','));
  if (opts.fields?.length)   qs.set('fields', opts.fields.join(','));
  if (opts.range)            qs.set('range', opts.range);
  if (opts.granularity)      qs.set('granularity', opts.granularity);
  const q = qs.toString();
  return call<HistorySeriesResponse>(`/api/history/series${q ? `?${q}` : ''}`, { timeoutMs: POLL_TIMEOUT_MS });
};

// ── API tokens (for integrations) ─────────────────────────────

export const fetchApiTokens = () => call<ApiTokenInfo[]>('/api/tokens');

/** Create a token. The response's `token` is the plaintext — shown ONCE. */
export const createApiToken = (name: string, access: string[]) =>
  call<{ token: string; info: ApiTokenInfo }>('/api/tokens', {
    method: 'POST',
    body: JSON.stringify({ name, access }),
  });

export const setApiTokenAccess = (id: string, access: string[]) =>
  call<{ ok: boolean; access: string[] }>(`/api/tokens/${id}`, {
    method: 'PATCH',
    body: JSON.stringify({ access }),
  });

export const revokeApiToken = (id: string) =>
  call<{ ok: boolean }>(`/api/tokens/${id}`, { method: 'DELETE' });

// ── Settings ──────────────────────────────────────────────────────────────

export const fetchSettings = () => call<AppSettings>('/api/settings');


// ── Update check (versions.json on the repo; contacts GitHub only on demand) ──
export const fetchUpdateStatus = () => call<UpdateStatus>('/api/updates');
export const runUpdateCheck = () => call<UpdateStatus>('/api/updates/check', { method: 'POST' });
/** Use the definitions the last check found: the ones published then, whose changes were shown. */
export const updateDefinitions = (published: number) =>
  call<UpdateStatus>('/api/updates/definitions', { method: 'POST', body: JSON.stringify({ published }) });

/** PATCH /api/settings changes only the fields sent and returns the full,
 *  masked settings. Send just what this action changed: a whole object built
 *  from a copy loaded earlier would put back anything another tab changed
 *  since (#94). Leaving out a secret means "keep it" (same origin only). */
export const patchSettings = (changes: Partial<AppSettings> & HostEdits) =>
  call<AppSettings>('/api/settings', { method: 'PATCH', body: JSON.stringify(changes) });

// ── Tracker definitions ───────────────────────────────────────────────────

export const fetchDefs = () => call<DefsPayload>('/api/defs');

export const reloadDefs = () =>
  call<DefsReloadResult>('/api/defs/reload', { method: 'POST' });

/** Pages wait for it to be drawn whole, but not for ever. */
export const fetchTrackerGroups = () =>
  call<TrackerGroupMap>('/api/tracker-groups', { timeoutMs: POLL_TIMEOUT_MS });

// ── In-app alerts ─────────────────────────────────────────────────────────

export const fetchAlerts = (q: { q?: string; tracker?: string; limit?: number; offset?: number } = {}) => {
  const p = new URLSearchParams();
  if (q.q) p.set('q', q.q);
  if (q.tracker) p.set('tracker', q.tracker);
  if (q.limit) p.set('limit', String(q.limit));
  if (q.offset) p.set('offset', String(q.offset));
  const qs = p.toString();
  return call<AlertsResponse>('/api/alerts' + (qs ? '?' + qs : ''));
};

/** No ids = mark every unread alert read. */
export const markAlertsRead = (ids?: number[]) =>
  call<{ unread: number }>('/api/alerts/read', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ ids: ids ?? [] }),
  });

export const deleteAlert = (id: number) =>
  call<{ unread: number }>(`/api/alerts/${id}`, { method: 'DELETE' });

/** Delete every alert that q and tracker list, but none newer than newest. */
export const clearAlerts = (q: { q: string; tracker: string; newest: number }) =>
  call<{ unread: number }>(`/api/alerts?${new URLSearchParams({ ...q, newest: String(q.newest) })}`, { method: 'DELETE' });

// ── Pathways ──────────────────────────────────────────────────────────────

/** 404 ({error:"pathways_data_missing"}) = feature off — hide the view. */
export const fetchPathwayTargets = () =>
  call<PathwayTargetsResponse>('/api/pathways/targets');

export const fetchPathwayPaths = (target: string) =>
  call<PathwayPathsResponse>(`/api/pathways/paths?target=${encodeURIComponent(target)}`);

export const fetchPathwayPinned = () =>
  call<PathwayPinnedResponse>('/api/pathways/pinned');

// ── Mock / demo trackers ──────────────────────────────────────────────────

export const fetchMockScenarios = () => call<string[]>('/api/mock/scenarios');

// ── Torrent clients ───────────────────────────────────────────────────────

/** What a change names; the rest stays. Naming url logs in with it first, and
 *  nothing is saved unless that worked. */
export type ClientChange = Partial<Omit<TorrentClient, 'id' | 'kind'>>;
/** Every change answers with the whole list. */
type ClientReply = { id?: string; torrent_clients?: TorrentClient[]; version?: string; error?: string };

export const addClient = (kind: ClientKind, login: ClientChange) =>
  call<ClientReply>('/api/clients', { method: 'POST', body: JSON.stringify({ kind, ...login }) });

export const changeClient = (id: string, change: ClientChange) =>
  call<ClientReply>(`/api/clients/${id}`, { method: 'PATCH', body: JSON.stringify(change) });

export const removeClient = (id: string) =>
  call<ClientReply>(`/api/clients/${id}`, { method: 'DELETE' });

/** The numbers for a client's bar, or for that of one of a qui's instances. */
export const fetchClientStats = (id: string, instance?: number) =>
  call<Record<string, unknown>>(`/api/clients/${id}/stats${instance === undefined ? '' : `?instance=${instance}`}`, { timeoutMs: POLL_TIMEOUT_MS });

export const fetchQUIInstances = (id: string) =>
  call<QUIInstance[]>(`/api/clients/${id}/instances`, { timeoutMs: POLL_TIMEOUT_MS });

/** Which of the others this client turns out to be, as in backup_for; '' = none. */
export const fetchClientSame = (id: string) =>
  call<{ same_as?: string }>(`/api/clients/${id}/same`);

// ── Prowlarr / Jackett imports ────────────────────────────────────────────
// Both proxy the manager's indexer list; the backend saves the connection
// (URL + secret) on a successful fetch so the sections come prefilled.

export const fetchProwlarrIndexers = (url: string, apiKey: string) =>
  call<ProwlarrIndexer[]>('/api/prowlarr/indexers', {
    method: 'POST',
    body: JSON.stringify({ url, api_key: apiKey }),
  });

export const fetchJackettIndexers = (url: string, adminPassword: string) =>
  call<ProwlarrIndexer[]>('/api/jackett/indexers', {
    method: 'POST',
    body: JSON.stringify({ url, admin_password: adminPassword }),
  });

// ── Themes ────────────────────────────────────────────────────────────────

export const fetchThemes = () =>
  call<ThemeInfo[]>('/api/themes');

/**
 * Apply a theme by setting data-theme on <html> and loading/unloading the
 * theme stylesheet.  Safe to call with "" or "default" to reset to defaults.
 */
export function applyTheme(themeId: string) {
  const id = (!themeId || themeId === 'default') ? '' : themeId;
  const html = document.documentElement;

  if (id) {
    html.setAttribute('data-theme', id);
  } else {
    html.removeAttribute('data-theme');
  }

  // Load / swap the theme stylesheet
  let link = document.getElementById('theme-stylesheet') as HTMLLinkElement | null;
  if (id) {
    if (!link) {
      link = document.createElement('link');
      link.id   = 'theme-stylesheet';
      link.rel  = 'stylesheet';
      document.head.appendChild(link);
    }
    // Fire themechange once the new CSS has parsed so sparklines can re-read variables
    const dispatch = () => document.dispatchEvent(new CustomEvent('themechange'));
    link.onload = dispatch;
    link.href = `/static/themes/${id}.css?v=${Date.now()}`;
    // If same href base (e.g. re-selecting active theme) force a refresh
    if (link.sheet) dispatch();
  } else {
    link?.remove();
    // Default theme removes the sheet — dispatch immediately since :root vars apply instantly
    document.dispatchEvent(new CustomEvent('themechange'));
  }
}
