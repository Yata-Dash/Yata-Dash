// components/settingsPage.ts — the Settings page: opening it, the theme and
// its live preview, config export and backups, the update check, allowed
// hosts, and saving the settings as they change. The tracker panel is in
// trackerPanel.ts and the account section in accountSettings.ts.
import type { AppSettings, DirectClientID, GroupDef, UpdateStatus, BarSwitch } from '../types';
import { MASKED_KEY } from '../types';
import * as api from '../api';
import { eventGlobeSvg } from '../utils/icons';
import { esc, fmtBytes, fmtEtaDays, fmtTrackerName, safeColor } from '../utils/format';
import { idOf, registerActions } from '../utils/actions';
import { displaySize } from '../utils/units';
import { renderGroupBadge, renderUsername } from '../utils/group';
import { parseHosts } from '../utils/hostList';
import type { HostEdits } from '../utils/hostList';
import { SettingsSaves } from '../utils/saveQueue';
import { setSwitch } from '../utils/controls';
import { setEl, setPlaceholder, setVal } from '../utils/elements';
import { applyBackupLock, applyScrapeLockouts, wireScrapeFields, wireSettingsSwitches } from './settingsSwitches';
import { renderAccountSection } from './accountSettings';
import type { ToastType } from './toast';
import { appSettings } from '../state';
import { checkClient, DIRECT_CLIENTS, fillClientForm } from './directClients';

interface SettingsDeps {
  loadSettings: () => Promise<unknown>;
  loadQUIInstances: () => Promise<void>;
  renderQuiBarsWrapper: () => void;
  refreshQuiStatsWrapper: () => Promise<void>;
  renderQUIInstanceChecklist: () => Promise<void>;
  renderTable: () => void;
  renderGrid: () => void;
  applyQuiInstances: (ids: number[]) => void;
  applyFavicon: (on: boolean) => void;
  applyNameMode: (mode: string) => void;
  applyBarVisible: (key: BarSwitch, on: boolean) => void;
  applyStatSources: (on: boolean) => void;
  rescheduleTimers: () => void;
  toast: (msg: string, type?: ToastType) => void;
}

// ─────────────────────────────────────────────────────────────────────────────
// Settings page
// ─────────────────────────────────────────────────────────────────────────────

let _sd: SettingsDeps | null = null;
let _selectedThemeId: string  = '';   // tracks the live selection in the settings modal

// Swatch fallback used when a theme CSS file has no /* swatches: */ comment.
const SWATCH_FALLBACK: [string, string, string, string] = ['#111', '#222', '#6d56eb', '#a855f7'];

// Swatches come from theme files, so anything not a real colour shows grey.
const swatch = (v: string): string => safeColor(v) || '#888';

function renderThemeGrid(currentThemeId: string) {
  _selectedThemeId = currentThemeId || 'default';
  const container = document.getElementById('s-theme-grid');
  if (!container) return;

  container.innerHTML = '<span style="font-size:12px;color:var(--text3);font-style:italic">Loading themes…</span>';

  api.fetchThemes().then(({ ok, data }) => {
    if (!ok || !data.length) return;

    container.innerHTML = data.map(t => {
      // Prefer swatches declared in the CSS file; fall back to a neutral default.
      const sw: [string, string, string, string] =
        (t.swatches && t.swatches.length === 4)
          ? t.swatches as [string, string, string, string]
          : SWATCH_FALLBACK;
      const active = (t.id === _selectedThemeId || (!_selectedThemeId && t.id === 'default')) ? 'active' : '';
      return `
        <button type="button" class="theme-option ${active}" aria-pressed="${active ? 'true' : 'false'}" data-theme-id="${esc(t.id)}" data-click="selectTheme" data-id="${esc(t.id)}">
          <span class="theme-swatch" aria-hidden="true" style="background:${esc(swatch(sw[0]))}">
            <span class="theme-swatch-col" style="background:${esc(swatch(sw[1]))}"></span>
            <span class="theme-swatch-col" style="background:${esc(swatch(sw[2]))}"></span>
            <span class="theme-swatch-col" style="background:${esc(swatch(sw[3]))}"></span>
          </span>
          <span class="theme-option-name">${esc(t.name)}</span>
        </button>`;
    }).join('');
  });
}

export function selectTheme(themeId: string) {
  _selectedThemeId = themeId;
  // Update active state in grid
  document.querySelectorAll<HTMLElement>('.theme-option').forEach(el => {
    el.classList.toggle('active', el.dataset['themeId'] === themeId);
    el.setAttribute('aria-pressed', String(el.dataset['themeId'] === themeId));
    const nameEl = el.querySelector('.theme-option-name');
    if (nameEl) (nameEl as HTMLElement).style.color = el.dataset['themeId'] === themeId ? 'var(--accent)' : '';
  });
  // Live preview
  api.applyTheme(themeId);
}

// ── Theme / display live preview ──────────────────────────────────────────────

// Fixed sample group for the preview card — a sparkling top-tier "Elite".
const PREVIEW_GROUP: GroupDef = {
  name: 'Elite',
  style: { color: '#f5b942', icon: 'fas fa-crown', sparkle: true },
  requirements: {},
};

// Event globe used by the preview event banner (matches the detail view).
const PREVIEW_EVENT_ICON = eventGlobeSvg('flex-shrink:0');

/** Display toggles the preview card can show the effect of. The three
 *  Pathways toggles and the filter bar are the only ones left out: they
 *  change things outside a card, so a card has nothing to show for them. Hover-only
 *  behaviour (trend rate) is demonstrated by hovering the preview's stats. */
const PREVIEW_TOGGLE_IDS = [
  's-private-track', 's-stat-src-track', 's-favicon-track', 's-target-eta-track',
  's-tracker-rules-track', 's-unread-mail-track', 's-unread-notif-track',
  's-hnr-highlight-track', 's-goal-chips-track', 's-goal-pacing-track', 's-rate-hover-track',
];

/** Read the live (possibly-unsaved) Display form state into a settings object
 *  so the preview reflects choices before they're saved. */
