// views/grid.ts — tracker card grid view (reads merged stats fields)
import type { AppSettings, GroupDef, Tracker, TrackerGroupMap, TrackerStatsResponse } from '../types';
import { MANUAL_TYPE, usesAPIKey } from '../types';
import { appSettings, COL_DEFS, fieldOf, numOf, scrapeStatus, strOf } from '../state';
import { getSortedTrackers } from '../utils/sort';
import type { SortDir } from '../types';
import { eventGlobeSvg, unavailEyeSvg } from '../utils/icons';
import { esc, errLabel, estMark, fieldLabel, fmtAgeDays, fmtBonusPoints, fmtBonusPointsExact, fmtDay, fmtDueDate, fmtEtaDays, fmtGib, fmtGoalRate, fmtRatio, fmtSeedTime, fmtSeedTimeStacked, fmtTrackerName, isEstimate, parseRatio, rateTip, ratioColorFor, safeColor, safeIconClass, safeUrl, srcDot, unreadFlagsHtml } from '../utils/format';
import { getFaviconUrl, memberDays, memberDur, parseAgeDays, parseSize, parseSeedTime } from '../utils/parse';
import { findGroupDef, groupRequirementsToTargets, hideSecondRankRow, renderGroupBadge, renderSecondRank, renderUsername, withSecondRank } from '../utils/group';
import { computeGoalPacing } from '../utils/pacing';
import { displaySize } from '../utils/units';
import { accountWarningBadges, loginRuleText } from '../utils/account';
import type { Pacing } from '../utils/pacing';
import { buildStatRows, buildScrapeRefreshBtn } from '../components/profile';
import { localStore } from '../utils/storage';
import { keepFocus } from '../utils/controls';
import { hnrText, hnrView } from '../utils/hnr';
import { filterTrackers } from '../utils/filters';
import { dashFilter, emptyMessage, renderFilterBar } from './filterBar';

type ReorderFn = (srcId: string, dstId: string) => void;

let dragSrcId: string | null = null;

// ── Grid view controls ───────────────────────────────────────────────────────
//
// Order, visibility and card height are VIEW state, not account settings: they
// answer "how do I want to look at this right now", they differ per screen (the
// even-height option exists because of ultrawides), and the custom order they
// sit alongside has always been local. So they live in localStorage next to it
// rather than in the settings API — same call the History view makes.

interface GridUIState {
  /** COL_DEFS key to sort by; '' = the user's own drag order. */
  sort: string;
  dir: SortDir;
  /** Tracker IDs hidden from THIS view only — they stay in the table, the
   *  detail page, the aggregate cards and every refresh. Hiding a tracker here
   *  is decluttering, not disabling. */
  hidden: string[];
  /** Collapse each card's Targets / More Stats so the cards line up. */
  evenHeights: boolean;
}

const GRID_UI_KEY = 'yata.grid.ui';

function loadGridUI(): GridUIState {
  const dflt: GridUIState = { sort: '', dir: 'asc', hidden: [], evenHeights: false };
  try {
    const raw = JSON.parse(localStore.get(GRID_UI_KEY) ?? '{}');
    return {
      sort: COL_DEFS.some(c => c.key === raw.sort && c.sortable) ? raw.sort : dflt.sort,
      dir: raw.dir === 'desc' ? 'desc' : 'asc',
      hidden: Array.isArray(raw.hidden) ? raw.hidden.filter((v: unknown) => typeof v === 'string') : dflt.hidden,
      evenHeights: typeof raw.evenHeights === 'boolean' ? raw.evenHeights : dflt.evenHeights,
    };
  } catch {
    return dflt;
  }
}

const gridUI = loadGridUI();

function saveGridUI() {
  localStore.set(GRID_UI_KEY, JSON.stringify(gridUI));
}

/** Drag-reorder only means something while the grid is in the user's own
 *  order — dragging a card in an alphabetical list would either be ignored or
 *  silently rewrite an order you can't see. */
function customOrderActive(): boolean { return gridUI.sort === ''; }

/** Re-render callback, set by main.ts so the controls can refresh the grid
 *  without grid.ts reaching back into app state. */
let rerender: () => void = () => {};

export function setGridRerender(fn: () => void): void { rerender = fn; }

/** The trackers the filters picked when the grid was last drawn. */
let gridSet = '';
const filteredKey = (trackers: Tracker[], statsCache: Record<string, TrackerStatsResponse>) =>
  filterTrackers(trackers, statsCache, dashFilter(), scrapeStatus).map(t => t.id).join('\n');

/** New stats can move a tracker into or out of the filters (it goes
 *  unreachable, mail arrives): true when the grid drawn is no longer the set
 *  they pick, and has to be drawn again rather than refilled card by card. */
export function gridFilterStale(trackers: Tracker[], statsCache: Record<string, TrackerStatsResponse>): boolean {
  return filteredKey(trackers, statsCache) !== gridSet;
}

/** Format a date/time: today → HH:MM am/pm, other → yyyy-mm-dd.
 *  Accepts ISO8601 string or unix timestamp (seconds).
 *
 *  The date half goes through fmtDay (local) rather than toISOString (UTC):
 *  "is it today" is asked in local time, so answering it in UTC meant an
 *  evening east of Greenwich could stop being "today" and immediately show
 *  tomorrow's date. */
export function fmtDateTime(raw: string | number | null | undefined): string {
  if (!raw) return '—';
  const d = typeof raw === 'number' ? new Date(raw * 1000) : new Date(raw as string);
  if (isNaN(d.getTime())) return '—';
  const now = new Date();
  const isToday = d.getFullYear() === now.getFullYear()
    && d.getMonth() === now.getMonth()
    && d.getDate() === now.getDate();
  if (isToday) return d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
  return fmtDay(d);
}

/** Render the full grid — creates card shells and fills them */
export function renderGrid(
  trackers: Tracker[],
  statsCache: Record<string, TrackerStatsResponse>,
  onReorder: ReorderFn,
  settings?: AppSettings,
  groupDefs?: TrackerGroupMap,
): void {
  const grid = document.getElementById('tracker-grid')!;
  grid.innerHTML = '';
  renderFilterBar('grid-filters', trackers, statsCache, scrapeStatus);
  gridSet = filteredKey(trackers, statsCache);

  if (!trackers.length) {
    grid.innerHTML = `<div style="grid-column:1/-1;text-align:center;padding:70px 20px;color:var(--text3)">
      <svg width="48" height="48" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1" style="margin-bottom:16px;opacity:.3">
        <circle cx="12" cy="12" r="10"/><line x1="12" y1="8" x2="12" y2="12"/><line x1="12" y1="16" x2="12.01" y2="16"/>
      </svg>
      <p style="font-size:16px;font-weight:600;color:var(--text)">Welcome to Yata</p>
      <p style="font-size:13px;margin:6px auto 18px;max-width:420px">Track your ratio, buffer, seed size and promotion paths across all your private trackers — with alerts when something needs attention.</p>
      <button class="btn btn-primary" data-click="openAddModal" data-focus-key="add-first">+ Add your first tracker</button>
      <p style="font-size:12px;margin-top:14px">…or import everything at once from <strong>Prowlarr / Jackett</strong> in Settings → Trackers.<br>
      Just exploring? Add the credential-free <strong>Test Tracker</strong> to see the whole UI with demo data.</p>
    </div>`;
    return;
  }

  // The filters choose the trackers (a disabled one only when "Disabled" is
  // chosen); the Show menu hides any of those by hand. Distinct empty states,
  // so a fully disabled set doesn't show the first-run welcome.
  const enabled = filterTrackers(trackers, statsCache, dashFilter(), scrapeStatus);
  if (!enabled.length) {
    renderGridControls([], statsCache);
    grid.innerHTML = `<div style="grid-column:1/-1;text-align:center;padding:50px 20px;color:var(--text3);font-size:13px">
      ${emptyMessage()}</div>`;
    return;
  }

  // Controls see every tracker the filters let through (the Show menu has to
  // list the ones it's hiding); the grid sees what survives it and the sort.
  renderGridControls(enabled, statsCache);
  const hidden = new Set(gridUI.hidden);
  const shown = enabled.filter(t => !hidden.has(t.id));
  const ordered = customOrderActive()
    ? shown
    : getSortedTrackers(shown, gridUI.sort, gridUI.dir, statsCache);

  grid.classList.toggle('grid--even', gridUI.evenHeights);

  if (!shown.length) {
    grid.innerHTML = `<div style="grid-column:1/-1;text-align:center;padding:50px 20px;color:var(--text3);font-size:13px">
      Every tracker is hidden from this view — use the Show menu above to bring some back.
      <br>They're all still tracked, and still in the table and detail pages.</div>`;
    return;
  }

  ordered.forEach(t => {
    const el = document.createElement('div');
    el.className = 'tracker-card';
    el.id = `card-${t.id}`;
    el.draggable = false;
    attachDragEvents(el, t.id, onReorder);
    grid.appendChild(el);
    if (settings) renderCard(t, statsCache[t.id], settings, groupDefs);
  });
}

