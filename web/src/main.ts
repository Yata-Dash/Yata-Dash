// main.ts — application bootstrap and refresh orchestration
//
// Boot flow: loadSettings → loadTrackers → bulk stats → scrape-status →
// render. A 5-minute timer refreshes stats/history; profile scrapes fire via
// /api/scrape/{id} from the per-tracker button or auto-sync (when allowed).
//
// STALE DATA RULE: statsCache entries are only ever *merged*, never blanked.
// When a refresh/scrape fails (error, 429, network down) the previously
// stored fields stay in the cache and keep rendering.
import * as api from './api';
import * as state from './state';
import { startIconFallback } from './utils/icons';
import { keepFocus, setSwitch } from './utils/controls';
import { modalFocusFor } from './utils/dialog';
import { gridFilterStale, renderGrid, renderCard, setGridRerender } from './views/grid';
import { renderFilterBar, setFilterRerender } from './views/filterBar';
import { renderAggCards } from './views/aggCards';
import { renderQuiBars, refreshQuiStats, renderQUIInstanceChecklist } from './components/qui';
import { initAlertsPanel, refreshAlertCount } from './components/alertsPanel';
import { toast } from './components/toast';
import { openColCustomizer, toggleColVisible } from './components/cols';
import { initTargetsPopover, openTargetsPopover, closeTargetsPopover } from './components/targetsPopover';
import { loadColPrefs, resetColPrefs, setScrapeStatus, scrapeStatus } from './state';
import { errLabel } from './utils/format';
import * as trackersTab from './components/trackersTab';
import * as logsTab from './components/logs';
import * as alertsTab from './components/alertsTab';
import * as tokensTab from './components/tokensTab';
import * as panel from './components/trackerPanel';
import * as account from './components/accountSettings';
import * as settingsPage from './components/settingsPage';
import * as detail from './views/detail';
import * as historyView from './views/history';
import * as tableView from './views/table';
import { initPathways, refreshPinned } from './views/pathways';
import { setCapsOpen } from './components/capabilities';
import { localStore, sessionStore } from './utils/storage';
import { newestFetchMs, refreshStamp } from './utils/freshness';
import { registerActions } from './utils/actions';
import type { ColPref, HistoryPoint, ScrapeBlocked, TrackerStatsResponse, ViewMode } from './types';

// ── Column prefs (persisted) ──────────────────────────────────────────────
let colPrefs: ColPref[] = loadColPrefs();

// ── Timers ────────────────────────────────────────────────────────────────
// Cadences are user-settable; the guards mirror the backend floors. The manual
// refresh button and Tracker Test bypass these entirely.
const refreshMs = () =>
  Math.max(15, state.appSettings.refresh_interval_minutes || 30) * 60 * 1000;
/** How often the page re-reads the stored stats between full cycles (see scheduleRefresh). */
const STORED_STATS_MS = 60_000;
const quiRefreshMs = () =>
  Math.max(1, state.appSettings.qui_refresh_seconds || 10) * 1000;
let refreshTimer: ReturnType<typeof setInterval> | null = null;
let storedTimer:  ReturnType<typeof setInterval> | null = null;
let quiTimer:     ReturnType<typeof setInterval> | null = null;

// ── Boot ──────────────────────────────────────────────────────────────────
window.addEventListener('DOMContentLoaded', async () => {
  applyView(state.currentView, false);
  applyRoute();
  await boot();
});

async function boot() {
  void loadSelfHostedIcons(); // swap to a self-hosted Font Awesome (e.g. Pro) if present
  // Auth gate: when an account is configured but this session isn't logged in,
  // show the login overlay and stop — boot resumes after a successful login.
  if (!(await ensureAuthenticated())) return;
  await loadSettings();
  maybeShowAuthNudge(); // after settings so the persistent opt-out is honoured
  await loadTrackers();
  initAlertsPanel(); // after trackers: the source filter names them
  // The first applyView ran before the trackers loaded: a page opened on
  // History draws it again now that they are here.
  if (state.currentView === 'history' && !isSettingsRoute()) applyView('history', false);
  void initPathwaysFeature(); // independent of stats — don't block the refresh
  await refreshAllStats();
  void refreshAlertCount();
  await loadScrapeStatus();
  await Promise.all([loadHistory(), loadTrackerGroups()]);
  // Tracker groups drive the History view's target reference lines; if the app
  // booted straight into that view, redraw now that the groups have arrived.
  historyView.redrawHistory();
  await loadQUIInstances();
  renderQuiBars(state.appSettings, state.quiInstancesMeta);
  await refreshQui();
  scheduleRefresh();
  scheduleQuiRefresh();
  scrapeWhatIsAllowed();
}

// ── Auth gate (single-user basic auth) ─────────────────────────────────────
/** Returns true if the app may load; false when the login gate was shown. */
async function ensureAuthenticated(): Promise<boolean> {
  const { ok, data } = await api.fetchAuthStatus();
  if (ok && data.configured && !data.authenticated) {
    showLogin();
    return false;
  }
  // Record whether login is unconfigured; the banner is shown later, AFTER
  // loadSettings, so the persistent hide_login_warning opt-out is honoured
  // (this runs before settings are loaded).
  _noAccount = ok && !data.configured;
  return true;
}

let _noAccount = false;

/** Show the "login protection is off" banner when login is unconfigured,
 *  unless the user opted out permanently (hide_login_warning) or dismissed it
 *  for this session. Called after settings load. */
function maybeShowAuthNudge() {
  if (!_noAccount) return;
  if (state.appSettings.hide_login_warning) return;
  if (sessionStore.get('yata-nudge-dismissed') === '1') return;
  const el = document.getElementById('auth-nudge');
  if (el) el.style.display = 'flex';
}
function hideAuthNudgeEl() {
  const el = document.getElementById('auth-nudge');
  if (el) el.style.display = 'none';
}
/** The × — dismiss for this session only (returns next session). */
function dismissAuthNudge() {
  sessionStore.set('yata-nudge-dismissed', '1');
  hideAuthNudgeEl();
}
/** "Don't warn me again" — persist the opt-out server-side so the banner
 *  never returns (reversible from Settings → General → Account). */
async function dontWarnLogin() {
  hideAuthNudgeEl();
  const { ok } = await api.patchSettings({ hide_login_warning: true });
  if (ok) {
    state.setAppSettings({ ...state.appSettings, hide_login_warning: true });
    toast('Login-protection warning hidden. Re-enable it in Settings → General.', 'success');
  }
}
(window as any).dismissAuthNudge = dismissAuthNudge;
(window as any).dontWarnLogin = dontWarnLogin;
/** Settings → General reversible control for the banner opt-out. show=true
 *  means "warn me" (hide_login_warning=false). Reflects immediately on the
 *  dashboard banner when login is still unconfigured. */
(window as any).setLoginWarnVisible = async (show: boolean) => {
  const { ok } = await api.patchSettings({ hide_login_warning: !show });
  if (!ok) return;
  state.setAppSettings({ ...state.appSettings, hide_login_warning: !show });
  sessionStore.remove('yata-nudge-dismissed'); // an explicit choice overrides a session dismiss
  if (show) maybeShowAuthNudge(); else hideAuthNudgeEl();
};

function showLogin() {
  const ov = document.getElementById('login-overlay');
  // Already showing: leave the form exactly as the user left it.
  //
  // This is wired as the handler for EVERY 401, and the background pollers
  // keep running while the gate is up — so it fires every few seconds. Reset
  // the fields here and a second-factor code is wiped out from under someone
  // mid-type, which made 2FA login effectively impossible to complete.
  // Stopping the pollers (see stopBackgroundRefresh) removes most of those
  // calls; this makes the remainder harmless.
  if (ov && ov.style.display === 'flex') return;
  if (ov) ov.style.display = 'flex';
  stopBackgroundRefresh();
  // A fresh visit starts at the first leg: whether 2FA applies is the server's
  // answer to this login, not a leftover from the last one.
  const group = document.getElementById('login-2fa-group');
  if (group) group.style.display = 'none';
  const codeEl = document.getElementById('login-code') as HTMLInputElement | null;
  if (codeEl) codeEl.value = '';
  // The app behind the gate goes inert, and Tab stays on the form.
  modalFocusFor(ov)?.open(document.getElementById('login-username'));
}

