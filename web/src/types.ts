// types.ts — all shared TypeScript interfaces
// To add a new field to a tracker or stat: update the interface here first.

// ── Trackers ──────────────────────────────────────────────────────────────

/** TrackerView — the safe public representation returned by GET /api/trackers */
export interface Tracker {
  id: string;
  name: string;
  abbr: string;        // from def registry; "" for manual trackers
  def_key: string;     // trackerdef registry key e.g. "fearnopeer"; "" for manual
  url: string;
  type: string;        // "unit3d" | "gazelle_antneb" | "custom" | "test" | ...
  type_label?: string; // its type's name ("UNIT3D"), for the dashboard's filters
  enabled: boolean;
  has_key: boolean;
  api_key_masked: string;  // "••••••••" or ""
  has_session: boolean;
  username: string;
  /** Canonical field -> target value, e.g. {"uploaded": "10 TiB", "ratio": "1.05"} */
  targets: Record<string, string>;
  target_group: string;    // group name whose requirements are used as targets; "" = manual
  /** Field key -> optional "reach it by" date (YYYY-MM-DD) — goal pacing.
   *  Account age ("days") never has one. Absent/empty entry = no deadline. */
  target_deadlines?: Record<string, string>;
  /** User-entered account creation date (YYYY-MM-DD); fallback when the
   *  tracker reports none. "" = unset. */
  join_date?: string;
  /** Stat values typed in by the user (canonical field -> display value).
   *  The whole stats picture for a "manual" type tracker; a gap-filler of
   *  last resort on any other. */
  manual_stats?: Record<string, string>;
  /** Per-tracker user override; 0 = unset (use global). */
  min_scrape_interval_minutes: number;
  /** Per-tracker daily cap; 0 = unset. */
  max_scrapes_per_day: number;
  /** Derive the per-tracker interval from max_scrapes_per_day. */
  auto_interval: boolean;
  /** Per-tracker API-only (no profile scraping for this tracker). */
  api_only: boolean;
  /** Def operator's requested minimum interval / daily cap (0 = none). */
  tracker_min_interval: number;
  tracker_max_per_day: number;
  mock_scenario?: string;
  /** False when the type architecturally cannot scrape OR the operator forbids it. */
  supports_html_scrape: boolean;
  /** The tracker's type has no API (scrape-only, manual, undefined); never
   *  set for a retired tracker, whose last data did come from one. */
  no_api?: boolean;
  /** True when the tracker def itself disables scraping (operator request). */
  scrape_disabled_by_tracker: boolean;
  /** Scraping is off because the tracker's staff haven't approved it. */
  scrape_not_approved?: boolean;
  api_key_hint?: string;
  /** Direct link to the user's profile page ("" / absent when unknown). */
  profile_url?: string;
  /** A second rank shown beside the group, from the def (absent = none). */
  second_rank?: SecondRank;
  /** Extra config fields this tracker's type needs (e.g. gazelle: ["username"]). */
  required_fields?: string[];
  /** What this tracker can report, resolved from its def (absent for a
   *  tracker with no definition). */
  capabilities?: TrackerCapabilities;
  /** Tracker's account-wide required ratio (0/absent = unknown). */
  min_ratio?: number;
  /** Tracker's minimum per-torrent seed time in days (0/absent = unknown).
   *  Display-only reference from the def — no calculations. */
  min_seed_days?: number;
  min_seed_hours?: number;
  /** Category-specific seed times, used instead of min_seed_days when set. */
  min_seed_days_episode?: number;
  min_seed_days_season?: number;
  /** Fine print for variable seed-time formulas, grace periods, or H&R rules. */
  /** Tracker's inactivity policy in days (0/absent = none known). */
  max_login_gap_days?: number;
  /** The rank from which that policy stops applying (a perk); absent = no
   *  exemption declared. Whether this account is exempt is the login_immune
   *  stat field. */
  login_immune_from_group?: string;
  /** The user's own recorded login (RFC3339 UTC); "" = never recorded. */
  last_login_at?: string;
  rule_note?: string;
  /** Def staff-approval status: approved | informal | pending | unknown.
   *  Manual trackers report "unknown"; the UI warns unless "approved". */
  def_approval?: string;
  def_approval_note?: string; // informal-OK note, shown in the tooltip
  /** True when this already-added tracker's host is now on the opt-out list:
   *  its operator has asked not to be supported, so Yata has STOPPED all API
   *  + scrape traffic to it and shows nothing of it. Only its bare row in
   *  Settings → Trackers is left, so id, name and opted_out_note (the public
   *  note, if any) are all that is set. */
  opted_out?: boolean;
  opted_out_note?: string;
  /** The tracker has SHUT DOWN. Nothing is fetched or scraped, but everything
   *  already collected stays visible — only new data has stopped. Distinct
   *  from opted_out: nobody asked Yata to stop, there is nothing left to ask.
   *  It counts as disabled (isOff in utils/filters.ts). */
  retired?: boolean;
  retired_date?: string;
  retired_note?: string;
}

/** Sentinel value meaning "credential unchanged" in PUT/POST payloads. */
export const MASKED_KEY = '••••••••';

