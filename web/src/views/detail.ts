// views/detail.ts — the per-tracker detail page: identity header, mini-charts
// driven by the tracker's targets (fallback: the main six; user-overridable),
// then a row of cards — every reported stat, targets progress and
// account rules, the direct invite routes leaving this tracker, and the group
// + connection timelines.
// Entered by clicking a tracker's name on a card/row (or the edit screen's
// Details button); NOT a persisted view — switching views or reloading
// returns to the dashboard.
import * as api from '../api';
import { renderChart } from '../components/chart';
import type { ChartSeries } from '../components/chart';
import { buildStatRows } from '../components/profile';
import { accountWarningBadges, fmtKeyExpiry, fmtLastLogin, fmtLoginAgo, loginRuleText, statDate } from '../utils/account';
import { capabilityCard } from '../components/capabilities';
import { appSettings, fieldOf, groupDefs, numOf, statsCache, strOf, trackers } from '../state';
import { jsId, connectionEventText, esc, fieldLabel, fmtDay, fmtEtaDays, fmtStamp, safeIconClass, safeUrl, fmtTrackerName, isConnectionKind, outageBands, safeColor, unreadFlagsHtml } from '../utils/format';
import { coachHtml, resetCoach, wireCoach } from './coach';
import { buildTargets, fmtDateTime } from './grid';
import { findGroupDef, renderGroupBadge, renderUsername } from '../utils/group';
import { eventGlobeSvg } from '../utils/icons';
import { getFaviconUrl, memberDur } from '../utils/parse';
import {
  fmtGiB, HISTORY_METRICS, metricLabel, metricUnit, recentRatePerDay, rollingRate, targetRefLinesFor,
} from '../utils/series';
import type { HistoryRangeKey, SeriesUnit } from '../utils/series';
import type { ActiveEvent, HistoryEvent, HistorySeriesResponse, PathwayStep, RankStint, Tracker, TrackerStatsResponse } from '../types';
import { isPinned, pinTitle, togglePin } from '../utils/pins';
import { localStore } from '../utils/storage';
import { dataStamp, LastGood } from '../utils/freshness';

// ── State (not persisted except the per-tracker chart picks) ────────────────

const METRICS_KEY = 'yata.detail.metrics'; // Record<trackerId, string[]>
const RANGE_KEY = 'yata.detail.range';
const PROJECTION_KEY = 'yata.detail.projection';
const DELTAS_KEY = 'yata.detail.deltas'; // '0' = per-stat change chips hidden

const DETAIL_RANGES: { key: HistoryRangeKey; label: string }[] = [
  { key: '7d', label: '7d' },
  { key: '30d', label: '30d' },
  { key: '90d', label: '90d' },
  { key: '365d', label: '1y' },
  { key: 'all', label: 'All' },
];

/** The fallback six when a tracker has no chartable targets. */
const DEFAULT_SIX = ['ratio', 'seed_size', 'uploaded', 'downloaded', 'buffer', 'avg_seed_time'];

/** targets-map key → history metric (inverse of TARGET_KEYS_FOR_METRIC). */
const TARGET_KEY_TO_METRIC: Record<string, string> = {
  total_uploads: 'uploads_approved',
  avg_seed: 'avg_seed_time',
};

const RANK_TIME = 'rank_time';

/** Charts of how fast a metric is changing → the metric. */
const RATE_OF: Record<string, string> = { buffer_rate: 'buffer', ratio_rate: 'ratio' };
/** The days each rate point looks back over: a week, as the alerts on a falling
 *  buffer or ratio measure it, except on the 7d range. History's Rate/day goes
 *  day by day, so the two differ on longer ranges; the chart says which it is. */
const rateWindow = () => range === '7d' ? 1 : 7;
const RATE_TIP = 'Each point is the change per day over the 7 days before it, as the alerts on a falling buffer or ratio measure it. '
  + 'On the 7d range, and in History, it goes day by day.';

/** Everything the Charts menu offers: the metrics, then what only this page draws. */
const CHARTS: { key: string; label: string }[] = [
  ...HISTORY_METRICS,
  { key: 'buffer_rate', label: 'Buffer per Day' },
  { key: 'ratio_rate', label: 'Ratio per Day' },
  { key: RANK_TIME, label: 'Time in Each Rank' },
];

/** Every canonical recorded field and the ranks held, requested in the one
 *  series call below — see loadData() for why this is a superset of
 *  chartMetrics(t). */
const SERIES_FIELDS = [...HISTORY_METRICS.map(m => m.key), 'rank'];

let trackerId: string | null = null;
let range: HistoryRangeKey = (localStore.get(RANGE_KEY) as HistoryRangeKey) || '90d';
let projection = localStore.get(PROJECTION_KEY) === '1';
let deltas = localStore.get(DELTAS_KEY) !== '0'; // default ON
let lastResp: HistorySeriesResponse | null = null;
/** The series across reloads: a failed reload keeps the last good charts,
 *  marked, while the tracker and range are unchanged. */
const seriesState = new LastGood<HistorySeriesResponse>();
let lastRoutes: PathwayStep[] | null = null; // null = pathways unavailable
let fetchSeq = 0;
let menuCloserWired = false; // document-level close handler, wired once

function savedMetricsMap(): Record<string, string[]> {
  try { return JSON.parse(localStore.get(METRICS_KEY) ?? '{}'); } catch { return {}; }
}

function saveMetrics(id: string, keys: string[]) {
  const map = savedMetricsMap();
  map[id] = keys;
  localStore.set(METRICS_KEY, JSON.stringify(map));
}

/** Invite routes listed before "+N more". Its own card now, so it can afford
 *  more than it could when it shared one with the timelines. */
const MAX_ROUTES = 12;

/** Rows the timelines card shows across BOTH timelines combined — see
 *  renderTimelinesCol for why one shared budget rather than one cap each. */
const TIMELINE_ROWS = 12;

/** Chart metrics for a tracker: its set targets first (that's what the page
 *  is for — watching progress toward them), padded to six with the classics. */
function defaultMetrics(t: Tracker): string[] {
  const out: string[] = [];
  for (const key of Object.keys(t.targets ?? {})) {
    const m = TARGET_KEY_TO_METRIC[key] ?? key;
    if (HISTORY_METRICS.some(hm => hm.key === m) && !out.includes(m)) out.push(m);
  }
  for (const m of DEFAULT_SIX) {
    if (out.length >= 6) break;
    if (!out.includes(m)) out.push(m);
  }
  return out;
}