function hideLogin() {
  const ov = document.getElementById('login-overlay');
  if (ov) ov.style.display = 'none';
  modalFocusFor(ov)?.close();
}

/** True while the login gate is covering the app. */
function loginGateOpen(): boolean {
  return document.getElementById('login-overlay')?.style.display === 'flex';
}

/** Stop the polling timers. Every poll while logged out is a guaranteed 401:
 *  it fills the console, hammers the server, and re-triggers the unauthorized
 *  handler. boot() re-arms them after a successful sign-in. */
function stopBackgroundRefresh() {
  if (refreshTimer) { clearInterval(refreshTimer); refreshTimer = null; }
  if (storedTimer) { clearInterval(storedTimer); storedTimer = null; }
  if (quiTimer) { clearInterval(quiTimer); quiTimer = null; }
}

/** Reveal the second-factor field and move focus into it. */
function showLogin2FA() {
  const group = document.getElementById('login-2fa-group');
  if (group) group.style.display = '';
  const input = document.getElementById('login-code') as HTMLInputElement | null;
  input?.focus();
}

async function submitLogin(e: Event) {
  e.preventDefault();
  const u = (document.getElementById('login-username') as HTMLInputElement).value.trim();
  const p = (document.getElementById('login-password') as HTMLInputElement).value;
  const codeEl = document.getElementById('login-code') as HTMLInputElement | null;
  const code = codeEl?.value.trim() ?? '';
  const errEl = document.getElementById('login-error');
  const btn = document.getElementById('login-submit') as HTMLButtonElement;
  if (errEl) errEl.style.display = 'none';
  btn.disabled = true; btn.textContent = 'Signing in…';
  const { ok, data, status } = await api.authLogin(u, p, code || undefined);
  btn.disabled = false; btn.textContent = 'Sign in';
  if (ok && data.ok) {
    (document.getElementById('login-password') as HTMLInputElement).value = '';
    if (codeEl) codeEl.value = '';
    hideLogin();
    await boot();
    return;
  }
  // The password was right and the account has 2FA — ask for the code. This
  // is the normal path, not an error, so nothing is shown in red.
  if (status === 401 && data.error === 'totp_required') {
    showLogin2FA();
    return;
  }
  // Locked out after too many attempts.
  if (status === 429 && data.error === 'locked') {
    const mins = Math.max(1, Math.ceil((data.retry_after ?? 0) / 60));
    const locked = document.getElementById('login-locked');
    const msg = document.getElementById('login-locked-msg');
    if (msg) msg.textContent = `Too many failed attempts — temporarily locked out. Try again in about ${mins} minute${mins === 1 ? '' : 's'}.`;
    if (locked) locked.style.display = 'block';
    return;
  }
  if (errEl) {
    errEl.textContent = data.error === 'totp_invalid'
      ? 'That code is not valid. Codes change every 30 seconds — try the current one, or use a recovery code.'
      : status === 401 ? 'Invalid username or password.'
      : 'Sign in failed — please try again.';
    errEl.style.display = 'block';
    if (data.error === 'totp_invalid' && codeEl) { codeEl.value = ''; codeEl.focus(); }
  }
}
(window as any).submitLogin = submitLogin;

/** Log out and re-show the gate (used by Settings → Account). */
async function doLogout() {
  await api.authLogout();
  showLogin();
}
(window as any).doLogout = doLogout;

// A 401 from any protected endpoint (expired session) re-shows the gate.
api.setUnauthorizedHandler(showLogin);

// ── Settings ──────────────────────────────────────────────────────────────
async function loadSettings() {
  const { ok, data } = await api.fetchSettings();
  if (ok) {
    state.setAppSettings(data);
    applyPrivateMode(data.private_mode ?? false);
    api.applyTheme(data.theme ?? '');
    updateScrapeAlert();
  }
}

/** Auto-load a self-hosted Font Awesome (e.g. Pro) if the user has dropped the
 *  files at /static/fontawesome/css/all.min.css — no setting needed. It
 *  supersedes the bundled free CDN, so tracker Pro icons (lobster, crab, …)
 *  render. Absent → silently keeps the free set. */
async function loadSelfHostedIcons(): Promise<void> {
  if (document.getElementById('icon-selfhost')) return;
  const url = '/static/fontawesome/css/all.min.css';
  let selfHosted = false;
  try {
    // no-store: a cached 200 must not outlive a removed/renamed Pro set.
    const res = await fetch(url, { method: 'HEAD', cache: 'no-store' });
    selfHosted = res.ok;
  } catch { /* keep the free set */ }

  // Runs after the fallback engine's font probe: writes the icon-set status
  // line in Settings → Display, and — when even the SOLID face of a
  // self-hosted kit is dead (fundamentally broken install) — re-enables the
  // free CDN so the fallback stars themselves can render.
  const finish = (dead: { label: string; prefix: string }[]) => {
    renderIconSetStatus(selfHosted, dead);
    // Only when the DEFAULT solid style itself is dead is the kit broken
    // enough that even fallback stars can't render — rescue with the free CDN.
    if (selfHosted && dead.some(d => d.prefix === 'fas')) {
      const cdn = document.querySelector('link[href*="font-awesome"]') as HTMLLinkElement | null;
      if (cdn) cdn.disabled = false;
    }
  };

  if (!selfHosted) {
    // Free set only: Pro-only icon classes in tracker defs have no CSS rule
    // here — start the fallback engine once every stylesheet has loaded so
    // missing glyphs get swapped for a free icon instead of blank space.
    if (document.readyState === 'complete') void startIconFallback().then(finish);
    else window.addEventListener('load', () => void startIconFallback().then(finish), { once: true });
    return;
  }

  const link = document.createElement('link');
  link.id = 'icon-selfhost';
  link.rel = 'stylesheet';
  link.href = url;
  // Even a Pro set can miss icons (older kits) — run the fallback once the
  // self-hosted CSS has actually parsed, never before (a premature sweep
  // would "fix" Pro icons whose rules simply hadn't arrived yet).
  link.onload = () => void startIconFallback().then(finish);
  link.onerror = () => void startIconFallback().then(finish);
  document.head.appendChild(link);
  // Disable the free CDN — the self-hosted set is a superset, so loading both
  // is wasteful and could create font-family ambiguity.
  const cdn = document.querySelector('link[href*="font-awesome"]') as HTMLLinkElement | null;
  if (cdn) cdn.disabled = true;
}

/** Icon-set health line under the Font Awesome hint in Settings → Display. */
function renderIconSetStatus(selfHosted: boolean, dead: { label: string }[]) {
  const el = document.getElementById('fa-status');
  if (!el) return;
  el.style.display = '';
  if (!selfHosted) {
    el.innerHTML = `<i class="fas fa-circle-info" style="margin-right:5px"></i>Using the bundled free icon set — Pro-only tracker icons show a generic fallback.`;
    el.style.color = 'var(--text3)';
  } else if (!dead.length) {
    el.innerHTML = `<i class="fas fa-circle-check" style="margin-right:5px"></i>Self-hosted Font Awesome loaded — all icon styles available.`;
    el.style.color = 'var(--green)';
  } else {
    el.innerHTML = `<i class="fas fa-triangle-exclamation" style="margin-right:5px"></i>` +
      `Self-hosted Font Awesome found, but these styles failed to load: <strong>${
        dead.map(d => d.label).join(', ')}</strong>. ` +
      `Copy the missing <code>.woff2</code> files from your Font Awesome download into ` +
      `<code>static/fontawesome/webfonts/</code> (next to <code>css/</code>) — affected icons show a fallback star until then.`;
    el.style.color = 'var(--amber)';
  }
}

function applyPrivateMode(on: boolean) {
  document.body.classList.toggle('private-mode', on);
  // Topbar eye reflects the state: open eye = visible, slashed = blurred.
  const eye = document.getElementById('privacy-eye');
  const eyeOff = document.getElementById('privacy-eye-off');
  if (eye) eye.style.display = on ? 'none' : '';
  if (eyeOff) eyeOff.style.display = on ? '' : 'none';
  document.getElementById('privacy-btn')?.classList.toggle('active', on);
  // Keep the settings-page toggle in sync if it's rendered.
  const track = document.getElementById('s-private-track');
  if (track) setSwitch(track, on);
}