// ── Controls bar ─────────────────────────────────────────────────────────────

/** Sort options: the user's own order, then every sortable table column, so the
 *  grid and the table agree on what "sort by ratio" means (both go through
 *  utils/sort.ts). Rebuilt on each render because the tracker list drives the
 *  filter menu. */
function renderGridControls(enabled: Tracker[], statsCache: Record<string, TrackerStatsResponse>): void {
  const bar = document.getElementById('grid-controls');
  if (!bar) return;

  const sortOpts = [{ key: '', label: 'My order' }]
    .concat(COL_DEFS.filter(c => c.sortable).map(c => ({ key: c.key, label: c.label })));
  const hidden = new Set(gridUI.hidden);
  const hiddenCount = enabled.filter(t => hidden.has(t.id)).length;

  bar.innerHTML = `
    <label class="grid-ctl-label" for="grid-sort">Order</label>
    <select class="form-input grid-ctl-select" id="grid-sort" data-focus-key="grid-sort" title="Sort the cards, or keep your own drag order">
      ${sortOpts.map(o => `<option value="${esc(o.key)}"${o.key === gridUI.sort ? ' selected' : ''}>${esc(o.label)}</option>`).join('')}
    </select>
    <button type="button" class="history-range-btn" id="grid-dir" data-focus-key="grid-dir" data-focus-then="grid-sort"
      title="${gridUI.dir === 'asc' ? 'Ascending — click for descending' : 'Descending — click for ascending'}"
      ${customOrderActive() ? 'disabled' : ''}>${gridUI.dir === 'asc' ? '↑ Asc' : '↓ Desc'}</button>
    <div class="history-menu-wrap">
      <button type="button" class="history-menu-btn" id="grid-filter-btn" data-focus-key="grid-filter-btn"
        title="Choose which trackers appear in this view">Show${hiddenCount ? ` (${enabled.length - hiddenCount}/${enabled.length})` : ''} ▾</button>
      <div class="history-menu grid-filter-menu" id="grid-filter-menu" hidden>
        <div class="history-menu-label">Show in grid <span class="history-menu-hint">(this view only)</span></div>
        ${enabled.map(t => `<label><input type="checkbox" data-hide="${esc(t.id)}" data-focus-key="grid-hide:${esc(t.id)}" data-focus-then="grid-filter-btn"${hidden.has(t.id) ? '' : ' checked'}> ${esc(fmtTrackerName(t.name, t.abbr ?? '', appSettings.tracker_name_mode || 'name'))}</label>`).join('')}
        <button type="button" class="history-menu-item" id="grid-filter-all" data-focus-key="grid-filter-all" data-focus-then="grid-filter-btn">Show all</button>
      </div>
    </div>
    <button type="button" class="history-range-btn${gridUI.evenHeights ? ' active' : ''}" id="grid-even" data-focus-key="grid-even"
      title="Line the cards up by collapsing each one's Targets and More Stats — expand any card individually">Even heights</button>
    <span class="grid-ctl-hint" id="grid-ctl-hint">${customOrderActive()
      ? 'Drag a card by its handle to reorder'
      : 'Sorted — switch to <b>My order</b> to drag'}</span>`;

  (document.getElementById('grid-sort') as HTMLSelectElement).onchange = e => {
    gridUI.sort = (e.target as HTMLSelectElement).value;
    saveGridUI();
    rerender();
  };
  document.getElementById('grid-dir')!.onclick = () => {
    gridUI.dir = gridUI.dir === 'asc' ? 'desc' : 'asc';
    saveGridUI();
    rerender();
  };
  document.getElementById('grid-even')!.onclick = () => {
    gridUI.evenHeights = !gridUI.evenHeights;
    saveGridUI();
    rerender();
  };
  const menu = document.getElementById('grid-filter-menu')!;
  document.getElementById('grid-filter-btn')!.onclick = e => {
    e.stopPropagation();
    menu.hidden = !menu.hidden;
  };
  menu.onclick = e => e.stopPropagation(); // ticking a box mustn't close the menu
  menu.querySelectorAll<HTMLInputElement>('input[data-hide]').forEach(cb => {
    cb.onchange = () => {
      const id = cb.dataset['hide']!;
      const next = new Set(gridUI.hidden);
      cb.checked ? next.delete(id) : next.add(id);
      gridUI.hidden = [...next];
      saveGridUI();
      rerender();
    };
  });
  document.getElementById('grid-filter-all')!.onclick = () => {
    gridUI.hidden = [];
    saveGridUI();
    rerender();
  };
  void statsCache; // sorting reads it via getSortedTrackers, not here
}

// One document-level listener closes the filter menu on an outside click,
// matching the History view's menus.
document.addEventListener('click', () => {
  const m = document.getElementById('grid-filter-menu');
  if (m) m.hidden = true;
});
document.addEventListener('keydown', e => {
  if (e.key !== 'Escape') return;
  const m = document.getElementById('grid-filter-menu');
  if (m) m.hidden = true;
});

/** Core fields shown in the card's compact stats grid (excluded from More Stats). */
const CARD_CORE_FIELDS = new Set([
  'uploaded', 'downloaded', 'ratio', 'buffer', 'seed_size',
  'avg_seed_time', 'seeding', 'leeching', 'bonus_points', 'hit_and_runs', 'active_hit_and_runs',
  'warnings', 'uploads_approved',
]);

