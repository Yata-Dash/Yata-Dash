// components/alertsTab.ts — Settings → Alerts editor: webhook destinations
// and rules, both as collapsible rows (toggle/edit/delete, plus Dry run and a
// trackers→destinations scope callout on rules) that expand into edit forms.
// Tracker scope and "send to" both use a searchable multi-select (qui-style:
// chips + dropdown with search) so 100+ trackers stay manageable.
// State is held in memory; Save sends only what changed since the load
// (PATCH /api/notifications), so an older tab can't put old rules back.
import * as api from '../api';
import { esc } from '../utils/format';
import { setSwitch } from '../utils/controls';
import { appSettings, trackers } from '../state';
import { DIRECT_CLIENTS } from './directClients';
import { normalizeInput } from '../utils/units';
import { WriteGate, writeOutcome } from '../utils/writeGate';
import type { AlertCondition, AlertRule, ClientDownConfig, DigestConfig, DryRunResult, NotificationsPatch, NotifyDestination } from '../types';
import type { ToastType } from './toast';

type Toast = (msg: string, type?: ToastType) => void;
let toast: Toast = () => {};

let destinations: NotifyDestination[] = [];
let rules: AlertRule[] = [];
let digest: DigestConfig = { enabled: false, weekday: 1, hour: 9, destinations: [] };
let clientDown: ClientDownConfig = { enabled: true, destinations: [] };
let baseClientDown: ClientDownConfig = { enabled: true, destinations: [] }; // as last loaded or saved
// What the server holds as far as this tab knows: set by a load, advanced by
// each save. Item maps are id → itemKey; a save sends what differs from them.
let baseDests = new Map<string, string>();
let baseRules = new Map<string, string>();
let baseDigest: Pick<DigestConfig, 'enabled' | 'weekday' | 'hour' | 'destinations'> =
  { enabled: false, weekday: 1, hour: 9, destinations: [] };
let loadCount = 0;   // bumped by each load, so a save's reply can tell it predates one
// Saves and imports run one at a time, each building on the last; a load
// never installs a snapshot that one of them overlapped.
const gate = new WriteGate();
let loading: Promise<void> | null = null; // the load in flight, which a second call joins
let editingDest = -1;   // index of the destination shown in its edit form (-1 = none)
let editingRule = -1;   // index of the rule shown in its edit form (-1 = none)
let pendingDelete: string | null = null; // dest/rule id awaiting inline delete confirm
let dryRunFor: string | null = null;          // rule id whose dry-run box is shown
let dryRunResults: DryRunResult[] | null = null; // null while the request is in flight
let digestPreviewText: string | null = null; // null = no preview shown; '' is a valid (quiet-week) preview
let wired = false;

// ── Field & operator catalogs (mirror internal/notify/engine.go) ────────────
type FieldType = 'numeric' | 'size' | 'bool' | 'string' | 'event';
interface OpDef { value: string; label: string; }
interface FieldDef {
  value: string;
  label: string;
  type: FieldType;
  // ops overrides the type's default operator list for this field alone, and
  // hint becomes the operator select's tooltip. Used by 'group', whose
  // operators span two different trigger models — see GROUP_OPS.
  ops?: OpDef[];
  hint?: string;
}

const NUM_OPS: OpDef[] = [
  { value: 'gt', label: '>' }, { value: 'gte', label: '≥' },
  { value: 'lt', label: '<' }, { value: 'lte', label: '≤' },
  { value: 'eq', label: '=' }, { value: 'ne', label: '≠' },
];
const BOOL_OPS: OpDef[] = [{ value: 'is_true', label: 'is true' }, { value: 'is_false', label: 'is false' }];
const STR_OPS: OpDef[] = [{ value: 'changed', label: 'changed' }];
const EVENT_OPS: OpDef[] = [{ value: 'is_true', label: 'occurs' }];

// GROUP_OPS presents three ways a group/class can move as operators on one
// field, rather than as one string field plus two event fields. The engine
// still stores promotions and demotions as the event fields 'promoted' and
// 'demoted' with op 'is_true' — see toDisplay/fromDisplay. Keeping the stored
// shape means no migration, and rules written before this still load.
const GROUP_OPS: OpDef[] = [
  { value: 'changed',  label: 'changed' },
  { value: 'promoted', label: 'promotions' },
  { value: 'demoted',  label: 'demotions' },
];

const PROWLARR_FIELD = 'prowlarr_failing_hours';

const FIELDS: FieldDef[] = [
  { value: 'ratio',            label: 'Ratio',              type: 'numeric' },
  { value: 'buffer',           label: 'Buffer (size)',      type: 'size' },
  { value: 'uploaded',         label: 'Uploaded (size)',    type: 'size' },
  { value: 'seed_size',        label: 'Seed size (size)',   type: 'size' },
  { value: 'warnings',         label: 'Warnings',           type: 'numeric' },
  { value: 'hit_and_runs',     label: 'Hit & runs',         type: 'numeric' },
  { value: 'active_hit_and_runs', label: 'Active hit & runs (where reported)', type: 'numeric' },
  { value: 'hit_and_runs_rose', label: 'New hit & run',      type: 'event',
    hint: 'Fires each time a tracker’s hit & run count goes up.' },
  { value: 'bonus_points',     label: 'Bonus points',       type: 'numeric' },
  { value: 'seeding',          label: 'Seeding',            type: 'numeric' },
  { value: 'leeching',         label: 'Leeching',           type: 'numeric' },
  { value: 'avg_seed_time',    label: 'Avg seed time (days)', type: 'numeric' },
  { value: 'total_seedtime',   label: 'Total seed time (days)', type: 'numeric' },
  // Standing guards — predictive decline signals (internal/stats's
  // DeclineSignals). Silent (never match) until enough history exists.
  { value: 'ratio_min_eta_days',   label: 'Ratio hits tracker min within (days)', type: 'numeric' },
  { value: 'buffer_zero_eta_days', label: 'Buffer runs out within (days)',        type: 'numeric' },
  { value: 'seed_size_drop_7d_pct', label: 'Seed size drop over 7d (%)',          type: 'numeric' },
  { value: 'seeding_drop_7d_pct',  label: 'Seeding count drop over 7d (%)',       type: 'numeric' },
  // Account deadlines (internal/stats/account.go). Absent — and so silently
  // false — on every tracker that reports no login time or key expiry.
  //
  // "Days left" rather than "days since" is the whole point of the pair:
  // days_since_login > 21 is wrong on every tracker whose policy is not 30
  // days, so someone with a 90-day tracker and a 30-day one could not express
  // "warn me a week out" as one rule. login_days_remaining normalises that
  // against each tracker's own declared policy, so one rule means the same
  // thing everywhere. days_since_login is still offered, because it is the
  // only one available on a tracker whose policy Yata does not know.
  { value: 'login_days_remaining', label: 'Login deadline within (days)', type: 'numeric',
    hint: 'Counts down to the tracker’s own inactivity deadline, so one rule fits trackers with different policies. Only trackers whose def declares a policy can report this.' },
  { value: 'days_since_login',     label: 'Days since last login',        type: 'numeric' },
  { value: 'api_key_expiry_days',  label: 'API key expires within (days)', type: 'numeric' },
  { value: 'freeleech_active', label: 'Active event (freeleech / announcement)', type: 'bool' },
  { value: 'unread_mail',          label: 'Unread mail (inbox)', type: 'bool' },
  { value: 'unread_notifications', label: 'Unread notifications (bell)', type: 'bool' },
  { value: 'reachable',        label: 'Tracker reachable',  type: 'bool' },
  { value: 'scrape_limited',   label: 'Daily scrape limit reached', type: 'bool',
    hint: 'The tracker has hit its cap on profile scrapes for today. Often the operator’s own limit rather than yours.' },
  { value: 'cookie_expired',   label: 'Session cookie expired', type: 'bool',
    hint: 'Profile scrapes are being refused. Re-copy the cookie in Settings → Trackers.' },
  { value: 'goal_behind_pace', label: 'Behind goal pace',   type: 'bool' },
  // Problem counts from qui or a client read directly, per tracker.
  // Labelled rather than hidden without one: a filtered catalogue would silently rewrite a
  // saved rule that uses one, see fieldDef. Absent — so never matching —
  // whenever the counts are off or the client could not be read.
  { value: 'qui_unregistered',  label: 'Unregistered torrents (torrent client)',        type: 'numeric' },
  { value: 'qui_tracker_down',  label: 'Torrents with tracker down (torrent client)',   type: 'numeric' },
  { value: 'qui_tracker_error', label: 'Torrents with tracker error (torrent client)',  type: 'numeric' },
  { value: 'qui_errored',       label: 'Errored torrents (torrent client)',             type: 'numeric' },
  { value: 'qui_seed_stopped',  label: 'Torrents stopped too soon (torrent client)',    type: 'numeric',
    hint: 'Torrents you downloaded, but stopped seeding before the tracker’s minimum seed time. Only trackers whose rule Yata knows.' },
  { value: PROWLARR_FIELD, label: 'Stopped by Prowlarr, errors for (hours)', type: 'numeric',
    hint: 'After errors, Prowlarr leaves a tracker alone for up to a day at a time. True only while it does.' },
  { value: 'group', label: 'Group / class', type: 'string', ops: GROUP_OPS,
    hint: '"changed" is checked on every refresh; promotions and demotions fire once, at the moment they are detected.' },
  // One-shot events (fire at the moment they happen, not polled) — see
  // notify.EvaluateEvent/EvaluateTargets. Promotions and demotions are events
  // too, but are presented as operators on 'group' rather than as their own
  // fields; toDisplay/fromDisplay do the translation.
  { value: 'target_met', label: 'Target met (any target row)', type: 'event' },
  { value: 'pathway_ready', label: 'Pinned path requirements met (next hop)', type: 'event' },
];