function chartMetrics(t: Tracker): string[] {
  const saved = savedMetricsMap()[t.id];
  if (Array.isArray(saved)) {
    const valid = saved.filter(m => CHARTS.some(c => c.key === m));
    if (valid.length) return valid;
  }
  return defaultMetrics(t);
}

// ── Entry / exit ────────────────────────────────────────────────────────────

export function openTrackerDetail(id: string): void {
  if (id !== trackerId) resetCoach();
  trackerId = id;
  lastResp = null;
  seriesState.reset();
  lastRoutes = null;
  // Hide whichever dashboard view is up; the view buttons stay unhighlighted
  // (detail is a drill-down, not a fourth tab). Any view switch exits it.
  for (const vid of ['view-grid', 'view-table', 'view-pathways', 'view-history']) {
    const el = document.getElementById(vid);
    if (el) el.style.display = 'none';
  }
  const root = document.getElementById('view-detail');
  if (root) root.style.display = 'block';
  render();
  void loadData();
  window.scrollTo(0, 0);
}

export function closeTrackerDetail(): void {
  trackerId = null;
  const root = document.getElementById('view-detail');
  if (root) { root.style.display = 'none'; root.innerHTML = ''; }
  // Restore the persisted dashboard view.
  (window as unknown as { setView: (v: string) => void }).setView(
    localStore.get('u3d-view') || 'grid');
}

/** Called from main.ts after tracker/stat reloads so an open page stays live.
 *  Re-fetches the series too: a target change can shift the default chart
 *  metrics and always shifts the target reference lines, so a redraw from
 *  cached data alone would look stale. */
export function redrawDetail(): void {
  if (!trackerId) return;
  if (document.getElementById('view-detail')?.style.display === 'none') return;
  render();       // immediate: fresh stats, targets, rules
  void loadData(); // async: fresh series (new metrics/reflines) + routes, then redraws
}

/** Called after a tracker delete succeeds. If the deleted tracker is the one
 *  currently open in the detail page, close it — a redrawDetail() here would
 *  just render "Tracker not found" once it's gone from state.trackers.
 *  If the detail page isn't the visible view right now (user navigated away
 *  without an explicit close, so `trackerId` is stale), just forget the id
 *  rather than forcing navigation via closeTrackerDetail()'s setView() call —
 *  that would yank the user out of, say, the Settings page they're deleting
 *  from. Deleting some other tracker while detail IS open is a no-op. */
export function detailTrackerDeleted(id: string): void {
  if (trackerId !== id) return;
  if (document.getElementById('view-detail')?.style.display === 'none') {
    trackerId = null;
    return;
  }
  closeTrackerDetail();
}

function current(): Tracker | undefined {
  return trackers.find(t => t.id === trackerId);
}

// ── Data ────────────────────────────────────────────────────────────────────

async function loadData(): Promise<void> {
  const t = current();
  if (!t) return;
  const seq = ++fetchSeq;
  // Request every canonical metric, not just the currently-charted ones: the
  // Stats section's per-stat delta chips (statDeltaChip below) want a series
  // for any stat that's ever recorded, and this is still ONE call — same
  // shape as before, just a wider (and bounded — 11 keys, one tracker) field
  // list — so it stays within "no per-stat network calls".
  const [seriesRes, fromRes] = await Promise.all([
    api.fetchHistorySeries({ trackers: [t.id], fields: SERIES_FIELDS, range }),
    api.fetchPathwaysFrom(t.id),
  ]);
  if (seq !== fetchSeq || trackerId !== t.id) return; // superseded / page left
  seriesState.take(`${t.id}|${range}`, seriesRes.ok, seriesRes.ok ? seriesRes.data : null);
  lastResp = seriesState.data;
  lastRoutes = fromRes.ok ? (fromRes.data.routes ?? []) : null;
  render();
  drawCharts();
}

// ── Rendering ───────────────────────────────────────────────────────────────