/** Topbar eye button: toggle username blur without opening settings. */
async function togglePrivacyQuick() {
  const next = !(state.appSettings.private_mode ?? false);
  applyPrivateMode(next); // instant feedback
  state.appSettings.private_mode = next;
  // Through the settings form's queue: the open form shows this toggle too.
  const { ok } = await settingsPage.patchSettingsNow({ private_mode: next });
  if (ok) {
    // Queued behind a form save, whose reload may have put the old value back.
    state.appSettings.private_mode = next;
    applyPrivateMode(next);
  } else {
    // Revert on failure so the UI never lies about what's stored.
    state.appSettings.private_mode = !next;
    applyPrivateMode(!next);
  }
}

// ── Scrape status ──────────────────────────────────────────────────────────
async function loadScrapeStatus() {
  const { ok, data } = await api.fetchScrapeStatus();
  if (ok) {
    setScrapeStatus(data);
    updateScrapeAlert();
    // Per-card/-row "Profile scraping off" badges read scrapeStatus directly
    // from state — re-render so they don't lag a full refresh cycle. The
    // Health card and the expanded rows' uptime strip read it too, so both
    // views have to redraw here as well.
    renderGridFull();
    renderTable();
    renderAggCards(state.trackers, state.statsCache, state.historyData);
  }
}

function updateScrapeAlert() {
  const bar = document.getElementById('scrape-alert-bar');
  if (!bar) return;
  // API-only mode is the only thing left on this bar: a standing statement of
  // configuration, not an event, so it has nothing to alert about.
  //
  // The scrape-limit and expired-cookie notices moved to the notification
  // centre (seed batch 4). As banners they were dismissed to sessionStorage,
  // so they returned every session and were re-dismissed forever; as rules
  // they get a cooldown, name the tracker, stay until read, and can go to a
  // webhook as well.
  const apiOnly = state.appSettings.api_only_mode ?? false;
  if (apiOnly) {
    bar.innerHTML = '<span style="color:var(--text3);font-size:12px"><i class="fas fa-ban" style="margin-right:5px;opacity:.7"></i>API only mode — profile scraping is disabled</span>';
    bar.style.display = 'flex';
  } else {
    bar.style.display = 'none';
  }
}

// ── Trackers ──────────────────────────────────────────────────────────────
async function loadTrackers() {
  const { ok, data } = await api.fetchTrackers();
  if (!ok) return;
  state.setTrackers(state.applySavedOrder(data));
  renderGridFull();
  renderTable();
  renderTrackersTab();
}

/** Render the Settings → Trackers tab table from current state. */
function renderTrackersTab() {
  trackersTab.renderTrackersTable(state.trackers, { loadTrackers, refreshSingle, loadScrapeStatus, toast });
  trackersTab.prefillImportCreds(); // saved Prowlarr/Jackett connections
  trackersTab.restoreImportSections(); // remembered open/closed state
  void trackersTab.loadTestStatus(); // fill in cached test-status pills
}

async function loadTrackerGroups() {
  const { ok, data } = await api.fetchTrackerGroups();
  if (ok && data) {
    state.setGroupDefs(data);
    renderGridFull();
    renderTable(); // re-render with group styling
  }
}

/** Drag-reorder, kept in this browser: the server stores no order.
 *  The move itself lives in state.reorderTrackers; see there for why the
 *  destination is resolved after the removal and why direction matters. */
function handleReorder(srcId: string, dstId: string) {
  const next = state.reorderTrackers(state.trackers, srcId, dstId);
  if (next === state.trackers) return; // no-op move
  state.setTrackers(next);
  state.saveOrder(next.map(t => t.id));
  renderGridFull();
  renderTable();
}

/** Render grid with current full state (settings + groupDefs) */
function renderGridFull() {
  keepFocus(() => renderGrid(state.trackers, state.statsCache, handleReorder, state.appSettings, state.groupDefs));
}
/** After cards are refilled with new stats: draw the grid again if the filters
 *  now pick other trackers, and recount the filter bar either way. */
function syncGridFilter() {
  if (gridFilterStale(state.trackers, state.statsCache)) renderGridFull();
  else keepFocus(() => renderFilterBar('grid-filters', state.trackers, state.statsCache, scrapeStatus));
}
// The grid's own controls (order / show / even heights) re-render through this
// rather than reaching into app state themselves.
setGridRerender(renderGridFull);
// A change of filter redraws both views, which share it.
setFilterRerender(() => { renderGridFull(); renderTable(); });

// ── Stats refresh ─────────────────────────────────────────────────────────

/**
 * Merge one fresh stats response into the cache. STALE DATA RULE: when the
 * fresh response carries no fields (e.g. error_kind "disabled" before any
 * data, or a degenerate error) but we already have stored fields, keep the
 * old fields and only update the ok/error metadata. Cached stats are never
 * cleared by an error.
 */
function mergeStatsEntry(id: string, fresh: TrackerStatsResponse) {
  const old = state.statsCache[id];
  const freshHasFields = fresh.fields && Object.keys(fresh.fields).length > 0;
  if (!freshHasFields && old?.fields && Object.keys(old.fields).length > 0) {
    fresh = { ...fresh, fields: old.fields };
  }
  if (!fresh.fields) fresh = { ...fresh, fields: {} };
  state.setStatsCacheEntry(id, fresh);
}

/** Ticket for refreshAllStats: only the newest call paints, so a slow answer
 *  can't overwrite one asked for after it. */
let statsSeq = 0;
/** Refreshes (fetchNow) in flight. They own the spinner, which goes when the
 *  last of them settles, whether it painted or was superseded. */
let refreshesRunning = 0;
/** Orders stats requests. singleEnd[id] is when that tracker's own refreshes
 *  last ended, Infinity while one runs: a bulk answer is applied to it only if
 *  the read began after that, or it could put back older numbers. */
let statsClock = 0;
const singleEnd: Record<string, number> = {};
const singleRunning: Record<string, number> = {};
/** The last bulk answer applied in full, so a read that finds nothing new repaints nothing. */
let lastStatsJSON = '';

/** Reads the stored stats; with fetchNow, Yata contacts every tracker first (the
 *  Refresh button, an import). Returns false when a newer call superseded this
 *  one (nothing painted). */
async function refreshAllStats(fetchNow = false): Promise<boolean> {
  // A read during a Refresh could only answer with older numbers.
  if (!fetchNow && refreshesRunning > 0) return false;
  const seq = ++statsSeq;
  const startedAt = ++statsClock;
  const icon = document.getElementById('refresh-icon');
  const btn  = document.getElementById('refresh-btn') as HTMLButtonElement;
  if (fetchNow) {
    refreshesRunning++;
    icon?.classList.add('spinning');
    if (btn) btn.disabled = true;
    state.trackers.forEach(t => setCardLoading(t.id, true));
  }

  const { ok, data } = fetchNow ? await api.refreshBulkStats() : await api.fetchBulkStats();
  if (fetchNow && --refreshesRunning === 0) {
    icon?.classList.remove('spinning');
    if (btn) btn.disabled = false;
  }
  if (seq !== statsSeq) return false;
  if (ok && data) {
    lastRefreshAt = newestFetchMs(data, Date.now());
    lastRefreshFailedAt = 0;
    const json = JSON.stringify(data);
    if (fetchNow || json !== lastStatsJSON) {
      // Merge each entry — never wholesale-replace the cache, so trackers
      // missing from the response (or errored without fields) keep old data.
      let skipped = false;
      for (const [id, resp] of Object.entries(data)) {
        if ((singleEnd[id] ?? 0) > startedAt) { skipped = true; continue; }
        mergeStatsEntry(id, resp);
      }
      // A skipped entry is still to apply, so the next read must not match this one.
      lastStatsJSON = skipped ? '' : json;
      state.trackers.forEach(t => {
        renderCard(t, state.statsCache[t.id], state.appSettings, state.groupDefs);
      });
      syncGridFilter();
      renderTable();
      // An open Tracker Detail page re-renders with the fresh stats (no-op otherwise).
      detail.redrawDetail();
      renderAggCards(state.trackers, state.statsCache, state.historyData);
    }
  } else {
    // Yata unreachable — keep everything currently displayed, and keep the
    // stamp on the last refresh rather than calling this fresh.
    if (fetchNow) state.trackers.forEach(t => setCardLoading(t.id, false));
    lastRefreshFailedAt = Date.now();
  }

  renderLastRefresh();
  return true;
}