/** Type key for a tracker with no definition whose software hasn't been
 *  identified yet. It fetches and scrapes nothing until a real type is set —
 *  see defs/types/unknown.json. */
export const UNKNOWN_TYPE = 'unknown';

/** Type key for a tracker Yata deliberately never contacts — its stats are
 *  typed in by hand. Unlike UNKNOWN_TYPE, which also fetches nothing, this is
 *  a choice rather than a gap waiting to be filled.
 *  See defs/types/manual.json. */
export const MANUAL_TYPE = 'manual';

/** Whether a tracker authenticates with an API key at all.
 *
 *  False for the two types that never make a request: demo trackers serve
 *  fixture data, and manual trackers are never contacted. Both would otherwise
 *  be met with "No API key configured — Configure", sending the user to hunt
 *  for a token that has nothing to authenticate against. Lives here, beside
 *  the type constants, because three separate views ask the same question. */
export function usesAPIKey(t: { type?: string }): boolean {
  return t.type !== 'test' && t.type !== MANUAL_TYPE;
}

/** Create/update payload for POST /api/trackers and PUT /api/trackers/{id}. */
export interface TrackerPayload {
  name?: string;
  url?: string;
  type?: string;
  api_key?: string;        // MASKED_KEY = unchanged; "" = clear
  session_cookie?: string; // MASKED_KEY = unchanged; "" = clear
  /** Edit only: the address the panel showed. A typed key or cookie is
   *  refused (409) if the tracker has since moved to another origin. */
  expected_url?: string;
  username?: string;
  enabled?: boolean;
  min_scrape_interval_minutes?: number;
  max_scrapes_per_day?: number;
  auto_interval?: boolean;
  api_only?: boolean;
  targets?: Record<string, string>;
  target_group?: string;
  target_deadlines?: Record<string, string>;
  join_date?: string;
  manual_stats?: Record<string, string>;
  mock_scenario?: string;
}

// ── Unified stats ─────────────────────────────────────────────────────────

export type StatSource = 'api' | 'scrape' | 'manual' | 'qui';

/** One merged stat value with provenance. */
export interface StatField {
  value: unknown;
  source: StatSource;
  updated_at: number; // unix seconds
}

/**
 * Per-tracker entry of GET /api/stats. STALE DATA RULE: when ok=false the
 * backend still returns the last stored fields — render them like fresh data
 * plus an offline indicator. Never blank previously displayed stats.
 */
export interface TrackerStatsResponse {
  tracker_id: string;
  ok: boolean;
  error?: string;
  error_kind?: string; // disabled | no_key | timeout | connection_error | http_NNN | parse_error | api_error
  fields: Record<string, StatField>;
  fetched_at: number;  // unix seconds — when this refresh RAN, success or not
  // When the API last actually returned data (0/absent = never). Diverges from
  // fetched_at whenever the API is failing while the tracker is still polled.
  api_updated_at?: number;
  /** True when Yata never contacted this tracker — the values are typed in.
   *  The card/table label their freshness as entered, not fetched. */
  manual_entry?: boolean;
  rates?: Record<string, number>; // per-day growth (uploaded/downloaded/seed_size in GiB/day, bonus_points raw/day); omitted when flat
}

export type StatsMap = Record<string, TrackerStatsResponse>;

// ── Tracker connectivity test (POST /api/trackers/{id}/test) ───────────────

/** Outcome of one connectivity check (API or scrape). */
export interface CheckResult {
  /** blocked = a scrape now would exceed the rate limits (nothing was sent). */
  status: 'ok' | 'fail' | 'not_configured' | 'not_applicable' | 'blocked' | string;
  /** Error kind (on fail) or reason (not_configured / not_applicable). */
  detail?: string;
  /** Number of fields returned on success. */
  fields?: number;
  /** When this outcome was recorded (unix seconds) and by what — a Test or
   *  an ordinary refresh. Absent on a static state (N/A, not set up) and on
   *  a live test's own response. */
  at?: number;
  source?: 'test' | 'refresh' | string;
}

/** Combined API + scrape test for one tracker. */
export interface TrackerTestResult {
  api: CheckResult;
  scrape: CheckResult;
  tested_at: number; // unix seconds
}

export type TestStatusMap = Record<string, TrackerTestResult>;

/** Optional body for POST /api/trackers/{id}/test — test the CURRENT edit-
 *  panel form values instead of only what's saved. Same pointer + masked-
 *  sentinel semantics as TrackerPayload: absent field = use the stored
 *  value; MASKED_KEY = unchanged; anything else (including "") = the value
 *  to test with. Never persisted. */
export interface TrackerTestOverrides {
  api_key?: string;
  session_cookie?: string;
  username?: string;
  url?: string;
}

// ── Scrape status ─────────────────────────────────────────────────────────

