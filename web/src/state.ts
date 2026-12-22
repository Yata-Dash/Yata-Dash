// state.ts — single source of truth for all mutable app state
import type {
  AppSettings, ColDef, ColPref, HistoryPoint, QUIInstance, ScrapeStatusMap,
  SortDir, StatField, StatsMap, TorrentClient, Tracker, TrackerGroupMap, TrackerStatsResponse,
  ViewMode,
} from './types';
import { localStore } from './utils/storage';

// ── Column definitions ────────────────────────────────────────────────────
// To add a new column: add an entry here, a buildCell case in views/table.ts
// and a sortKey case in utils/sort.ts.
//
// Most columns read from statsCache[id].fields (the merged API+scrape view) —
// which fields a given tracker actually reports varies enormously, so any
// column can legitimately be empty for some trackers. That is not an error
// state and the customizer says so rather than labelling columns by origin:
// the old "extended = from profile scrapes" split stopped being true once
// trackers started exposing these same fields over their APIs.
//
// The last three read tracker/scrape metadata rather than a stat field.
export const COL_DEFS: ColDef[] = [
  { key: 'name',          label: 'Tracker',       sortable: true,  always: true,  center: false, defaultVisible: true,  minWidth: 180 },
  { key: 'username',      label: 'User / Group',  sortable: true,  always: true,  center: false, defaultVisible: true,  minWidth: 130 },
  { key: 'uploaded',      label: 'Uploaded',      sortable: true,  always: false, center: false, defaultVisible: true,  minWidth:  90 },
  { key: 'downloaded',    label: 'Downloaded',    sortable: true,  always: false, center: false, defaultVisible: true,  minWidth:  90 },
  { key: 'ratio',         label: 'Ratio',         sortable: true,  always: false, center: false, defaultVisible: true,  minWidth:  70 },
  { key: 'buffer',        label: 'Buffer',        sortable: true,  always: false, center: false, defaultVisible: true,  minWidth:  90 },
  { key: 'seed_size',     label: 'Seed Size',     sortable: true,  always: false, center: true,  defaultVisible: true,  minWidth:  90 },
  { key: 'avg_seed_time', label: 'Avg Seed Time', sortable: true,  always: false, center: true,  defaultVisible: true,  minWidth: 130 },
  { key: 'total_seedtime', label: 'Total Seed Time', sortable: true, always: false, center: true, defaultVisible: false, minWidth: 130 },
  { key: 'seeding',       label: 'Seeding',       sortable: true,  always: false, center: true,  defaultVisible: true,  minWidth:  70 },
  { key: 'leeching',      label: 'Leeching',      sortable: true,  always: false, center: true,  defaultVisible: true,  minWidth:  75 },
  { key: 'hit_and_runs',  label: 'H&Rs',          sortable: true,  always: false, center: true,  defaultVisible: true,  minWidth:  60 },
  { key: 'account_age',   label: 'Account Age',   sortable: true,  always: false, center: false, defaultVisible: true,  minWidth: 100 },
  { key: 'bonus_points',    label: 'Bonus Points',    sortable: true, always: false, center: true, defaultVisible: false, minWidth:  95 },
  { key: 'snatched',        label: 'Snatched',        sortable: true, always: false, center: true, defaultVisible: false, minWidth:  80 },
  { key: 'upload_snatches', label: 'Upload Snatches', sortable: true, always: false, center: true, defaultVisible: false, minWidth: 110 },
  { key: 'real_ratio',    label: 'Real Ratio',    sortable: true,  always: false, center: true,  defaultVisible: false, minWidth:  80 },
  // Pre-freeleech transfer — the true numbers behind Real Ratio.
  { key: 'real_uploaded',   label: 'Real Uploaded',   sortable: true, always: false, center: false, defaultVisible: false, minWidth: 105 },
  { key: 'real_downloaded', label: 'Real Downloaded', sortable: true, always: false, center: false, defaultVisible: false, minWidth: 115 },
  { key: 'fl_tokens',     label: 'FL Tokens',     sortable: true,  always: false, center: true,  defaultVisible: false, minWidth:  80 },
  { key: 'invites',       label: 'Invites',       sortable: true,  always: false, center: true,  defaultVisible: false, minWidth:  70 },
  { key: 'warnings',      label: 'Warnings',      sortable: true,  always: false, center: true,  defaultVisible: true,  minWidth:  75 },
  { key: 'total_uploads', label: 'Uploads',       sortable: true,  always: false, center: true,  defaultVisible: false, minWidth:  75 },
  { key: 'adoptions',     label: 'Adoptions',     sortable: true,  always: false, center: true,  defaultVisible: false, minWidth:  85 },
  { key: 'reqs_filled',   label: 'Reqs Filled',   sortable: true,  always: false, center: true,  defaultVisible: false, minWidth:  90 },
  { key: 'forum_posts',   label: 'Forum Posts',   sortable: true,  always: false, center: true,  defaultVisible: false, minWidth:  95 },
  { key: 'scrape_health', label: 'Scrape',        sortable: true,  always: false, center: true,  defaultVisible: false, minWidth:  80 },
  { key: 'last_api_update', label: 'Last API Update', sortable: true, always: false, center: true, defaultVisible: false, minWidth: 125 },
  { key: 'last_scrape',     label: 'Last Scrape',     sortable: true, always: false, center: true, defaultVisible: false, minWidth: 105 },
];