/** A stored field the catalogue does not know — a config written by a newer
 *  Yata, say — must keep its name. Resolving it to FIELDS[0] made the select
 *  show "Ratio", and the next collectFromDOM saved that: a rule quietly
 *  rewritten by being looked at. */
function fieldDef(name: string): FieldDef {
  return FIELDS.find(f => f.value === name) ?? { value: name, label: `${name} (unknown field)`, type: 'numeric' };
}
const isQuiField = (name: string) => name.startsWith('qui_');
function opsFor(fd: FieldDef): OpDef[] {
  if (fd.ops) return fd.ops;
  return fd.type === 'bool' ? BOOL_OPS : fd.type === 'string' ? STR_OPS : fd.type === 'event' ? EVENT_OPS : NUM_OPS;
}

// ── Stored ⇄ displayed condition shape ──────────────────────────────────────
// Stored, the engine's shape: {field:'promoted', op:'is_true'}.
// Displayed, the user's shape: {field:'group', op:'promoted'}.
// Only these two event fields move; everything else passes through unchanged.
const GROUP_EVENT_FIELDS = ['promoted', 'demoted'];

function toDisplay(c: AlertCondition): { field: string; op: string } {
  return GROUP_EVENT_FIELDS.includes(c.field)
    ? { field: 'group', op: c.field }
    : { field: c.field, op: c.op };
}

function fromDisplay(field: string, op: string): { field: string; op: string } {
  return field === 'group' && GROUP_EVENT_FIELDS.includes(op)
    ? { field: op, op: 'is_true' }
    : { field, op };
}
function genId(): string { return Math.random().toString(16).slice(2, 10) + Date.now().toString(16).slice(-6); }
function opt(value: string, label: string, sel: string): string {
  return `<option value="${esc(value)}"${value === sel ? ' selected' : ''}>${esc(label)}</option>`;
}
const DEST_TYPE_LABEL: Record<string, string> = { in_app: 'In-app', discord: 'Discord', telegram: 'Telegram', gotify: 'Gotify', generic: 'Generic JSON' };

/** The notification centre is a destination like any webhook — that is what
 *  lets a rule go in-app only, or to Discord only, or both. It differs in that
 *  it is built in: always present, nothing to configure, and it cannot be
 *  deleted (the server re-creates it). It can be disabled, which turns the
 *  centre off. */
const IN_APP_DEST_ID = 'in-app';
export function isInAppDest(d: { id?: string; type?: string }): boolean {
  return d.id === IN_APP_DEST_ID || d.type === 'in_app';
}

// ── Reusable searchable multi-select (chips + dropdown) ─────────────────────
// 'digest-dest' and 'client-dest' reuse the exact same component as a rule's
// 'dest' select, but read/write the digest's or the client notice's own
// destinations instead of a rule's — ri is unused for them (callers pass -1).
type MsKind = 'tracker' | 'dest' | 'digest-dest' | 'client-dest';
interface MsOption { id: string; label: string; }

function msOptions(kind: MsKind): MsOption[] {
  return kind === 'tracker'
    ? trackers.map(t => ({ id: t.id, label: t.name }))
    : destinations
        .filter(d => kind !== 'digest-dest' || !isInAppDest(d))
        .map(d => ({ id: d.id, label: d.name || DEST_TYPE_LABEL[d.type] || d.type }));
}
function msArr(kind: MsKind, ri: number): string[] {
  if (kind === 'tracker') return rules[ri].tracker_ids;
  if (kind === 'digest-dest') return digest.destinations;
  if (kind === 'client-dest') return clientDown.destinations;
  return rules[ri].destinations;
}

function msChips(kind: MsKind, ri: number, placeholder: string): string {
  const arr = msArr(kind, ri);
  const opts = msOptions(kind);
  if (!arr.length) return `<span class="ms-placeholder">${esc(placeholder)}</span>`;
  return arr.map(id => {
    const o = opts.find(x => x.id === id);
    const label = o ? o.label : id;
    return `<span class="ms-chip">${esc(label)}<button type="button" data-action="ms-remove" data-kind="${kind}" data-rule="${ri}" data-id="${esc(id)}">✕</button></span>`;
  }).join('');
}

function msHtml(kind: MsKind, ri: number, placeholder: string): string {
  const arr = new Set(msArr(kind, ri));
  const opts = msOptions(kind);
  const optsHtml = opts.length
    ? opts.map(o => `<button type="button" class="ms-option${arr.has(o.id) ? ' selected' : ''}" aria-pressed="${arr.has(o.id)}" data-action="ms-toggle" data-kind="${kind}" data-rule="${ri}" data-id="${esc(o.id)}" data-label="${esc(o.label.toLowerCase())}"><span>${esc(o.label)}</span><span class="ms-check" aria-hidden="true">✓</span></button>`).join('')
    : `<div class="ms-empty">${kind === 'tracker' ? 'No trackers configured' : 'Add a destination first'}</div>`;
  return `<div class="ms" data-kind="${kind}" data-rule="${ri}">
    <div class="ms-control" data-action="ms-open"><div class="ms-chips">${msChips(kind, ri, placeholder)}</div><button type="button" class="ms-caret" data-action="ms-open" aria-expanded="false" aria-label="${kind === 'tracker' ? 'Choose trackers' : 'Choose destinations'}">▾</button></div>
    <div class="ms-dropdown" hidden>
      <input class="ms-search" type="text" placeholder="Search…" data-action="ms-search"/>
      <div class="ms-options">${optsHtml}</div>
    </div>
  </div>`;
}

/** Refresh one multi-select's chips + option highlights in place (keeps the
 *  dropdown open and the search text intact). */
function msRefresh(msEl: HTMLElement): void {
  const kind = msEl.dataset['kind'] as MsKind;
  const ri = Number(msEl.dataset['rule']);
  const arr = new Set(msArr(kind, ri));
  const chips = msEl.querySelector('.ms-chips');
  if (chips) chips.innerHTML = msChips(kind, ri, kind === 'tracker' ? 'All trackers' : 'All enabled destinations');
  msEl.querySelectorAll<HTMLElement>('.ms-option').forEach(o => {
    const on = arr.has(o.dataset['id'] ?? '');
    o.classList.toggle('selected', on);
    o.setAttribute('aria-pressed', String(on));
  });
}