// Relative freshness stamp — "Updated 2m ago" reads faster than a clock
// time; the absolute timestamp lives in the hover title. Re-rendered on a
// timer so it stays honest between refreshes. It says when Yata last
// contacted a tracker; failing to reach Yata is said, not counted as fresh.
let lastRefreshAt = 0;
let lastRefreshFailedAt = 0;
function renderLastRefresh() {
  const lr = document.getElementById('last-refresh');
  const stamp = refreshStamp(lastRefreshAt, lastRefreshFailedAt, Date.now());
  if (!lr || !stamp) return;
  lr.textContent = stamp.text;
  lr.style.color = stamp.failed ? 'var(--amber)' : 'var(--text3)';
  lr.title = [
    lastRefreshAt ? `Last refresh: ${new Date(lastRefreshAt).toLocaleString()}` : '',
    stamp.failed ? `Could not reach Yata: ${new Date(lastRefreshFailedAt).toLocaleString()}` : '',
  ].filter(Boolean).join('\n');
}
setInterval(renderLastRefresh, 15_000);

async function refreshSingle(id: string) {
  singleRunning[id] = (singleRunning[id] ?? 0) + 1;
  singleEnd[id] = Infinity;
  setCardLoading(id, true);
  const { ok, data } = await api.refreshSingleStats(id);
  if (--singleRunning[id] === 0) singleEnd[id] = ++statsClock;
  if (ok && data) {
    mergeStatsEntry(id, data);
  }
  // !ok (network/404): leave the cached entry untouched — stale beats blank.
  const t = state.trackers.find(x => x.id === id);
  if (t) renderCard(t, state.statsCache[id], state.appSettings, state.groupDefs);
  setCardLoading(id, false);
  syncGridFilter();
  renderTable();
  renderAggCards(state.trackers, state.statsCache, state.historyData);
  // An open Tracker Detail page re-renders with the fresh stats (no-op otherwise).
  detail.redrawDetail();
}
(window as any).refreshSingle = refreshSingle;

/**
 * Record (or clear) the user's own "I logged in" for a tracker.
 *
 * The stats have to be re-read afterwards, not just the tracker list: the
 * countdown is DERIVED server-side from the merged last_login, so the new
 * number only exists once /api/stats is asked again.
 *
 * `silent` is for the link-click path, where the user asked to open a tracker
 * and a toast about bookkeeping would be noise.
 */
async function recordTrackerLogin(id: string, opts: { clear?: boolean; silent?: boolean } = {}) {
  const t = state.trackers.find(x => x.id === id);
  const res = await api.recordTrackerLogin(id, opts.clear ? '' : undefined);
  if (!res.ok) {
    if (!opts.silent) toast(`Could not record login for ${t?.name ?? 'tracker'}`, 'error');
    return;
  }
  await loadTrackers();
  const stats = await api.fetchSingleStats(id);
  if (stats.ok && stats.data) mergeStatsEntry(id, stats.data);
  const fresh = state.trackers.find(x => x.id === id);
  if (fresh) renderCard(fresh, state.statsCache[id], state.appSettings, state.groupDefs);
  syncGridFilter();
  renderTable();
  detail.redrawDetail();
  if (!opts.silent) {
    toast(opts.clear
      ? `Cleared the recorded login for ${t?.name ?? 'tracker'}`
      : `Login recorded for ${t?.name ?? 'tracker'}`, 'success');
  }
}
(window as any).recordTrackerLogin = recordTrackerLogin;

/**
 * Called from a tracker link's onclick. Records a login when the user has
 * opted in; with the setting off, opening a link means nothing and stores
 * nothing. Never blocks or delays the navigation: the link opens immediately
 * and the bookkeeping follows.
 *
 * Deliberately NOT gated on the tracker declaring an inactivity policy. Doing
 * that skipped every manual-entry tracker — the ones with no def, and so no
 * policy — which are exactly the sites Yata never contacts and where a
 * recorded login is the only possible source of a "last login N days ago".
 */
function trackerLinkOpened(id: string): void {
  if (!state.appSettings.login_reset_on_link_click) return;
  const t = state.trackers.find(x => x.id === id);
  if (!t || t.retired) return;
  // A tracker that reports its own login time answers from the API, which wins
  // the merge outright — recording one here would write a value nothing reads.
  const src = state.statsCache[id]?.fields?.['last_login']?.source;
  if (src === 'api' || src === 'scrape') return;
  void recordTrackerLogin(id, { silent: true });
}
(window as any).trackerLinkOpened = trackerLinkOpened;

// ── Tracker Detail (drill-down page) ──────────────────────────────────────
(window as any).openTrackerDetail = (id: string) => {
  detail.openTrackerDetail(id);
};
(window as any).closeTrackerDetail = () => {
  detail.closeTrackerDetail();
};

// ── History ───────────────────────────────────────────────────────────────
// Feeds the top aggregate cards + the table's expanded-row sparklines. Reads
// the robust /api/history/series endpoint (7-day window, all trackers) and
// flattens its per-tracker/field tuple series back into the flat
// {tracker_id, recorded_at, field, value} shape buildAggSeries/trackerSeries
// already consume, so only the data source changed here.
let historySeq = 0; // drops a slower, older reply — same reason as statsSeq
async function loadHistory() {
  const seq = ++historySeq;
  const { ok, data } = await api.fetchHistorySeries({
    range: '7d',
    fields: ['uploaded', 'downloaded', 'buffer', 'ratio', 'avg_seed_time'],
    granularity: 'fine',
  });
  if (seq !== historySeq) return;
  if (ok && Array.isArray(data.series)) {
    const flat: HistoryPoint[] = [];
    for (const s of data.series) {
      for (const [recorded_at, value] of s.points) {
        if (!Number.isFinite(value)) continue; // defensive: server already skips non-finite rows
        flat.push({ tracker_id: s.tracker_id, recorded_at, field: s.field, value });
      }
    }
    state.setHistoryData(flat);
    renderAggCards(state.trackers, state.statsCache, state.historyData);
  }
}

// ── Profile scraping (POST /api/scrape/{id}) ──────────────────────────────

/**
 * Run a profile scrape for one tracker. 200 → merge the fresh merged view
 * into statsCache. 429 / errors → cache untouched (stale data stays up),
 * with a toast unless silent.
 */
async function scrapeProfile(id: string, silent = false): Promise<void> {
  const t = state.trackers.find(x => x.id === id);
  const res = await api.runScrape(id);
  if (res.ok && res.data) {
    // A scrape brings fields, nothing more. The rest of the entry (ok/error,
    // fetched_at, api_updated_at, rates) describes the last refresh, and
    // replacing it made every scrape pose as an API update: "API <now>" on
    // the card, a failing API's banner gone, the ETAs blanked.
    const old = state.statsCache[id];
    mergeStatsEntry(id, old ? { ...old, fields: res.data.fields } : { ...res.data, fetched_at: 0 });
    if (t) renderCard(t, state.statsCache[id], state.appSettings, state.groupDefs);
    syncGridFilter();
    renderTable();
      renderAggCards(state.trackers, state.statsCache, state.historyData);
    // An open Tracker Detail page re-renders with the fresh stats (no-op otherwise).
    detail.redrawDetail();
    if (!silent) toast(`${t?.name ?? 'Tracker'} profile scraped`, 'success');
  } else if (res.status === 429) {
    // Rate-limited — keep displaying what we have.
    const blocked = res.data as unknown as ScrapeBlocked;
    const reasons: Record<string, string> = {
      opted_out:         'tracker operator opted out — Yata no longer contacts it',
      api_only:          'API only mode is on',
      no_scrape_support: 'tracker type does not support scraping',
      scrape_disabled:   'scraping disabled by tracker operator',
      no_username:       'add your username first (Settings → Trackers)',
      no_cookie:         'add your session cookie first (Settings → Trackers)',
      ledger_error:      'the scrape log can’t be read or written',
      daily_limit:       'daily scrape limit reached',
      cooldown:          'scrape cooldown active',
    };
    if (!silent) toast(`Scrape blocked — ${reasons[blocked?.error ?? ''] ?? blocked?.error ?? 'rate limited'}`, 'error');
  } else if (res.status !== 0) {
    if (!silent) toast(`Scrape failed: ${errLabel((res.data as any)?.error ?? 'error')}`, 'error');
  }
  await loadScrapeStatus(); // refresh cooldown/limit badges either way
  renderTable();
}
(window as any).scrapeProfile = scrapeProfile;