function previewSettings(): AppSettings {
  const radio = (name: string, fb: string) =>
    document.querySelector<HTMLInputElement>(`input[name="${name}"]:checked`)?.value || fb;
  const on = (id: string) => !!document.getElementById(id)?.classList.contains('on');
  return {
    ...appSettings,
    tracker_name_mode: radio('s-name-mode', 'name'),
    group_name_style:  radio('s-group-name-style', 'plain'),
    username_style:    radio('s-username-style', 'group'),
    duration_format:   radio('s-duration-format', 'ym'),
    size_units:        radio('s-size-units', 'reported'),
    private_mode:      on('s-private-track'),
    show_stat_sources: on('s-stat-src-track'),
    // Everything below was settable but invisible here, so the preview could
    // not answer "what does this do?" for most of the page — which is the one
    // job it has.
    show_favicons:              on('s-favicon-track'),
    show_target_etas:           on('s-target-eta-track'),
    show_tracker_rules:         on('s-tracker-rules-track'),
    show_unread_mail:           on('s-unread-mail-track'),
    show_unread_notifications:  on('s-unread-notif-track'),
    highlight_hnr:              on('s-hnr-highlight-track'),
    show_goal_chips:            on('s-goal-chips-track'),
    show_goal_pacing:           on('s-goal-pacing-track'),
    show_rate_hovers:           on('s-rate-hover-track'),
  } as AppSettings;
}