/** Each multi-select's caret button says whether its list is open. */
function msSyncExpanded(): void {
  document.querySelectorAll<HTMLElement>('.ms').forEach(ms => {
    const open = ms.querySelector<HTMLElement>('.ms-dropdown')?.hidden === false;
    ms.querySelector('.ms-caret')?.setAttribute('aria-expanded', String(open));
  });
}

// ── Load / save / export / import ───────────────────────────────────────────
let loaded = false; // fetched from the server at least once this page-load

/** Called on every Alerts-tab activation. Fetches only the FIRST time — the
 *  panel's DOM persists across tab switches, and re-fetching would silently
 *  discard unsaved in-memory edits (rules/destinations live here until the
 *  user hits Save alerts). Import uses reload() to force a re-fetch. */
export async function loadAlerts(deps: { toast: Toast }): Promise<void> {
  toast = deps.toast;
  wire();
  if (loaded) return;
  await reload();
}

/** Fetch destinations/rules from the server and re-render, dropping any
 *  in-memory edits and editor/dry-run state. One load at a time: a second
 *  call joins the one in flight rather than racing it. */
function reload(): Promise<void> {
  loading ??= fetchAndInstall().finally(() => { loading = null; });
  return loading;
}

async function fetchAndInstall(): Promise<void> {
  // A snapshot a save overlapped may predate it, and would put the old values
  // back as the baseline: the gate waits for a save in flight before reading,
  // and reads again if one started meanwhile.
  const { ok, data } = await gate.read(() => api.fetchNotifications());
  if (!ok) {
    // Never fall back to an empty, editable model: saving it would replace
    // the real rules and destinations with nothing.
    loaded = false;
    renderLoadError();
    return;
  }
  destinations = data.destinations ?? [];
  rules = (data.rules ?? []).map(r => ({
    ...r,
    tracker_ids: r.tracker_ids?.length ? r.tracker_ids : (r.tracker_id ? [r.tracker_id] : []),
    tracker_mode: r.tracker_mode || 'include',
    destinations: r.destinations ?? [],
    conditions: r.conditions ?? [],
  }));
  digest = data.digest ?? { enabled: false, weekday: 1, hour: 9, destinations: [] };
  digest.destinations = digest.destinations ?? [];
  clientDown = { enabled: data.client_down?.enabled ?? true, destinations: data.client_down?.destinations ?? [] };
  baseClientDown = { ...clientDown, destinations: [...clientDown.destinations] };
  baseDests = new Map(destinations.map(d => [d.id, destKey(d)]));
  baseRules = new Map(rules.map(r => [r.id, ruleKey(r)]));
  baseDigest = { enabled: digest.enabled, weekday: digest.weekday, hour: digest.hour, destinations: [...digest.destinations] };
  loadCount++;
  loaded = true;
  editingDest = -1;
  editingRule = -1;
  pendingDelete = null;
  dryRunFor = null;
  dryRunResults = null;
  digestPreviewText = null;
  render();
}

/** Inline delete confirmation (same pattern as the trackers table) — a
 *  one-click Delete is too easy to fat-finger on a rule built up over time. */
function confirmDeleteHtml(kind: 'dest' | 'rule', idx: number, name: string): string {
  return `<span class="trk-del-confirm">Delete <strong>${esc(name)}</strong>?</span>
    <button type="button" class="btn btn-danger btn-sm" data-action="remove-${kind}" data-${kind === 'dest' ? 'dest' : 'rule'}="${idx}">Delete</button>
    <button type="button" class="btn btn-ghost btn-sm" data-action="cancel-remove">Cancel</button>`;
}

export async function saveAlerts(): Promise<void> {
  if (gate.busy) return;
  if (!loaded) { toast('Alerts haven’t loaded, so there is nothing to save yet', 'error'); return; }
  collectFromDOM();
  // A threshold that is not a size or a number is refused here, not stored:
  // the engine would read "1 terabyte" as 0 and the rule would be quietly
  // wrong forever. Only open rule cards have inputs to flag; a collapsed
  // rule's conditions were checked when it was last edited and saved.
  if (!flagInvalidThresholds()) {
    toast('Fix the highlighted value first', 'error');
    return;
  }
  const { patch, destKeys, ruleKeys } = changesSinceLoad();
  const load = loadCount;
  const { ok } = await gate.write(() => api.patchNotifications(patch));
  // A load since the send already holds this save's result.
  if (ok && load === loadCount) {
    // What was sent is now stored; the rest stays as last loaded.
    for (const id of patch.delete_destinations ?? []) baseDests.delete(id);
    for (const id of patch.delete_rules ?? []) baseRules.delete(id);
    destKeys.forEach((k, id) => baseDests.set(id, k));
    ruleKeys.forEach((k, id) => baseRules.set(id, k));
    if (patch.digest) baseDigest = { ...baseDigest, ...patch.digest };
    if (patch.client_down) baseClientDown = { ...baseClientDown, ...patch.client_down };
  }
  toast(ok ? 'Alerts saved' : 'Failed to save alerts', ok ? 'success' : 'error');
}

/** A destination's or rule's editable content, for comparing with the last
 *  load. Thresholds are compared in the form Save stores them in. */
function destKey(d: NotifyDestination): string {
  return JSON.stringify([d.name, d.type, d.url, d.token, d.chat_id, d.enabled]);
}
function ruleKey(r: AlertRule): string {
  const conds = r.conditions.map(c => {
    const type = fieldDef(toDisplay(c).field).type;
    let value = c.value.trim();
    if ((type === 'size' || type === 'numeric') && value) {
      const res = normalizeInput(type === 'size' ? 'size' : 'number', value);
      if (res.ok) value = res.value;
    }
    return [c.field, c.op, value];
  });
  return JSON.stringify([r.name, r.enabled, r.tracker_ids, r.tracker_mode, r.match, conds,
    r.destinations, r.cooldown_minutes]);
}

/** The PATCH body for this tab's edits since the last load or save, plus the
 *  keys of what it sends (the model can change while the save is in flight). */
function changesSinceLoad(): { patch: NotificationsPatch; destKeys: Map<string, string>; ruleKeys: Map<string, string> } {
  const patch: NotificationsPatch = {};
  const destKeys = new Map<string, string>();
  const ruleKeys = new Map<string, string>();
  for (const d of destinations) {
    const k = destKey(d);
    if (baseDests.get(d.id) !== k) destKeys.set(d.id, k);
  }
  for (const r of rules) {
    const k = ruleKey(r);
    if (baseRules.get(r.id) !== k) ruleKeys.set(r.id, k);
  }
  const upD = destinations.filter(d => destKeys.has(d.id));
  const upR = rules.filter(r => ruleKeys.has(r.id));
  const delD = [...baseDests.keys()].filter(id => !destinations.some(d => d.id === id));
  const delR = [...baseRules.keys()].filter(id => !rules.some(r => r.id === id));
  if (upD.length) patch.upsert_destinations = JSON.parse(JSON.stringify(upD));
  if (delD.length) patch.delete_destinations = delD;
  if (upR.length) patch.upsert_rules = JSON.parse(JSON.stringify(upR));
  if (delR.length) patch.delete_rules = delR;
  const dg: NonNullable<NotificationsPatch['digest']> = {};
  if (digest.enabled !== baseDigest.enabled) dg.enabled = digest.enabled;
  if (digest.weekday !== baseDigest.weekday) dg.weekday = digest.weekday;
  if (digest.hour !== baseDigest.hour) dg.hour = digest.hour;
  if (JSON.stringify(digest.destinations) !== JSON.stringify(baseDigest.destinations)) dg.destinations = [...digest.destinations];
  if (Object.keys(dg).length) patch.digest = dg;
  const cd: Partial<ClientDownConfig> = {};
  if (clientDown.enabled !== baseClientDown.enabled) cd.enabled = clientDown.enabled;
  if (JSON.stringify(clientDown.destinations) !== JSON.stringify(baseClientDown.destinations)) cd.destinations = [...clientDown.destinations];
  if (Object.keys(cd).length) patch.client_down = cd;
  return { patch, destKeys, ruleKeys };
}