// ── Targets quick-edit popover (the ONE edit that stays on the dashboard) ──
initTargetsPopover({
  trackers:  () => state.trackers,
  groupDefs: () => state.groupDefs,
  loadTrackers,
  toast,
  afterApply: () => { detail.redrawDetail(); },
});
(window as any).openTargetsPopover = openTargetsPopover;

/** Fire the profile scrapes the policy currently allows.
 *
 *  Ungated: whether a tracker may be scraped at all is API-only mode (global
 *  or per tracker), and how often is the interval and daily cap. The old
 *  profile_auto_sync toggle added a third axis that only applied while a
 *  browser was open, never gated the server's fallback scrape despite being
 *  called "on refresh", and did nothing whatsoever on a headless instance. */
function scrapeWhatIsAllowed() {
  state.trackers
    .filter(t => t.enabled !== false && t.username && t.supports_html_scrape)
    .filter(t => scrapeStatus[t.id]?.allowed)
    .forEach(t => { void scrapeProfile(t.id, true); });
}

// ── Table view ────────────────────────────────────────────────────────────
function renderTable() {
  keepFocus(() => tableView.renderTable(
    state.trackers, state.statsCache,
    state.appSettings, state.expandedRows,
    state.sortCol, state.sortDir, colPrefs,
    { onSort: handleSort, onToggleRow: toggleRow },
    state.groupDefs,
  ));
}

function handleSort(col: string) {
  if (state.sortCol === col) state.setSortDir(state.sortDir === 'asc' ? 'desc' : 'asc');
  else { state.setSortCol(col); state.setSortDir('asc'); }
  renderTable();
}

function toggleRow(id: string) {
  state.toggleExpanded(id);
  renderTable();
}
(window as any).toggleRow = toggleRow;

// ── View switching ────────────────────────────────────────────────────────
function applyView(v: ViewMode, rerender: boolean) {
  // Any view switch exits the tracker-detail drill-down.
  const detailDiv = document.getElementById('view-detail');
  if (detailDiv) { detailDiv.style.display = 'none'; detailDiv.innerHTML = ''; }
  const gridDiv  = document.getElementById('view-grid');
  const tableDiv = document.getElementById('view-table');
  const pwDiv    = document.getElementById('view-pathways');
  const histDiv  = document.getElementById('view-history');
  const btnGrid  = document.getElementById('btn-grid-view');
  const btnTable = document.getElementById('btn-table-view');
  const btnPw    = document.getElementById('btn-pathways-view');
  const btnHist  = document.getElementById('btn-history-view');
  const onSettings = isSettingsRoute();
  if (gridDiv)  gridDiv.style.display  = (!onSettings && v === 'grid')  ? 'block' : 'none';
  if (tableDiv) tableDiv.style.display = (!onSettings && v === 'table') ? 'block' : 'none';
  if (pwDiv)    pwDiv.style.display    = (!onSettings && v === 'pathways') ? 'block' : 'none';
  if (histDiv)  histDiv.style.display  = (!onSettings && v === 'history') ? 'block' : 'none';
  btnGrid?.classList.toggle('active',  v === 'grid');
  btnTable?.classList.toggle('active', v === 'table');
  btnPw?.classList.toggle('active',    v === 'pathways');
  btnHist?.classList.toggle('active',  v === 'history');
  if (!onSettings && v === 'history') {
    historyView.renderHistory(state.trackers);
  }
  // Pins are measured against live stats, which move between visits.
  if (!onSettings && v === 'pathways') void refreshPinned();
  if (rerender) { renderGridFull(); renderTable(); renderAggCards(state.trackers, state.statsCache, state.historyData); }
}
(window as any).setView = (v: ViewMode) => {
  state.setCurrentView(v);
  localStore.set('u3d-view', v);
  if (isSettingsRoute()) location.hash = '#/'; // leave settings, then show the view
  applyView(v, true);
};


/** Pathways: show the view button only when the backend has route data. */
async function initPathwaysFeature() {
  const available = await initPathways();
  // A persisted 'pathways' view with the feature off would show an empty
  // page — fall back to the grid in that case.
  if (!available && state.currentView === 'pathways') (window as any).setView('grid');
}

// ── Settings page routing (#/settings ↔ dashboard, no router lib) ─────────
function isSettingsRoute(): boolean {
  return location.hash.startsWith('#/settings');
}

function applyRoute() {
  const onSettings = isSettingsRoute();
  const sp = document.getElementById('settings-page');
  if (sp) sp.style.display = onSettings ? 'block' : 'none';
  applyView(state.currentView, false); // hides both dashboard views on settings
  if (onSettings) void initSettingsPage();
  else logsTab.stopLogsAuto(); // don't poll logs off the settings page
}
window.addEventListener('hashchange', applyRoute);

/** Populate the settings page form + trackers tab from fresh settings. */
async function initSettingsPage() {
  await loadSettings();
  settingsPage.openSettingsPage(state.appSettings, settingsDeps());
  renderTrackersTab();
}

/** What each settings tab is called, and what it is for.
 *
 *  The lede is not decoration — it is where a page gets to state the thing a
 *  user would otherwise have to infer, e.g. that alerts work with no webhook
 *  configured at all. */
const SETTINGS_TAB_INFO: Record<string, { title: string; lede: string }> = {
  general:  { title: 'General',      lede: 'Signing in to Yata, the names it answers to, and backups of your setup. Changes save automatically.' },
  display:  { title: 'Display',      lede: 'What the dashboard shows and how it is arranged. Changes save automatically.' },
  scraping: { title: 'Data sources',  lede: 'Where Yata’s numbers come from: each tracker’s API, its profile page when the API falls short, and what you tell Yata yourself. Everything here stays within each tracker’s own limits.' },
  trackers: { title: 'Trackers',     lede: 'The accounts Yata watches, their credentials, and their per-tracker overrides.' },
  qui:      { title: 'Integrations', lede: 'Other apps in your setup: what Yata reads from them, and tokens that let them read Yata.' },
  alerts:   { title: 'Alerts',       lede: 'Rules that watch your trackers, and where the results go. Alerts appear in the notification centre whether or not you set up a webhook.' },
  logs:     { title: 'Logs',         lede: 'What Yata has been doing. Useful when a tracker stops reporting and it is not obvious why.' },
};