/** Re-render a single tracker card */
export function renderCard(
  tracker: Tracker,
  stats: TrackerStatsResponse | undefined,
  settings: AppSettings,
  groupDefs?: TrackerGroupMap,
): void {
  const el = document.getElementById(`card-${tracker.id}`);
  if (!el) return;
  el.classList.remove('loading', 'error-state');
  // A disabled tracker is a record: dimmed, never refreshed, never "offline".
  const disabled = tracker.enabled === false;
  el.classList.toggle('tracker-card--disabled', disabled);

  // def_key comes from the server-side defs registry (URL + alias match) —
  // the only source of tracker identity. "" = manual tracker, no group data.
  const tKey      = tracker.def_key;
  const liveGroup = strOf(stats, 'group');
  const groupDef  = groupDefs ? findGroupDef(groupDefs, tKey, liveGroup) : undefined;

  const joinDate = strOf(stats, 'join_date');
  const memberBadge = joinDate
    ? `<span class="badge-membership" title="Since ${esc(joinDate)}">${memberDur(joinDate)}</span>`
    : '';

  // Account deadlines (inactivity pruning, API key expiry). Absent unless one
  // is actually near, so the header stays as it is for every tracker that
  // reports no such date — which is most of them.
  const deadlineBadges = accountWarningBadges(stats);

  const activeEvent = strOf(stats, 'active_event');
  const eventBeacon = activeEvent
    ? `<span class="event-beacon" title="${esc(activeEvent)}">
        ${eventGlobeSvg()}
      </span>`
    : '';

  // Unread mail/notification flags. Freshness follows whichever source
  // actually supplied the flag — an API that reports it directly, or the
  // profile scrape's header presence — so the tooltip is right for both.
  const unreadFlags = unreadFlagsHtml(
    tracker.name, fieldOf(stats, 'unread_mail'), fieldOf(stats, 'unread_notifications'), settings);

  // Favicon sits next to the tracker name in the header
  const favicon = settings.show_favicons && tracker.url
    ? `<img class="tracker-favicon" src="${getFaviconUrl(tracker.url)}" alt="" data-error="hide" style="width:14px;height:14px;flex-shrink:0">`
    : '';

  const header = `<div class="card-header">
    <div class="drag-handle" title="Drag to reorder">
      <svg width="12" height="16" viewBox="0 0 12 16" fill="currentColor">
        <circle cx="4" cy="3" r="1.5"/><circle cx="8" cy="3" r="1.5"/>
        <circle cx="4" cy="8" r="1.5"/><circle cx="8" cy="8" r="1.5"/>
        <circle cx="4" cy="13" r="1.5"/><circle cx="8" cy="13" r="1.5"/>
      </svg>
    </div>
    ${makeSdot(tracker, stats)}
    <div class="card-header-info">
      <div class="card-tracker-name" style="display:flex;align-items:center;gap:5px">
        ${favicon}
        <button type="button" class="tracker-name-link" title="Open tracker detail" data-focus-key="card-name:${esc(tracker.id)}"
          data-click="openTrackerDetail" data-id="${esc(tracker.id)}" data-stop
          style="overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${esc(fmtTrackerName(tracker.name, tracker.abbr, settings.tracker_name_mode))}</button><span style="flex-shrink:0">${tracker.type === 'test' ? '<span class="mock-badge">TEST</span>' : ''}${eventBeacon}${unreadFlags}</span>
      </div>
      <div class="card-header-meta">
        <a class="card-tracker-url" href="${esc(safeUrl(tracker.url))}" target="_blank" rel="noopener" data-focus-key="card-url:${esc(tracker.id)}"
          data-click="trackerLinkOpened" data-id="${esc(tracker.id)}" data-stop>${esc(tracker.url)}</a>
        ${memberBadge}
        ${deadlineBadges}
        ${tracker.profile_url
          ? `<a class="card-profile-link" href="${esc(safeUrl(tracker.profile_url))}" target="_blank" rel="noopener noreferrer" data-focus-key="card-profile:${esc(tracker.id)}" data-focus-then="card-name:${esc(tracker.id)}" data-click="trackerLinkOpened" data-id="${esc(tracker.id)}" data-stop>Open profile&nbsp;&#8599;</a>`
          : ''}
      </div>
    </div>
  </div>`;

  let body: string;
  const hasFields = !!stats && Object.keys(stats.fields ?? {}).length > 0;

  if (!hasFields && tracker.type === MANUAL_TYPE) {
    // A manual tracker is not missing a key — it is waiting for its numbers.
    // Sending the user to "Configure API Key" would be a dead end.
    body = `<div class="card-body"><div class="card-no-key">
      <svg width="32" height="32" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round">
        <path d="M12 20h9"/><path d="M16.5 3.5a2.12 2.12 0 0 1 3 3L7 19l-4 1 1-4Z"/>
      </svg>
      <p>No stats entered yet</p>
      <button class="btn btn-ghost btn-sm" data-focus-key="card-edit:${esc(tracker.id)}" data-focus-then="card-name:${esc(tracker.id)}" data-click="openEditModal" data-id="${esc(tracker.id)}">Add stats</button>
    </div></div>`;
  } else if (!stats && !tracker.has_key && usesAPIKey(tracker)) {
    body = `<div class="card-body"><div class="card-no-key">
      <svg width="32" height="32" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round">
        <rect x="3" y="11" width="18" height="11" rx="2" ry="2"/><path d="M7 11V7a5 5 0 0 1 10 0v4"/>
      </svg>
      <p>No API key configured</p>
      <button class="btn btn-ghost btn-sm" data-focus-key="card-edit:${esc(tracker.id)}" data-focus-then="card-name:${esc(tracker.id)}" data-click="openEditModal" data-id="${esc(tracker.id)}">Configure API Key</button>
    </div></div>`;
  } else if (!stats) {
    body = `<div class="card-body">${skelStats()}</div>`;
  } else if (!hasFields && disabled) {
    body = `<div class="card-body"><div class="card-disabled-msg">Disabled, with nothing recorded. Enable it in Settings → Trackers.</div></div>`;
  } else if (!hasFields && !stats.ok) {
    // Error and nothing stored yet — only here may we show an error-only body.
    el.classList.add('error-state');
    body = `<div class="card-body">
      <div class="card-error-msg">${esc(errLabel(stats.error_kind || stats.error || 'error'))}</div>
      <button class="btn btn-ghost btn-sm" style="align-self:flex-start" data-focus-key="card-retry:${esc(tracker.id)}" data-focus-then="card-name:${esc(tracker.id)}" data-click="refreshSingle" data-id="${esc(tracker.id)}">Retry</button>
    </div>`;
  } else {
    // STALE DATA RULE: render fields exactly like fresh data even when
    // stats.ok is false — the offline state only adds a banner + dimmed dot.
    const ratio    = parseRatio(strOf(stats, 'ratio'));
    const requiredRatio = parseRatio(strOf(stats, 'required_ratio'));
    const effectiveMinRatio = !isNaN(requiredRatio) && requiredRatio > 0 ? requiredRatio : tracker.min_ratio;
    const rc       = ratioColorFor(ratio, effectiveMinRatio);
    const hnr      = hnrView(stats, settings);
    // "API <time>" is when the API last RETURNED DATA, the same number as the
    // table's Last API Update column. fetched_at is only the attempt: on an API
    // failing for a week it read "API 09:52" over week-old numbers. The
    // attempt moves to the hover text, as it does in the table.
    const footerText = stats.manual_entry ? 'Entered by hand'
      : tracker.no_api ? 'No API'
      : `API ${fmtDateTime(stats.api_updated_at)}`;
    const footerTip = stats.manual_entry ? 'Yata never contacts this tracker — these are the numbers you typed in'
      : tracker.no_api ? 'This tracker type has no API to update from'
      : stats.fetched_at ? `Last attempt: ${fmtDateTime(stats.fetched_at)}` : '';
    const ast      = parseSeedTime(strOf(stats, 'avg_seed_time'));
    const seeding  = parseInt(strOf(stats, 'seeding'))  || 0;
    const leeching = parseInt(strOf(stats, 'leeching')) || 0;
    const bonusRaw = strOf(stats, 'bonus_points');

    const displayUsername = strOf(stats, 'username') || tracker.username || '';
    const usernameHtml = renderUsername(displayUsername || '—', groupDef, settings, 'card-username private-blur');
    const groupHtml    = liveGroup ? renderGroupBadge(groupDef, liveGroup, settings, 'badge-group') : '';

    // Perk icons — small row of FA icons shown immediately after the group badge
    const perksIconHtml = buildPerkIcons(groupDef, settings);

    const targetsHtml = buildTargets(tracker, stats, settings, groupDefs, tKey);
    const moreHtml    = buildMoreStatsBoxes(tracker, stats, settings);

    const offlineBanner = disabled
      ? '<div class="card-disabled-msg">Disabled: what Yata last had. Enable it in Settings → Trackers.</div>'
      : !stats.ok
      ? `<div class="card-error-msg" style="padding:6px 10px;font-size:11px">
          ${esc(errLabel(stats.error_kind || stats.error || 'error'))} — showing last known stats
          <button class="btn btn-ghost btn-sm" style="margin-left:auto" data-focus-key="card-retry:${esc(tracker.id)}" data-focus-then="card-name:${esc(tracker.id)}" data-click="refreshSingle" data-id="${esc(tracker.id)}" data-stop>Retry</button>
        </div>`
      : '';
    if (!stats.ok && !disabled) el.classList.add('error-state');

    const stat = (label: string, key: string, color: string, value: string, tip = '') =>
      `<div class="stat-item"${tip ? ` title="${esc(tip)}"` : ''}><div class="stat-label">${label}</div><div class="stat-value ${color}">${value}${srcDot(fieldOf(stats, key), settings)}</div></div>`;

    const warnings = numOf(stats, 'warnings');
    const minRatioTip = !isNaN(requiredRatio) && requiredRatio > 0
      ? `Your required ratio: ${requiredRatio}`
      : tracker.min_ratio && tracker.min_ratio > 0 ? `Tracker minimum: ${tracker.min_ratio}` : '';
    const totalUploads = strOf(stats, 'uploads_approved');
    // Per-day trend rollover ("≈ 245.3 GiB per day") from the growth rates.
    const rTip = (f: string) => rateTip(stats?.rates, f, settings);
    // Bonus is floored and abbreviated in the box, so the exact figure joins
    // the trend in its hover text rather than being lost.
    const bonusTip = [fmtBonusPointsExact(bonusRaw), rTip('bonus_points')].filter(Boolean).join('\n');

    body = `<div class="card-body">
      ${offlineBanner}
      <div class="card-user">
        ${usernameHtml}
        ${withSecondRank(tracker, groupHtml + perksIconHtml, renderSecondRank(tracker, stats, settings))}
      </div>
      <div class="stats-grid">
        ${stat('Uploaded',      'uploaded',        'green',  esc(displaySize(strOf(stats, 'uploaded'))   || '—'), rTip('uploaded'))}
        ${stat('Downloaded',    'downloaded',      'purple', esc(displaySize(strOf(stats, 'downloaded')) || '—'), rTip('downloaded'))}
        ${stat('Ratio',         'ratio',           rc,       fmtRatio(ratio), minRatioTip)}
        ${stat('Seeding',       'seeding',         'blue',   String(seeding))}
        ${stat('Leeching',      'leeching',        'amber',  String(leeching))}
        ${stat('Buffer',        'buffer',          'blue',   esc(displaySize(strOf(stats, 'buffer'))     || '—'), rTip('buffer'))}
        ${stat('Seed Size',     'seed_size',       'teal',   esc(displaySize(strOf(stats, 'seed_size'))  || '—'))}
        ${stat('Avg Seed Time', 'avg_seed_time',   'pink',   ast !== null ? fmtSeedTimeStacked(ast, estMark('avg_seed_time', fieldOf(stats, 'avg_seed_time'))) : '—')}
        ${stat('Bonus',         'bonus_points',    'orange', esc(fmtBonusPoints(bonusRaw) || '—'), bonusTip)}
        ${stat('Total Uploads', 'uploads_approved','green',  esc(totalUploads || '—'), rTip('uploads_approved'))}
        ${stat('Warnings',      'warnings',        warnings !== null && warnings > 0 ? 'red' : 'text3', warnings !== null ? String(warnings) : '—')}
        <div class="stat-item${hnr.attention ? ' hnr-alert' : ''}"${hnr.tip ? ` title="${esc(hnr.tip)}"` : ''}><div class="stat-label">H&amp;Rs</div><div class="stat-value ${hnr.color}">${esc(hnrText(hnr))}${srcDot(fieldOf(stats, 'hit_and_runs'), settings)}</div></div>
      </div>
      ${cardExtras(tracker.id, targetsHtml, moreHtml)}
      ${buildRulesLine(tracker, stats, settings)}
    </div>
    <div class="card-footer">
      <span class="card-last-updated"${footerTip ? ` title="${esc(footerTip)}"` : ''}>${
        // A manual tracker has no fetch time to report (see internal/api/stats.go),
        // so it says what the numbers ARE rather than pairing "Entered" with a
        // dash — or, as it did before, with whenever the page last polled.
        footerText}</span>
      ${(() => {
        // A manual tracker is never scraped BECAUSE it is never contacted at
        // all. "API only" would be doubly wrong there — there is no API either.
        if (stats?.manual_entry) {
          return `<span class="scrape-limit-badge setup" title="Yata never contacts this tracker — its stats are the ones you typed in">Manual</span>`;
        }
        if (disabled) return ''; // nothing is scraped, so no scrape policy to show
        const ss = scrapeStatus[tracker.id];
        if (!ss) return '';
        // A dead cookie outranks the policy text — it can coexist with
        // allowed=true (the next attempt is permitted, it'll just fail too).
        if (ss.cookie_expired) {
          const n = ss.consecutive_failures ?? 0;
          const tip = `Session cookie expired${n > 1 ? ` — ${n} failed scrapes` : ''} — re-copy your session cookie (Settings → Trackers)`;
          return `<span class="scrape-limit-badge" title="${esc(tip)}">Cookie expired</span>`;
        }
        if (ss.allowed) return '';
        let tip: string;
        let setup = false; // setup states (missing credentials) — muted, not amber
        if (ss.reason === 'retired')                tip = 'Retired';
        else if (ss.reason === 'opted_out')         tip = 'Operator opted out';
        // api_only / no_scrape_support / scrape_disabled differ only in CAUSE
        // (user toggle vs type can't scrape vs operator forbids) — to the user
        // they all mean the same thing here: stats come from the API alone.
        // One label; the precise cause stays in the edit-modal hint and the
        // connectivity-test detail.
        else if (ss.reason === 'api_only' || ss.reason === 'no_scrape_support' || ss.reason === 'scrape_disabled')
          tip = 'API only';
        else if (ss.reason === 'no_cookie')   { tip = 'Profile scraping off — add your session cookie (Settings → Trackers)'; setup = true; }
        else if (ss.reason === 'no_username') { tip = 'Profile scraping off — add your username (Settings → Trackers)'; setup = true; }
        else if (ss.reason === 'ledger_error')      tip = 'Scrape log unavailable — scraping paused';
        else if (ss.reason === 'daily_limit')       tip = 'Daily limit reached';
        else if (ss.reason === 'cooldown' && ss.next_allowed_at) {
          const d = new Date(ss.next_allowed_at * 1000);
          tip = `Scrape at ${d.toLocaleTimeString([], {hour:'2-digit',minute:'2-digit'})}`;
        } else tip = 'Scraping blocked';
        return `<span class="scrape-limit-badge${setup ? ' setup' : ''}" title="${esc(tip)}">${esc(tip)}</span>`;
      })()}
    </div>`;
  }

  keepFocus(() => { el.innerHTML = header + body; });
  // Card listeners survive the innerHTML swap; only the handle is new. Re-attaching them stacked up.
  wireDragHandle(el);
  // Per-card expand for the collapsed extras. Local to the card and not
  // persisted: it's a peek, not a preference — the next render starts closed.
  const toggle = el.querySelector<HTMLElement>('.card-extra-toggle');
  toggle?.addEventListener('click', () => {
    const wrap = toggle.closest<HTMLElement>('.card-extra');
    if (wrap) wrap.dataset['open'] = wrap.dataset['open'] === '1' ? '0' : '1';
  });
}

/**
 * A card's Targets and More Stats sections.
 *
 * These are what make cards different heights: the twelve-box stats grid above
 * them is fixed, so a tracker with six targets and a dozen extra stats towers
 * over one with none. At three or four columns the ragged bottom edge reads as
 * density; across an ultrawide's seven or eight it just reads as mess.
 *
 * With "Even heights" on they collapse behind a per-card toggle, which is what
 * levels the cards — the alternative, stretching every card to the tallest,
 * would give most of them a large empty area instead. Expanding one card grows
 * only its row, and nothing is hidden that a click doesn't reach.
 */
function cardExtras(trackerId: string, targetsHtml: string, moreHtml: string): string {
  const sections =
    (targetsHtml ? `<div class="card-section-wrap">${targetsHtml}</div>` : '') +
    (moreHtml ? `<div class="card-section-wrap">
      <div class="card-section-title">More Stats</div>
      ${moreHtml}
    </div>` : '');
  if (!sections || !gridUI.evenHeights) return sections;
  const label = [targetsHtml ? 'Targets' : '', moreHtml ? 'More Stats' : ''].filter(Boolean).join(' & ');
  return `<div class="card-extra" data-open="0">
    <button type="button" class="card-extra-toggle" title="Show this card's ${esc(label)}" data-focus-key="card-extra:${esc(trackerId)}" data-focus-then="card-name:${esc(trackerId)}">${esc(label)} <span class="card-extra-caret">▾</span></button>
    <div class="card-extra-body">${sections}</div>
  </div>`;
}

/** Compact display-only rules line at the bottom of a card (def account-wide
 *  rules: min ratio / min seed time). Follows the Display toggle; the fine
 *  print stays on the tracker's rules page. */
function buildRulesLine(tracker: Tracker, stats: TrackerStatsResponse | undefined, settings: AppSettings): string {
  if (settings.show_tracker_rules === false) return '';
  const parts: string[] = [];
  if (tracker.min_ratio && tracker.min_ratio > 0) parts.push(`Ratio ≥ ${tracker.min_ratio}`);
  if (tracker.min_seed_days_episode && tracker.min_seed_days_episode > 0)
    parts.push(`Episode seed ≥ ${tracker.min_seed_days_episode} day${tracker.min_seed_days_episode === 1 ? '' : 's'}`);
  if (tracker.min_seed_days_season && tracker.min_seed_days_season > 0)
    parts.push(`Season seed ≥ ${tracker.min_seed_days_season} day${tracker.min_seed_days_season === 1 ? '' : 's'}`);
  if (tracker.min_seed_hours && tracker.min_seed_hours > 0)
    parts.push(`Seed ≥ ${tracker.min_seed_hours} hours`);
  if (!tracker.min_seed_hours && !tracker.min_seed_days_episode && !tracker.min_seed_days_season && tracker.min_seed_days && tracker.min_seed_days > 0)
    parts.push(`Seed ≥ ${tracker.min_seed_days} day${tracker.min_seed_days === 1 ? '' : 's'}`);
  const loginRule = loginRuleText(tracker, stats);
  if (loginRule) parts.push(`Login ${loginRule}`);
  if (tracker.rule_note) parts.push(tracker.rule_note);
  if (!parts.length) return '';
  return `<div class="card-rules" title="Tracker rules (reference) — full details on the tracker's rules page">
    <i class="fas fa-scale-balanced"></i><span>${parts.map(esc).join(' · ')}</span>
  </div>`;
}

/** Small row of perk icons (with custom tooltip) shown after the group badge */
export function buildPerkIcons(groupDef: ReturnType<typeof findGroupDef>, settings: AppSettings): string {
  if (!groupDef?.perks?.length) return '';
  const styled   = (settings.group_name_style || 'plain') === 'styled';
  const iconColor = (styled && safeColor(groupDef.style?.color)) || 'var(--text3)';
  const icons = groupDef.perks
    .filter(p => p.icon)
    .map(p => `<span class="perk-icon-wrap" data-tip="${esc(p.label)}"><i class="${esc(safeIconClass(p.icon))}" style="color:${esc(iconColor)};font-size:11px;opacity:.85"></i><span class="perk-tip">${esc(p.label)}</span></span>`)
    .join('');
  if (!icons) return '';
  return `<span class="card-perk-icons">${icons}</span>`;
}

/** Extended merged fields rendered as stat-item boxes (card "More Stats"). */
function buildMoreStatsBoxes(
  tracker: Tracker,
  stats: TrackerStatsResponse,
  settings: AppSettings,
): string {
  const rows = buildStatRows(stats, hideSecondRankRow(tracker, CARD_CORE_FIELDS));

  if (!rows.length) {
    const refresh = buildScrapeRefreshBtn(tracker);
    if (!refresh) return '';
    return `<div class="prof-footer" style="margin-top:0;align-items:center">
      <span style="font-size:10px;color:var(--text3);font-style:italic">No extended data yet.</span>
      <div style="margin-left:auto">${refresh}</div>
    </div>`;
  }

  // Duration stats (seed times) get the stacked Y/M/W/D + wrapped h/m/s
  // treatment here so long values don't overflow the card box; other surfaces
  // (detail page, table) keep the single-line form from buildStatRows.
  const isSeedTime = (key: string) => /seed_?time$/.test(key);
  const grid = `<div class="stats-grid" style="margin-top:0">${rows.map(r => {
    const secs = isSeedTime(r.key) ? parseSeedTime(strOf(stats, r.key)) : null;
    const value = secs === null ? esc(r.value) : fmtSeedTimeStacked(secs);
    return `<div class="stat-item"><div class="stat-label">${esc(r.label)}</div><div class="stat-value ${esc(r.color)}">${value}${srcDot(r.field, settings)}</div></div>`;
  }).join('')}</div>`;

  const footer = `<div class="prof-footer" style="margin-top:6px;align-items:center">
    <span></span>
    <div style="display:flex;align-items:center;gap:6px;margin-left:auto">
      ${buildScrapeRefreshBtn(tracker)}
    </div>
  </div>`;

  return grid + footer;
}

export type TgtRow = {
  label: string; cur: string; tgt: string; pct: number; color: string;
  etaDays?: number;   // projected/exact days to reach this target (only when unmet + projectable)
  etaApprox?: boolean; // true for projections that assume continuous activity (e.g. avg seed)
  etaExact?: boolean;  // true for account-age (exact countdown → "in X" not "≈ X")
  estimated?: boolean; // the current figure is a guess that reads high, so it can't show the row as met
  unavailable?: boolean; // requirement the tracker's API can't report — shown with an icon, no bar
  key?: string;        // canonical target key — drives the goal-pacing lookup below
  pacing?: Pacing;      // computed goal pacing, only when this row carries a deadline
  deadline?: string;    // the row's raw deadline (YYYY-MM-DD), for display
};

/**
 * Build progress rows for a targets map (canonical target keys → values).
 * A base target whose current stat is missing is either hidden (the tracker
 * has no data yet) or shown as UNAVAILABLE — an icon + tooltip, no bar — when
 * the tracker returns data but simply doesn't report that stat (e.g. an
 * API-only tracker whose profile omits seedtime). This keeps a real
 * requirement visible even though it can't be tracked. With alwaysShow=true a
 * still-trackable-but-empty row renders with "—" and an empty bar (used for
 * any_of alternatives so they stay visible even before stats arrive).
 */
export function targetRowsFor(
  targets: Record<string, string>,
  stats: TrackerStatsResponse | undefined,
  minRatio: number | undefined,
  alwaysShow: boolean,
  deadlines: Record<string, string> = {},
): TgtRow[] {
  const rows: TgtRow[] = [];
  const rates = stats?.rates ?? {};
  // The tracker has been fetched and returned at least one field — so a stat
  // that's still absent is one this tracker's API genuinely can't report,
  // not merely one that hasn't arrived yet.
  const hasData = !!stats && Object.keys(stats.fields ?? {}).length > 0;
  const push = (label: string, cur: string, tgt: string, pct: number, color: string, eta?: Partial<TgtRow>) =>
    rows.push({ label, cur, tgt, pct: Math.min(100, Math.max(0, pct)), color, ...eta });
  const miss = (label: string, tgt: string, color: string) => {
    if (hasData) push(label, '—', tgt, 0, color, { unavailable: true });
    else if (alwaysShow) push(label, '—', tgt, 0, color);
  };

  // Projected ETA (days) for a rate-based target: remaining / per-day rate.
  // Returns undefined when already met, no rate, non-positive rate, or NaN.
  const rateEta = (curV: number, tgtV: number, rate: number | undefined): number | undefined => {
    if (rate == null || !(rate > 0)) return undefined;
    const remain = tgtV - curV;
    if (!(remain > 0)) return undefined;
    const d = remain / rate;
    return isFinite(d) && d > 0 ? d : undefined;
  };

  // Goal pacing (dated rows only) — computed once per key when the row
  // carries a deadline; folded into the eta partial alongside etaDays so
  // push() stores everything renderTargetRow/the detail pacing line need.
  // Never called for "days" (account age) — its own block below never wires
  // this in, matching the rule that age can't take a deadline.
  const pacingFor = (key: string, tgtRaw: string): Partial<TgtRow> => {
    const deadline = deadlines[key];
    if (!deadline) return {};
    const p = computeGoalPacing(key, tgtRaw, deadline, stats?.fields, rates);
    return p ? { key, pacing: p, deadline } : {};
  };

  // Uploaded
  if (targets['uploaded']) {
    const cur = strOf(stats, 'uploaded');
    const curV = parseSize(cur), tgtV = parseSize(targets['uploaded']);
    if (cur && curV !== null && tgtV && tgtV > 0) push('Uploaded', displaySize(cur), displaySize(targets['uploaded']), (curV / tgtV) * 100, 'green', { etaDays: rateEta(curV, tgtV, rates['uploaded']), ...pacingFor('uploaded', targets['uploaded']) });
    else miss('Uploaded', displaySize(targets['uploaded']), 'green');
  }
  // Downloaded
  if (targets['downloaded']) {
    const cur = strOf(stats, 'downloaded');
    const curV = parseSize(cur), tgtV = parseSize(targets['downloaded']);
    if (cur && curV !== null && tgtV && tgtV > 0) push('Downloaded', displaySize(cur), displaySize(targets['downloaded']), (curV / tgtV) * 100, 'purple', { etaDays: rateEta(curV, tgtV, rates['downloaded']), ...pacingFor('downloaded', targets['downloaded']) });
    else miss('Downloaded', displaySize(targets['downloaded']), 'purple');
  }
  // Ratio — no projection (can't sensibly project a ratio); pacingFor covers
  // the ratio_info needed-upload figure instead.
  if (targets['ratio']) {
    const curV = parseRatio(strOf(stats, 'ratio')), tgtV = parseFloat(targets['ratio']);
    if (strOf(stats, 'ratio') && !isNaN(curV) && !isNaN(tgtV) && tgtV > 0) push('Ratio', fmtRatio(curV), fmtRatio(tgtV), (curV / tgtV) * 100, ratioColorFor(curV, minRatio), pacingFor('ratio', targets['ratio']));
    else miss('Ratio', fmtRatio(parseFloat(targets['ratio'])), 'amber');
  }
  // Seed size
  if (targets['seed_size']) {
    const cur = strOf(stats, 'seed_size');
    const curV = parseSize(cur), tgtV = parseSize(targets['seed_size']);
    if (cur && curV !== null && tgtV && tgtV > 0) push('Seed Size', displaySize(cur), displaySize(targets['seed_size']), (curV / tgtV) * 100, 'teal', { etaDays: rateEta(curV, tgtV, rates['seed_size']), ...pacingFor('seed_size', targets['seed_size']) });
    else miss('Seed Size', displaySize(targets['seed_size']), 'teal');
  }
  // Total uploads (uploads_approved from merged fields)
  if (targets['total_uploads']) {
    const curStr = strOf(stats, 'uploads_approved');
    const curV = parseInt(curStr.replace(/,/g, ''), 10);
    const tgtV = parseInt(targets['total_uploads'].replace(/,/g, ''), 10);
    if (curStr && !isNaN(curV) && !isNaN(tgtV) && tgtV > 0) push('Total Uploads', curStr, targets['total_uploads'], (curV / tgtV) * 100, 'orange', pacingFor('total_uploads', targets['total_uploads']));
    else miss('Total Uploads', targets['total_uploads'], 'orange');
  }
  // Account age
  const joinDate = strOf(stats, 'join_date');
  if (targets['days']) {
    const tgtDays = parseAgeDays(targets['days']) ?? 0;
    const tgtDLabel = (() => {
      const Y = Math.floor(tgtDays / 365), r1 = tgtDays % 365;
      const M = Math.floor(r1 / 30), r2 = r1 % 30;
      const W = Math.floor(r2 / 7), D = r2 % 7;
      return ([[Y,'Y'],[M,'M'],[W,'W'],[D,'D']] as [number,string][])
        .filter(([v]) => v).map(([v,u]) => `${v}${u}`).join(' ') || '0D';
    })();
    if (joinDate && tgtDays > 0) {
      const curDays = memberDays(joinDate) ?? 0;
      // Account age is an exact countdown (1 day/day), not a projection.
      const remainDays = tgtDays - curDays;
      push('Account Age', memberDur(joinDate), tgtDLabel, (curDays / tgtDays) * 100, 'blue',
        remainDays > 0 ? { etaDays: remainDays, etaExact: true } : undefined);
    } else if (tgtDays > 0) {
      miss('Account Age', tgtDLabel, 'blue');
    }
  }
  // Avg seed time — approximate projection (~1 day of seedtime per real day)
  if (targets['avg_seed']) {
    const curV = parseSeedTime(strOf(stats, 'avg_seed_time')), tgtV = parseSeedTime(targets['avg_seed']);
    if (curV !== null && tgtV && tgtV > 0) {
      const remainSec = tgtV - curV;
      const estimated = isEstimate('avg_seed_time', stats?.fields?.avg_seed_time);
      const pct = (curV / tgtV) * 100;
      push('Avg Seed Time', fmtSeedTime(curV), fmtSeedTime(tgtV), estimated ? Math.min(99, pct) : pct, 'pink',
        { ...(estimated ? { estimated } : {}), ...(remainSec > 0 ? { etaDays: remainSec / 86400, etaApprox: true } : {}), ...pacingFor('avg_seed', targets['avg_seed']) });
    }
    else if (tgtV && tgtV > 0) miss('Avg Seed Time', fmtSeedTime(tgtV), 'pink');
  }
  // Total seed time — every torrent seeding now adds a day a day. Whole days
  // once there is one: the full form ("157Y 9M 3W 4D 17h 30m 25s") overruns.
  if (targets['total_seedtime']) {
    const curV = parseSeedTime(strOf(stats, 'total_seedtime')), tgtV = parseSeedTime(targets['total_seedtime']);
    const show = (sec: number) => sec < 86400 ? fmtSeedTime(sec) : fmtAgeDays(Math.floor(sec / 86400));
    if (curV !== null && tgtV && tgtV > 0) {
      const remainDays = (tgtV - curV) / 86400, seeding = numOf(stats, 'seeding') ?? 0;
      push('Total Seed Time', show(curV), show(tgtV), (curV / tgtV) * 100, 'pink',
        { ...(remainDays > 0 && seeding > 0 ? { etaDays: remainDays / seeding, etaApprox: true } : {}), ...pacingFor('total_seedtime', targets['total_seedtime']) });
    }
    else if (tgtV && tgtV > 0) miss('Total Seed Time', show(tgtV), 'pink');
  }
  // Bonus Points — all tracker types. Both sides go through fmtBonusPoints:
  // the row is "current / target" on one line in a ~400px card, and an
  // unabbreviated nine-digit balance beside a typed-out target overruns it.
  // Progress is still computed from the full values.
  if (targets['bonus_points']) {
    const curStr = strOf(stats, 'bonus_points');
    const curV = parseInt(curStr.replace(/,/g, ''), 10);
    const tgtV = parseInt(targets['bonus_points'].replace(/,/g, ''), 10);
    if (curStr && !isNaN(curV) && !isNaN(tgtV) && tgtV > 0) push('Bonus Points', fmtBonusPoints(curStr), fmtBonusPoints(targets['bonus_points']), (curV / tgtV) * 100, 'orange', { etaDays: rateEta(curV, tgtV, rates['bonus_points']), ...pacingFor('bonus_points', targets['bonus_points']) });
    else miss('Bonus Points', fmtBonusPoints(targets['bonus_points']) || targets['bonus_points'], 'orange');
  }
  // Adoptions — Gazelle adoption program (count; no rate to project)
  if (targets['adoptions']) {
    const curStr = strOf(stats, 'adoptions');
    const curV = parseInt(curStr.replace(/,/g, ''), 10);
    const tgtV = parseInt(targets['adoptions'].replace(/,/g, ''), 10);
    if (curStr && !isNaN(curV) && !isNaN(tgtV) && tgtV > 0) push('Adoptions', curStr, targets['adoptions'], (curV / tgtV) * 100, 'teal', pacingFor('adoptions', targets['adoptions']));
    else miss('Adoptions', targets['adoptions'], 'teal');
  }
  // Snatched — Gazelle
  if (targets['snatched']) {
    const curStr = strOf(stats, 'snatched');
    const curV = parseInt(curStr.replace(/,/g, ''), 10);
    const tgtV = parseInt(targets['snatched'].replace(/,/g, ''), 10);
    if (curStr && !isNaN(curV) && !isNaN(tgtV) && tgtV > 0) push('Snatched', curStr, targets['snatched'], (curV / tgtV) * 100, 'amber', pacingFor('snatched', targets['snatched']));
    else miss('Snatched', targets['snatched'], 'amber');
  }

  // Any other key targets a merged stat field directly (set from the manual
  // target builder — e.g. fl_tokens, upload_snatches, HUNO's *_seeds).
  // Sizes compare as sizes when both parse; everything else numerically.
  for (const [key, tgt] of Object.entries(targets)) {
    if (KNOWN_TARGET_KEYS.has(key)) continue;
    const label = fieldLabel(key);
    const curStr = strOf(stats, key);
    let curV = parseSize(curStr), tgtV = parseSize(tgt);
    if (curV === null || tgtV === null) {
      const c = parseFloat(curStr.replace(/,/g, ''));
      const g = parseFloat(tgt.replace(/,/g, ''));
      curV = isNaN(c) ? null : c;
      tgtV = isNaN(g) ? null : g;
    }
    if (curStr && curV !== null && tgtV !== null && tgtV > 0) {
      push(label, displaySize(curStr), displaySize(tgt), (curV / tgtV) * 100, 'teal', { etaDays: rateEta(curV, tgtV, rates[key]), ...pacingFor(key, tgt) });
    } else {
      miss(label, displaySize(tgt), 'teal');
    }
  }

  return rows;
}

/** Target keys with dedicated rendering above — everything else is generic. */
const KNOWN_TARGET_KEYS = new Set([
  'uploaded', 'downloaded', 'ratio', 'seed_size', 'total_uploads',
  'days', 'avg_seed', 'total_seedtime', 'bonus_points', 'adoptions', 'snatched',
]);

/** Amber ETA chip for a target row — gated by show_target_etas. Account age is
 *  exact ("in X"); rate-projected stats use "≈ X"; approximate ones add a title. */
function targetEtaChip(r: TgtRow): string {
  if (appSettings.show_target_etas === false) return '';
  if (r.etaDays == null || !(r.etaDays > 0)) return '';
  const prefix = r.etaExact ? 'in' : '≈';
  const title = r.etaApprox ? ' title="Approximate — assumes continuous seeding"' : '';
  return ` <span class="target-eta"${title}>${prefix} ${esc(fmtEtaDays(r.etaDays))}</span>`;
}

/** Eye-with-a-slash mark for a requirement this tracker's API can't report. */
const UNAVAIL_ICON = unavailEyeSvg('target-unavail-icon');

const UNAVAIL_TIP = 'This tracker’s API doesn’t report this stat, so progress can’t be tracked — the requirement still applies.';

const ESTIMATE_TIP = 'Estimated from qui, and likely higher than the tracker’s own figure: check there before counting on it.';

/** Compact on-track/behind/overdue/neutral chip after a dated row's ETA
 *  chip — gated by show_goal_chips (default on). "done" rows render nothing
 *  (the bar already reads met); no_rate/ratio_info fall back to a neutral
 *  "by <date>" chip since neither has a verdict to show. */
function goalChip(r: TgtRow, settings: AppSettings): string {
  if (settings.show_goal_chips === false) return '';
  const p = r.pacing;
  if (!p || p.state === 'done') return '';
  const due = r.deadline ? fmtDueDate(r.deadline) : '';
  const rateBits = () => `needs ${fmtGoalRate(r.key ?? '', p.required)} · doing ${fmtGoalRate(r.key ?? '', p.rate)}${due ? ` · due ${due}` : ''}`;

  switch (p.state) {
    case 'on_track':
      return ` <span class="goal-chip goal-chip--ontrack" title="${esc(rateBits())}">on track</span>`;
    case 'behind':
      return ` <span class="goal-chip goal-chip--behind" title="${esc(rateBits())}">behind</span>`;
    case 'overdue':
      return ` <span class="goal-chip goal-chip--overdue" title="${esc(due ? `was due ${due}` : 'overdue')}">overdue</span>`;
    case 'no_rate':
    case 'ratio_info': {
      if (!due) return '';
      const tip = p.state === 'ratio_info' && p.neededUploadGiB > 0
        ? `needs +${fmtGib(p.neededUploadGiB)} upload · due ${due}`
        : `due ${due}`;
      return ` <span class="goal-chip goal-chip--neutral" title="${esc(tip)}">by ${esc(due)}</span>`;
    }
    default:
      return '';
  }
}

/** Detail view's full pacing line under a dated row — gated by
 *  show_goal_pacing (default on). Spells out the same states as the compact
 *  chip: "needs X/day · doing Y/day · on track (≈ date)", "behind — needs
 *  X/day, doing Y/day", "overdue — was due date", or the ratio row's "needs
 *  +N GiB upload · by date". */
function goalPacingLine(r: TgtRow, settings: AppSettings): string {
  if (settings.show_goal_pacing === false) return '';
  const p = r.pacing;
  if (!p || p.state === 'done') return '';
  const due = r.deadline ? fmtDueDate(r.deadline) : '';
  let text = '';
  switch (p.state) {
    case 'on_track':
      text = `needs ${fmtGoalRate(r.key ?? '', p.required)} · doing ${fmtGoalRate(r.key ?? '', p.rate)} · on track${due ? ` (≈ ${due})` : ''}`;
      break;
    case 'behind':
      text = `behind — needs ${fmtGoalRate(r.key ?? '', p.required)}, doing ${fmtGoalRate(r.key ?? '', p.rate)}`;
      break;
    case 'overdue':
      text = due ? `overdue — was due ${due}` : 'overdue';
      break;
    case 'no_rate':
      text = `needs ${fmtGoalRate(r.key ?? '', p.required)}${due ? ` · by ${due}` : ''}`;
      break;
    case 'ratio_info':
      if (p.neededUploadGiB > 0) text = `needs +${fmtGib(p.neededUploadGiB)} upload${due ? ` · by ${due}` : ''}`;
      else if (due) text = `by ${due}`;
      break;
  }
  return text ? `<div class="target-goal-line">${esc(text)}</div>` : '';
}

/** A rank's min_counts requirements (e.g. HUNO's seed-time brackets), in def
 *  order. Read live from the def, like any_of: never stored as targets. */
export function countRowsFor(g: GroupDef | undefined, stats: TrackerStatsResponse | undefined): TgtRow[] {
  const rows: TgtRow[] = [];
  const hasData = !!stats && Object.keys(stats.fields ?? {}).length > 0;
  for (const mc of g?.requirements?.min_counts ?? []) {
    if (!mc.field || !(mc.count > 0)) continue;
    const label = mc.label || fieldLabel(mc.field);
    const curStr = strOf(stats, mc.field);
    const curV = parseInt(curStr.replace(/,/g, ''), 10);
    if (curStr && !isNaN(curV)) {
      rows.push({ label, cur: curStr, tgt: String(mc.count), pct: Math.min(100, Math.max(0, (curV / mc.count) * 100)), color: 'teal' });
    } else {
      // Present-but-empty: show as untrackable when the tracker returns data
      // yet omits this field, otherwise a plain pending "—".
      rows.push({ label, cur: '—', tgt: String(mc.count), pct: 0, color: 'teal', unavailable: hasData });
    }
  }
  return rows;
}

/** A rank's any_of alternatives: one column of rows each, "or" between. */
export const anyOfBlock = (alts: string[]): string => `<div class="anyof-wrap">
    <div class="anyof-label">One of</div>
    ${alts.map(a => `<div class="anyof-alt">${a}</div>`).join('<div class="anyof-or">or</div>')}
  </div>`;

export const renderTargetRow = (r: TgtRow, settings: AppSettings = appSettings, mode: 'chip' | 'full' = 'chip'): string => {
  if (r.unavailable) return `<div class="target-row target-row--unavail" title="${esc(UNAVAIL_TIP)}">
  <div class="target-header">
    <span class="target-lbl">${esc(r.label)}</span>
    <span class="target-vals target-vals--unavail">${UNAVAIL_ICON}<span class="target-unavail-txt">Not available</span> <span class="tgt">/ ${esc(r.tgt)}</span></span>
  </div>
  <div class="progress-track progress-track--unavail"></div>