function render(): void {
  const root = document.getElementById('view-detail');
  if (!root || !trackerId) return;
  const t = current();
  if (!t) {
    root.innerHTML = `<div class="pw-notice"><p class="pw-notice-title">Tracker not found.</p></div>`;
    return;
  }
  const stats = statsCache[t.id];
  const liveGroup = String(stats?.fields?.['group']?.value ?? '');
  const gDef = findGroupDef(groupDefs, t.def_key ?? '', liveGroup);
  const username = String(stats?.fields?.['username']?.value ?? t.username ?? '');
  const joinDate = String(stats?.fields?.['join_date']?.value ?? '');
  const favicon = t.url
    ? `<img class="detail-favicon" src="${esc(getFaviconUrl(t.url))}" alt="" onerror="this.style.display='none'">`
    : '';

  // Unread mail/notification flags — same icons and Display toggles as the
  // grid cards and table rows.
  const unreadFlags = unreadFlagsHtml(
    t.name, fieldOf(stats, 'unread_mail'), fieldOf(stats, 'unread_notifications'), appSettings);

  // Account deadlines. On Detail the badge sits with the identity line, where
  // the dates it is derived from are also shown — and the page recomputes on
  // render, so its countdown can't go stale the way an all-night dashboard
  // could.
  const deadlineBadges = accountWarningBadges(stats);

  const eventBanner = renderEventBanners(stats);

  const header = `<div class="detail-header">
    <button type="button" class="btn btn-ghost btn-sm" onclick="closeTrackerDetail()" title="Back to the dashboard">
      <i class="fas fa-arrow-left" style="margin-right:5px"></i>Back</button>
    ${favicon}
    <div class="detail-title-wrap">
      <div class="detail-title">${esc(fmtTrackerName(t.name, t.abbr ?? '', appSettings.tracker_name_mode))}
        ${liveGroup ? renderGroupBadge(gDef, liveGroup, appSettings, 'badge-group') : ''}
        ${deadlineBadges}
        ${unreadFlags}
      </div>
      <div class="detail-sub">
        ${username ? renderUsername(username, gDef, appSettings, 'private-blur') : ''}
        ${joinDate ? `<span title="Joined ${esc(joinDate)}">member ${memberDur(joinDate)}</span>` : ''}
        ${lastLoginChip(stats)}
        ${keyExpiryChip(stats)}
        ${freshnessChip(stats, !!t.no_api)}
      </div>
    </div>
    <div class="detail-actions">
      ${loginActions(t, stats)}
      <button type="button" class="btn btn-ghost btn-sm" onclick="refreshSingle('${jsId(t.id)}')" title="Refresh stats now">
        <i class="fas fa-rotate"></i></button>
      ${safeUrl(t.profile_url) ? `<a class="btn btn-ghost btn-sm" href="${esc(safeUrl(t.profile_url))}" target="_blank" rel="noopener noreferrer" onclick="trackerLinkOpened('${jsId(t.id)}')" title="Open your profile on the tracker">
        <i class="fas fa-arrow-up-right-from-square"></i></a>` : ''}
      <button type="button" class="btn btn-ghost btn-sm" onclick="openEditModal('${jsId(t.id)}')" title="Edit tracker">
        <i class="fas fa-pen"></i></button>
    </div>
  </div>`;

  const rangeChips = DETAIL_RANGES.map(r =>
    `<button type="button" class="history-range-btn${r.key === range ? ' active' : ''}" data-range="${r.key}">${r.label}</button>`).join('');
  const metricsMenu = `<div class="detail-controls-right">
    <button type="button" class="history-range-btn${deltas ? ' active' : ''}" id="detail-deltas-btn"
      title="Show each stat's change over the selected range">Changes</button>
    <button type="button" class="history-range-btn${projection ? ' active' : ''}" id="detail-projection-btn"
      title="Extend each line at its recent rate — dashed, turning green where it reaches a target">Projection</button>
    <div class="history-menu-wrap">
      <button type="button" class="history-menu-btn" id="detail-metrics-btn">Charts <span style="opacity:.6">▾</span></button>
      <div class="history-menu" id="detail-metrics-menu" hidden>
        ${CHARTS.map(c => `<label><input type="checkbox" data-metric="${c.key}"
          ${chartMetrics(t).includes(c.key) ? 'checked' : ''}> ${esc(c.label)}</label>`).join('')}
      </div>
    </div>
  </div>`;

  const chartCards = chartMetrics(t).map(m => `
    <div class="detail-chart-card">
      <div class="detail-chart-head">
        <span>${esc(CHARTS.find(c => c.key === m)?.label ?? m)}${RATE_OF[m]
          ? `<span class="detail-chart-sub" title="${esc(RATE_TIP)}">${rateWindow() === 1 ? 'day by day' : 'over 7 days'}</span>` : ''}</span>
        ${m !== RANK_TIME ? `<button type="button" class="detail-chart-open" data-metric="${RATE_OF[m] ?? m}" data-mode="${RATE_OF[m] ? 'rate' : 'value'}"
          title="${RATE_OF[m] ? 'Open in History, which goes day by day' : 'Open in History'}"><i class="fas fa-chart-line"></i></button>` : ''}
      </div>
      <div class="detail-chart" id="dchart-${m}"></div>
    </div>`).join('');

  root.innerHTML = `${header}
    ${eventBanner}
    <div class="detail-controls">
      <div class="history-ranges">${rangeChips}</div>
      ${metricsMenu}
    </div>
    ${seriesState.stale ? `<div class="detail-stale" style="font-size:12px;color:var(--amber);margin:0 0 8px">
      Couldn't refresh the history; these charts are from ${esc(fmtStamp(Math.floor(seriesState.at / 1000)))}.</div>` : ''}
    <div class="detail-charts">${chartCards}</div>
    ${coachHtml(t, stats, groupDefs, appSettings)}
    <div class="detail-cols">
      <div class="detail-col" id="detail-stats"></div>
      <div class="detail-col" id="detail-targets"></div>
      <div class="detail-col" id="detail-pathways"></div>
      <div class="detail-col" id="detail-timelines"></div>
    </div>`;

  renderStats(t);
  renderTargetsCol(t);
  renderPathwaysCol();
  renderTimelinesCol(t);
  wireCoach(root);
  wireControls(t);
}

/**
 * Active-event banners — the countdown ticker in main.ts drives any
 * .event-countdown in the document, so these only need the data attribute.
 *
 * Two shapes are handled. Trackers that expose the structured `active_events`
 * list (expanded UNIT3D stats) get one banner per event, carrying everything
 * they bothered to send: the description, a link to the event page, the user's
 * own standing in it. Everything else — every scrape, and every UNIT3D install
 * that hasn't shipped the new endpoint — has only the flat `active_event`
 * string, and gets the single banner it always had. The Detail page is the one
 * surface with room for the long form; cards and table rows stay on the flat
 * summary the backend derives from the same list.
 */
function renderEventBanners(stats: TrackerStatsResponse | undefined): string {
  const list = eventList(stats);
  if (list.length) return list.map(eventBanner).join('');

  const text = strOf(stats, 'active_event');
  if (!text) return '';
  const endsAt = numOf(stats, 'active_event_ends_at');
  return `<div class="exp-event-banner">
    ${eventGlobeSvg('flex-shrink:0')}
    <span class="exp-event-text">${esc(text)}</span>
    ${endsAt ? countdownHtml(endsAt) : ''}
  </div>`;
}

/** The structured event list, or [] when this tracker doesn't report one. */
function eventList(stats: TrackerStatsResponse | undefined): ActiveEvent[] {
  const raw = stats?.fields?.['active_events']?.value;
  if (!Array.isArray(raw)) return [];
  // Stored data from a tracker: keep objects only, and only the text fields
  // that are text. Events stored before the backend checked them still render.
  return raw
    .filter((e): e is Record<string, unknown> => !!e && typeof e === 'object' && !Array.isArray(e))
    .map(e => {
      const ev: ActiveEvent = { ...e };
      for (const k of ['type', 'name', 'title', 'label', 'description', 'icon', 'status', 'url'] as const) {
        if (ev[k] !== undefined && typeof ev[k] !== 'string') delete ev[k];
      }
      for (const k of ['starts_at', 'ends_at'] as const) {
        if (ev[k] !== undefined && !(typeof ev[k] === 'number' && Number.isFinite(ev[k]))) delete ev[k];
      }
      return ev;
    });
}

function countdownHtml(at: number, verb: 'ends' | 'starts' = 'ends'): string {
  return `<span class="exp-event-timer-wrap">
    <span class="event-countdown exp-event-timer" data-ends-at="${esc(String(at))}">…</span>
    <span class="exp-event-ends">${verb} ${esc(fmtStamp(at))}</span>
  </span>`;
}

/** The countdown an event actually wants. A live event is counting down to its
 *  end; one that hasn't started is counting down to its START — ticking toward
 *  the end of something that isn't running yet tells you nothing. */
function eventCountdown(ev: ActiveEvent, live: boolean): string {
  const now = Date.now() / 1000;
  if (!live && ev.starts_at && ev.starts_at > now) return countdownHtml(ev.starts_at, 'starts');
  return ev.ends_at ? countdownHtml(ev.ends_at) : '';
}

function eventBanner(ev: ActiveEvent): string {
  // label is derived server-side and is the only field that has seen every
  // spelling — name, title, and the type prefix. The rest are the fallback for
  // events stored before it existed, and "title" has to be in that chain: it is
  // the spelling PeerGarden uses, so skipping it fell through to the raw slug
  // and showed "movie_club" for a stored event until the next fetch.
  const name = ev.label || ev.name || ev.title || ev.type || 'Event';
  // The tracker's own Font Awesome class when it sent one — the icon is part of
  // how the event is presented on the tracker, so borrowing it keeps the two
  // recognisably the same thing. Falls back to Yata's globe.
  // Class names only — see safeIconClass.
  const iconCls = safeIconClass(ev.icon);
  const icon = iconCls
    ? `<i class="${esc(iconCls)}" style="flex-shrink:0"></i>`
    : eventGlobeSvg('flex-shrink:0');
  // Anything not currently running is dimmed and labelled, so an event that
  // starts next week can be listed without reading as active now.
  const live = !ev.status || ev.status.toLowerCase() === 'live';
  const badge = live ? '' : `<span class="exp-event-status">${esc(ev.status!)}</span>`;
  // The tracker's own link, when it gave one that is actually a web address.
  const url = safeUrl(ev.url);
  const title = url
    ? `<a class="exp-event-link" href="${esc(url)}" target="_blank" rel="noopener noreferrer">${esc(name)}</a>`
    : esc(name);
  const progress = eventProgress(ev);
  // has-desc lets the name keep its width and the description absorb the
  // shrinking; without one, the name itself has to give way (see the CSS).
  return `<div class="exp-event-banner${live ? '' : ' is-upcoming'}${ev.description ? ' has-desc' : ''}">
    ${icon}
    <span class="exp-event-text">${title}${badge}</span>
    ${ev.description ? `<span class="exp-event-desc">${esc(ev.description)}</span>` : ''}
    ${progress}
    ${eventCountdown(ev, live)}
  </div>`;
}

/** The user's own standing in an event ("Rank 2 · Uploads 6"). Free-form — the
 *  tracker decides the keys, so they're rendered generically rather than
 *  guessed at.
 *
 *  Label first, value second: the keys mix counts with positions, and
 *  value-first turns "rank: 2" into "2 rank", which reads as a quantity of
 *  ranks. "Rank 2" and "Uploads 6" both work. */
function eventProgress(ev: ActiveEvent): string {
  const p = ev.user_progress;
  if (!p || typeof p !== 'object') return '';
  const parts = Object.entries(p)
    .filter(([, v]) => v !== null && v !== undefined && v !== '')
    .map(([k, v]) => `${esc(fieldLabel(k))} ${esc(String(v))}`);
  if (!parts.length) return '';
  return `<span class="exp-event-progress" title="Your standing in this event">${parts.join(' · ')}</span>`;
}

function renderStats(t: Tracker): void {
  const el = document.getElementById('detail-stats');
  if (!el) return;
  // Settings passed so hit_and_runs honours the highlight_hnr display toggle.
  const rows = buildStatRows(statsCache[t.id], undefined, t.min_ratio, appSettings);
  el.innerHTML = `<div class="exp-section-title">Stats</div>
    <div class="exp-stat-list">${rows.map(r => `<div class="exp-stat">
      <span class="exp-stat-label">${esc(r.label)}</span>
      <span class="exp-stat-value" style="color:var(--${r.color})">${statDeltaChip(t, r.key)}${esc(r.value)}</span>
    </div>`).join('') || '<div class="detail-empty">No stats recorded yet.</div>'}</div>`;
}

/** Sign-preserving delta formatting per unit — mirrors targetRefLinesFor's
 *  unit switch in utils/series.ts, but always shows a sign (target labels
 *  never do) and works from a raw delta rather than an absolute value.
 *  Seconds go through fmtEtaDays (which respects the duration_format
 *  setting) rather than fmtSeedTime, matching how series.ts already formats
 *  seconds-unit reference-line labels. */
function fmtSignedDelta(unit: SeriesUnit, dv: number): string {
  const sign = dv > 0 ? '+' : '-';
  const abs = Math.abs(dv);
  switch (unit) {
    case 'GiB':     return sign + fmtGiB(abs, 2);
    case 'ratio':   return sign + abs.toFixed(2);
    case 'seconds': return sign + fmtEtaDays(abs / 86400);
    default:        return sign + Math.round(abs).toLocaleString();
  }
}

/** Small muted "(+2.30 TiB /30d)" chip before a Stats-section value — the
 *  change over the currently selected range chip, read off the same series
 *  data loadData() already fetched for the mini-charts (see the comment
 *  there). Sits BEFORE the value so the coloured values stay flush on the
 *  right. Gated by the Changes toggle; omitted when the stat has no matching
 *  history series, too few points to diff, or a zero delta — a silent stat
 *  reads better than a "+0" chip on every row. */
function statDeltaChip(t: Tracker, key: string): string {
  if (!deltas) return '';
  const s = lastResp?.series.find(x => x.tracker_id === t.id && x.field === key);
  if (!s || s.points.length < 2) return '';
  const dv = s.points[s.points.length - 1][1] - s.points[0][1];
  if (!dv) return '';
  const unit = s.unit ?? metricUnit(key);
  const label = DETAIL_RANGES.find(r => r.key === range)?.label ?? range;
  return `<span class="stat-delta-chip">(${esc(fmtSignedDelta(unit, dv))} /${esc(label)})</span> `;
}

/** Last login on the identity line, beside "member 8M 3W".
 *
 *  The Detail page has no Info column — its account facts live in this
 *  subtitle — so this is where the date the countdown reads from belongs. The
 *  tooltip names the source, because "the tracker told us" and "you told us"
 *  are very different claims. */
/** When the numbers are from, with the last attempt on hover. Not
 *  fetched_at alone: that is when Yata last tried, success or not, so an API
 *  failing for a week still read "updated" a few minutes ago (dataStamp). */
function freshnessChip(stats: TrackerStatsResponse | undefined, noApi: boolean): string {
  const d = dataStamp(stats, noApi);
  const tip = d.tried ? ` title="${esc(`Last attempt: ${fmtDateTime(d.tried)}`)}"` : '';
  switch (d.label) {
    case 'manual': return '<span>entered by hand</span>';
    case 'api':    return `<span${tip}>API ${esc(fmtDateTime(d.at))}</span>`;
    case 'data':   return `<span${tip}>data ${esc(fmtDateTime(d.at))}</span>`;
    default:       return d.tried ? `<span${tip}>${noApi ? 'no data yet' : 'API never answered'}</span>` : '';
  }
}

function lastLoginChip(stats: TrackerStatsResponse | undefined): string {
  const raw = String(stats?.fields?.['last_login']?.value ?? '').trim();
  if (!raw) return '';
  const src = stats?.fields?.['last_login']?.source;
  const tip = src === 'manual'
    ? 'You recorded this login — Yata never observes one'
    : src === 'scrape'
      ? "Read from the tracker's profile page"
      : "Reported by the tracker's API";
  return `<span title="${esc(tip)}">last login ${esc(fmtLastLogin(raw))}</span>`;
}

/** API key expiry on the identity line. Detail has no Info column, so this is
 *  the counterpart to the row the table's Info section carries. Only LST
 *  issues expiring keys today, so it is absent almost everywhere; the exact
 *  date is in the tooltip since the countdown is what you act on. */
function keyExpiryChip(stats: TrackerStatsResponse | undefined): string {
  const raw = String(stats?.fields?.['api_key_expires_at']?.value ?? '').trim();
  if (!raw) return '';
  const days = Number(stats?.fields?.['api_key_expiry_days']?.value);
  const urgent = Number.isFinite(days) && days <= 30;
  const style = urgent ? ' style="color:var(--amber)"' : '';
  return `<span${style} title="API key expires on ${esc(statDate(raw))} — stats stop arriving when it does">key ${esc(fmtKeyExpiry(raw).split(' · ')[1] ?? fmtKeyExpiry(raw))}</span>`;
}

/**
 * The "I've logged in" control, plus a clear button once something is
 * recorded.
 *
 * Offered on any tracker Yata could count from — which is nearly all of them,
 * deliberately. It was once gated on the tracker declaring an inactivity
 * policy, and that got it exactly backwards: a manual-entry tracker has no def
 * and therefore no policy, yet those are the sites Yata never contacts, so a
 * recorded login is the ONLY thing that can produce a "last login 40 days ago"
 * there. Without a policy there is no countdown, but the elapsed time alone is
 * enough to prompt a visit.
 *
 * Hidden in two cases. When the tracker REPORTS its own login time the API
 * wins the merge outright, so the button would appear to work and change
 * nothing. And a retired tracker has nothing left to log in to. The clear
 * button survives the first case, so a record made before the tracker started
 * reporting can still be tidied away.
 *
 * Clearing matters more than it looks: this is a one-click action, so a
 * mistaken tap is easy, and without a way back the wrong date would sit there
 * driving the countdown until the deadline passed.
 */
function loginActions(t: Tracker, stats: TrackerStatsResponse | undefined): string {
  if (t.retired) return '';
  const recorded = (t.last_login_at ?? '').trim();
  const src = stats?.fields?.['last_login']?.source;
  const trackerReports = src === 'api' || src === 'scrape';

  const clear = recorded
    ? `<button type="button" class="btn btn-ghost btn-sm" onclick="recordTrackerLogin('${jsId(t.id)}', { clear: true })" title="Clear the login you recorded${trackerReports ? ' — this tracker reports its own, so the record is unused' : ' — the countdown falls back to whatever the tracker itself reports, if anything'}">
        <i class="fas fa-xmark"></i></button>`
    : '';
  if (trackerReports) return clear;

  const tip = recorded
    ? `You recorded a login on ${esc(statDate(recorded))} — click to record one now`
    : t.max_login_gap_days
      ? `Record that you logged in just now (this tracker asks for one every ${t.max_login_gap_days} days)`
      : 'Record that you logged in just now';
  return `<button type="button" class="btn btn-ghost btn-sm" onclick="recordTrackerLogin('${jsId(t.id)}')" title="${tip}">
      <i class="fas fa-right-to-bracket"></i></button>${clear}`;
}

function renderTargetsCol(t: Tracker): void {
  const el = document.getElementById('detail-targets');
  if (!el) return;
  const targetsHtml = buildTargets(t, statsCache[t.id], appSettings, groupDefs, t.def_key ?? '', 'full');
  const rules: string[] = [];
  if (t.min_ratio && t.min_ratio > 0) rules.push(`<div class="exp-stat"><span class="exp-stat-label">Min Ratio</span><span class="exp-stat-value">${esc(String(t.min_ratio))}</span></div>`);
  if (t.min_seed_days_episode && t.min_seed_days_episode > 0) rules.push(`<div class="exp-stat"><span class="exp-stat-label">Episode Seed Time</span><span class="exp-stat-value">${t.min_seed_days_episode} day${t.min_seed_days_episode === 1 ? '' : 's'}</span></div>`);
  if (t.min_seed_days_season && t.min_seed_days_season > 0) rules.push(`<div class="exp-stat"><span class="exp-stat-label">Season Seed Time</span><span class="exp-stat-value">${t.min_seed_days_season} day${t.min_seed_days_season === 1 ? '' : 's'}</span></div>`);
  if (t.min_seed_hours && t.min_seed_hours > 0) rules.push(`<div class="exp-stat"><span class="exp-stat-label">Min Seed Time</span><span class="exp-stat-value">${t.min_seed_hours} hours</span></div>`);
  if (!t.min_seed_hours && !t.min_seed_days_episode && !t.min_seed_days_season && t.min_seed_days && t.min_seed_days > 0) rules.push(`<div class="exp-stat"><span class="exp-stat-label">Min Seed Time</span><span class="exp-stat-value">${t.min_seed_days} day${t.min_seed_days === 1 ? '' : 's'}</span></div>`);
  // The inactivity policy is the one rule here that tells you to DO something
  // rather than describing a threshold, so it is shown whether or not the
  // tracker reports a login time — on the trackers that don't, this number is
  // the entire answer to "how often do I need to visit?".
  const loginRule = loginRuleText(t, statsCache[t.id]);
  if (loginRule) {
    rules.push(`<div class="exp-stat"><span class="exp-stat-label" title="Log in at least this often or the tracker disables or prunes the account — unless your rank grants inactivity immunity">Login Required</span><span class="exp-stat-value">${esc(loginRule)}</span></div>`);
    // Where you actually stand against that policy, directly beneath it. Only
    // the elapsed time is shown: next to "every 90 days", the exact calendar
    // date answers a question nobody is asking. Muted and smaller because it
    // is context for the rule above rather than another rule.
    const lastLogin = String(statsCache[t.id]?.fields?.['last_login']?.value ?? '').trim();
    if (lastLogin) {
      rules.push(`<div class="exp-stat" style="margin-top:-4px">
        <span class="exp-stat-label" style="font-size:11px;color:var(--text3)">last login</span>
        <span class="exp-stat-value" style="font-size:11px;color:var(--text3);font-weight:500">${esc(fmtLoginAgo(lastLogin))}</span>
      </div>`);
    }
  }
  if (t.rule_note) rules.push(`<div class="exp-stat"><span class="exp-stat-label">Details</span><span class="exp-stat-value">${esc(t.rule_note)}</span></div>`);
  el.innerHTML = (targetsHtml || '<div class="exp-section-title">Targets</div><div class="detail-empty">No targets set — add some from the edit screen.</div>')
    + (rules.length ? `<div style="margin-top:14px">
        <div class="exp-section-title" title="Reference from the tracker's rules page — full details stay on the tracker">Rules</div>
        <div class="exp-stat-list">${rules.join('')}</div>
      </div>` : '')
    // What this tracker can report, right beneath the targets it feeds — the
    // one place a "Not available" row above has an explanation to point to.
    // Collapsed by default — it explains the targets above when you need it,
    // and stays out of the way when you don't.
    + (t.capabilities ? `<div style="margin-top:14px">${capabilityCard(t.capabilities)}</div>` : '');
}

/** Direct invite routes leaving this tracker (community data, first-hop
 *  evaluation — same engine as the Pathways view), in their own card. The
 *  Pathways lists apply here too: favourites get their star and sort first,
 *  "not interested" targets are hidden.
 *
 *  Hidden entirely when there's nothing to list — an empty card in the row
 *  would be worse than one fewer card. */
function renderPathwaysCol(): void {
  const el = document.getElementById('detail-pathways');
  if (!el) return;
  const favs = new Set(appSettings.pathway_favorites ?? []);
  const notInterested = new Set(appSettings.pathway_not_interested ?? []);
  const routes = (lastRoutes ?? [])
    .filter(s => !notInterested.has(s.to))
    .sort((a, b) => Number(favs.has(b.to)) - Number(favs.has(a.to))); // stable: keeps met-first within each half
  if (!routes.length) {
    el.style.display = 'none';
    el.innerHTML = '';
    return;
  }
  el.style.display = '';
  const showEtas = appSettings.show_pathway_etas !== false;
  const rows = routes.slice(0, MAX_ROUTES).map(s => {
    const met = s.eta_days === 0 && !s.has_unknown;
    const chip = met
      ? '<span class="pw-met-dot" title="Meets the listed requirements — community data, not a guarantee of an invite">✓ reqs met</span>'
      : (showEtas && s.eta_days > 0 ? `<span class="pw-req-eta">${fmtEtaDays(s.eta_days)}${s.has_unknown ? '+' : ''}</span>` : '');
    const star = favs.has(s.to) ? '<span class="detail-route-fav" title="Pathways favourite">★</span>' : '';
    // A direct route is a one-hop chain, so it can be pinned from here —
    // for most people the next hop is the one that matters. Longer chains
    // are pinned from the Pathways view.
    const hops = [s.from, s.to];
    const pin = `<button type="button" class="pw-pin-btn pw-pin-btn-sm${isPinned(hops) ? ' on' : ''}" data-pin-to="${esc(s.to)}" title="${esc(pinTitle(hops))}"><i class="fas fa-thumbtack"></i></button>`;
    return `<div class="detail-route">
      <span class="detail-route-to">→ ${esc(s.to)}</span>${star}${chip}${pin}
      ${s.reqs_raw ? `<div class="detail-route-reqs">${esc(s.reqs_raw)}</div>` : ''}
    </div>`;
  }).join('');
  el.innerHTML = `<div class="exp-section-title" title="Active direct invite routes in the community pathways dataset — reference only">Pathways from here</div>
    <div class="detail-routes">${rows}</div>
    ${routes.length > MAX_ROUTES ? `<div class="detail-empty">+ ${routes.length - MAX_ROUTES} more in the Pathways view.</div>` : ''}`;
  if (!el.dataset['pinWired']) {
    el.dataset['pinWired'] = '1';
    el.addEventListener('click', e => {
      const btn = (e.target as HTMLElement).closest<HTMLElement>('[data-pin-to]');
      const to = btn?.dataset['pinTo'];
      const from = (lastRoutes ?? []).find(r => r.to === to)?.from;
      if (!to || !from) return;
      void togglePin([from, to]).then(renderPathwaysCol);
    });
  }
}

/** The two event timelines, sharing one card and one row budget.
 *
 *  Group changes and connection changes answer different questions — "how is
 *  this account doing" versus "can I trust the numbers above are current" — but
 *  they're the same kind of record, so they live together. They also arrive in
 *  wildly different volumes: a tracker whose API is failing while its scrape
 *  still works records a down/up pair on EVERY refresh, which runs to hundreds
 *  of rows a day and buries the handful of group changes beside it. Hence
 *  fairShare: the card shows the most recent TIMELINE_ROWS between them, split
 *  so neither list can starve the other, and each says how many it left out. */
function renderTimelinesCol(t: Tracker): void {
  const el = document.getElementById('detail-timelines');
  if (!el) return;
  const evs = lastResp?.events ?? [];
  // Newest first, so a cap keeps the most recent — what you came to see.
  const groups = evs.filter(e => e.kind === 'group_change').reverse();
  const conns = evs.filter(e => isConnectionKind(e.kind)).reverse();
  const [gShow, cShow] = fairShare([groups.length, conns.length], TIMELINE_ROWS);

  const groupRows = groups.slice(0, gShow).map(e => {
    const dir = groupDirection(t, e);
    const icon = dir === 'promotion' ? '<span style="color:var(--green)">▲</span>'
      : dir === 'demotion' ? '<span style="color:var(--red)">▼</span>' : '•';
    return eventRow(icon, esc(e.detail.replace('→', ' → ')), e.at);
  }).join('');

  const connRows = conns.slice(0, cShow).map(e => {
    const c = connectionEventText(e.kind, e.detail);
    const icon = c.up ? '<span style="color:var(--green)">▲</span>' : '<span style="color:var(--red)">▼</span>';
    return eventRow(icon, esc(c.text), e.at);
  }).join('');

  el.innerHTML = `
    <div class="exp-section-title" title="Recorded promotions and demotions within the selected range">Group timeline</div>
    ${groupRows ? `<div class="detail-events">${groupRows}</div>`
      : '<div class="detail-empty">No group changes in this range</div>'}
    ${moreLine(groups.length - gShow)}
    <div class="exp-section-title" style="margin-top:14px"
      title="Recorded outages and recoveries within the selected range — whether Yata could reach the tracker, not how the account is doing">Connection timeline</div>
    ${connRows ? `<div class="detail-events">${connRows}</div>`
      // Recorded only on a CHANGE of state (internal/api/stats.go), so nothing
      // here is the good outcome, not missing data — say that rather than
      // nudging for a longer range the way the group timeline does.
      : '<div class="detail-empty">No connection changes in this range — nothing went down or came back.</div>'}
    ${moreLine(conns.length - cShow)}`;
}

/** "+ N more" footer for a capped timeline, pointing at where the rest can be
 *  seen — History draws every event in the range as a chart marker. */
function moreLine(hidden: number): string {
  if (hidden <= 0) return '';
  return `<div class="detail-empty" style="margin-top:6px">+ ${hidden} earlier — all of them are marked on the History chart.</div>`;
}

/** One timeline row — shared by the group and connection timelines so the two
 *  read as the same kind of record rather than two different widgets. */
function eventRow(icon: string, detailHtml: string, at: number): string {
  const when = fmtDay(new Date(at * 1000));
  return `<div class="detail-event">${icon}
    <span class="detail-event-detail">${detailHtml}</span>
    <span class="detail-event-when">${esc(when)}</span>
  </div>`;
}

/**
 * Split `budget` rows between lists that want `wants[i]` each, so no list can
 * starve another. Everyone gets an equal share; whatever a short list doesn't
 * need is redistributed to the ones that still want more, repeatedly.
 *
 *   [10, 10] of 12 → [6, 6]   — not [12, 0]
 *   [2, 200] of 12 → [2, 10]  — the short list doesn't waste its share
 *   [0, 200] of 12 → [0, 12]
 *
 * Odd rows left at the end go to the earlier list, which keeps the result
 * deterministic; with two lists that's at most a one-row difference.
 */
function fairShare(wants: number[], budget: number): number[] {
  const out = wants.map(() => 0);
  let left = budget;
  let active = wants.map((_, i) => i).filter(i => wants[i] > 0);
  while (left > 0 && active.length) {
    const share = Math.floor(left / active.length);
    if (share === 0) break; // fewer rows left than lists — handed out one each below
    let used = 0;
    for (const i of active) {
      const take = Math.min(share, wants[i] - out[i]);
      out[i] += take;
      used += take;
    }
    left -= used;
    active = active.filter(i => out[i] < wants[i]);
  }
  for (const i of active) {
    if (left <= 0) break;
    out[i]++;
    left--;
  }
  return out;
}

/** Promotion or demotion, by the two groups' positions in the def order. */
function groupDirection(t: Tracker, e: HistoryEvent): 'promotion' | 'demotion' | 'neutral' {
  const parts = e.detail.split('→').map(s => s.trim());
  if (parts.length !== 2 || !t.def_key) return 'neutral';
  const groups = groupDefs[t.def_key] ?? [];
  const oldIdx = groups.findIndex(g => g.name.toLowerCase() === parts[0].toLowerCase());
  const newIdx = groups.findIndex(g => g.name.toLowerCase() === parts[1].toLowerCase());
  if (oldIdx < 0 || newIdx < 0 || oldIdx === newIdx) return 'neutral';
  return newIdx > oldIdx ? 'promotion' : 'demotion';
}

// ── Charts ──────────────────────────────────────────────────────────────────

function drawCharts(): void {
  const t = current();
  if (!t) return;
  for (const m of chartMetrics(t)) {
    const el = document.getElementById(`dchart-${m}`);
    if (!el) continue;
    if (m === RANK_TIME && lastResp) {
      el.innerHTML = rankTimeHtml(t, (lastResp.ranks ?? []).filter(r => r.tracker_id === t.id));
      continue;
    }
    const isRate = m in RATE_OF;
    const field = RATE_OF[m] ?? m;
    const s = lastResp?.series.find(x => x.tracker_id === t.id && x.field === field);
    const points = !s || !isRate ? s?.points ?? [] : rollingRate(s.points, rateWindow());
    // One point draws as a dot.
    if (!lastResp || !s || !points.length) {
      el.innerHTML = `<div class="detail-empty" style="padding:24px 10px;text-align:center">${lastResp ? (isRate && s ? 'Not enough history yet' : 'No history yet') : seriesState.failed ? 'Couldn’t load the history' : 'Loading…'}</div>`;
      continue;
    }
    const unit = s.unit ?? metricUnit(field);
    const refLines = isRate ? [] : targetRefLinesFor(t, m, groupDefs);
    // Clamp the window to the data (mirrors History's effectiveWindow).
    let to = lastResp.range.to;
    const from = Math.max(lastResp.range.from, points[0][0]);
    const series: ChartSeries[] = [{
      id: t.id, label: metricLabel(field) + (isRate ? ' per day' : ''), color: '--accent', unit, points,
      // Uptime's missing days are days nobody measured — break, don't join.
      ...(unit === 'percent' ? { gapSec: 1.5 * 86400 } : {}),
    }];
    // Projecting a bounded metric walks the tail straight off the scale, and
    // "your uptime will be 140% next month" is not a forecast worth drawing.
    // Nor does carrying a rate on say where the stat itself is heading.
    if (projection && unit !== 'percent' && !isRate) {
      // Continue the line at its recent rate (backend's stable rate if present,
      // else the charted slope). Extend the window ~25% (1–90 days).
      const [lt, lv] = s.points[s.points.length - 1];
      const rate = statsCache[t.id]?.rates?.[m] ?? recentRatePerDay(s.points) ?? 0;
      to = to + Math.min(Math.max((to - from) * 0.25, 86400), 90 * 86400);
      const projEnd = lv + rate * ((to - lt) / 86400);
      // Turn the tail green where it rises to meet a target the current value is
      // still below — "on this trajectory you reach it".
      const crosses = refLines.some(r => lv < r.value && projEnd >= r.value);
      series.push({
        id: `${t.id}:proj`, label: metricLabel(m), unit, ghost: true,
        color: crosses ? '--green' : '--accent', points: [[lt, lv], [to, projEnd]],
      });
    }
    renderChart(el as HTMLElement, {
      series, from, to, height: 130, pins: [],
      refLines, integerTicks: unit === 'count', tooltip: true,
      // Uptime already shows an outage as its dip.
      bands: unit === 'percent' ? [] : outageBands(lastResp.outages, t.id, lastResp.range.to),
    });
  }
}

/** A rank's time: at least it where history begins during it (+), at most it
 *  where a change Yata missed falls inside it (up to), neither where it is both.
 *  At least part of a day is said in hours, as "under a day+" would say nothing. */
function rankLen(sec: number, atLeast: boolean, atMost: boolean): string {
  if (atLeast && !atMost && sec < 86400) return sec < 3600 ? `${Math.max(1, Math.floor(sec / 60))}m+` : `${Math.floor(sec / 3600)}h+`;
  const len = sec < 86400 ? 'under a day' : fmtEtaDays(sec / 86400);
  if (atLeast && atMost) return `about ${len}`;
  if (atMost) return sec < 86400 ? len : `up to ${len}`;
  return atLeast ? `${len}+` : len;
}

/** How long the account has held each rank, all its time in one added up. Every
 *  recorded change counts, whatever range the other charts show. */
function rankTimeHtml(t: Tracker, stints: RankStint[]): string {
  if (!stints.length) return '<div class="detail-empty" style="padding:24px 10px;text-align:center">No rank recorded yet</div>';
  const ranks = new Map<string, { sec: number; atLeast: boolean; atMost: boolean; when: string[] }>();
  const held = stints[stints.length - 1];
  for (const s of stints) {
    const r = ranks.get(s.rank) ?? { sec: 0, atLeast: false, atMost: false, when: [] };
    const from = fmtDay(new Date(s.from * 1000));
    r.sec += s.to - s.from;
    r.atLeast ||= s.at_least;
    r.atMost ||= !!s.at_most;
    r.when.push((s === held ? `since ${from}` : `${from} to ${fmtDay(new Date(s.to * 1000))}`)
      + (s.at_least ? ', where your history begins' : '')
      + (s.at_most ? ', with a change of rank Yata didn’t see' : ''));
    ranks.set(s.rank, r);
  }
  const longest = Math.max(...[...ranks.values()].map(r => r.sec));
  return `<div class="rank-time">${[...ranks].map(([name, r]) => {
    const color = safeColor(findGroupDef(groupDefs, t.def_key ?? '', name)?.style.color) || 'var(--accent)';
    const len = rankLen(r.sec, r.atLeast, r.atMost);
    return `<div class="rank-time-row${name === held.rank ? ' is-held' : ''}" title="${esc(`${name}: ${r.when.join('; ')}`)}">
      <span class="rank-time-name">${esc(name)}</span>
      <span class="rank-time-bar"><span style="width:${(r.sec / longest * 100).toFixed(1)}%;background:${esc(color)}"></span></span>
      <span class="rank-time-len">${esc(len)}${name === held.rank ? ' so far' : ''}</span>
    </div>`;
  }).join('')}</div>`;
}

// ── Controls ────────────────────────────────────────────────────────────────

function wireControls(t: Tracker): void {
  document.querySelectorAll<HTMLElement>('#view-detail [data-range]').forEach(btn => {
    btn.onclick = () => {
      range = btn.dataset['range'] as HistoryRangeKey;
      localStore.set(RANGE_KEY, range);
      // Not the last range's charts and changes meanwhile: "Loading…".
      seriesState.ask(`${t.id}|${range}`);
      lastResp = seriesState.data;
      render();
      drawCharts();
      void loadData();
    };
  });

  // Changes (per-stat delta chips) toggle — persisted; re-renders the Stats
  // section only (the series data is already loaded).
  const deltasBtn = document.getElementById('detail-deltas-btn');
  if (deltasBtn) deltasBtn.onclick = () => {
    deltas = !deltas;
    localStore.set(DELTAS_KEY, deltas ? '1' : '0');
    deltasBtn.classList.toggle('active', deltas);
    renderStats(t);
  };

  // Projection toggle — persisted; redraws the charts (no refetch needed).
  const projBtn = document.getElementById('detail-projection-btn');
  if (projBtn) projBtn.onclick = () => {
    projection = !projection;
    localStore.set(PROJECTION_KEY, projection ? '1' : '0');
    projBtn.classList.toggle('active', projection);
    drawCharts();
  };

  // Charts menu — checkbox picks persist per tracker.
  const menuBtn = document.getElementById('detail-metrics-btn');
  const menu = document.getElementById('detail-metrics-menu');
  if (menuBtn && menu) {
    menuBtn.onclick = (e) => {
      e.stopPropagation();
      // `hidden`, not a display style: History's own click-away handler sets it
      // on every .history-menu, and no display style shows a hidden element.
      menu.hidden = !menu.hidden;
    };
    menu.onclick = (e) => e.stopPropagation();
    if (!menuCloserWired) {
      menuCloserWired = true;
      document.addEventListener('click', () => {
        const m = document.getElementById('detail-metrics-menu');
        if (m) m.hidden = true;
      });
      // Escape closes it too — matches the pattern other popovers/dropdowns
      // use (main.ts's global handler, targetsPopover.ts's own listener).
      document.addEventListener('keydown', (e) => {
        if (e.key !== 'Escape') return;
        const m = document.getElementById('detail-metrics-menu');
        if (m) m.hidden = true;
      });
    }
    menu.querySelectorAll<HTMLInputElement>('input[data-metric]').forEach(cb => {
      cb.onchange = () => {
        const picked = [...menu.querySelectorAll<HTMLInputElement>('input[data-metric]:checked')]
          .map(x => x.dataset['metric']!);
        if (!picked.length) { cb.checked = true; return; } // keep at least one
        saveMetrics(t.id, picked);
        render();
        void loadData();
      };
    });
  }

  // Mini-chart → History, pre-filtered to this tracker + metric (through the
  // History module's own seam — its UI state lives in module memory, so
  // writing localStorage directly would be ignored once it's loaded).
  document.querySelectorAll<HTMLElement>('#view-detail .detail-chart-open').forEach(btn => {
    btn.onclick = () => {
      void import('./history').then(h => {
        h.presetHistory(btn.dataset['metric']!, [t.id], btn.dataset['mode'] as 'value' | 'rate');
        trackerId = null;
        const root = document.getElementById('view-detail');
        if (root) { root.style.display = 'none'; root.innerHTML = ''; }
        (window as unknown as { setView: (v: string) => void }).setView('history');
      });
    };
  });
}