/** Switch the active settings tab (sidebar) and panel. */
function switchSettingsTab(tab: string) {
  document.querySelectorAll<HTMLElement>('.settings-tab').forEach(b =>
    b.classList.toggle('active', b.dataset['tab'] === tab));
  const info = SETTINGS_TAB_INFO[tab];
  const titleEl = document.getElementById('settings-title');
  const ledeEl = document.getElementById('settings-lede');
  if (info && titleEl && ledeEl) {
    titleEl.textContent = info.title;
    ledeEl.textContent = info.lede;
  }
  document.querySelectorAll<HTMLElement>('.settings-panel').forEach(p => {
    p.style.display = p.id === `settings-tab-${tab}` ? '' : 'none';
  });
  // The Logs tab polls live only while it's the visible tab.
  if (tab === 'logs') logsTab.startLogsAuto({ toast });
  else logsTab.stopLogsAuto();
  // Load the Alerts editor the first time its tab is opened.
  if (tab === 'alerts') void alertsTab.loadAlerts({ toast });
  // The Integrations tab also hosts the API-token list — refresh it on open.
  if (tab === 'qui') void tokensTab.loadApiTokens();
}
(window as any).switchSettingsTab = switchSettingsTab;
(window as any).createApiTokenFromSettings = () => { void tokensTab.createApiToken(); };
(window as any).revokeApiToken     = (id: string, btn?: HTMLButtonElement) => { void tokensTab.revokeApiToken(id, btn); };
(window as any).editApiTokenAccess = tokensTab.editApiTokenAccess;
(window as any).saveApiTokenAccess = (id: string, btn: HTMLButtonElement) => { void tokensTab.saveApiTokenAccess(id, btn); };
(window as any).copyNewApiToken    = (btn: HTMLButtonElement) => { void tokensTab.copyNewApiToken(btn); };
(window as any).dismissNewApiToken = tokensTab.dismissNewApiToken;
(window as any).exportAlerts     = () => alertsTab.exportAlerts();
(window as any).importAlertsFile = (input: HTMLInputElement) => { void alertsTab.importAlertsFile(input); };
(window as any).toggleLogLevel = (lvl: string) => logsTab.toggleLogLevel(lvl);
(window as any).filterLogs     = () => logsTab.filterLogs();
(window as any).toggleLogPause = logsTab.toggleLogPause;
(window as any).clearLogs      = () => { void logsTab.clearLogs(); };
(window as any).downloadLogs   = logsTab.downloadLogs;

// ── Data: config import/export + history CSV (Settings → General → Data) ────
// The config export is a POST behind a password re-check, so it is registered
// with the other modal handlers below. History CSV carries no credentials and
// stays a plain link.
(window as any).exportHistoryCsv = () => window.open(api.historyCsvUrl(), '_blank');

/** Import a config file — destructive replace, guarded by a confirm dialog.
 *  The backend backs up the current config first. */
async function importConfigFile(input: HTMLInputElement) {
  const file = input.files?.[0];
  if (!file) return;
  const text = await file.text();
  input.value = ''; // allow re-picking the same file later
  if (!confirm('Import this config?\n\nThis OVERWRITES your current trackers and settings — that data will be lost. A backup of your current config is saved automatically first.')) return;
  const { ok, data } = await api.importConfig(text);
  if (ok && data.ok) {
    toast('Config imported — previous config backed up', 'success');
    await loadSettings();
    await loadTrackers();
    // The whole cycle: a superseded poll skips its follow-ups, so this one must do them.
    await fullRefreshCycle(true); // fresh config: contact every tracker now
    renderGridFull();
    renderTable();
    if (isSettingsRoute()) await initSettingsPage();
  } else {
    toast(`Import failed: ${errLabel((data as any)?.error ?? 'invalid config')}`, 'error');
  }
}
(window as any).importConfigFile = (input: HTMLInputElement) => { void importConfigFile(input); };

/** Navigate to Settings → Trackers (used by dashboard Edit / Add buttons). */
function gotoSettingsTrackers() {
  if (!isSettingsRoute()) { location.hash = '#/settings'; applyRoute(); }
  switchSettingsTab('trackers');
}

// ── QUI settings form helpers ─────────────────────────────────────────────
/** Read the url/key currently TYPED in the QUI form (may be unsaved). */
function quiFormOverride(): { url?: string; key?: string } {
  const url = (document.getElementById('s-qui-url') as HTMLInputElement | null)?.value.trim();
  const key = (document.getElementById('s-qui-key') as HTMLInputElement | null)?.value.trim();
  return { ...(url ? { url } : {}), ...(key ? { key } : {}) };
}

/** "Reload" button — tests the credentials currently in the form. */
async function loadQuiInstancesForSettings() {
  const btn = document.getElementById('s-qui-refresh-btn') as HTMLButtonElement | null;
  if (btn) btn.disabled = true;
  const res = await renderQUIInstanceChecklist(state.appSettings, quiFormOverride());
  if (btn) btn.disabled = false;
  if (!res.ok) toast(`Could not reach QUI — ${errLabel(res.error ?? 'connection_error')}`, 'error');
}
(window as any).loadQuiInstancesForSettings = loadQuiInstancesForSettings;

/** Debounced silent reload while typing in the QUI url/key fields. */
let quiInstLoadTimer: ReturnType<typeof setTimeout> | null = null;
function scheduleQuiInstanceLoad() {
  if (quiInstLoadTimer) clearTimeout(quiInstLoadTimer);
  quiInstLoadTimer = setTimeout(() => {
    void renderQUIInstanceChecklist(state.appSettings, quiFormOverride());
  }, 700);
}
(window as any).scheduleQuiInstanceLoad = scheduleQuiInstanceLoad;

// ── Refresh scheduling ────────────────────────────────────────────────────
/** Full refresh cycles running; the poller skips a tick while any are. */
let cyclesRunning = 0;

async function fullRefreshCycle(fetchNow = false) {
  cyclesRunning++;
  try {
    // Superseded by a newer cycle: that one does the rest.
    if (!(await refreshAllStats(fetchNow))) return;
    // Yata's refreshes evaluate the rules, so an alert can be raised while
    // the app sits open: the bubble is re-read with the stats, or it would
    // show no count until the next reload.
    void refreshAlertCount();
    await loadHistory();
    await loadScrapeStatus();
    scrapeWhatIsAllowed();
  } finally {
    cyclesRunning--;
  }
}

// Both pollers skip a tick while the login gate is up. Belt and braces with
// stopBackgroundRefresh: that clears the timers when the gate opens, and this
// covers any path that re-arms them while it is still showing.
// They also skip a tick while the previous one is still in flight.
function scheduleRefresh() {
  if (refreshTimer) clearInterval(refreshTimer);
  refreshTimer = setInterval(() => {
    if (loginGateOpen()) return;
    if (cyclesRunning > 0) return;
    void fullRefreshCycle();
  }, refreshMs());
  // Yata refreshes on the same interval, but not in step with the page, so the
  // stored stats are also read every minute: a pass shows soon after it lands.
  // The read contacts nothing, and repaints only when something changed.
  if (storedTimer) clearInterval(storedTimer);
  storedTimer = setInterval(() => {
    if (loginGateOpen() || cyclesRunning > 0 || document.hidden) return;
    void refreshAllStats();
  }, STORED_STATS_MS);
}

/** The qui stats request in flight, if any. */
let quiInFlight: Promise<void> | null = null;

/** At most one qui stats request out, so replies can't land out of order. User-caused
 *  refreshes queue behind it; the poller passes `poll` and skips. */
function refreshQui(poll = false): Promise<void> {
  if (quiInFlight) {
    if (poll) return quiInFlight;
    return quiInFlight.then(() => refreshQui());
  }
  const p = refreshQuiStats(state.appSettings)
    .catch(() => { /* a failed poll just leaves the last numbers up */ })
    .finally(() => { if (quiInFlight === p) quiInFlight = null; });
  quiInFlight = p;
  return p;
}

function scheduleQuiRefresh() {
  if (quiTimer) clearInterval(quiTimer);
  quiTimer = setInterval(() => {
    if (loginGateOpen()) return;
    void refreshQui(true);
  }, quiRefreshMs());
}

/** Re-arm both timers with the latest settings — call after a settings save so
 *  a changed interval takes effect immediately (not on next app load). */
function rescheduleTimers() {
  scheduleRefresh();
  scheduleQuiRefresh();
}

async function loadQUIInstances() {
  if (!state.appSettings.qui_url?.trim()) return;
  const { ok, data } = await api.fetchQUIInstances();
  if (ok && Array.isArray(data)) state.setQUIInstancesMeta(data);
}

// ── Actions elements name in data-click and data-error (utils/actions.ts) ──
// The grid and table use these. The rest of the page still calls the window
// functions until its inline handlers move here too.
const idOf = (el: HTMLElement) => el.dataset['id'] ?? '';
registerActions('click', {
  openAddModal: () => openAddModal(),
  openColCustomizer: () => openColCustomizer(colPrefs),
  openEditModal: el => openEditModal(idOf(el)),
  openTargetsPopover: el => openTargetsPopover(idOf(el), el),
  openTrackerDetail: el => detail.openTrackerDetail(idOf(el)),
  refreshSingle: el => { void refreshSingle(idOf(el)); },
  toggleRow: el => toggleRow(idOf(el)),
  trackerLinkOpened: el => trackerLinkOpened(idOf(el)),
});
registerActions('error', {
  hide: el => { el.style.display = 'none'; },
});