export interface ScrapeStatus {
  allowed: boolean;
  reason?: 'retired' | 'not_approved' | 'api_only' | 'no_scrape_support' | 'scrape_disabled' | 'no_username' | 'no_cookie' | 'ledger_error' | 'daily_limit' | 'cooldown';
  next_allowed_at?: number;          // unix sec, set for "cooldown"
  effective_interval_minutes: number;
  effective_max_per_day: number;     // 0 = unlimited
  scrapes_today: number;
  last_scrape_at?: number;           // unix sec, 0/absent = never
  tracker_min_interval?: number;     // operator request, for UI explanation
  supports_html_scrape: boolean;
  // Scrape health — absent while the latest attempt succeeded.
  last_error_kind?: string;          // latest attempt's scrape error kind
  last_error_at?: number;            // unix sec
  consecutive_failures?: number;     // failures since the last success
  cookie_expired?: boolean;          // latest failures look like a dead session cookie
  // Connection health — could Yata REACH the tracker (API or scrape), rather
  // than whether the stats it returned look good. Oldest→newest, one entry
  // per UTC day over the last week: 0..1 = fraction of that day's contacts
  // that succeeded, -1 = nothing attempted (never render -1 as an outage).
  uptime?: number[];
  unreachable?: boolean;             // most recent day with contact failed outright
  last_down_kind?: string;           // failure kind behind `unreachable`
  // api_down: every API call on the last day it was tried failed, but the
  // scrape fallback still got through. The tracker isn't dark — half of how
  // Yata reaches it is broken and its stats are running on the fallback.
  api_down?: boolean;
  api_down_kind?: string;
}

export type ScrapeStatusMap = Record<string, ScrapeStatus>;

/** Body of a 429 response from /api/scrape/{id}. */
export interface ScrapeBlocked {
  error: string;
  policy: ScrapeStatus;
}

// ── History ───────────────────────────────────────────────────────────────

/** Long-format numeric history point. Populated client-side by flattening
 *  GET /api/history/series's per-tracker/field tuple series (see main.ts'
 *  loadHistory) — buildAggSeries/trackerSeries in utils/history.ts still
 *  consume this shape. */
export interface HistoryPoint {
  tracker_id: string;
  recorded_at: number; // unix seconds
  field: string;       // uploaded | downloaded | buffer | seed_size | ratio | seeding | leeching | hit_and_runs | bonus_points | avg_seed_time | total_seedtime
  value: number;       // sizes in GiB, durations in seconds
}

// ── API tokens (for integrations) ─────────────────────────────

export interface ApiTokenInfo {
  id: string;
  name: string;
  prefix: string;       // display hint (yata_xxxxxxxx…) — never the full token
  created_at: number;   // unix seconds
  last_used_at: number; // unix seconds; 0 = never used
  access: string[];     // what it may do: summary | highlights | history | standing | logins
}

/** One tracker/field line from GET /api/history/series. */
export interface HistorySeries {
  tracker_id: string;
  field: string;
  unit: 'GiB' | 'count' | 'ratio' | 'seconds' | 'percent';
  points: [number, number][]; // [unixSec, value], oldest first
}

/**
 * One entry of the `active_events` merged field — the structured promotion list
 * newer UNIT3D installs return, covering both global states (site-wide
 * freeleech) and rows from the tracker's events table (upload contests).
 *
 * The backend normalises it (internal/fetch/fetch.go, normalizeActiveEvents):
 * timestamps arrive as unix seconds and null fields are dropped, so every
 * optional key here is genuinely absent rather than null. Extra keys a tracker
 * adds are passed through untouched, hence the index signature — read them
 * defensively, this shape is the tracker's, not Yata's.
 */
export interface ActiveEvent {
  type?: string;
  name?: string;
  /** The other spelling of `name` in the wild (PeerGarden/traxary use it). */
  title?: string;
  /** Display label derived server-side (internal/fetch's eventName): the
   *  event's own name, prefixed by its type where that adds meaning. Prefer it
   *  over name/type, which are the raw fields it was built from. */
  label?: string;
  description?: string;
  icon?: string;         // Font Awesome class, e.g. "fas fa-upload"
  status?: string;       // "live" | "upcoming" | … — only "live" feeds the banner
  url?: string;
  starts_at?: number;    // unix seconds
  ends_at?: number;      // unix seconds
  user_progress?: Record<string, number | string>;
  [key: string]: unknown;
}

/** A point-in-time timeline marker from GET /api/history/series. */
export interface HistoryEvent {
  tracker_id: string;
  at: number;     // unix sec
  kind: string;   // "group_change" | "connection"
  // group_change: "Seeker→PowerPool"
  // connection:   "up" | "down:<errorKind>" — recorded on state CHANGES only
  detail: string;
}

/** A stretch in which Yata couldn't reach a tracker and recorded no history. */
export interface HistoryOutage {
  tracker_id: string;
  from: number;   // unix sec; may be before the range
  to: number;     // the range's end when it is still down
  kind: string;   // the connection event's kind
  reason: string; // the error kind it began with
}

/** A stretch of an account's time in one rank. */
export interface RankStint {
  tracker_id: string;
  rank: string;
  from: number;      // unix sec
  to: number;        // now, for the rank it holds
  at_least: boolean; // it began before the tracker's history does
  at_most?: boolean; // a change of rank Yata didn't see falls inside it
}

export interface HistorySeriesResponse {
  range: { from: number; to: number; granularity: 'fine' | 'daily' };
  series: HistorySeries[];
  events: HistoryEvent[];
  outages: HistoryOutage[];
  ranks?: RankStint[]; // asked for with the field "rank"
}