/** Check every size/numeric condition value in the model against its shape,
 *  marking the matching input red. Returns whether all passed. */
function flagInvalidThresholds(): boolean {
  let ok = true;
  rules.forEach((r, ri) => {
    r.conditions.forEach((c, ci) => {
      const type = fieldDef(toDisplay(c).field).type;
      if ((type !== 'size' && type !== 'numeric') || !c.value.trim()) return;
      const res = normalizeInput(type === 'size' ? 'size' : 'number', c.value);
      const input = document.querySelector<HTMLInputElement>(`.cond-row[data-rule="${ri}"][data-cond="${ci}"] .cond-value`);
      if (input) { input.classList.toggle('input-error', !res.ok); input.title = res.ok ? '' : res.error; }
      if (res.ok) c.value = res.value; else ok = false;
    });
  });
  return ok;
}

export function exportAlerts(): void {
  window.open(api.notificationsExportUrl(), '_blank');
}

export async function importAlertsFile(input: HTMLInputElement): Promise<void> {
  const file = input.files?.[0];
  if (!file) return;
  // Import keeps the current digest schedule, which is only known once loaded.
  if (!loaded) { input.value = ''; toast('Alerts haven’t loaded yet, so import would reset the digest. Retry first.', 'error'); return; }
  // A save landing after the import would put edited rules back over it.
  if (gate.busy) { input.value = ''; toast('A save is still running. Import again once it finishes.', 'error'); return; }
  const text = await file.text();
  input.value = '';
  let parsed: { destinations?: NotifyDestination[]; rules?: AlertRule[] };
  try { parsed = JSON.parse(text); } catch { toast('Import failed: not valid JSON', 'error'); return; }
  if (!parsed || (!Array.isArray(parsed.destinations) && !Array.isArray(parsed.rules))) {
    toast('Import failed: not an alerts file', 'error'); return;
  }
  if (!confirm('Import alerts?\n\nThis REPLACES your current destinations and rules. Any new rule already met will notify immediately.')) return;
  // Again: a save may have started while the file was read.
  if (gate.busy) { toast('A save is still running. Import again once it finishes.', 'error'); return; }
  // digest isn't part of the share-safe export/import format (it has no
  // secrets to strip) — carry the CURRENT schedule forward so importing an
  // alerts file never resets the weekly digest as a side effect.
  // From here until the reload lands, the editor holds the pre-import model:
  // a Save now would put it back over the import, so Save is off throughout.
  loaded = false;
  setSaveEnabled(false);
  const res = await gate.write(() => api.saveNotifications({ destinations: parsed.destinations ?? [], rules: parsed.rules ?? [], digest }));
  switch (writeOutcome(res)) {
    case 'applied':
      toast('Alerts imported', 'success');
      await reload();
      return;
    case 'refused': {
      // Refused before anything changed, so the editor's model is still current.
      loaded = true;
      setSaveEnabled(true);
      const why = (res.data as { error?: unknown } | null)?.error;
      toast(typeof why === 'string' && why ? `Import failed: ${why}` : 'Import failed', 'error');
      return;
    }
    case 'unknown':
      // No reply, or a server error: the import may have landed. Editing stays
      // off until a load shows what is stored; if that fails, the tab offers Retry.
      toast('Couldn’t confirm the import — reloading your alerts', 'warning');
      await reload();
  }
}

// ── Rendering ───────────────────────────────────────────────────────────────
//
// Three sections, in the order the job is done: where alerts go, what raises
// them, and the standing weekly summary. They stay on one page deliberately —
// an alert always has a destination and a destination is useless without a
// rule, so splitting them would mean switching tabs mid-task.
function setSaveEnabled(on: boolean): void {
  document.querySelectorAll<HTMLButtonElement>('[data-action="save-alerts"]').forEach(b => { b.disabled = !on; });
}

function renderLoadError(): void {
  setSaveEnabled(false);
  const root = document.getElementById('alerts-content');
  if (!root) return;
  root.innerHTML = `<div class="set-empty">Couldn${'’'}t load your alerts, so they can${'’'}t be edited or saved right now.
    <button type="button" class="btn btn-ghost btn-sm" style="margin-left:8px" data-action="retry-load">Retry</button></div>`;
}

function render(): void {
  const root = document.getElementById('alerts-content');
  if (!root) return;
  setSaveEnabled(loaded);
  const webhookCount = destinations.filter(d => !isInAppDest(d)).length;
  root.innerHTML = `
  <div class="set-grid">
    <div class="set-section">
      <div class="set-section-head">
        <h2 class="set-section-title">Where alerts go</h2>
        <p class="set-section-note">The notification centre is built in, so alerts work with no setup. Add a webhook to also send them somewhere else. Webhook URLs can hold secrets, so they stay hidden until you Edit.</p>
      </div>
      ${destinations.map((d, i) => i === editingDest ? renderDestEdit(d, i) : renderDestRow(d, i)).join('')}
      <button type="button" class="btn btn-ghost btn-sm" style="margin-top:8px" data-action="add-dest">+ Add destination</button>
    </div>

    <div>
      ${renderDigestCard()}
      ${renderClientDownCard()}
    </div>
  </div>

  <div class="set-section">
      <div class="set-section-head">
        <h2 class="set-section-title">Rules</h2>
        <p class="set-section-note">A rule fires when its conditions become true for a tracker, and won${'’'}t fire again until they clear. ${webhookCount === 0
          ? 'With no webhook set up, every rule goes to the notification centre.'
          : `A rule that names no destination goes to all ${webhookCount + 1} enabled destinations.`} Adding a rule that is already true notifies straight away.</p>
      </div>
      ${rules.map((r, ri) => ri === editingRule ? renderRule(r, ri) : renderRuleRow(r, ri)).join('')
        || `<div class="set-empty">No rules yet. Without one, nothing is watched — add a rule to start.</div>`}
    <button type="button" class="btn btn-ghost btn-sm" style="margin-top:8px" data-action="add-rule">+ Add rule</button>
  </div>`;
}

// ── Weekly digest card ───────────────────────────────────────────────────────
const WEEKDAY_LABELS = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday'];

function renderDigestCard(): string {
  const dayOpts = WEEKDAY_LABELS.map((label, i) => opt(String(i), label, String(digest.weekday))).join('');
  const hourOpts = Array.from({ length: 24 }, (_, h) => opt(String(h), `${String(h).padStart(2, '0')}:00`, String(digest.hour))).join('');
  return `<div class="set-section">
    <div class="set-section-head">
      <h2 class="set-section-title">Weekly digest</h2>
      <p class="set-section-note">One summary a week: per-tracker deltas, goal progress, promotions, and pathway targets you now qualify for. A quiet week still sends a short heartbeat, so silence never means it broke. Webhooks only for now.</p>
    </div>
    <div class="set-card">
      <div class="set-field">
        <span class="set-field-label">Send digest</span>
        <div class="set-field-control">
          <label class="alerts-inline"><input type="checkbox" id="digest-enabled" ${digest.enabled ? 'checked' : ''}/> Enabled</label>
        </div>
      </div>
      <div class="set-field">
        <span class="set-field-label">When</span>
        <div class="set-field-control">
          <select class="form-input" id="digest-weekday" style="width:auto">${dayOpts}</select>
          <select class="form-input" id="digest-hour" style="width:auto">${hourOpts}</select>
        </div>
      </div>
      <div class="set-field">
        <span class="set-field-label">Send to</span>
        <div class="set-field-control">${msHtml('digest-dest', -1, 'All enabled webhooks')}</div>
      </div>
      <div class="set-card-actions" style="margin-top:10px">
        <button type="button" class="btn btn-ghost btn-sm" data-action="digest-preview">Preview</button>
        <button type="button" class="btn btn-primary btn-sm" data-action="digest-send">Send now</button>
      </div>
    </div>
    ${digestPreviewText !== null ? resultPanel('digest-preview-panel', 'Digest preview',
        `<pre style="white-space:pre-wrap;margin:0;font:inherit">${esc(digestPreviewText)}</pre>`) : ''}
  </div>`;
}