// ── Global event wiring ───────────────────────────────────────────────────
document.addEventListener('DOMContentLoaded', () => {
  document.getElementById('refresh-btn')?.addEventListener('click', async () => {
    scheduleRefresh();
    await fullRefreshCycle(true); // the Refresh button: contact every tracker now
  });
  // Gear button → full settings page (hash route, not a modal)
  document.getElementById('settings-btn')?.addEventListener('click', () => {
    if (!isSettingsRoute()) { location.hash = '#/settings'; applyRoute(); }
  });
  // Eye button → quick privacy (username blur) toggle, persisted
  document.getElementById('privacy-btn')?.addEventListener('click', () => { void togglePrivacyQuick(); });

  // Settings sidebar tabs
  document.querySelectorAll<HTMLElement>('.settings-tab').forEach(b =>
    b.addEventListener('click', () => switchSettingsTab(b.dataset['tab'] ?? 'general')));

  // Main settings tabs save automatically on modify (qui-style) — only
  // editor-style tabs (Trackers, Alerts) keep explicit actions.
  settingsPage.wireSettingsControls();
  settingsPage.wireSettingsAutoSave();

  // Trackers tab buttons
  document.getElementById('trk-add-btn')?.addEventListener('click', openAddModal);
  document.getElementById('trk-test-all-btn')?.addEventListener('click', () => { void trackersTab.testAllTrackers(); });
  document.getElementById('prowlarr-toggle')?.addEventListener('click', () => (window as any).prowlarrToggle?.());
  document.getElementById('jackett-toggle')?.addEventListener('click', () => (window as any).jackettToggle?.());

  // Overlay close — only when BOTH mousedown and mouseup land on the backdrop
  // itself. A click that starts inside the dialog (e.g. selecting text) and
  // ends on the backdrop must NOT close it.
  wireOverlayClose(document.getElementById('col-modal'), closeColModal);

  document.addEventListener('keydown', e => {
    if (e.key === 'Escape') { (window as any).closeModal?.(); closeColModal(); closeTargetsPopover(); }
  });

  // Re-render sparklines whenever a theme is applied so they pick up the new CSS variable values
  document.addEventListener('themechange', () => {
    renderAggCards(state.trackers, state.statsCache, state.historyData);
  });

  // Same on resize. A sparkline's viewBox is measured from its box at draw
  // time and the SVG scales with preserveAspectRatio="none", so a window that
  // changed width since the last render shows a horizontally smeared stroke
  // until the next data refresh. Cheap to redraw, but debounced so a drag
  // across monitors doesn't redraw twelve SVGs per frame.
  let resizeTimer: number | undefined;
  window.addEventListener('resize', () => {
    clearTimeout(resizeTimer);
    resizeTimer = window.setTimeout(() => {
      renderAggCards(state.trackers, state.statsCache, state.historyData);
    }, 150);
  });

  // ── Mirror scrollbar (top of table) ──────────────────────────────────────
  // Inject a thin div directly above .table-scroll that shows the same
  // horizontal scrollbar. This means it's always reachable right under the
  // column headers without needing to scroll to the bottom of a long list.
  const scrollEl = document.querySelector<HTMLElement>('.table-scroll');
  if (scrollEl) {
    // Create mirror strip
    const mirror = document.createElement('div');
    mirror.className = 'table-scroll-mirror';
    const mirrorInner = document.createElement('div');
    mirrorInner.className = 'table-scroll-mirror-inner';
    mirror.appendChild(mirrorInner);
    scrollEl.parentElement!.insertBefore(mirror, scrollEl);

    // Sync inner width → mirror inner, so scrollbar range matches table
    const syncMirrorWidth = () => {
      mirrorInner.style.width = `${scrollEl.scrollWidth}px`;
      // A hidden view measures 0. Writing that would pin
      // --table-scroll-w at 0px and collapse every expanded row to a sliver
      // (its inner is `width: var(--table-scroll-w, 100vw)`) until something
      // else happened to re-measure — which is exactly what the app does at
      // boot, when the table view has not been shown yet. Skip the write and
      // let the 100vw fallback stand until there's a real width to report.
      if (scrollEl.clientWidth > 0) {
        scrollEl.style.setProperty('--table-scroll-w', `${scrollEl.clientWidth}px`);
      }
    };
    syncMirrorWidth();
    const ro = new ResizeObserver(syncMirrorWidth);
    ro.observe(scrollEl);
    // Also watch the table itself — its min-width changes when columns are added/removed
    const tableEl = scrollEl.querySelector('.tracker-table');
    if (tableEl) ro.observe(tableEl);

    // Bidirectional scroll sync — no feedback loop guard needed since
    // setting scrollLeft on the listener target during its own event is a no-op
    let syncing = false;
    mirror.addEventListener('scroll', () => {
      if (syncing) return; syncing = true;
      scrollEl.scrollLeft = mirror.scrollLeft;
      syncing = false;
    });
    scrollEl.addEventListener('scroll', () => {
      if (syncing) return; syncing = true;
      mirror.scrollLeft = scrollEl.scrollLeft;
      syncing = false;
    });
  }
});

// ── Countdown tickers ─────────────────────────────────────────────────────
setInterval(() => {
  const now = Date.now();
  document.querySelectorAll<HTMLElement>('.event-countdown[data-ends-at]').forEach(el => {
    const endsAt = parseInt(el.dataset['endsAt'] ?? '0', 10);
    if (!endsAt || isNaN(endsAt)) { el.textContent = '—'; return; }
    const rem = Math.max(0, Math.floor((endsAt * 1000 - now) / 1000));
    if (rem <= 0) { el.textContent = 'Ended'; return; }
    const d = Math.floor(rem / 86400);
    const h = Math.floor((rem % 86400) / 3600);
    const m = Math.floor((rem % 3600) / 60);
    const s = rem % 60;
    el.textContent = (d > 0 ? d + 'd ' : '') +
      String(h).padStart(2, '0') + 'h ' +
      String(m).padStart(2, '0') + 'm ' +
      String(s).padStart(2, '0') + 's';
  });
}, 1000);

// ── Loading helper ────────────────────────────────────────────────────────
function setCardLoading(id: string, loading: boolean) {
  document.getElementById(`card-${id}`)?.classList.toggle('loading', loading);
}

// ── Settings / tracker-panel dependency bundles ───────────────────────────
const settingsDeps = () => ({
  loadSettings, loadQUIInstances,
  renderQuiBarsWrapper: () => { renderQuiBars(state.appSettings, state.quiInstancesMeta); },
  refreshQuiStatsWrapper: () => refreshQui(),
  renderQUIInstanceChecklist: async () => { await renderQUIInstanceChecklist(state.appSettings, quiFormOverride()); },
  renderTable,
  renderGrid: () => renderGridFull(),
  applyQuiInstances: (ids: number[]) => { state.appSettings.qui_enabled_instances = ids; renderQuiBars(state.appSettings, state.quiInstancesMeta); void refreshQui(); },
  applyFavicon: (on: boolean) => { state.appSettings.show_favicons = on; renderTable(); renderGridFull(); },
  applyNameMode: (mode: string) => { state.appSettings.tracker_name_mode = mode; renderTable(); renderGridFull(); },
  applyQuiBarsVisible: (on: boolean) => { state.appSettings.qui_bars_visible = on; renderQuiBars(state.appSettings, state.quiInstancesMeta); },
  applyStatSources: (on: boolean) => { state.appSettings.show_stat_sources = on; renderTable(); renderGridFull(); },
  rescheduleTimers,
  toast,
});

// ── Tracker panel and Settings page wiring, exposed on window ─────────────
const editDeps = () => ({
  loadTrackers, refreshSingle, loadScrapeStatus, loadTestStatus: trackersTab.loadTestStatus, toast,
  scrapeProfile: (id: string) => scrapeProfile(id),
  loadSettings, renderTable,
  renderGrid: () => renderGridFull(),
  renderAggCards: () => renderAggCards(state.trackers, state.statsCache, state.historyData),
});