// ── Settings ──────────────────────────────────────────────────────────────

export type ClientKind = 'qui' | 'qbittorrent' | 'deluge';
/** A torrent client Yata reads (models.TorrentClient). */
export interface TorrentClient {
  id: string;
  kind: ClientKind;
  name: string;
  enabled: boolean;    // read, and counted with the others
  bar: boolean;        // has a bar on the dashboard
  url: string;
  username: string;
  password: string;    // or an API key; masked
  instances: number[]; // of a qui: those that are read
  /** The client this one is read in place of while that can't be: its id, or
   *  `<id>/<instance>` for a qui's. */
  backup_for?: string;
}

export interface AppSettings {
  theme: string;                    // theme id; "" or "default" = Colorful default
  tracker_name_mode: 'name' | 'both' | 'abbr' | string;
  group_name_style: 'plain' | 'styled' | string;
  username_style: 'plain' | 'group' | string;
  private_mode: boolean;            // blur usernames
  show_favicons: boolean;
  show_stat_sources: boolean;       // per-stat api/scrape origin dot
  show_pathway_etas: boolean | null; // pathway time estimates; null = true
  show_trend_estimates: boolean | null; // per-stat 7-day projection chips; null = true
  show_target_etas: boolean | null; // dashboard target time estimates; null = true
  show_rate_hovers: boolean | null; // per-day trend tooltips on stat hover; null = true
  duration_format: 'ym' | 'days' | string; // "" = "ym" (1Y 9M style)
  /** How sizes are labelled: 'reported' ("" = each tracker's own label) or
   *  'binary' (always KiB/MiB/GiB/TiB — a relabel, GB already reads as GiB). */
  size_units?: 'reported' | 'binary' | string;
  api_only_mode: boolean;           // disable all HTML scraping globally
  scrape_interval_minutes: number;  // min 60 — backend enforces
  max_scrapes_per_day: number;      // 0 = unlimited
  auto_interval: boolean;           // derive interval from max_scrapes_per_day
  refresh_interval_minutes: number; // idle API auto-refresh cadence; floor 15 (default 30)
  qui_refresh_seconds: number;      // qui bar refresh cadence; floor 1 (default 10)
  show_unread_mail?: boolean | null;          // null = true — unread envelope icons
  show_unread_notifications?: boolean | null; // null = true — unread bell icons
  show_tracker_rules?: boolean | null;        // null = true — compact rules line on grid cards
  highlight_hnr?: boolean | null;             // null = true — red colouring for a nonzero H&R count
  hnr_highlight_days?: number;                // days a rise in a lifetime H&R count stays highlighted (default 7)
  /** Opening a tracker's link records a login for it. Default FALSE — a click
   *  quietly meaning something is the part people object to. */
  login_reset_on_link_click?: boolean;
  show_goal_pacing?: boolean | null;          // null = true — full pacing line on Detail's Targets section
  show_goal_chips?: boolean | null;           // null = true — compact on-track/behind chip on cards/table
  show_filter_bar?: boolean | null;           // null = true — filter chips above the grid and the table
  hide_login_warning?: boolean;                // opt-out of the "login protection is off" banner (default false = warn)
  update_check_auto?: boolean;                 // opt-in daily update check (default false)
  trust_proxy_headers?: boolean;               // honor X-Forwarded-* behind a reverse proxy (default false)
  /** Hostnames this instance answers to, beyond IP addresses and localhost.
   *  Empty for anyone browsing to an IP or localhost. Applies without a restart. */
  allowed_hosts?: string[];
  pathway_favorites?: string[];                // pathway targets pinned to the top of the picker
  pathway_not_interested?: string[];           // pathway targets pushed to the bottom, excluded from reqs-met
  /** Pinned invite paths — dataset names, start first, destination last.
   *  Names only; the server re-resolves them on every read. */
  pathway_pins?: PathwayPin[];
  pathways_include_disabled?: boolean;         // disabled trackers can start paths (stats always unknown)
  /** Changed through /api/clients, not with the settings. */
  torrent_clients: TorrentClient[];
  /** Fill avg_seed_time in from qui where nothing else has it. */
  qui_seed_time_estimate?: boolean;
  /** Poll qui for per-tracker problem counts that alert rules can use. */
  qui_alerts_enabled?: boolean;
  /** Where qui's per-tracker seeding totals slot into the seed_size merge.
   *  Never beats the tracker's own API in any mode. */
  qui_seedsize_mode: 'off' | 'missing' | 'prefer';
  backup_enabled: boolean;          // automatic config backups (opt-in)
  backup_frequency: 'daily' | 'weekly' | 'monthly' | string;
  backup_keep: number;              // retain last N backups (1–99)
  // Indexer-manager imports — saved server-side on first successful fetch;
  // secrets round-trip as the mask sentinel.
  prowlarr_url: string;
  prowlarr_api_key: string;
  jackett_url: string;
  jackett_admin_password: string;
}