function renderClientDownCard(): string {
  return `<div class="set-section">
    <div class="set-section-head">
      <h2 class="set-section-title">Torrent client down</h2>
      <p class="set-section-note">Says when a client set up under Integrations has missed two refreshes in a row, and when it is back.</p>
    </div>
    <div class="set-card">
      <div class="set-field">
        <span class="set-field-label">Send notices</span>
        <div class="set-field-control">
          <label class="alerts-inline"><input type="checkbox" id="client-down-enabled" ${clientDown.enabled ? 'checked' : ''}/> Enabled</label>
        </div>
      </div>
      <div class="set-field">
        <span class="set-field-label">Send to</span>
        <div class="set-field-control">${msHtml('client-dest', -1, 'All enabled destinations')}</div>
      </div>
    </div>
  </div>`;
}

/** A transient answer to something the user asked for: collapsible, capped,
 *  and dismissible. The dry-run used to render a row per tracker with no lid
 *  and no way to close it, so on 22 trackers it buried the page. */
function resultPanel(id: string, summary: string, body: string, open = true): string {
  return `<div class="set-result" id="${id}" data-open="${open ? 1 : 0}">
    <div class="set-result-head">
      <button type="button" class="set-result-summary" data-action="result-toggle" data-result="${id}">
        <i class="fas fa-chevron-right set-result-caret"></i>${summary}
      </button>
      <button type="button" class="set-result-x" data-action="result-dismiss" data-result="${id}" aria-label="Dismiss">&times;</button>
    </div>
    <div class="set-result-body">${body}</div>
  </div>`;
}

// ── Rule scope callouts (collapsed rows) ─────────────────────────────────────
// "ALL", a short name list ("Seedpool, Aither"), or a count ("6 trackers").
function scopeSummary(r: AlertRule): string {
  const names = r.tracker_ids.map(id => trackers.find(t => t.id === id)?.name ?? id);
  const list = names.length <= 3 ? names.join(', ') : `${names.length} trackers`;
  if (r.tracker_mode === 'exclude') return names.length ? `All except ${list}` : 'ALL';
  return names.length ? list : 'ALL';
}

function destSummary(r: AlertRule): string {
  const names = r.destinations.map(id => {
    const d = destinations.find(x => x.id === id);
    return d ? (d.name || DEST_TYPE_LABEL[d.type] || d.type) : id;
  });
  // "all destinations" was accurate but told you nothing — every seeded rule
  // said it. Naming the count makes it clear that adding a webhook silently
  // widens every rule that picked nothing, which is the surprising part.
  if (!names.length) {
    // Name the one that is on, rather than assuming a single enabled
    // destination must be the centre: with the centre switched off and one
    // webhook enabled, "notification centre" was the one place the alert would
    // not go.
    const on = destinations.filter(d => d.enabled);
    if (on.length === 1) {
      const d = on[0]!;
      return isInAppDest(d) ? 'notification centre' : (d.name || DEST_TYPE_LABEL[d.type] || d.type);
    }
    return on.length === 0 ? 'nowhere — every destination is off' : `all ${on.length} destinations`;
  }
  return names.length <= 2 ? names.join(', ') : `${names.length} destinations`;
}

function renderRuleRow(r: AlertRule, ri: number): string {
  const n = r.conditions.length;
  const actions = pendingDelete === r.id
    ? confirmDeleteHtml('rule', ri, r.name || '(unnamed rule)')
    : `<button type="button" class="btn btn-ghost btn-sm" data-action="dryrun-rule" data-rule="${ri}" title="Evaluate against current stats without sending anything">Dry run</button>
      <button type="button" class="btn btn-ghost btn-sm" data-action="edit-rule" data-rule="${ri}">Edit</button>
      <button type="button" class="btn btn-danger btn-sm" data-action="ask-remove-rule" data-rule="${ri}">Delete</button>`;
  return `<div class="set-card${r.enabled ? '' : ' is-off'}" data-rule-card="${ri}" data-rule="${ri}">
    <div class="set-card-head">
      <button type="button" class="toggle-track ${r.enabled ? 'on' : ''}" role="switch" aria-checked="${!!r.enabled}" aria-label="Rule enabled: ${esc(r.name || '(unnamed rule)')}" data-action="rule-toggle" data-rule="${ri}" title="Enabled"><span class="toggle-thumb"></span></button>
      <span class="set-card-name">${esc(r.name || '(unnamed rule)')}</span>
      <span class="set-card-meta">${n} condition${n === 1 ? '' : 's'}</span>
      <span class="set-card-meta rule-row-scope" title="Trackers → destinations">${esc(scopeSummary(r))} <span class="rule-row-arrow">→</span> ${esc(destSummary(r))}</span>
      <div class="set-card-actions">${actions}</div>
    </div>
    ${dryRunFor === r.id ? renderDryRunBox(r) : ''}
  </div>`;
}

function renderDryRunBox(r: AlertRule): string {
  // Dry run deliberately works on disabled rules (test before enabling) —
  // but say so, or "would fire" reads as if the rule is live.
  const disabledNote = r.enabled ? ''
    : `<div class="dryrun-disabled-note">This rule is currently <strong>disabled</strong> — it will not actually fire until you enable it.</div>`;
  if (!dryRunResults) return `<div class="alerts-dryrun">Evaluating…</div>`;
  if (!dryRunResults.length) return `<div class="alerts-dryrun">${disabledNote}No enabled trackers are in this rule's scope.</div>`;
  const fired = dryRunResults.filter(x => x.matched);
  // The count IS the answer; the per-tracker rows are the evidence, and on 22
  // trackers they buried the page. Summary in the header, rows behind the
  // disclosure, and the whole thing dismissible.
  const summary = fired.length
    ? `Would fire for <strong>${fired.length}</strong> of ${dryRunResults.length} tracker${dryRunResults.length === 1 ? '' : 's'} — nothing was sent`
    : `Would not fire for any of ${dryRunResults.length} tracker${dryRunResults.length === 1 ? '' : 's'} — nothing was sent`;
  const rows = dryRunResults.map(x =>
    `<div class="dryrun-row${x.matched ? ' hit' : ''}"><span class="dryrun-mark">${x.matched ? '✓' : '–'}</span><span class="dryrun-name">${esc(x.tracker_name)}</span><span class="dryrun-detail">${esc(x.detail)}</span></div>`).join('');
  // Collapsed when nothing fired: "no" is the whole answer, and the rows are
  // only worth opening when you want to know why.
  return resultPanel('dryrun-panel', summary, `${disabledNote}${rows}`, fired.length > 0);
}

function renderDestRow(d: NotifyDestination, i: number): string {
  // The centre has nothing to configure and cannot be removed — there is no
  // URL, no token, and the server re-creates it. Its toggle is the whole
  // control: off means alerts stop being recorded and the flag disappears.
  const actions = isInAppDest(d)
    ? `<span class="dest-row-builtin">Built in — no setup needed</span>
      <button type="button" class="btn btn-ghost btn-sm" data-action="test-dest" data-dest="${i}">Test</button>`
    : pendingDelete === d.id
      ? confirmDeleteHtml('dest', i, d.name || '(unnamed)')
      : `<button type="button" class="btn btn-ghost btn-sm" data-action="test-dest" data-dest="${i}">Test</button>
      <button type="button" class="btn btn-ghost btn-sm" data-action="edit-dest" data-dest="${i}">Edit</button>
      <button type="button" class="btn btn-danger btn-sm" data-action="ask-remove-dest" data-dest="${i}">Delete</button>`;
  return `<div class="set-card${d.enabled ? '' : ' is-off'}" data-dest-card="${i}" data-dest="${i}">
    <div class="set-card-head">
      <button type="button" class="toggle-track ${d.enabled ? 'on' : ''}" role="switch" aria-checked="${!!d.enabled}" aria-label="Destination enabled: ${esc(d.name || '(unnamed)')}" data-action="dest-toggle" data-dest="${i}" title="Enabled"><span class="toggle-thumb"></span></button>
      <span class="set-card-name">${esc(d.name || '(unnamed)')}</span>
      <span class="set-card-meta">${esc(DEST_TYPE_LABEL[d.type] || d.type)}</span>
      <div class="set-card-actions">${actions}</div>
    </div>
  </div>`;
}