// A stand-in favicon: an inline data URI, never a real tracker's. The preview
// must not reach out to a site the user may not even have an account on, and
// the whole card is deliberately fictional.
const PREVIEW_FAVICON =
  'data:image/svg+xml;utf8,' + encodeURIComponent(
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><rect width="16" height="16" rx="4" fill="%236d56eb"/><path d="M4.5 11V5h2.2c1.2 0 2 .7 2 1.8s-.8 1.9-2 1.9H5.8V11zm1.3-3.4h.8c.6 0 .9-.3.9-.8s-.3-.8-.9-.8h-.8zM10 11V5h1.3v6z" fill="%23fff"/></svg>`
      .replace(/#/g, '%23'));

/** Render the live theme/display preview card from current form state. */
export function renderThemePreview(): void {
  const card = document.getElementById('theme-preview-card');
  if (!card) return;
  const s = previewSettings();

  const nameTxt    = fmtTrackerName('Tracker Name', 'TrN', s.tracker_name_mode || 'name');
  const groupBadge = renderGroupBadge(PREVIEW_GROUP, 'Elite', s, 'badge-group');
  // Generic dummy username — matches the app's card-user styling (this is a
  // public app, so no real username here).
  const username   = renderUsername('Username', PREVIEW_GROUP, s, 'card-username private-blur');
  const dot = (src: 'api' | 'scrape') =>
    s.show_stat_sources ? `<span class="stat-src stat-src--${src}" style="margin-left:5px"></span>` : '';
  const eta = (days: number) =>
    s.show_target_etas === false ? ''
      : `<span class="target-eta" style="margin-left:6px">≈ ${esc(fmtEtaDays(days, s.duration_format))}</span>`;
  const chip = (kind: 'ontrack' | 'behind', label: string) =>
    s.show_goal_chips === false ? ''
      : ` <span class="goal-chip goal-chip--${kind}">${label}</span>`;
  // The Detail page's pacing line, under a dated target (goalPacingLine in
  // views/grid.ts renders the real one); the card stands in for that page.
  const pacing = (text: string) =>
    s.show_goal_pacing === false ? '' : `<div class="target-goal-line">${text}</div>`;
  // Trend rate on hover — a tooltip on the stat, exactly as on a real card.
  const rate = (text: string) =>
    s.show_rate_hovers === false ? '' : ` title="${esc(text)}"`;
  const flags =
    (s.show_unread_mail !== false ? '<span class="unread-flag" title="Unread mail"><i class="fas fa-envelope"></i></span>' : '') +
    (s.show_unread_notifications !== false ? '<span class="unread-flag" title="Unread notifications"><i class="fas fa-bell"></i></span>' : '');
  // Green under 1, otherwise red unless the user has turned the highlight off.
  const hnrColor = s.highlight_hnr === false ? 'text3' : 'red';
  const rulesLine = s.show_tracker_rules === false ? ''
    : `<div class="card-rules" style="margin-top:10px"><i class="fas fa-scale-balanced"></i><span>Ratio ≥ 1.0 · Seed ≥ 14 days · Login every 90 days</span></div>`;

  card.innerHTML = `
    <div class="theme-preview-head">
      <span class="theme-preview-name">
        <span class="theme-preview-dot"></span>
        ${s.show_favicons ? `<img class="tracker-favicon" src="${PREVIEW_FAVICON}" alt="" style="width:14px;height:14px;flex-shrink:0">` : ''}
        ${esc(nameTxt)}
        ${flags}
      </span>
      <span class="badge-membership" title="Account age">6M 5W 4D</span>
    </div>
    <div class="card-user" style="margin-bottom:8px">
      ${username}
      ${groupBadge}
    </div>
    <div class="exp-event-banner" style="margin:8px 0 0">
      ${PREVIEW_EVENT_ICON}
      <span class="exp-event-text">Global Freeleech</span>
      <span class="exp-event-ends">ends in 2d 4h</span>
    </div>
    <div class="theme-preview-stats" style="margin-top:10px">
      <div class="stat-item"${rate('≈ 24.6 GiB per day')}><div class="stat-label">Uploaded</div><div class="stat-value green">${displaySize('8.24 TB', s)}${dot('api')}</div></div>
      <div class="stat-item"><div class="stat-label">Ratio</div><div class="stat-value red">2.41${dot('api')}</div></div>
      <div class="stat-item"><div class="stat-label">Buffer</div><div class="stat-value blue">${displaySize('3.10 TB', s)}${dot('scrape')}</div></div>
      <div class="stat-item"><div class="stat-label">Avg Seed Time</div><div class="stat-value pink">88d${dot('scrape')}</div></div>
      <div class="stat-item"${rate('≈ 3,423 per day')}><div class="stat-label">Bonus</div><div class="stat-value orange">14,208${dot('api')}</div></div>
      <div class="stat-item"><div class="stat-label">Hit &amp; Runs</div><div class="stat-value ${hnrColor}">2${dot('scrape')}</div></div>
    </div>
    <div class="targets-section" style="margin-top:10px">
      <div class="target-row">
        <div class="target-header">
          <span class="target-lbl">Ratio target</span>
          <span class="target-vals">2.41 <span class="tgt">/ 3.00</span>${eta(44)}</span>
        </div>
        <div class="progress-track"><div class="progress-fill green" style="width:80%"></div></div>
      </div>
      <div class="target-row">
        <div class="target-header">
          <span class="target-lbl">Seed time</span>
          <span class="target-vals">88d <span class="tgt">/ 120d</span>${eta(32)}${chip('ontrack', 'on track')}</span>
        </div>
        <div class="progress-track"><div class="progress-fill amber" style="width:43%"></div></div>
      </div>
      <div class="target-row">
        <div class="target-header">
          <span class="target-lbl">Upload target</span>
          <span class="target-vals">${displaySize('1.8 TB', s)} <span class="tgt">/ ${displaySize('10 TB', s)}</span>${eta(852)}${chip('behind', 'behind')}</span>
        </div>
        <div class="progress-track"><div class="progress-fill red" style="width:18%"></div></div>
        ${pacing(`behind — needs ${esc(displaySize('96.4 GB', s))}/day, doing ${esc(displaySize('24.6 GB', s))}/day`)}
      </div>
    </div>
    ${rulesLine}
    <div class="theme-preview-actions">
      <span class="btn btn-primary btn-sm" role="presentation">Refresh</span>
      <span class="btn btn-ghost btn-sm" role="presentation">Details</span>
      <span class="btn btn-danger btn-sm" role="presentation">Remove</span>
      <span class="theme-preview-srcs">
        <span class="stat-src stat-src--api"></span>API
        <span class="stat-src stat-src--scrape" style="margin-left:8px"></span>Scrape
      </span>
    </div>`;
}

// ── Config export (Settings → General → Data) ────────────────────────────────
//
// The export is the one artifact Yata produces that is never safe to share, so
// it is the one download that asks twice: a warning aimed at the person who
// has been ASKED for the file, and the account password, which a borrowed
// session does not supply.

function exportEl<T extends HTMLElement>(id: string): T | null {
  return document.getElementById(id) as T | null;
}

function exportError(msg: string): void {
  const el = exportEl('s-export-error');
  if (!el) return;
  el.textContent = msg;
  el.style.display = msg ? '' : 'none';
}

/** Reveal the confirmation, showing the password fields the account needs. */
export async function openExportConfirm(): Promise<void> {
  const box = exportEl('s-export-confirm');
  if (!box) return;
  box.style.display = '';
  exportError('');

  // An instance with no account has no password to ask for — the backend
  // skips the check there too, so asking would be a prompt nothing can answer.
  const { data } = await api.fetchAuthStatus();
  const authRow = exportEl('s-export-authrow');
  const pw = exportEl<HTMLInputElement>('s-export-pw');
  const code = exportEl<HTMLInputElement>('s-export-code');
  if (authRow) authRow.style.display = data.configured ? '' : 'none';
  if (code) code.style.display = data.configured && data.totp_enabled ? '' : 'none';
  if (pw) { pw.value = ''; if (data.configured) pw.focus(); }
  if (code) code.value = '';
}

export function cancelExportConfirm(): void {
  const box = exportEl('s-export-confirm');
  if (box) box.style.display = 'none';
  const pw = exportEl<HTMLInputElement>('s-export-pw');
  const code = exportEl<HTMLInputElement>('s-export-code');
  if (pw) pw.value = '';
  if (code) code.value = '';
  exportError('');
}

/** Re-authenticate, then save the returned blob as a file. */
export async function confirmExportConfig(): Promise<void> {
  exportError('');
  const pw = exportEl<HTMLInputElement>('s-export-pw')?.value ?? '';
  const code = exportEl<HTMLInputElement>('s-export-code')?.value ?? '';

  const res = await api.exportConfigFile(pw, code);
  if (!res.ok) {
    exportError(exportErrorText(res));
    return;
  }
  // The browser cannot save a POST response by navigating to it, so the blob
  // is turned into a one-shot object URL and clicked.
  const url = URL.createObjectURL(res.blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = 'yata-config.json';
  document.body.appendChild(a);
  a.click();
  a.remove();
  URL.revokeObjectURL(url);

  cancelExportConfirm();
  _sd?.toast('Backup downloaded — keep it private', 'success');
}

function exportErrorText(res: Extract<api.ConfigExportResult, { ok: false }>): string {
  if (res.error === 'locked') {
    const mins = Math.ceil((res.retryAfter ?? 0) / 60);
    return `Too many failed attempts. Try again in ${mins} minute${mins === 1 ? '' : 's'}.`;
  }
  if (res.error === 'totp_invalid') return 'That authenticator code is not valid.';
  if (res.status === 401) return 'That password is not correct.';
  if (res.status === 0) return 'Could not reach Yata.';
  return 'Could not export the configuration.';
}

// ── Config backups (Settings → General → Data) ───────────────────────────────

/** Render the list of existing config backups. */
export async function renderBackupList(): Promise<void> {
  const el = document.getElementById('s-backup-list');
  if (!el) return;
  const { ok, data } = await api.fetchBackups();
  if (!ok) { el.textContent = ''; return; }
  const list = data.backups ?? [];
  if (!list.length) {
    el.innerHTML = `<span style="font-style:italic">No backups yet.</span>`;
    return;
  }
  const rows = list.slice(0, 10).map(b =>
    `<div>${esc(b.name)} <span style="color:var(--text3)">· ${fmtBytes(b.size)} · ${new Date(b.mod_time * 1000).toLocaleString()}</span></div>`
  ).join('');
  el.innerHTML =
    `<div style="margin-bottom:5px;color:var(--text2)">${list.length} backup${list.length > 1 ? 's' : ''} in <code>${esc(data.dir)}</code></div>${rows}`;
}

/** Create an on-demand backup now, then refresh the list. */
export async function backupNow(): Promise<void> {
  const { ok } = await api.createBackup();
  if (ok) { _sd?.toast('Backup created', 'success'); await renderBackupList(); }
  else _sd?.toast('Backup failed', 'error');
}

// ── Version / update check (General tab) ─────────────────────────────────────

function renderUpdateStatus(s: UpdateStatus, checked: boolean): void {
  const rows: [string, keyof UpdateStatus][] = [['app', 'app'], ['defs', 'defs'], ['pathways', 'pathways']];
  for (const [id, key] of rows) {
    const comp = s[key] as { current: string; latest?: string; update_available: boolean };
    setEl(`s-ver-${id}`, comp.current || '—');
    const badge = document.getElementById(`s-ver-${id}-badge`);
    if (!badge) continue;
    if (comp.update_available) {
      badge.className = 'ver-badge out';
      badge.textContent = `update available → ${comp.latest}`;
    } else if (checked && comp.latest) {
      badge.className = 'ver-badge ok';
      badge.textContent = 'up to date';
    } else {
      badge.className = 'ver-badge';
      badge.textContent = '';
    }
  }
  // Build identity. Both rows stay hidden on an unstamped build rather than
  // showing an empty value, which reads as a fault rather than as "not
  // recorded".
  const commitRow = document.getElementById('s-ver-commit-row');
  if (commitRow) {
    commitRow.hidden = !s.commit;
    if (s.commit) {
      setEl('s-ver-commit', s.commit);
      // "-dirty" means the working tree had uncommitted changes, so the SHA
      // does NOT describe the code that produced this binary. Worth calling
      // out: it is the difference between a reproducible build and a local one.
      const badge = document.getElementById('s-ver-commit-badge');
      if (badge) {
        const dirty = s.commit.endsWith('-dirty');
        badge.className = dirty ? 'ver-badge out' : 'ver-badge';
        badge.textContent = dirty ? 'built from uncommitted changes' : '';
      }
    }
  }
  const builtRow = document.getElementById('s-ver-built-row');
  if (builtRow) {
    builtRow.hidden = !s.build_date;
    if (s.build_date) {
      const d = new Date(s.build_date);
      setEl('s-ver-built', isNaN(d.getTime()) ? s.build_date : d.toLocaleString());
    }
  }

  const status = document.getElementById('s-update-status');
  if (status) {
    if (s.error) status.textContent = `Check failed: ${s.error}`;
    else if (s.checked_at) status.textContent = `Last checked ${new Date(s.checked_at * 1000).toLocaleString()}`;
    else status.textContent = '';
  }
}

/** Load cached update status (no network) on tab open. */
async function loadUpdateStatus(): Promise<void> {
  const { ok, data } = await api.fetchUpdateStatus();
  if (ok) renderUpdateStatus(data, !!data.checked_at);
}

/** "Check for updates" — contacts GitHub now. */
export async function checkForUpdates(): Promise<void> {
  const btn = document.getElementById('s-update-check') as HTMLButtonElement | null;
  const status = document.getElementById('s-update-status');
  if (btn) { btn.disabled = true; btn.textContent = 'Checking…'; }
  if (status) status.textContent = 'Contacting GitHub…';
  const { ok, data } = await api.runUpdateCheck();
  if (btn) { btn.disabled = false; btn.textContent = 'Check for updates'; }
  if (ok) {
    renderUpdateStatus(data, true);
    const any = data.app.update_available || data.defs.update_available || data.pathways.update_available;
    _sd?.toast(any ? 'Updates available — see About' : 'Everything is up to date', any ? 'success' : 'success');
  } else {
    _sd?.toast('Update check failed', 'error');
  }
}

/** Persist the daily-auto-check opt-in immediately (like the other toggles).
 *  On failure, revert appSettings AND the checkbox — mirrors togglePrivacyQuick
 *  (main.ts) — so the UI never claims a setting persisted when it didn't. */
export async function toggleAutoUpdate(): Promise<void> {
  if (!_sd) return;
  const cb = document.getElementById('s-update-auto') as HTMLInputElement | null;
  const on = cb?.checked ?? false;
  appSettings.update_check_auto = on;
  const { ok } = await patchSettingsNow({ update_check_auto: on });
  if (ok) {
    // Queued behind a form save, whose reload may have put the old value back.
    appSettings.update_check_auto = on;
    if (cb) cb.checked = on;
    _sd.toast(on ? 'Daily update check on' : 'Daily update check off', 'success');
  } else {
    appSettings.update_check_auto = !on;
    if (cb) cb.checked = !on;
    _sd.toast('Failed to save — daily update check unchanged', 'error');
  }
}

/** Draw the chips from the saved list. A chip's × carries its hostname in
 *  data-host, and the click is delegated below. */
export function renderAllowedHosts(): void {
  const list = document.getElementById('s-host-list');
  if (!list) return;
  const hosts = appSettings.allowed_hosts ?? [];
  list.innerHTML = hosts.length
    ? hosts.map(h => `<span class="host-chip" data-host="${esc(h)}">
        <span class="host-chip-name">${esc(h)}</span>
        <button type="button" class="host-chip-x" data-host-remove title="Stop answering to this name" aria-label="Remove ${esc(h)}">&times;</button>
      </span>`).join('')
    : `<span class="host-empty">No names set &mdash; IP and localhost still work.</span>`;
  wireHostList(list);
}

function wireHostList(list: HTMLElement): void {
  if (list.dataset['wired']) return;
  list.dataset['wired'] = '1';
  list.addEventListener('click', e => {
    const btn = (e.target as HTMLElement).closest<HTMLElement>('[data-host-remove]');
    if (!btn) return;
    const host = btn.closest<HTMLElement>('[data-host]')?.dataset['host'];
    if (host) void removeAllowedHost(host);
  });
}

/** Add whatever is in the box. A pasted comma- or space-separated run still
 *  works, because that is how this field used to be filled in and muscle
 *  memory outlives a redesign. */
export async function addAllowedHost(): Promise<void> {
  const input = document.getElementById('s-host-input') as HTMLInputElement | null;
  if (!input) return;
  const parts = parseHosts(input.value);
  if (!parts.length) { input.focus(); return; }
  if (await commitAllowedHosts({ allowed_hosts_add: parts })) input.value = '';
  input.focus();
}

export async function removeAllowedHost(host: string): Promise<void> {
  await commitAllowedHosts({ allowed_hosts_remove: [host] });
}

/** Change the hostname list, redrawing from whatever actually stuck. Resolves
 *  false when the change is refused.
 *
 *  Worth getting right: someone typing their domain here is usually doing it
 *  BEFORE they travel, and will not find out it failed until they are away
 *  from the machine. So a rejection has to be visible now, not silent. */
async function commitAllowedHosts(edit: HostEdits): Promise<boolean> {
  if (!_sd) return false;
  // In turn with this tab's other saves, so a name removed and added again
  // quickly ends up on the list.
  const { ok, data } = await _settings.run(async () => {
    const res = await api.patchSettings(edit);
    if (res.ok) appSettings.allowed_hosts = res.data.allowed_hosts ?? [];
    return res;
  });
  const hosts = appSettings.allowed_hosts ?? [];
  if (ok) {
    renderAllowedHosts();
    _sd.toast(hosts.length
      ? `Yata will answer to ${hosts.join(', ')}`
      : 'Hostnames cleared — IP and localhost access still work', 'success');
    return true;
  }
  renderAllowedHosts();
  _sd.toast((data as { error?: string })?.error ?? 'Could not save the hostname list', 'error');
  return false;
}

/** Persist the reverse-proxy header opt-in immediately (like the other toggles).
 *  On failure, revert appSettings AND the checkbox — mirrors togglePrivacyQuick
 *  (main.ts) — so the UI never claims a setting persisted when it didn't. */
export async function toggleTrustProxy(): Promise<void> {
  if (!_sd) return;
  const cb = document.getElementById('s-trust-proxy') as HTMLInputElement | null;
  const on = cb?.checked ?? false;
  appSettings.trust_proxy_headers = on;
  const { ok } = await patchSettingsNow({ trust_proxy_headers: on });
  if (ok) {
    appSettings.trust_proxy_headers = on;
    if (cb) cb.checked = on;
    _sd.toast(on ? 'Proxy headers trusted' : 'Proxy headers ignored', 'success');
  } else {
    appSettings.trust_proxy_headers = !on;
    if (cb) cb.checked = !on;
    _sd.toast('Failed to save — proxy header trust unchanged', 'error');
  }
}

/** Populate the settings page form from current settings (no modal — full page). */

export function openSettingsPage(settings: AppSettings, deps: SettingsDeps) {
  _sd = deps;
  (document.getElementById('s-qui-url') as HTMLInputElement).value = settings.qui_url ?? 'http://localhost:7476';
  // Mask round-trip: show the mask sentinel (NOT a blank field) when a key is
  // stored — saving sends it back unchanged; typing replaces; clearing clears.
  (document.getElementById('s-qui-key') as HTMLInputElement).value = settings.qui_api_key ?? '';
  setPlaceholder('s-qui-key', settings.qui_api_key ? `${MASKED_KEY} = keep current key` : 'Your qui API key');
  (document.getElementById('s-qui-seedsize-mode') as HTMLSelectElement).value = settings.qui_seedsize_mode ?? 'off';
  const quiSeedTimeTrack = document.getElementById('s-qui-seed-time-track');
  if (quiSeedTimeTrack) setSwitch(quiSeedTimeTrack, settings.qui_seed_time_estimate);
  const quiAlertsTrack = document.getElementById('s-qui-alerts-track');
  if (quiAlertsTrack) setSwitch(quiAlertsTrack, settings.qui_alerts_enabled);

  const faviconTrack = document.getElementById('s-favicon-track');
  const privateTrack = document.getElementById('s-private-track');
  const statSrcTrack = document.getElementById('s-stat-src-track');
  if (faviconTrack) setSwitch(faviconTrack, settings.show_favicons);
  if (privateTrack) setSwitch(privateTrack, settings.private_mode);
  const quiOn = settings.qui_bars_visible !== false;
  setSwitch(document.getElementById('s-qui-bars-track'), quiOn);
  foldClientCard('qui', quiOn, settings);
  for (const { id } of DIRECT_CLIENTS) {
    const on = settings[`${id}_bar_visible`] !== false && !!settings[`${id}_url`];
    setSwitch(document.getElementById(`s-${id}-bar-track`), on);
    foldClientCard(id, on, settings);
    fillClientForm(id, settings);
    void checkClient(id, settings);
  }
  if (statSrcTrack) setSwitch(statSrcTrack, settings.show_stat_sources);
  const pwEtaTrack = document.getElementById('s-pw-eta-track');
  if (pwEtaTrack) setSwitch(pwEtaTrack, settings.show_pathway_etas !== false);
  const pwDisabledTrack = document.getElementById('s-pw-disabled-track');
  if (pwDisabledTrack) setSwitch(pwDisabledTrack, settings.pathways_include_disabled);
  const trendTrack = document.getElementById('s-trend-est-track');
  if (trendTrack) setSwitch(trendTrack, settings.show_trend_estimates !== false);
  const targetEtaTrack = document.getElementById('s-target-eta-track');
  if (targetEtaTrack) setSwitch(targetEtaTrack, settings.show_target_etas !== false);
  const rateHoverTrack = document.getElementById('s-rate-hover-track');
  if (rateHoverTrack) setSwitch(rateHoverTrack, settings.show_rate_hovers !== false);
  const trackerRulesTrack = document.getElementById('s-tracker-rules-track');
  if (trackerRulesTrack) setSwitch(trackerRulesTrack, settings.show_tracker_rules !== false);
  const filterBarTrack = document.getElementById('s-filter-bar-track');
  if (filterBarTrack) setSwitch(filterBarTrack, settings.show_filter_bar !== false);
  const unreadMailTrack = document.getElementById('s-unread-mail-track');
  if (unreadMailTrack) setSwitch(unreadMailTrack, settings.show_unread_mail !== false);
  const unreadNotifTrack = document.getElementById('s-unread-notif-track');
  if (unreadNotifTrack) setSwitch(unreadNotifTrack, settings.show_unread_notifications !== false);
  const hnrHighlightTrack = document.getElementById('s-hnr-highlight-track');
  if (hnrHighlightTrack) setSwitch(hnrHighlightTrack, settings.highlight_hnr !== false);
  const hnrDays = document.getElementById('s-hnr-days') as HTMLInputElement | null;
  if (hnrDays) hnrDays.value = String(settings.hnr_highlight_days || 7);
  const loginClickTrack = document.getElementById('s-login-click-track');
  // Off by default, so this reads truthiness rather than "!== false".
  if (loginClickTrack) setSwitch(loginClickTrack, settings.login_reset_on_link_click);
  const goalPacingTrack = document.getElementById('s-goal-pacing-track');
  if (goalPacingTrack) setSwitch(goalPacingTrack, settings.show_goal_pacing !== false);
  const goalChipsTrack = document.getElementById('s-goal-chips-track');
  if (goalChipsTrack) setSwitch(goalChipsTrack, settings.show_goal_chips !== false);
  const durFmt = settings.duration_format || 'ym';
  document.querySelectorAll<HTMLInputElement>('input[name="s-duration-format"]').forEach(r => {
    r.checked = r.value === durFmt;
  });

  // Scrape rate-limit settings
  const apiOnlyTrack = document.getElementById('s-api-only-track');
  if (apiOnlyTrack) setSwitch(apiOnlyTrack, settings.api_only_mode);
  const maxScrapes = document.getElementById('s-max-scrapes') as HTMLInputElement | null;
  if (maxScrapes) maxScrapes.value = String(settings.max_scrapes_per_day ?? 0);
  const autoIntervalCb = document.getElementById('s-auto-interval') as HTMLInputElement | null;
  if (autoIntervalCb) autoIntervalCb.checked = settings.auto_interval ?? false;
  const intervalInput = document.getElementById('s-scrape-interval') as HTMLInputElement | null;
  if (intervalInput) {
    if (settings.auto_interval && (settings.max_scrapes_per_day ?? 0) > 0) {
      intervalInput.value = String(Math.max(60, Math.floor(1440 / (settings.max_scrapes_per_day ?? 1))));
      intervalInput.disabled = true;
    } else {
      intervalInput.value = String(settings.scrape_interval_minutes ?? 120);
      intervalInput.disabled = false;
    }
  }
  const refreshInput = document.getElementById('s-refresh-interval') as HTMLInputElement | null;
  if (refreshInput) refreshInput.value = String(settings.refresh_interval_minutes || 30);
  const quiRefreshInput = document.getElementById('s-qui-refresh') as HTMLInputElement | null;
  if (quiRefreshInput) quiRefreshInput.value = String(settings.qui_refresh_seconds || 10);

  // Populate theme grid
  renderThemeGrid(settings.theme ?? '');

  // Set tracker name mode radio
  const nameMode = settings.tracker_name_mode || 'name';
  document.querySelectorAll<HTMLInputElement>('input[name="s-name-mode"]').forEach(r => {
    r.checked = r.value === nameMode;
    r.onchange = () => {
      if (r.checked) _sd?.applyNameMode(r.value);
      renderThemePreview();
    };
  });

  // Set group name mode radio
  const groupNameMode = settings.group_name_style || 'plain';
  document.querySelectorAll<HTMLInputElement>('input[name="s-group-name-style"]').forEach(r => {
    r.checked = r.value === groupNameMode;
    r.onchange = renderThemePreview;
  });

  // Set username style radio
  const usernameStyle = settings.username_style || 'plain';
  document.querySelectorAll<HTMLInputElement>('input[name="s-username-style"]').forEach(r => {
    r.checked = r.value === usernameStyle;
    r.onchange = renderThemePreview;
  });

  // Duration format radios also drive the preview ETAs.
  document.querySelectorAll<HTMLInputElement>('input[name="s-duration-format"]').forEach(r => {
    r.onchange = renderThemePreview;
  });

  // Size units: the preview's "8.24 TB" becomes "8.24 TiB" as you switch.
  const sizeUnits = settings.size_units === 'binary' ? 'binary' : 'reported';
  document.querySelectorAll<HTMLInputElement>('input[name="s-size-units"]').forEach(r => {
    r.checked = r.value === sizeUnits;
    r.onchange = renderThemePreview;
  });


  // Versions + update check (General tab). Loads cached status (no network).
  void loadUpdateStatus();
  const auto = document.getElementById('s-update-auto') as HTMLInputElement | null;
  if (auto) auto.checked = settings.update_check_auto ?? false;

  // Account / login protection (General tab).
  void renderAccountSection();
  const trustProxy = document.getElementById('s-trust-proxy') as HTMLInputElement | null;
  if (trustProxy) trustProxy.checked = settings.trust_proxy_headers ?? false;
  renderAllowedHosts();

  // Data: automatic backup settings + backup list (General tab).
  const backupTrack = document.getElementById('s-backup-track');
  if (backupTrack) setSwitch(backupTrack, settings.backup_enabled);
  const freqSel = document.getElementById('s-backup-frequency') as HTMLSelectElement | null;
  if (freqSel) freqSel.value = settings.backup_frequency || 'weekly';
  const keepInput = document.getElementById('s-backup-keep') as HTMLInputElement | null;
  if (keepInput) keepInput.value = String(settings.backup_keep || 5);
  applyBackupLock();
  void renderBackupList();

  // Initial preview render reflecting the saved settings.
  renderThemePreview();

  // The scrape fields' locks follow API-only mode and Auto.
  applyScrapeLockouts();

  // What the form showed when it opened: saves send only what differs.
  _settings.opened({ ...readSettingsForm(), qui_enabled_instances: [...(settings.qui_enabled_instances ?? [])].sort((a, b) => a - b) });

  setTimeout(() => deps.renderQUIInstanceChecklist(), 80);
}

/** Fold a torrent client's card down to its heading while its switch is off.
 *  The switch is only its bar's: a connected client is still read, so say so. */
function foldClientCard(id: 'qui' | DirectClientID, on: boolean, settings: AppSettings): void {
  const show = (part: string, visible: boolean) => {
    const el = document.getElementById(`s-${id}-${part}`);
    if (el) el.style.display = visible ? '' : 'none';
  };
  const connected = id === 'qui' ? settings.qui_enabled_instances?.length : settings[`${id}_url`];
  show('options', on);
  show('about', on || !connected);
  show('hidden', !on && !!connected);
}

export function onQuiInstanceToggle() {
  if (!_sd) return;
  const enabledIds: number[] = [];
  document.querySelectorAll<HTMLInputElement>('.qui-inst-toggle:checked')
    .forEach(cb => enabledIds.push(parseInt(cb.value)));
  _sd.applyQuiInstances(enabledIds);
}

// ── Auto-save (qui-style): main settings persist on modify ──────────────────
// The General / Display / Scraping / Integrations tabs save automatically a
// moment after any control changes — no Save button. Tabs whose content is an
// EDITOR (Trackers, Alerts) keep their explicit actions. Debounced so a burst
// of toggles becomes one PUT.
let _autoSaveTimer: ReturnType<typeof setTimeout> | null = null;

export function scheduleSettingsAutoSave(): void {
  if (!_sd) return; // settings page not initialised yet
  if (_autoSaveTimer) clearTimeout(_autoSaveTimer);
  _autoSaveTimer = setTimeout(() => {
    _autoSaveTimer = null;
    if (_sd) void saveSettings(_sd);
  }, 700);
}

/** What a Settings switch does on the page besides being saved. */
const SWITCH_EFFECTS: Record<string, (on: boolean) => void> = {
  's-favicon-track':  on => _sd?.applyFavicon(on),
  's-private-track':  on => document.body.classList.toggle('private-mode', on),
  's-stat-src-track': on => _sd?.applyStatSources(on),
  's-qui-bars-track': on => { foldClientCard('qui', on, appSettings); _sd?.applyBarVisible('qui_bars_visible', on); },
  's-qbittorrent-bar-track': on => { foldClientCard('qbittorrent', on, appSettings); _sd?.applyBarVisible('qbittorrent_bar_visible', on); },
  's-deluge-bar-track': on => { foldClientCard('deluge', on, appSettings); _sd?.applyBarVisible('deluge_bar_visible', on); },
  's-backup-track':   () => applyBackupLock(),
  's-api-only-track': () => applyScrapeLockouts(),
};

/** Wire the Settings page's switches and scrape fields, once (the page is
 *  static DOM). A switch the preview card can show redraws it. */
export function wireSettingsControls(): void {
  const root = document.getElementById('settings-page');
  if (!root) return;
  wireSettingsSwitches(root, (id, on) => {
    SWITCH_EFFECTS[id]?.(on);
    if (PREVIEW_TOGGLE_IDS.includes(id)) renderThemePreview();
  });
  wireScrapeFields();
}

/** Attach the auto-save listeners once (the panels are static DOM). */
export function wireSettingsAutoSave(): void {
  const relevant = (el: HTMLElement | null): boolean => {
    if (!el) return false;
    if (el.closest('[data-no-autosave]')) return false;
    if ((el as HTMLInputElement).type === 'file') return false; // config import picker
    if (el.id.startsWith('s-acct-')) return false;              // login/password fields
    return true;
  };
  for (const tab of ['general', 'display', 'scraping', 'qui']) {
    const panel = document.getElementById(`settings-tab-${tab}`);
    if (!panel) continue;
    panel.addEventListener('change', e => {
      if (relevant(e.target as HTMLElement)) scheduleSettingsAutoSave();
    });
    panel.addEventListener('click', e => {
      const hit = (e.target as HTMLElement).closest<HTMLElement>('.toggle-track, .theme-option');
      if (hit && relevant(hit)) scheduleSettingsAutoSave();
    });
  }
}

/** Every setting the form controls, as currently shown. */
function readSettingsForm(): Partial<AppSettings> {
  const enabledIds: number[] = [];
  document.querySelectorAll<HTMLInputElement>('.qui-inst-toggle:checked')
    .forEach(cb => enabledIds.push(parseInt(cb.value)));

  const isOn = (id: string, fallback: boolean) => {
    const t = document.getElementById(id);
    return t ? t.classList.contains('on') : fallback;
  };

  // QUI key mask semantics: the field shows the mask sentinel when a key is
  // stored — sending it back unchanged keeps the stored key, a typed value
  // replaces it, and an EMPTY field clears it. Send the field value as-is.
  const quiKey = (document.getElementById('s-qui-key') as HTMLInputElement).value.trim();

  const form: Partial<AppSettings> = {
    qui_url:               (document.getElementById('s-qui-url') as HTMLInputElement).value.trim(),
    qui_api_key:           quiKey,
    qui_bars_visible:      isOn('s-qui-bars-track', true),
    qbittorrent_bar_visible: isOn('s-qbittorrent-bar-track', true),
    deluge_bar_visible:    isOn('s-deluge-bar-track', true),
    qui_seedsize_mode:     ((document.getElementById('s-qui-seedsize-mode') as HTMLSelectElement)?.value ?? 'off') as AppSettings['qui_seedsize_mode'],
    qui_seed_time_estimate: isOn('s-qui-seed-time-track', false),
    qui_alerts_enabled:    isOn('s-qui-alerts-track', false),
    show_favicons:         isOn('s-favicon-track', false),
    private_mode:          isOn('s-private-track', false),
    show_stat_sources:     isOn('s-stat-src-track', false),
    show_pathway_etas:     isOn('s-pw-eta-track', true),
    pathways_include_disabled: isOn('s-pw-disabled-track', false),
    show_trend_estimates:  isOn('s-trend-est-track', true),
    show_target_etas:      isOn('s-target-eta-track', true),
    show_rate_hovers:      isOn('s-rate-hover-track', true),
    show_unread_mail:          isOn('s-unread-mail-track', true),
    show_unread_notifications: isOn('s-unread-notif-track', true),
    show_tracker_rules:        isOn('s-tracker-rules-track', true),
    show_filter_bar:           isOn('s-filter-bar-track', true),
    highlight_hnr:             isOn('s-hnr-highlight-track', true),
    hnr_highlight_days:        Math.min(365, Math.max(1, parseInt((document.getElementById('s-hnr-days') as HTMLInputElement | null)?.value ?? '7', 10) || 7)),
    login_reset_on_link_click: isOn('s-login-click-track', false),
    show_goal_pacing:          isOn('s-goal-pacing-track', true),
    show_goal_chips:           isOn('s-goal-chips-track', true),
    update_check_auto:     (document.getElementById('s-update-auto') as HTMLInputElement | null)?.checked ?? false,
    trust_proxy_headers:   (document.getElementById('s-trust-proxy') as HTMLInputElement | null)?.checked ?? false,
    duration_format:       (document.querySelector<HTMLInputElement>('input[name="s-duration-format"]:checked')?.value ?? 'ym'),
    size_units:            (document.querySelector<HTMLInputElement>('input[name="s-size-units"]:checked')?.value ?? 'reported'),
    api_only_mode:         isOn('s-api-only-track', false),
    theme:                 _selectedThemeId === 'default' ? '' : _selectedThemeId,
    tracker_name_mode:     (document.querySelector<HTMLInputElement>('input[name="s-name-mode"]:checked')?.value ?? 'name'),
    group_name_style:      (document.querySelector<HTMLInputElement>('input[name="s-group-name-style"]:checked')?.value ?? 'plain'),
    username_style:        (document.querySelector<HTMLInputElement>('input[name="s-username-style"]:checked')?.value ?? 'plain'),
    backup_enabled:          isOn('s-backup-track', false),
    backup_frequency:        ((document.getElementById('s-backup-frequency') as HTMLSelectElement | null)?.value ?? 'weekly'),
    backup_keep:             Math.min(99, Math.max(1, parseInt((document.getElementById('s-backup-keep') as HTMLInputElement | null)?.value ?? '5', 10) || 5)),
    auto_interval:           ((document.getElementById('s-auto-interval') as HTMLInputElement | null)?.checked ?? false),
    scrape_interval_minutes: Math.max(60, parseInt((document.getElementById('s-scrape-interval') as HTMLInputElement | null)?.value ?? '120', 10) || 120),
    max_scrapes_per_day:     Math.max(0, parseInt((document.getElementById('s-max-scrapes') as HTMLInputElement | null)?.value ?? '0', 10) || 0),
    refresh_interval_minutes: Math.max(15, parseInt((document.getElementById('s-refresh-interval') as HTMLInputElement | null)?.value ?? '30', 10) || 30),
    qui_refresh_seconds:      Math.max(1,  parseInt((document.getElementById('s-qui-refresh') as HTMLInputElement | null)?.value ?? '10', 10) || 10),
  };
  // The instance list is drawn after a qui round trip; until it is on screen
  // there is nothing to read, and reading [] would switch every instance off.
  if (document.querySelector('.qui-inst-toggle')) form.qui_enabled_instances = enabledIds.sort((a, b) => a - b);
  return form;
}


/** This tab's settings saves: one at a time, in order, each sending only what
 *  differs from the form's baseline (see SettingsSaves, where it is tested). */
const _settings = new SettingsSaves<AppSettings>();

export function saveSettings(deps: SettingsDeps): Promise<void> {
  return _settings.run(() => saveSettingsNow(deps));
}

/** Save a few settings straight away (a toggle), queued behind this tab's form
 *  saves. On success they join the baseline, so a later save of something else
 *  doesn't resend them over another tab's change. */
export function patchSettingsNow(changes: Partial<AppSettings>): ReturnType<typeof api.patchSettings> {
  // Applied by the queue before the next save runs, not by the caller.
  return _settings.patch(changes, c => api.patchSettings(c), c => {
    Object.assign(appSettings, JSON.parse(JSON.stringify(c)));
  });
}

async function saveSettingsNow(deps: SettingsDeps) {
  const btn = document.getElementById('s-save-btn') as HTMLButtonElement | null;
  const form = readSettingsForm();
  const base = _settings.base();
  const changes = _settings.changes(form);
  if (!Object.keys(changes).length) return;
  const quiKey = form.qui_api_key ?? '';
  if (btn) { btn.disabled = true; btn.textContent = 'Saving…'; }

  // A typed key is meant for the address this page showed; the server
  // refuses it if another tab has since moved qui elsewhere.
  const typedKey = changes.qui_api_key !== undefined && quiKey !== '' && quiKey !== MASKED_KEY;
  const { ok, data } = await api.patchSettings(typedKey && base.qui_url !== undefined
    ? { ...changes, expected: { qui_url: base.qui_url } } : changes);
  if (btn) { btn.disabled = false; btn.textContent = 'Save Settings'; }
  if (ok) {
    _settings.landed(changes);
    deps.toast('Settings saved', 'success');
    await deps.loadSettings();
    // Re-sync the key field with the (re)masked value so a second save
    // round-trips safely instead of wiping the stored key.
    setVal('s-qui-key', appSettings.qui_api_key ?? '');
    _settings.set('qui_api_key', appSettings.qui_api_key ?? '');
    setPlaceholder('s-qui-key', appSettings.qui_api_key ? `${MASKED_KEY} = keep current key` : 'Your qui API key');
    // A move to another host cleared the masked key; say so, it's easy to miss.
    if (quiKey === MASKED_KEY && !appSettings.qui_api_key) {
      deps.toast('The qui address is a different host, so its saved API key was cleared — re-enter it', 'warning');
      setPlaceholder('s-qui-key', 'Enter the API key for this address');
    }
    await deps.loadQUIInstances();
    deps.renderQuiBarsWrapper();
    deps.renderTable();
    deps.renderGrid();
    // Re-arm the auto-refresh + qui timers so a changed cadence applies now.
    deps.rescheduleTimers();
    // Full-page settings: stay on the page — the toast is the confirmation.
    await deps.refreshQuiStatsWrapper();
  } else {
    deps.toast((data as { error?: string } | null)?.error ?? 'Failed to save settings', 'error');
  }
}

// The actions this page's markup names, qui's instance list included (utils/actions.ts).
registerActions('click', {
  selectTheme: el => selectTheme(idOf(el)),
});
registerActions('change', {
  onQuiInstanceToggle: () => onQuiInstanceToggle(),
});