// ── Alerts & notifications (webhooks) ──────────────────────────────────────
export interface NotifyDestination {
  id: string;
  name: string;
  type: 'discord' | 'telegram' | 'gotify' | 'generic' | string;
  url: string;
  token: string;
  chat_id: string;
  enabled: boolean;
}
export interface AlertCondition {
  field: string;
  op: string;
  value: string;
}
export interface AlertRule {
  id: string;
  name: string;
  enabled: boolean;
  tracker_ids: string[];           // trackers included/excluded
  tracker_mode: 'include' | 'exclude' | string;
  tracker_id?: string;             // legacy single-tracker field
  match: 'all' | 'any' | string;
  conditions: AlertCondition[];
  destinations: string[];          // destination ids; empty = all enabled
  cooldown_minutes: number;
}
export interface NotificationConfig {
  destinations: NotifyDestination[];
  rules: AlertRule[];
  digest: DigestConfig;
  /** Left out of a save, the stored one stays. */
  client_down?: ClientDownConfig;
}

/** The notice that a torrent client stopped answering. */
export interface ClientDownConfig {
  enabled: boolean;
  destinations: string[]; // destination ids; empty = all enabled
}

/** PATCH /api/notifications: only what the editor changed. Items are matched
 *  by id; anything not named stays as stored. */
export interface NotificationsPatch {
  upsert_destinations?: NotifyDestination[];
  delete_destinations?: string[];
  upsert_rules?: AlertRule[];
  delete_rules?: string[];
  digest?: Partial<Pick<DigestConfig, 'enabled' | 'weekday' | 'hour' | 'destinations'>>;
  client_down?: Partial<ClientDownConfig>;
}

/** Weekly digest schedule (Settings → Alerts). last_sent_at/last_ready_targets
 *  are server-maintained — round-trip them but never edit; the backend
 *  ignores/overwrites them on save (see internal/api/notifications.go's
 *  putNotifications). */
export interface DigestConfig {
  enabled: boolean;
  weekday: number;          // 0=Sunday … 6=Saturday
  hour: number;             // 0-23 server-local
  destinations: string[];   // destination ids; empty = all enabled
  last_sent_at?: number;          // unix seconds
  last_ready_targets?: string[];  // pathway targets ready at last digest
}

// ── Update check (GET /api/updates, POST /api/updates/check) ────────────────
export interface UpdateComponent {
  current: string;
  latest?: string;          // "" / absent until a check has run
  update_available: boolean;
}
export interface UpdateStatus {
  app: UpdateComponent;
  defs: UpdateComponent;
  pathways: UpdateComponent;
  // The exact build. The version alone can't identify one — the :dev image
  // moves with every merge, so many builds share a version string. Absent when
  // the binary was built without stamping.
  commit?: string;          // short SHA, "-dirty" suffixed if built from uncommitted changes
  build_date?: string;      // RFC 3339, UTC
  checked_at?: number;      // unix seconds; absent = never checked
  error?: string;
  /** The newer releases, newest first; absent when their notes couldn't be read. */
  releases?: { version: string; notes: string }[];
  install: {
    kind: 'docker' | 'source' | 'release';
    os: string;             // Go's name for it: windows, linux, darwin…
    download?: string;      // the newer release's zip for this machine
  };
  /** Newer definitions that can be used without a new Yata. Absent until a check
   *  has found the published file, or failed to use it. */
  definitions?: {
    update_available: boolean;
    published?: number;     // unix seconds
    changes: DefinitionChanges;
    /** The user's trackers whose key or cookie would go to an address it doesn't now. */
    moved_keys?: { tracker: string; address: string }[];
    error?: string;
  };
}
export interface DefinitionChanges {
  trackers?: { name: string; change: 'added' | 'changed' | 'removed' }[];
  types?: string[];
  opt_outs?: string[];
  opted_in?: string[];
  pathways?: boolean;
  // Not changes: left out because the user has their own, needs a newer Yata, or
  // has a definition that only works with these as they are.
  kept?: string[];
  held?: string[];
  needed?: string[];
}
export interface DryRunResult {
  tracker_id: string;
  tracker_name: string;
  matched: boolean;
  detail: string;
}

// ── Config backups ─────────────────────────────────────────────────────────
export interface BackupInfo {
  name: string;
  size: number;
  mod_time: number; // unix seconds
}
export interface BackupsResponse {
  backups: BackupInfo[];
  dir: string;
}

// ── Logs (rolling logger / Logs settings tab) ─────────────────────────────
export interface LogEntry {
  time: number;   // unix milliseconds
  level: 'trace' | 'debug' | 'info' | 'warn' | 'error' | string;
  msg: string;
}
export interface LogsResponse {
  entries: LogEntry[];
  level: string;  // active log level
  file: string;   // log file path on disk
}

// ── Auth (single-user basic auth) ─────────────────────────────────────────
export interface AuthStatus {
  configured: boolean;     // an account exists → login protection is on
  authenticated: boolean;  // the current request has a valid session
  // Everything below is only sent to an authenticated caller.
  username?: string;
  totp_enabled?: boolean;
  /** The password predates the current length floor — nudge, don't force. */
  password_weak?: boolean;
  min_password_len?: number;
  recovery_codes_left?: number;
}