</div>`;
  return `<div class="target-row">
  <div class="target-header">
    <span class="target-lbl">${esc(r.label)}</span>
    <span class="target-vals"${r.estimated ? ` title="${esc(ESTIMATE_TIP)}"` : ''}>${r.estimated ? '≈ ' : ''}${esc(r.cur)} <span class="tgt">/ ${esc(r.tgt)}</span>${targetEtaChip(r)}${mode === 'chip' ? goalChip(r, settings) : ''}</span>
  </div>
  <div class="progress-track"><div class="progress-fill ${r.color}" style="width:${r.pct.toFixed(1)}%"></div></div>
  ${mode === 'full' ? goalPacingLine(r, settings) : ''}
</div>`;
};

/** Build the progress-bar targets section (shared by grid cards and table).
 *  mode drives goal pacing's two independent Display toggles: 'chip'
 *  (default — cards/table) shows the compact on-track/behind chip after the
 *  ETA chip; 'full' (Tracker Detail) shows the muted pacing line instead. */
export function buildTargets(
  tracker: Tracker,
  stats: TrackerStatsResponse | undefined,
  settings: AppSettings,
  groupDefs: TrackerGroupMap | undefined,
  tKey: string,
  mode: 'chip' | 'full' = 'chip',
): string {
  const rows = targetRowsFor(tracker.targets ?? {}, stats, tracker.min_ratio, false, tracker.target_deadlines ?? {});

  const defGroups = (groupDefs && tKey) ? (groupDefs[tKey] ?? []) : [];
  const hasGroups = defGroups.length > 0;

  // any_of alternatives of the target group — rendered dynamically from the
  // groupDefs data (NEVER stored in the targets map, which holds base
  // requirements only). Base must be met PLUS at least one alternative.
  const targetGroupDef = tracker.target_group && groupDefs ? findGroupDef(groupDefs, tKey, tracker.target_group) : undefined;

  // Folded into `rows` so the promotion-ETA headline and "Eligible now" state
  // see min_counts as base requirements.
  rows.push(...countRowsFor(targetGroupDef, stats));
  const anyOf = targetGroupDef?.requirements?.any_of ?? [];
  const anyOfHtml = anyOf.length
    ? anyOfBlock(anyOf.map(req =>
        targetRowsFor(groupRequirementsToTargets(req), stats, tracker.min_ratio, true).map(r => renderTargetRow(r, settings, mode)).join('')))
    : '';
  const requirementNoteHtml = targetGroupDef?.requirements?.note
    ? `<div class="target-group-desc">${esc(targetGroupDef.requirements.note)}</div>`
    : '';

  if (!rows.length && !anyOfHtml && !requirementNoteHtml && !hasGroups) return '';

  // Quick-edit pencil — opens the dashboard targets popover. Hidden for
  // trackers without def groups (nothing to load from).
  const pencil = hasGroups
    ? `<button type="button" class="btn btn-ghost btn-icon btn-sm targets-edit-btn" title="Edit targets"
        data-focus-key="targets:${esc(tracker.id)}" data-focus-then="expand:${esc(tracker.id)} card-name:${esc(tracker.id)}"
        data-click="openTargetsPopover" data-id="${esc(tracker.id)}" data-stop>
        <svg width="11" height="11" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round">
          <path d="M11 4H4a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2v-7"/>
          <path d="M18.5 2.5a2.121 2.121 0 0 1 3 3L12 15l-4 1 1-4 9.5-9.5z"/>
        </svg>
      </button>`
    : '';

  // Group badge shown under "TARGETS" title when targets were loaded from a group
  const targetPerksHtml = buildPerkIcons(targetGroupDef, settings);
  const groupBadgeHtml = tracker.target_group
    ? `<div class="targets-group-badge" style="display:flex;align-items:center;gap:6px;flex-wrap:wrap">${renderGroupBadge(targetGroupDef, tracker.target_group, settings)}${targetPerksHtml}</div>`
    : '';

  // Promotion ETA headline — the binding (slowest) base requirement decides
  // when the next group is reachable. "+" means at least this (some unmet
  // requirement can't be projected, e.g. ratio). any_of alternatives count:
  // "Eligible now" requires the base AND at least one fully-met alternative.
  const promoEtaHtml = (() => {
    if (!tracker.target_group || appSettings.show_target_etas === false || !rows.length) return '';
    let maxEta = 0;
    let unmetUnprojectable = false;
    let anyUnmet = false;
    for (const r of rows) {
      if (r.unavailable) {
        // Untrackable requirement — many trackers omit zero-valued stats
        // entirely, so the only safe assumption is zero: it counts as UNMET
        // (blocks "Eligible now") but can never be projected.
        anyUnmet = true;
        unmetUnprojectable = true;
        continue;
      }
      if (r.pct >= 100) continue; // met
      anyUnmet = true;
      if (r.etaDays != null && r.etaDays > 0) maxEta = Math.max(maxEta, r.etaDays);
      else unmetUnprojectable = true; // unmet but no projectable eta (e.g. ratio)
    }
    // Alternatives: eligible only when ONE is fully met; otherwise the
    // CLOSEST alternative (smallest projected eta) extends the headline.
    let altMet = anyOf.length === 0;
    let bestAltEta = Infinity;
    let bestAltUnprojectable = false;
    for (const req of anyOf) {
      // Untrackable rows stay in: they carry pct 0 and no eta, so an
      // alternative containing one reads as unmet-and-unprojectable —
      // assume-zero, same as the base rows above.
      const aRows = targetRowsFor(groupRequirementsToTargets(req), stats, tracker.min_ratio, true);
      const unmet = aRows.filter(r => r.pct < 100);
      if (aRows.length && !unmet.length) { altMet = true; break; }
      let eta = 0, unproj = !aRows.length;
      for (const r of unmet) {
        if (r.etaDays != null && r.etaDays > 0) eta = Math.max(eta, r.etaDays);
        else unproj = true;
      }
      const key = eta > 0 ? eta : Infinity;
      if (key < bestAltEta || (bestAltEta === Infinity && !unproj)) {
        bestAltEta = key;
        bestAltUnprojectable = unproj;
      }
    }
    if (!anyUnmet && altMet) return `<span class="targets-eta targets-eta--ready">Eligible now</span>`;
    if (!altMet) {
      if (bestAltEta !== Infinity) maxEta = Math.max(maxEta, bestAltEta);
      else unmetUnprojectable = true; // no alternative can be projected
      if (bestAltUnprojectable) unmetUnprojectable = true;
    }
    if (maxEta <= 0) return ''; // nothing projectable → no useful headline
    return `<span class="targets-eta">Next group ≈ ${esc(fmtEtaDays(maxEta))}${unmetUnprojectable ? '+' : ''}</span>`;
  })();

  const emptyHint = (() => {
    if (rows.length || anyOfHtml) return '';
    // A selected class with no stat requirements (uploader/staff/donor
    // classes, e.g. a special class like "Internal"): show the
    // def's description so it's clear why there's nothing to work toward.
    if (tracker.target_group) {
      const desc = targetGroupDef?.requirements?.description ?? '';
      return `<div style="font-size:11px;color:var(--text3);font-style:italic">
        ${desc ? `${esc(desc)}<br>` : ''}No user reachable targets</div>`;
    }
    return `<div style="font-size:11px;color:var(--text3);font-style:italic">No targets set</div>`;
  })();

  return `<div class="exp-targets">
    <div class="exp-section-title" style="margin-bottom:${(groupBadgeHtml || promoEtaHtml) ? '4px' : '8px'}">Targets${pencil}${promoEtaHtml}</div>
    ${groupBadgeHtml}
    ${rows.map(r => renderTargetRow(r, settings, mode)).join('')}
    ${anyOfHtml}
    ${requirementNoteHtml}
    ${emptyHint}
  </div>`;
}

/** Generate status dot HTML.
 *  STALE DATA RULE: an ok=false response with stored fields gets a dimmed
 *  offline dot (with error tooltip) — the stats themselves stay rendered. */
export function makeSdot(tracker: Tracker, stats: TrackerStatsResponse | undefined): string {
  if (!tracker.enabled) return `<div class="sdot amber" title="Disabled"></div>`;
  // A manual tracker is healthy once it has numbers and waiting before that.
  // It can never be "missing a key", and the amber no-key dot below would
  // otherwise mark a perfectly complete tracker as needing attention forever.
  if (tracker.type === MANUAL_TYPE) {
    const hasFields = Object.keys(stats?.fields ?? {}).length > 0;
    return hasFields
      ? `<div class="sdot green" title="Entered by hand — Yata never contacts this tracker"></div>`
      : `<div class="sdot amber" title="No stats entered yet"></div>`;
  }
  if (!tracker.has_key && usesAPIKey(tracker)) return `<div class="sdot amber"></div>`;
  if (!stats) return `<div class="sdot amber pulse"></div>`;
  if (!stats.ok) {
    const tip = errLabel(stats.error_kind || stats.error || 'error');
    const hasFields = Object.keys(stats.fields ?? {}).length > 0;
    return `<div class="sdot red${hasFields ? ' sdot--offline' : ''}" title="${esc(tip)}"></div>`;
  }
  return `<div class="sdot green"></div>`;
}

function skelStats(): string {
  return `<div class="card-user">
    <div class="skeleton" style="width:120px;height:15px"></div>
    <div class="skeleton" style="width:60px;height:15px"></div>
  </div>
  <div class="stats-grid">${Array(12).fill('<div class="stat-item"><div class="skeleton" style="height:30px"></div></div>').join('')}</div>`;
}

/** Card-level drag/drop listeners. Attach ONCE, in renderGrid; they outlive re-renders. */
function attachDragEvents(el: HTMLElement, id: string, onReorder: ReorderFn): void {
  el.draggable = false;
  // No reordering under a sort; changing the order rebuilds cards via renderGrid.
  if (!customOrderActive()) return;

  el.addEventListener('dragstart', e => {
    if (!el.draggable) { e.preventDefault(); return; }
    dragSrcId = id;
    el.classList.add('dragging');
    e.dataTransfer!.effectAllowed = 'move';
    e.dataTransfer!.setData('text/plain', id);
  });
  el.addEventListener('dragend', () => {
    el.draggable = false;
    el.classList.remove('dragging');
    document.querySelectorAll('.tracker-card').forEach(c => c.classList.remove('drag-over'));
    dragSrcId = null;
  });
  el.addEventListener('dragover', e => {
    e.preventDefault();
    e.dataTransfer!.dropEffect = 'move';
    if (id !== dragSrcId) {
      document.querySelectorAll('.tracker-card').forEach(c => c.classList.remove('drag-over'));
      el.classList.add('drag-over');
    }
  });
  el.addEventListener('dragleave', () => el.classList.remove('drag-over'));
  el.addEventListener('drop', e => {
    e.preventDefault();
    el.classList.remove('drag-over');
    if (!dragSrcId || dragSrcId === id) return;
    onReorder(dragSrcId, id);
    dragSrcId = null;
  });
}

/** Wire the drag handle, which is a new element after every renderCard. */
function wireDragHandle(el: HTMLElement): void {
  // Only start dragging when the pointer is down on the drag handle
  el.draggable = false;
  const handle = el.querySelector<HTMLElement>('.drag-handle');
  if (!handle) return;
  // Reordering is meaningless while a sort is applied: the drop would either be
  // discarded on the next render or quietly rewrite an order the user can't
  // see. The handle stays visible but says why it's inert.
  if (!customOrderActive()) {
    handle.classList.add('is-disabled');
    handle.title = 'Sorted by a column — switch Order to “My order” to drag';
    return;
  }
  handle.classList.remove('is-disabled');
  handle.title = 'Drag to reorder';
  handle.addEventListener('mousedown', () => { el.draggable = true; });
  handle.addEventListener('mouseleave', () => { if (!dragSrcId) el.draggable = false; });
}