// Edit/Add open the inline panel on the Settings → Trackers tab; navigate
// there first when invoked from the dashboard.
function openEditModal(id: string) {
  gotoSettingsTrackers();
  panel.openEditModal(id, state.trackers, state.statsCache, state.appSettings, editDeps());
}
function openAddModal() {
  gotoSettingsTrackers();
  void panel.openAddModal({ loadTrackers, refreshSingle, loadScrapeStatus, loadTestStatus: trackersTab.loadTestStatus, toast });
}
(window as any).openEditModal   = openEditModal;
(window as any).openAddModal    = openAddModal;
(window as any).closeModal      = panel.closeModal;
// Config export: a confirmation panel plus a password re-check, because the
// exported file unlocks every tracker the user has added.
(window as any).openExportConfirm   = () => { void settingsPage.openExportConfirm(); };
(window as any).cancelExportConfirm = settingsPage.cancelExportConfirm;
(window as any).confirmExportConfig = () => { void settingsPage.confirmExportConfig(); };
(window as any).onQuiInstanceToggle     = settingsPage.onQuiInstanceToggle;
(window as any).saveSettings            = () => settingsPage.saveSettings(settingsDeps());
// Reload Definitions is a FULL refresh: fresh def_approval (settings table),
// a fresh import-picker opt-out cache and list of definition problems, and
// fresh group defs — all derive from the def files that were just reloaded,
// so a partial refresh would leave stale approval badges / opt-out state /
// group data on screen. The reset comes first: loadTrackers' render is what
// re-reads the definitions.
(window as any).reloadDefs              = async () => {
  const reloaded = await panel.reloadDefs();
  if (!reloaded) return;
  trackersTab.resetDefsMeta();
  await loadTrackers();
  await loadTrackerGroups();
};
(window as any).openColCustomizer  = () => { openColCustomizer(colPrefs); };
(window as any).closeColModal   = () => { closeColModal(); };
(window as any).toggleColVisible = (key: string, el: Element) => { toggleColVisible(key, el, colPrefs); };
(window as any).resetColPrefs   = () => { colPrefs = resetColPrefs(); openColCustomizer(colPrefs); };
(window as any).saveTracker     = () => panel.saveTracker({ loadTrackers, refreshSingle, loadScrapeStatus, loadTestStatus: trackersTab.loadTestStatus, toast });
(window as any).modalTestTracker = () => { void panel.modalTestTracker(); };
(window as any).modalAddTargetRow    = panel.modalAddTargetRow;
(window as any).modalRemoveTargetRow = panel.modalRemoveTargetRow;
(window as any).modalAddManualRow    = panel.modalAddManualRow;
(window as any).modalRemoveManualRow = panel.modalRemoveManualRow;
(window as any).showDeleteConfirm    = panel.showDeleteConfirm;
(window as any).closeDeletePopup     = panel.closeDeletePopup;
(window as any).confirmDeletePopup   = () => panel.confirmDeletePopup(state.trackers, state.statsCache, state.expandedRows, { loadTrackers, loadScrapeStatus, toast });
(window as any).toggleEnabled        = panel.toggleEnabled;
(window as any).onAddTrackerSelect   = panel.onAddTrackerSelect;
(window as any).onAddTrackerFilter   = panel.onAddTrackerFilter;
(window as any).onAddTypeSelect      = panel.onAddTypeSelect;
(window as any).modalToggleApiOnly       = panel.modalToggleApiOnly;
(window as any).allowUnapprovedScrape    = panel.allowUnapprovedScrape;
(window as any).modalValidateInterval    = panel.modalValidateInterval;
(window as any).modalOnAutoIntervalChange = panel.modalOnAutoIntervalChange;
(window as any).modalOnMaxScrapesChange  = panel.modalOnMaxScrapesChange;
(window as any).selectTheme          = settingsPage.selectTheme;
(window as any).checkTrackerOptOut   = panel.checkTrackerOptOut;
(window as any).checkUrlCredentialHint = panel.checkUrlCredentialHint;
(window as any).accountSetup          = () => account.accountSetup();
(window as any).accountChangePassword = () => account.accountChangePassword();
(window as any).accountDisable        = () => account.accountDisable();
(window as any).acctPwMeter           = account.acctPwMeter;
(window as any).twoFactorStart        = () => { void account.twoFactorStart(); };
(window as any).twoFactorEnable       = () => { void account.twoFactorEnable(); };
(window as any).twoFactorDisable      = () => { void account.twoFactorDisable(); };
(window as any).twoFactorRegenerate   = () => { void account.twoFactorRegenerate(); };
(window as any).copyTOTPSecret        = () => { void account.copyTOTPSecret(); };
(window as any).copyRecoveryCodes     = () => { void account.copyRecoveryCodes(); };
(window as any).downloadRecoveryCodes = account.downloadRecoveryCodes;
(window as any).dismissRecoveryCodes  = account.dismissRecoveryCodes;
(window as any).detectTrackerType     = () => { void panel.detectTrackerType(); };
// <details> fires ontoggle after the user opens/closes it; remember which.
(window as any).capsToggled = (el: HTMLDetailsElement) => setCapsOpen(el.open);
(window as any).backupNow             = () => settingsPage.backupNow();
(window as any).checkForUpdates       = () => { void settingsPage.checkForUpdates(); };
(window as any).toggleAutoUpdate      = () => { void settingsPage.toggleAutoUpdate(); };
(window as any).toggleTrustProxy      = () => { void settingsPage.toggleTrustProxy(); };
(window as any).addAllowedHost        = () => { void settingsPage.addAllowedHost(); };
(window as any).toggleAcctPanel       = (id: string) => account.toggleAcctPanel(id);

// ── Trackers tab wiring (trackersTab.ts, exposed on window) ───────────────
(window as any).trkToggleEnabled = (id: string) => { void trackersTab.trkToggleEnabled(id); };
(window as any).trkTest          = (id: string) => { void trackersTab.trkTest(id); };
(window as any).trkAskDelete     = trackersTab.trkAskDelete;
(window as any).trkSort          = trackersTab.trkSort;
(window as any).trkCancelDelete  = trackersTab.trkCancelDelete;
(window as any).trkConfirmDelete = (id: string) => { void trackersTab.trkConfirmDelete(id); };
(window as any).prowlarrToggle  = () => trackersTab.toggleImportSection('prowlarr');
(window as any).prowlarrFetch   = () => { void trackersTab.fetchImportIndexers('prowlarr'); };
(window as any).prowlarrImport  = () => { void trackersTab.importSelected('prowlarr'); };
(window as any).jackettToggle   = () => trackersTab.toggleImportSection('jackett');
(window as any).jackettFetch    = () => { void trackersTab.fetchImportIndexers('jackett'); };
(window as any).jackettImport   = () => { void trackersTab.importSelected('jackett'); };
(window as any).updateImportBtn = trackersTab.updateImportBtn;
(window as any).toggleImportConn = (k: 'prowlarr' | 'jackett') => trackersTab.toggleImportConn(k);
(window as any).trkFavFailed    = (img: HTMLImageElement) => trackersTab.trkFavFailed(img);

function closeColModal() {
  const modal = document.getElementById('col-modal');
  // Focus goes back to the Customize button, which renderTable then
  // replaces; keepFocus follows it by its data-focus-key.
  modalFocusFor(modal)?.close();
  modal?.classList.remove('open');
  renderTable();
}

/**
 * Global modal-backdrop close behaviour: close only when BOTH mousedown AND
 * mouseup hit the backdrop element itself. Fixes the text-selection bug where
 * releasing the mouse outside the dialog closed it and lost changes.
 */
function wireOverlayClose(el: HTMLElement | null, close: () => void) {
  if (!el) return;
  let downOnBackdrop = false;
  el.addEventListener('mousedown', e => { downOnBackdrop = e.target === el; });
  el.addEventListener('mouseup', e => {
    if (downOnBackdrop && e.target === el) close();
    downOnBackdrop = false;
  });
}