function renderDestEdit(d: NotifyDestination, i: number): string {
  return `<div class="set-card" data-dest-card="${i}" data-dest="${i}">
    <div class="alerts-row">
      <input class="form-input dest-name" placeholder="Name (e.g. My Discord)" value="${esc(d.name)}" style="flex:2"/>
      <select class="form-input dest-type" data-action="dest-type" data-dest="${i}" style="flex:1">
        ${opt('discord', 'Discord', d.type)}${opt('telegram', 'Telegram', d.type)}${opt('gotify', 'Gotify', d.type)}${opt('generic', 'Generic JSON', d.type)}
      </select>
      <label class="alerts-inline"><input type="checkbox" class="dest-enabled" ${d.enabled ? 'checked' : ''}/> Enabled</label>
    </div>
    <div class="alerts-row" style="margin-top:6px">
      <input class="form-input dest-url" placeholder="${d.type === 'gotify' ? 'Gotify base URL (e.g. https://gotify.example)' : 'Webhook URL'}" value="${esc(d.url)}" style="flex:3;${d.type === 'telegram' ? 'display:none' : ''}"/>
      <input class="form-input dest-token" placeholder="${d.type === 'gotify' ? 'App token' : 'Bot token'}" value="${esc(d.token)}" style="flex:2;${(d.type === 'gotify' || d.type === 'telegram') ? '' : 'display:none'}"/>
      <input class="form-input dest-chatid" placeholder="Chat ID" value="${esc(d.chat_id)}" style="flex:1;${d.type === 'telegram' ? '' : 'display:none'}"/>
    </div>
    <div class="alerts-row" style="margin-top:6px;justify-content:flex-end;gap:6px;align-items:center">
      ${pendingDelete === d.id
        ? confirmDeleteHtml('dest', i, d.name || '(unnamed)')
        : `<button type="button" class="btn btn-ghost btn-sm" data-action="test-dest" data-dest="${i}">Test</button>
      <button type="button" class="btn btn-danger btn-sm" data-action="ask-remove-dest" data-dest="${i}">Delete</button>
      <button type="button" class="btn btn-primary btn-sm" data-action="done-dest" data-dest="${i}">Done</button>`}
    </div>
  </div>`;
}

function renderRule(r: AlertRule, ri: number): string {
  const mode = r.tracker_mode === 'exclude' ? 'exclude' : 'include';
  const scopeHint = mode === 'exclude'
    ? 'All trackers except those selected.'
    : (r.tracker_ids.length === 0 ? 'No trackers selected = all trackers.' : 'Only the selected trackers.');
  return `<div class="set-card" data-rule-card="${ri}" data-rule="${ri}">
    <div class="alerts-row">
      <input class="form-input rule-name" placeholder="Rule name (e.g. Low ratio)" value="${esc(r.name)}" style="flex:2"/>
      <label class="alerts-inline"><input type="checkbox" class="rule-enabled" ${r.enabled ? 'checked' : ''}/> Enabled</label>
    </div>
    <div class="alerts-row" style="margin-top:8px;align-items:center;gap:8px">
      <span style="font-size:11px;color:var(--text3);width:60px">Trackers</span>
      <div class="seg">
        <button type="button" class="seg-btn${mode === 'include' ? ' active' : ''}" data-action="rule-mode" data-mode="include">Include</button>
        <button type="button" class="seg-btn${mode === 'exclude' ? ' active' : ''}" data-action="rule-mode" data-mode="exclude">Exclude</button>
      </div>
      ${msHtml('tracker', ri, 'All trackers')}
    </div>
    <div style="font-size:11px;color:var(--text3);margin:4px 0 8px 68px">${scopeHint}</div>
    <div class="alerts-row" style="align-items:center;gap:8px">
      <span style="font-size:11px;color:var(--text3);width:60px">Match</span>
      <select class="form-input rule-match" style="width:auto">${opt('all', 'all (AND)', r.match)}${opt('any', 'any (OR)', r.match)}</select>
      <span style="font-size:11px;color:var(--text3)">of these conditions</span>
    </div>
    <div class="alerts-conds">
      ${r.conditions.map((c, ci) => renderCond(c, ri, ci)).join('')}
      <button type="button" class="btn btn-ghost btn-sm" data-action="add-cond" data-rule="${ri}">+ Add condition</button>
      ${quiNeededNote(r)}
      ${prowlarrNeededNote(r)}
    </div>
    <div class="alerts-row" style="margin-top:8px;align-items:center;gap:8px">
      <span style="font-size:11px;color:var(--text3);width:60px">Send to</span>
      ${msHtml('dest', ri, 'All enabled destinations')}
      <span style="font-size:11px;color:var(--text3);margin-left:auto">Cooldown (min)</span>
      <input class="form-input rule-cooldown" type="number" min="0" value="${r.cooldown_minutes || 0}" style="width:70px"/>
    </div>
    <div class="alerts-row" style="margin-top:8px;justify-content:flex-end;gap:6px;align-items:center">
      ${pendingDelete === r.id
        ? confirmDeleteHtml('rule', ri, r.name || '(unnamed rule)')
        : `<button type="button" class="btn btn-ghost btn-sm" data-action="dryrun-rule" data-rule="${ri}" title="Evaluate against current stats without sending anything">Dry run</button>
      <button type="button" class="btn btn-danger btn-sm" data-action="ask-remove-rule" data-rule="${ri}">Delete</button>
      <button type="button" class="btn btn-primary btn-sm" data-action="done-rule" data-rule="${ri}">Done</button>`}
    </div>
  </div>${dryRunFor === r.id ? renderDryRunBox(r) : ''}`;
}

function renderCond(c: AlertCondition, ri: number, ci: number): string {
  const d = toDisplay(c);
  const fd = fieldDef(d.field);
  const known = FIELDS.some(f => f.value === d.field);
  const fieldSel = `<select class="form-input cond-field" data-action="cond-field" data-rule="${ri}" data-cond="${ci}" style="flex:2">${
    (known ? FIELDS : [fd, ...FIELDS]).map(f => opt(f.value, f.label, d.field)).join('')}</select>`;
  const opTitle = fd.hint ? ` title="${esc(fd.hint)}"` : '';
  const opSel = `<select class="form-input cond-op" style="flex:1"${opTitle}>${opsFor(fd).map(o => opt(o.value, o.label, d.op)).join('')}</select>`;
  const needsValue = fd.type === 'numeric' || fd.type === 'size';
  const valInput = `<input class="form-input cond-value" placeholder="${fd.type === 'size' ? 'e.g. 1 TiB' : 'value'}" value="${esc(c.value)}" style="flex:1;${needsValue ? '' : 'visibility:hidden'}"/>`;
  return `<div class="alerts-row cond-row" data-rule="${ri}" data-cond="${ci}" style="margin-top:6px;gap:6px">
    ${fieldSel}${opSel}${valInput}
    <button type="button" class="btn btn-ghost btn-sm" data-action="remove-cond" data-rule="${ri}" data-cond="${ci}">✕</button>
  </div>`;
}

/** A rule on a torrent client's count with no client to read can never fire.
 *  Said once, in the rule, only when both halves are true — a label says the
 *  field needs a client; this says this rule is currently dead. */