// ── Tracker type detection (POST /api/trackers/{id}/detect) ───────────────

/** One candidate type's outcome, so the user sees what was tried rather than
 *  just "nothing worked". */
export interface DetectAttempt {
  type: string;
  label: string;
  status: string;   // ok | fail | not_configured
  detail?: string;
  fields?: number;
}

export interface DetectTypeResponse {
  detected?: string;   // type key; absent/empty = nothing matched
  label?: string;
  applied: boolean;    // the type was saved to the tracker
  attempts: DetectAttempt[];
  error?: string;
}

// ── Group definition types (from /api/tracker-groups) ─────────────────────

export interface GroupStyle {
  color?: string;
  icon?: string;     // Font Awesome class, e.g. "fas fa-chess-rook"
  sparkle?: boolean; // top-tier groups get a shimmering animation
}

/** A rank held beside the main one, such as a class the member chose: shown
 *  as a second badge, display only (the def's second_rank). */
export interface SecondRank {
  /** The stat that holds it. */
  field: string;
  /** Names it in the badge's hover text ("Class"). */
  label?: string;
  /** Its badge goes before the rank's rather than after. */
  before_rank?: boolean;
  /** Names and styles for reported values; one not listed shows as reported. */
  values?: SecondRankValue[];
  /** The style of a value that values doesn't style. */
  style?: GroupStyle;
}

export interface SecondRankValue {
  /** The value as the tracker reports it, compared ignoring case. */
  match: string;
  name?: string;
  style?: GroupStyle;
}

export interface GroupPerk {
  icon: string;
  label: string; // e.g. "DL Slots: 15" or "Send Invite"
}

export interface GroupRequirements {
  min_uploaded?: string;
  /** The part of the upload that must be real (downloaded by other members),
   *  where bought upload counts toward the total. Tracked as real_uploaded. */
  min_real_uploaded?: string;
  /** Some trackers promote on download volume instead (TBDev family). */
  min_downloaded?: string;
  /** Combined upload + download threshold. */
  min_total_transfer?: string;
  min_ratio?: number;
  min_seedtime?: string;
  /** Seed time of every torrent added together (min_seedtime is the average). */
  min_total_seedtime?: string;
  min_seed_size?: string;
  min_uploads?: number;
  /** Adopted-torrent count (ANT adoption program). */
  min_adoptions?: number;
  min_bonus_points?: number;
  min_age?: string;
  /** Uploads required per rolling month (e.g. RocketHD/Aither uploader
   *  classes). Mapped to the "monthly_uploads" target key, which tracks
   *  progress on trackers reporting the stat (Aither) and renders as an
   *  untrackable ("Not available") row on those that don't. */
  min_monthly_uploads?: number;
  description?: string;  // non-empty = text-only / special group
  note?: string;         // extra non-numeric conditions alongside targets
  /**
   * Alternative requirement sets: the base fields above must ALL be met,
   * PLUS at least ONE complete any_of entry. Entries never nest further.
   */
  any_of?: GroupRequirements[];
  /**
   * Minimum counts of per-tracker stat fields (e.g. HUNO's seed-time
   * brackets: vanguard_seeds ≥ 1). Ordered — rendered live from the def,
   * never copied into the stored targets map.
   */
  min_counts?: MinCountReq[];
}

/** One "stat field ≥ count" group requirement (GroupRequirements.min_counts). */
export interface MinCountReq {
  field: string;  // canonical stat field holding the current count
  count: number;  // minimum required value
  label?: string; // display override, e.g. "Vanguard (1–10d seed)"
}

export interface GroupDef {
  name: string;
  /** The side ladder this rank is on ("Uploader"), or "Staff allocated";
   *  absent = the main ladder. */
  track?: string;
  style: GroupStyle;
  requirements: GroupRequirements;
  perks?: GroupPerk[];
}

/** Keyed by tracker def key (e.g. "seedpool") → list of groups for that tracker */
export type TrackerGroupMap = Record<string, GroupDef[]>;

// ── Tracker definition registry (from /api/defs) ──────────────────────────

export interface DefInfo {
  key: string;
  name: string;
  abbr: string;
  url: string;
  type: string;
  has_groups: boolean;
  scrape_disabled: boolean;
  min_interval_minutes?: number;
  max_scrapes_per_day?: number;
  api_key_hint?: string;
  /** The def's custom API authenticates with the session cookie — keep the
   *  cookie field visible even when scraping is off. */
  needs_session_cookie?: boolean;
  approval_status?: string; // approved | informal | pending | unknown
  approval_note?: string;
  /** Site has shut down — hidden from the Add Tracker picker. */
  retired?: boolean;
  /** Type's required config fields minus any the def's API provides. */
  required_fields?: string[];
  capabilities?: TrackerCapabilities;
}

/**
 * What a tracker can actually report, resolved from its definition — so the UI
 * can tell "Yata is broken" apart from "this tracker's API doesn't expose that
 * stat" and "the operator doesn't allow scraping".
 */