// ── Runtime state ─────────────────────────────────────────────────────────

export let trackers: Tracker[] = [];
/** ONE unified stats cache — merged API+scrape fields per tracker. */
export let statsCache: StatsMap = {};
export let historyData: HistoryPoint[] = [];
export let appSettings: AppSettings = {
  theme: '', tracker_name_mode: '', group_name_style: '', username_style: '',
  private_mode: false, show_favicons: false, show_stat_sources: false,
  show_pathway_etas: true, show_trend_estimates: true, show_target_etas: true,
  show_rate_hovers: true, show_unread_mail: true, show_unread_notifications: true,
  show_tracker_rules: true, show_filter_bar: true, highlight_hnr: true, hnr_highlight_days: 7, login_reset_on_link_click: false,
  update_check_auto: false, trust_proxy_headers: false, duration_format: 'ym',
  pathway_favorites: [], pathway_not_interested: [], pathways_include_disabled: false,
  api_only_mode: false,
  scrape_interval_minutes: 120, max_scrapes_per_day: 0, auto_interval: false,
  refresh_interval_minutes: 30, qui_refresh_seconds: 10,
  torrent_clients: [], qui_seedsize_mode: 'off',
  backup_enabled: false, backup_frequency: 'weekly', backup_keep: 5,
  prowlarr_url: '', prowlarr_api_key: '', jackett_url: '', jackett_admin_password: '',
};
export let groupDefs: TrackerGroupMap = {};
/** The instances of each qui, by its client id. */
export const quiInstances = new Map<string, QUIInstance[]>();
/** Counts the changes to the torrent clients, so settings asked for before one
 *  can be told. */
export let clientChanges = 0;
export let scrapeStatus: ScrapeStatusMap = {};

export let currentView: ViewMode = (localStore.get('u3d-view') as ViewMode) || 'grid';
const isDashboard = (v: string | null): v is 'grid' | 'table' => v === 'grid' || v === 'table';
/** Where Dashboard goes: Grid or Detail, whichever was up last. */
export let dashboardView: 'grid' | 'table' =
  [localStore.get('u3d-dashboard'), currentView].find(isDashboard) ?? 'grid';
export let expandedRows = new Set<string>();
// Detail-table sort persists across reloads (same treatment as the view mode).
export let sortCol = localStore.get('u3d-sort-col') ?? '';
export let sortDir: SortDir = (localStore.get('u3d-sort-dir') as SortDir) || 'asc';

// Setters (keeps mutation explicit and searchable)
export function setTrackers(v: Tracker[]) { trackers = v; }
export function setStatsCacheEntry(id: string, v: TrackerStatsResponse) { statsCache[id] = v; }
export function setHistoryData(v: HistoryPoint[]) { historyData = v; }
export function setAppSettings(v: AppSettings) { appSettings = v; }
export function setGroupDefs(v: TrackerGroupMap) { groupDefs = v; }
/** Settings that arrive after a change to the torrent clients, but were asked
 *  for before it, don't bring the old ones back. */
export function setAppSettingsAsOf(changes: number, v: AppSettings) {
  appSettings = changes === clientChanges ? v : { ...v, torrent_clients: appSettings.torrent_clients };
}
export function setTorrentClients(v: TorrentClient[]) { clientChanges++; appSettings.torrent_clients = v; }
export function setScrapeStatus(v: ScrapeStatusMap) { scrapeStatus = v; }
/** The view on screen; a reload without an address opens it again. */
export function setCurrentView(v: ViewMode) {
  currentView = v;
  localStore.set('u3d-view', v);
  if (isDashboard(v)) { dashboardView = v; localStore.set('u3d-dashboard', v); }
}
export function toggleExpanded(id: string) {
  if (expandedRows.has(id)) expandedRows.delete(id); else expandedRows.add(id);
}
export function setSortCol(col: string) { sortCol = col; localStore.set('u3d-sort-col', col); }
export function setSortDir(d: SortDir) { sortDir = d; localStore.set('u3d-sort-dir', d); }

// ── Merged-field accessors ────────────────────────────────────────────────
// STALE DATA RULE: these read fields regardless of resp.ok — when a tracker
// is down or rate-limited, the backend keeps returning the last stored
// fields, and the UI must keep rendering them. Never gate on resp.ok here.