/** Rules on Prowlarr need its connection, which an import saves. */
function prowlarrNeededNote(r: AlertRule): string {
  if (!r.conditions.some(c => c.field === PROWLARR_FIELD) || appSettings.prowlarr_url?.trim()) return '';
  return neededNote('This rule asks Prowlarr, which isn’t connected. It cannot fire until you fetch its indexers once (Settings → Trackers → Import trackers).');
}
const neededNote = (text: string): string =>
  `<div style="font-size:11px;color:var(--amber);margin-top:6px"><i class="fas fa-triangle-exclamation" style="margin-right:5px"></i>${text}</div>`;

function quiNeededNote(r: AlertRule): string {
  if (!r.conditions.some(c => isQuiField(c.field))) return '';
  const url = [appSettings.qui_url, ...DIRECT_CLIENTS.map(({ id }) => appSettings[`${id}_url`])].some(u => u?.trim());
  const on = !!appSettings.qui_alerts_enabled;
  if (url && on) return '';
  const why = !url ? 'none is set up' : 'those counts are switched off';
  return neededNote(`This rule uses a count from your torrent client, but ${why} — it cannot fire until that changes (Settings → Integrations).`);
}

// ── Collect DOM → model (selections live in the model, not the DOM) ──────────
function collectFromDOM(): void {
  const root = document.getElementById('alerts-content');
  if (!root) return;
  // Destinations: read fields only from the edit form; keep model for rows.
  //
  // Selected by data-dest-card, NOT by class. This used to filter on
  // .alerts-dest-row/.alerts-card, so renaming those classes for the new card
  // styling matched nothing and silently emptied the array — a purely visual
  // rename destroyed unsaved destinations AND rules. Behaviour keys on data
  // attributes; classes are for styling only.
  destinations = [...root.querySelectorAll<HTMLElement>('[data-dest-card]')]
    .map((el, i) => {
      const nameInput = el.querySelector<HTMLInputElement>('.dest-name');
      if (!nameInput) return destinations[i]; // collapsed row — model is current
      return {
        id: destinations[i]?.id || genId(),
        name: nameInput.value.trim(),
        type: el.querySelector<HTMLSelectElement>('.dest-type')?.value ?? 'discord',
        url: el.querySelector<HTMLInputElement>('.dest-url')?.value.trim() ?? '',
        token: el.querySelector<HTMLInputElement>('.dest-token')?.value.trim() ?? '',
        chat_id: el.querySelector<HTMLInputElement>('.dest-chatid')?.value.trim() ?? '',
        enabled: el.querySelector<HTMLInputElement>('.dest-enabled')?.checked ?? false,
      };
    });

  // Rules: read fields only from the edit card; collapsed rows keep the model.
  rules = [...root.querySelectorAll<HTMLElement>('[data-rule-card]')].map((el, i) => {
    const q = <T extends HTMLElement>(s: string) => el.querySelector<T>(s);
    if (!q<HTMLInputElement>('.rule-name')) return rules[i]; // collapsed row — model is current
    const conds: AlertCondition[] = [...el.querySelectorAll<HTMLElement>('.cond-row')].map(cr => {
      const { field, op } = fromDisplay(
        cr.querySelector<HTMLSelectElement>('.cond-field')?.value ?? 'ratio',
        cr.querySelector<HTMLSelectElement>('.cond-op')?.value ?? 'lt',
      );
      return { field, op, value: cr.querySelector<HTMLInputElement>('.cond-value')?.value.trim() ?? '' };
    });
    const mode = el.querySelector<HTMLElement>('[data-action="rule-mode"].active')?.dataset['mode'] ?? 'include';
    return {
      id: rules[i]?.id || genId(),
      name: q<HTMLInputElement>('.rule-name')?.value.trim() ?? '',
      enabled: q<HTMLInputElement>('.rule-enabled')?.checked ?? false,
      tracker_ids: rules[i]?.tracker_ids ?? [],   // managed by the multi-select
      tracker_mode: mode,
      destinations: rules[i]?.destinations ?? [],  // managed by the multi-select
      match: q<HTMLSelectElement>('.rule-match')?.value ?? 'all',
      conditions: conds,
      cooldown_minutes: parseInt(q<HTMLInputElement>('.rule-cooldown')?.value ?? '0', 10) || 0,
    };
  });

  const clientDownOn = root.querySelector<HTMLInputElement>('#client-down-enabled');
  if (clientDownOn) clientDown.enabled = clientDownOn.checked;

  // Digest: destinations are managed in place by the multi-select (see
  // msArr's 'digest-dest' case) — only the plain fields need reading here.
  const digestEnabled = root.querySelector<HTMLInputElement>('#digest-enabled');
  if (digestEnabled) {
    digest = {
      ...digest,
      enabled: digestEnabled.checked,
      weekday: Number(root.querySelector<HTMLSelectElement>('#digest-weekday')?.value ?? digest.weekday),
      hour: Number(root.querySelector<HTMLSelectElement>('#digest-hour')?.value ?? digest.hour),
    };
  }
}