export interface TrackerCapabilities {
  /** Stats this tracker's own promotion ladder needs — the "of M". */
  ladder_total: number;
  /** How many of those the API covers. */
  met_api: number;
  /** How many with scraping as well — INCLUDES met_api, not a separate tally. */
  met_scrape: number;
  /** Which ladder requirements neither route reaches. */
  missing?: string[];
  /** False when the operator forbids scraping or the type can't scrape. */
  scrape_possible: boolean;
  /** Canonical field → "api" | "scrape" | "" (not available). */
  notables: Record<string, string>;
  /** The full API field set, for the detailed breakdown. */
  api_stats?: string[];
  /** False when nothing is declared or derived — "not recorded", which is a
   *  different claim from "reports nothing". */
  known: boolean;
}

export interface TypeInfo {
  key: string;
  label: string;
  api_kind: string; // "unit3d" | "gazelle" | "custom" | "demo"
  /** Extra config fields this type needs (e.g. gazelle: ["username"]). */
  required_fields?: string[];
  /** The type's own API signs in with the session cookie. */
  needs_session_cookie?: boolean;
}

export interface DefIssue {
  file: string;
  error: string;
  /** The def still loaded — something inside it was ignored (e.g. a
   *  misspelled key). Without this flag it reads as "def skipped". */
  warning?: boolean;
}

/** A tracker that has asked NOT to be supported by Yata (defs/optout.json). */
export interface OptOutEntry {
  name: string;
  /** Bare hostname matched against tracker URLs (also matches www./any scheme). */
  host: string;
  date?: string;
  note?: string;
}

export interface DefsPayload {
  trackers: DefInfo[];
  types: TypeInfo[];
  issues: DefIssue[];
  opt_outs?: OptOutEntry[];
}

export interface DefsReloadResult {
  ok: boolean;
  trackers: number;
  types: number;
  issues: DefIssue[];
}

// ── Prowlarr import (POST /api/prowlarr/indexers) ─────────────────────────

export interface ProwlarrIndexer {
  name: string;
  privacy: string;        // private | semiPrivate | public (Jackett: semi-private)
  base_url: string;
  has_api_key: boolean;
  api_key?: string;         // or the one typed into the list, where it is masked
  api_key_masked?: boolean; // Prowlarr has a key but its API hides it
  session_cookie?: string; // Jackett only — stored cookie for cookie-auth indexers
  def_key: string;        // matched Yata def ("" = manual)
  def_approval?: string;  // approval status of the matched def
  already_added: boolean; // URL matches an existing tracker
  enabled: boolean;       // enabled in Prowlarr (Jackett: configured)
}

// ── Pathways (GET /api/pathways/*) ────────────────────────────────────────

/** Dataset attribution — must be shown in the disclosure footer. */
export interface PathwaySource {
  name: string;
  url: string;
  license: string;
  fetched: string;
}

/** One selectable target tracker from GET /api/pathways/targets. */
export interface PathwayTarget {
  name: string;
  abbr?: string;
  def_key?: string;   // matched Yata def ("" / absent = none)
  is_mine: boolean;   // user already has this tracker
  inbound: number;    // active routes into it (0 = unreachable by invite)
  reqs_met?: boolean; // all requirements met on ≥1 direct route (community data, no guarantee)
}

export interface PathwayTargetsResponse {
  source: PathwaySource;
  targets: PathwayTarget[];
}

/** Evaluation of one requirement for display.
 *  When kind is set, have/need (+texts) carry quantitative progress for a
 *  bar (have -1 = unknown current value). */
export interface PathwayReqProgress {
  label: string;
  met: boolean;
  eta_days: number;   // 0 when met; -1 unknown
  note?: string;
  kind?: string;      // uploaded|seed_size|ratio|seedtime|total_seedtime|uploads|bonus|count|age
  have?: number;
  need?: number;
  have_text?: string;
  need_text?: string;
  /** eta_days is a LOWER BOUND (known components only) — render with "+". */
  has_unknown?: boolean;
  /** Set when the requirement can't be measured at all, and why — rendered
   *  like an untrackable target (dashed track, plain-language reason) rather
   *  than a bare "?". Never means met.
   *    'stat'  — a real stat this tracker doesn't report (a zero is often
   *              simply omitted, so it can start tracking on its own later)
   *    'text'  — community free text that will never be a stat ("2 more
   *              proofs") — the user has to check it on the tracker
   *    'class' — a class Yata has no group data for. */
  unavail?: 'stat' | 'text' | 'class';
  /** Per-class breakdown for "reach class X (or Y)" requirements. */
  classes?: PathwayClassEval[];
  /** Alternatives of an "A or B and C" requirement (kind 'any_of') — ONE
   *  set must be met in full. met/eta_days describe the whole requirement. */
  any_of?: PathwayReqProgress[][];
}

/** Full requirement breakdown for one group/class a route requires. */
export interface PathwayClassEval {
  name: string;
  met: boolean;
  held?: boolean;               // met by the rank held, not by its targets: reqs is empty
  buy?: boolean;                // every target reached, but the rank has to be bought
  eta_days: number;             // floor when has_unknown; -1 truly unknown
  has_unknown?: boolean;
  fastest?: boolean;            // marked when multiple alternatives listed
  reqs: PathwayReqProgress[];   // base requirements (ALL must be met)
  any_of?: PathwayReqProgress[][]; // alternatives (ONE must be met)
}