/** Full StatField (value + source + updated_at) for a tracker field. */
export function fieldOf(resp: TrackerStatsResponse | undefined, key: string): StatField | undefined {
  return resp?.fields?.[key];
}

/** Raw value of a merged field, or undefined. */
export function valOf(resp: TrackerStatsResponse | undefined, key: string): unknown {
  const f = resp?.fields?.[key];
  return f === undefined ? undefined : f.value;
}

/** String form of a merged field; '' when missing/empty. */
export function strOf(resp: TrackerStatsResponse | undefined, key: string): string {
  const v = valOf(resp, key);
  return v == null ? '' : String(v);
}

/** Numeric form of a merged field (commas stripped); null when missing/NaN. */
export function numOf(resp: TrackerStatsResponse | undefined, key: string): number | null {
  const v = valOf(resp, key);
  if (v == null || v === '') return null;
  const n = parseFloat(String(v).replace(/,/g, ''));
  return isNaN(n) ? null : n;
}

// ── Column preferences ────────────────────────────────────────────────────

function defaultColPrefs(): ColPref[] {
  return COL_DEFS.map(d => ({ key: d.key, visible: d.defaultVisible }));
}

export function loadColPrefs(): ColPref[] {
  try {
    const saved = JSON.parse(localStore.get('u3d-cols') || 'null') as ColPref[] | null;
    if (!saved) return defaultColPrefs();
    const savedKeys = saved.map(c => c.key);
    const merged = saved.filter(c => COL_DEFS.some(d => d.key === c.key));
    COL_DEFS.forEach(d => {
      if (!savedKeys.includes(d.key)) merged.push({ key: d.key, visible: d.defaultVisible });
    });
    return merged;
  } catch { return defaultColPrefs(); }
}

export function saveColPrefs(prefs: ColPref[]) {
  localStore.set('u3d-cols', JSON.stringify(prefs));
}

export function getVisibleCols(prefs: ColPref[]): ColDef[] {
  return prefs
    .filter(c => c.visible)
    .map(c => COL_DEFS.find(d => d.key === c.key))
    .filter(Boolean) as ColDef[];
}

export function resetColPrefs(): ColPref[] {
  const prefs = defaultColPrefs();
  saveColPrefs(prefs);
  return prefs;
}

// ── Tracker display order (local — backend has no reorder endpoint) ───────

const ORDER_KEY = 'u3d-order';

/** Apply the locally saved drag-reorder order to a tracker list. */
export function applySavedOrder(list: Tracker[]): Tracker[] {
  try {
    const order = JSON.parse(localStore.get(ORDER_KEY) || 'null') as string[] | null;
    if (!order) return list;
    const pos = new Map(order.map((id, i) => [id, i]));
    return [...list].sort((a, b) =>
      (pos.get(a.id) ?? Number.MAX_SAFE_INTEGER) - (pos.get(b.id) ?? Number.MAX_SAFE_INTEGER));
  } catch { return list; }
}

export function saveOrder(ids: string[]) {
  localStore.set(ORDER_KEY, JSON.stringify(ids));
}

/**
 * Move `srcId` to `dstId`'s position, returning the reordered list.
 *
 * Two things this has to get right, both of which the previous in-place splice
 * got wrong:
 *
 *  1. The destination index is resolved AFTER the source is removed. Taking it
 *     from the original array meant that dragging a card FORWARD landed it one
 *     slot past the drop target (removing the source shifts everything after it
 *     left), while dragging BACKWARD worked — so the same gesture behaved
 *     differently depending on which way you went, and neighbouring cards
 *     appeared to shuffle on their own.
 *
 *  2. Direction decides before-or-after. Always inserting before the target
 *     makes the last position unreachable — drop onto the final card and you
 *     land second-to-last, forever. Dragging forward inserts AFTER the target
 *     (you pushed past it), backward inserts BEFORE it. Every position is then
 *     reachable and the card always ends up where it was dropped.
 *
 * Positions are resolved by ID relative to the target rather than by raw index,
 * which is also what makes DISABLED trackers harmless: they sit in this array
 * but not in the grid, so index arithmetic across them silently misplaced the
 * card by however many hidden entries lay between the two.
 */
export function reorderTrackers(list: Tracker[], srcId: string, dstId: string): Tracker[] {
  const from = list.findIndex(t => t.id === srcId);
  const to = list.findIndex(t => t.id === dstId);
  if (from === -1 || to === -1 || from === to) return list;
  const out = [...list];
  const [moved] = out.splice(from, 1);
  const target = out.findIndex(t => t.id === dstId);
  out.splice(from < to ? target + 1 : target, 0, moved);
  return out;
}