// ── Event delegation ─────────────────────────────────────────────────────────
function wire(): void {
  if (wired) return;
  wired = true;
  const panel = document.getElementById('settings-tab-alerts');

  panel?.addEventListener('click', e => {
    const el = (e.target as HTMLElement).closest<HTMLElement>('[data-action]');
    if (!el) return;
    const action = el.dataset['action'];
    const ri = Number(el.dataset['rule']);
    const ci = Number(el.dataset['cond']);
    const di = Number(el.dataset['dest']);
    const kind = el.dataset['kind'] as MsKind;
    const id = el.dataset['id'] ?? '';
    switch (action) {
      // ── multi-select (in place; no re-render so the dropdown stays open) ──
      case 'ms-open': {
        const ms = el.closest<HTMLElement>('.ms'); if (!ms) return;
        const dd = ms.querySelector<HTMLElement>('.ms-dropdown'); if (!dd) return;
        const willOpen = dd.hidden;
        document.querySelectorAll<HTMLElement>('.ms-dropdown').forEach(d => { d.hidden = true; });
        dd.hidden = !willOpen;
        msSyncExpanded();
        if (willOpen) ms.querySelector<HTMLInputElement>('.ms-search')?.focus();
        return;
      }
      case 'ms-toggle': {
        const arr = msArr(kind, ri);
        const idx = arr.indexOf(id);
        if (idx >= 0) arr.splice(idx, 1); else arr.push(id);
        const ms = el.closest<HTMLElement>('.ms'); if (ms) msRefresh(ms);
        return;
      }
      case 'ms-remove': {
        const arr = msArr(kind, ri);
        const idx = arr.indexOf(id);
        if (idx >= 0) arr.splice(idx, 1);
        const ms = el.closest<HTMLElement>('.ms'); if (ms) msRefresh(ms);
        return;
      }
      // ── tracker include/exclude segment (in place) ──
      case 'rule-mode':
        el.closest('[data-rule-card]')?.querySelectorAll<HTMLElement>('[data-action="rule-mode"]')
          .forEach(b => b.classList.toggle('active', b === el));
        return;
      // ── destinations ──
      case 'dest-toggle':
        if (destinations[di]) {
          destinations[di].enabled = !destinations[di].enabled;
          setSwitch(el, destinations[di].enabled);
          el.closest('[data-dest-card]')?.classList.toggle('is-off', !destinations[di].enabled);
        }
        return;
      case 'result-toggle': {
        const panel = document.getElementById(el.dataset['result'] ?? '');
        if (panel) panel.dataset['open'] = panel.dataset['open'] === '1' ? '0' : '1';
        break;
      }
      case 'result-dismiss': {
        // Clearing the STATE, not just the element: a re-render would otherwise
        // bring it straight back.
        if (el.dataset['result'] === 'dryrun-panel') { dryRunFor = null; dryRunResults = null; }
        else digestPreviewText = null;
        collectFromDOM(); render();
        break;
      }
      case 'edit-dest': if (isInAppDest(destinations[di] ?? {})) break; collectFromDOM(); editingDest = di; render(); break;
      case 'done-dest': collectFromDOM(); editingDest = -1; render(); break;
      case 'add-dest': collectFromDOM(); destinations.push({ id: genId(), name: '', type: 'discord', url: '', token: '', chat_id: '', enabled: true }); editingDest = destinations.length - 1; render(); break;
      case 'ask-remove-dest': if (isInAppDest(destinations[di] ?? {})) break; collectFromDOM(); pendingDelete = destinations[di]?.id ?? null; render(); break;
      case 'cancel-remove': pendingDelete = null; render(); break;
      case 'remove-dest': if (isInAppDest(destinations[di] ?? {})) break; collectFromDOM(); pendingDelete = null; destinations.splice(di, 1); if (editingDest === di) editingDest = -1; else if (editingDest > di) editingDest--; render(); break;
      case 'test-dest': void testDest(di); break;
      // ── rules / conditions ──
      case 'rule-toggle':
        if (rules[ri]) {
          rules[ri].enabled = !rules[ri].enabled;
          setSwitch(el, rules[ri].enabled);
          el.closest('[data-rule-card]')?.classList.toggle('is-off', !rules[ri].enabled);
        }
        return;
      case 'edit-rule': collectFromDOM(); editingRule = ri; render(); break;
      case 'done-rule': collectFromDOM(); editingRule = -1; render(); break;
      case 'add-rule': collectFromDOM(); rules.push({ id: genId(), name: '', enabled: true, tracker_ids: [], tracker_mode: 'include', match: 'all', conditions: [{ field: 'ratio', op: 'lt', value: '1.0' }], destinations: [], cooldown_minutes: 0 }); editingRule = rules.length - 1; render(); break;
      case 'ask-remove-rule': collectFromDOM(); pendingDelete = rules[ri]?.id ?? null; render(); break;
      case 'remove-rule': {
        collectFromDOM();
        pendingDelete = null;
        if (dryRunFor === rules[ri]?.id) { dryRunFor = null; dryRunResults = null; }
        rules.splice(ri, 1);
        if (editingRule === ri) editingRule = -1; else if (editingRule > ri) editingRule--;
        render();
        break;
      }
      case 'dryrun-rule': void runDryRun(ri); break;
      case 'add-cond': collectFromDOM(); rules[ri]?.conditions.push({ field: 'ratio', op: 'lt', value: '1.0' }); render(); break;
      case 'remove-cond': collectFromDOM(); rules[ri]?.conditions.splice(ci, 1); render(); break;
      case 'save-alerts': void saveAlerts(); break;
      case 'retry-load': void reload(); break;
      // ── weekly digest ──
      case 'digest-preview': void previewDigest(); break;
      case 'digest-send': void sendDigestNowClick(); break;
    }
  });

  panel?.addEventListener('input', e => {
    const el = (e.target as HTMLElement).closest<HTMLElement>('[data-action="ms-search"]');
    if (!el) return;
    const q = (el as HTMLInputElement).value.trim().toLowerCase();
    el.closest('.ms')?.querySelectorAll<HTMLElement>('.ms-option').forEach(o => {
      o.style.display = !q || (o.dataset['label'] ?? '').includes(q) ? '' : 'none';
    });
  });

  // A threshold typed against a size or numeric field is rewritten in its
  // canonical form on leaving the box ("1tb" → "1.00 TB"), or flagged red with
  // the expected shape as its tooltip — a rule on "1 terabyte" never fires.
  panel?.addEventListener('focusout', e => {
    const input = (e.target as HTMLElement).closest<HTMLInputElement>('.cond-value');
    const row = input?.closest<HTMLElement>('.cond-row');
    if (!input || !row || !input.value.trim()) return;
    const type = fieldDef(row.querySelector<HTMLSelectElement>('.cond-field')?.value ?? '').type;
    if (type !== 'size' && type !== 'numeric') return;
    const res = normalizeInput(type === 'size' ? 'size' : 'number', input.value);
    input.classList.toggle('input-error', !res.ok);
    input.title = res.ok ? '' : res.error;
    if (res.ok) input.value = res.value;
  });

  panel?.addEventListener('change', e => {
    const el = (e.target as HTMLElement).closest<HTMLElement>('[data-action]');
    if (!el) return;
    const action = el.dataset['action'];
    if (action === 'dest-type') { collectFromDOM(); render(); return; }
    if (action === 'cond-field') {
      collectFromDOM();
      const ri = Number(el.dataset['rule']); const ci = Number(el.dataset['cond']);
      const c = rules[ri]?.conditions[ci];
      // The op select still holds the previous field's operator, so reset it to
      // the new field's first when it doesn't carry over. Done in DISPLAY space
      // — c.field may be an event field that has no entry in FIELDS.
      if (c) {
        const d = toDisplay(c);
        const ops = opsFor(fieldDef(d.field));
        if (!ops.some(o => o.value === d.op)) {
          const stored = fromDisplay(d.field, ops[0].value);
          c.field = stored.field;
          c.op = stored.op;
        }
      }
      render();
    }
  });

  // Close any open multi-select dropdown when clicking outside it.
  document.addEventListener('click', e => {
    const t = e.target as HTMLElement;
    const own = t.closest?.('.ms');
    document.querySelectorAll<HTMLElement>('.ms-dropdown').forEach(dd => {
      if (dd.parentElement !== own) dd.hidden = true;
    });
    msSyncExpanded();
  });
  // Escape closes any open multi-select dropdown too — matches detail.ts's
  // Charts menu.
  document.addEventListener('keydown', e => {
    if (e.key !== 'Escape') return;
    document.querySelectorAll<HTMLElement>('.ms-dropdown').forEach(dd => { dd.hidden = true; });
    msSyncExpanded();
  });
}

/** Dry run: evaluate the rule (as currently edited, saved or not) against
 *  every in-scope tracker's current stats server-side. Nothing is sent. */
let dryRunSeq = 0; // discards responses from superseded dry-run requests

async function runDryRun(ri: number): Promise<void> {
  collectFromDOM();
  const r = rules[ri];
  if (!r) return;
  if (!r.conditions.length) { toast('Add at least one condition first', 'error'); return; }
  const seq = ++dryRunSeq;
  dryRunFor = r.id;
  dryRunResults = null;
  render();
  const { ok, data } = await api.dryRunRule(r);
  if (seq !== dryRunSeq) return; // a newer dry run started while this one ran
  if (!ok) {
    toast(`Dry run failed: ${data.error ?? 'error'}`, 'error');
    dryRunFor = null;
    render();
    return;
  }
  dryRunResults = data.results ?? [];
  const fired = dryRunResults.filter(x => x.matched).length;
  toast(fired ? `Dry run: would fire for ${fired} tracker${fired === 1 ? '' : 's'}` : 'Dry run: no tracker matches right now', 'success');
  render();
}

async function testDest(i: number): Promise<void> {
  collectFromDOM();
  const d = destinations[i];
  if (!d) return;
  toast('Sending test…', 'success');
  const { ok, data } = await api.testNotification(d);
  toast(ok && data.ok ? `Test sent to ${d.name || d.type}` : `Test failed: ${data.error ?? 'error'}`, ok && data.ok ? 'success' : 'error');
}

/** Builds the digest text server-side (against LIVE stats, not the unsaved
 *  form) and shows it in an inline <pre> box, like the rule dry-run box.
 *  Sends nothing and touches no server state. */
async function previewDigest(): Promise<void> {
  collectFromDOM();
  const { ok, data } = await api.fetchDigestPreview();
  if (!ok) { toast('Preview failed', 'error'); return; }
  digestPreviewText = data.text;
  render();
}

/** Builds and sends the digest right now, independent of the schedule. */
async function sendDigestNowClick(): Promise<void> {
  collectFromDOM();
  toast('Sending digest…', 'success');
  const { ok, data } = await api.sendDigestNow();
  toast(ok && data.ok
    ? `Digest sent to ${data.sent_to} destination${data.sent_to === 1 ? '' : 's'}`
    : `Send failed: ${data.error ?? 'error'}`, ok && data.ok ? 'success' : 'error');
}