/** One edge of a path with its evaluated requirements. */
export interface PathwayStep {
  from: string;
  to: string;
  days: number;        // route's min account age in days (-1 unknown)
  reqs_raw: string;    // community free text — ALWAYS shown verbatim
  updated?: string;    // e.g. "Dec 2025" — data freshness per route
  reqs: PathwayReqProgress[] | null;
  eta_days: number;     // max of KNOWN req ETAs (a floor when has_unknown)
  has_unknown: boolean; // some requirement not estimable
  /** At the recent pace: account age and each projectable stat's daily rate.
   *  -1 = no estimate (past two years, join date unknown, disabled). */
  pace_days: number;
  pace_unknown?: boolean; // something can't be projected: pace_days is a floor
  estimated: boolean;   // true beyond hop 1 (no live stats)
  /** Extra context from the FROM tracker's def invite_requirements —
   *  shown distinctly from the community reqs_raw text. */
  def_note?: string;
}

/** A full chain from one of the user's trackers to the target. */
export interface PathwayPath {
  start_tracker_id: string; // user's tracker id (favicon/name lookup)
  start_name: string;       // pathway name of the starting tracker
  steps: PathwayStep[];
  total_eta_days: number;   // sum of step ETAs (a floor when has_unknown)
  has_unknown: boolean;     // some requirement is still unmet
  pace_days: number;        // sum of the steps' pace_days; -1 when any has none
  pace_unknown?: boolean;
  /** Path starts from a DISABLED tracker — no stats are measurable, so it is
   *  badged and shows no time estimate. Ranked below all enabled paths. */
  start_disabled?: boolean;
}

/** GET /api/pathways/from — active direct routes leaving one tracker,
 *  evaluated against live stats (Tracker Detail's "pathways from here"). */
export interface PathwayFromResponse {
  source: PathwaySource;
  routes: PathwayStep[] | null;
}

export interface PathwayPin { hops: string[] }

/** One pinned chain measured against the user's trackers
 *  (GET /api/pathways/pinned). See PINNED_PATHWAYS_PLAN.md. */
export interface PinResult extends PathwayPath {
  hops: string[];
  destination: string;
  state: 'ok' | 'inactive' | 'missing' | 'no_start' | 'reached';
  /** Index into hops of the hop whose route is missing/inactive; -1 otherwise. */
  broken_hop: number;
  /** Index into hops the evaluation started from — the furthest hop the user
   *  already holds. Hops before it are done. -1 when none is held. */
  start_index: number;
  /** Leaf requirements met / listed on the first open hop. */
  met: number;
  total: number;
}

export interface PathwayPinnedResponse {
  source: PathwaySource;
  pins: PinResult[];
}

/** Offered when the user has no path to the target. */
export interface PathwaySuggestion {
  name: string;
  days: number;
  reqs: string;
  updated?: string;
}

export interface PathwayPathsResponse {
  target: string;
  source: PathwaySource;
  direct: boolean;          // at least one 1-hop path exists
  paths: PathwayPath[] | null;
  suggestions?: PathwaySuggestion[];
}

// ── Misc ──────────────────────────────────────────────────────────────────

export interface ThemeInfo {
  id: string;
  name: string;
  swatches?: string[]; // [bg, surface, accent, highlight] — declared in CSS via /* swatches: */
}

/** One qBittorrent a qui manages. */
export interface QUIInstance {
  id: number;
  name: string;
  connected: boolean;
  host: string;
  isActive?: boolean; // false: switched off in qui
}

export interface ColDef {
  key: string;
  label: string;
  sortable: boolean;
  always: boolean;
  center: boolean;
  defaultVisible: boolean;
  minWidth: number; // px — minimum column width; prevents squishing when many cols visible
}

export interface ColPref {
  key: string;
  visible: boolean;
}

export type SortDir = 'asc' | 'desc';
export type ViewMode = 'grid' | 'table' | 'pathways' | 'history';

// ── In-app alerts (from /api/alerts) ──────────────────────────────────────

/** One alert the rule engine raised. Rule and tracker NAMES are stored with
 *  the row, so a renamed rule or removed tracker never rewrites history. */
export interface AppAlert {
  id: number;
  at: number;
  rule_id: string;
  rule_name: string;
  /** '' for a signal that belongs to no tracker. */
  tracker_id: string;
  tracker_name: string;
  title: string;
  body: string;
  /** Somewhere to go, when the alert has one (the update notice). */
  url?: string;
  /** 0 = unread. */
  read_at: number;
}

/** One origin that has raised an alert. tracker_id '' = Yata itself. */
export interface AlertSource {
  tracker_id: string;
  tracker_name: string;
}

export interface AlertsResponse {
  alerts: AppAlert[];
  /** Total matching the current filter — the page may be shorter. */
  total: number;
  /** Unfiltered unread count: it drives the header bubble, so filtering the
   *  list must not change how many alerts the user is told they have. */
  unread: number;
  /** Every origin that has raised an alert — unfiltered, for the same reason:
   *  the filter control describes the whole set, not the current view. */
  sources: AlertSource[];
}
