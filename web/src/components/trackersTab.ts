// components/trackersTab.ts — Settings → Trackers tab
// Configured-trackers table (enabled toggle / edit / inline-confirm delete)
// plus the collapsible "Import from Prowlarr" / "Import from Jackett" sections.
import type {
  OptOutEntry, ProwlarrIndexer, TestStatusMap, Tracker,
} from '../types';
import { MASKED_KEY, UNKNOWN_TYPE } from '../types';
import * as api from '../api';
import { detailTrackerDeleted, redrawDetail } from '../views/detail';
import { appSettings } from '../state';
import { approvalIcon, approvalTitle, approvalWarns, scrapeSanctioned } from '../utils/approval';
import { esc, safeUrl } from '../utils/format';
import { idOf, registerActions } from '../utils/actions';
import { keepFocus } from '../utils/controls';
import { getFaviconUrl } from '../utils/parse';
import { findOptOut } from '../utils/optout';
import { defIssuesHtml } from '../utils/defIssues';
import { renderTestPills } from './trackerTest';
import { capabilityRow } from './capabilities';
import type { ToastType } from './toast';
import { localStore } from '../utils/storage';
import { testRank, testToast } from '../utils/checkStatus';

interface TabDeps {
  loadTrackers: () => Promise<void>;
  refreshSingle: (id: string) => Promise<void>;
  loadScrapeStatus: () => Promise<void>;
  toast: (msg: string, type?: ToastType) => void;
}

let _deps: TabDeps | null = null;
let _trackers: Tracker[] = [];
let _pendingRowDelete: string | null = null;
let _testStatus: TestStatusMap = {};
let _testing = new Set<string>(); // tracker ids with a test in flight

// ─────────────────────────────────────────────────────────────────────────────
// Column sorting
// ─────────────────────────────────────────────────────────────────────────────

/** Sortable columns. "Actions" isn't one — there's nothing to order by, and
 *  neither is the URL any more: it now sits under the name, where sorting by
 *  it would reorder the rows by a string most people never read. */
export type SortKey = 'enabled' | 'name' | 'type' | 'caps' | 'def' | 'test';

let _sortKey: SortKey | null = null; // null = the order trackers were added in
let _sortAsc = true;

/** Ladder coverage as a fraction, for the Capabilities column. Ascending puts
 *  the least-covered trackers first, which is the only reason to sort this
 *  column — "what can Yata actually not track here?". A tracker with no ladder
 *  data sorts after both, since "nothing known" is not "nothing covered". */
function capsRank(t: Tracker): number {
  const c = t.capabilities;
  if (!c || !c.known || c.ladder_total <= 0) return 2;
  return c.met_api / c.ladder_total;
}

function sortValue(t: Tracker, key: SortKey): string | number {
  switch (key) {
    case 'enabled': return t.enabled === false ? 1 : 0; // enabled first
    case 'name':    return t.name.toLowerCase();
    case 'caps':    return capsRank(t);
    // Sort by what's on screen (the type's label), not the raw key.
    case 'type':    return typeLabel(t.type).toLowerCase();
    // Def-backed trackers alphabetically, then the manual ones as a block —
    // "manual" is a different category, not a def key that happens to start
    // with an m, so interleaving it just hides the trackers with no def.
    case 'def':     return t.def_key ? `0${t.def_key.toLowerCase()}` : '1';
    case 'test':    return testRank(_testStatus[t.id]);
  }
}

/** Trackers in display order. Sorts a COPY — _trackers is the array handed to
 *  us by the reload path and has to keep its own (insertion) order so that
 *  clicking a header a third time can restore it. */
function sortedTrackers(): Tracker[] {
  const key = _sortKey;
  if (!key) return _trackers;
  const dir = _sortAsc ? 1 : -1;
  return [..._trackers].sort((a, b) => {
    const av = sortValue(a, key);
    const bv = sortValue(b, key);
    const cmp = typeof av === 'number' && typeof bv === 'number'
      ? av - bv
      : String(av).localeCompare(String(bv), undefined, { numeric: true, sensitivity: 'base' });
    // Ties break by name in a fixed direction, so reversing the sort doesn't
    // also shuffle rows that compare equal.
    return cmp !== 0 ? cmp * dir : a.name.localeCompare(b.name);
  });
}

/** Header click: cycle ascending → descending → off (insertion order). */
export function trkSort(key: SortKey): void {
  if (_sortKey !== key)   { _sortKey = key; _sortAsc = true; }
  else if (_sortAsc)      { _sortAsc = false; }
  else                    { _sortKey = null; _sortAsc = true; }
  if (_deps) renderTrackersTable(_trackers, _deps);
}

/** Paint the active column's arrow and aria-sort onto the header row. */
function paintSortHeaders(): void {
  for (const btn of document.querySelectorAll<HTMLElement>('.trk-sort')) {
    const active = btn.dataset.sortkey === _sortKey;
    btn.classList.toggle('active', active);
    const ind = btn.querySelector('.trk-sort-ind');
    if (ind) ind.textContent = active ? (_sortAsc ? '▲' : '▼') : '';
    btn.closest('th')?.setAttribute(
      'aria-sort', active ? (_sortAsc ? 'ascending' : 'descending') : 'none');
  }
}

// ─────────────────────────────────────────────────────────────────────────────
// Configured trackers table
// ─────────────────────────────────────────────────────────────────────────────

/** The tracker's own favicon, when the display setting asks for them.
 *
 *  Drawn for every tracker with a URL — manual and disabled included. A
 *  favicon is a public file served to anyone who loads the site, so fetching
 *  one is not the kind of contact that needs a tracker's approval, and a row
 *  that loses its icon for being switched off just breaks the column's
 *  alignment.
 *
 *  A failed load swaps in a placeholder rather than hiding the image: hiding
 *  it shifts that row's name left and the column stops lining up, which is
 *  worse than a generic mark. */
function favicon(t: Tracker): string {
  if (!appSettings.show_favicons || !t.url) return '';
  const src = getFaviconUrl(t.url);
  if (!src) return '<span class="trk-fav trk-fav-ph"></span>';
  return `<img class="trk-fav" src="${esc(src)}" alt="" loading="lazy" data-error="trkFavFailed">`;
}

/** Replace a favicon that did not load with a themed placeholder mark. */
export function trkFavFailed(img: HTMLImageElement): void {
  const ph = document.createElement('span');
  ph.className = 'trk-fav trk-fav-ph';
  ph.title = 'No favicon';
  img.replaceWith(ph);
}

/** An opted-out tracker's row: why it went, and its Delete. Nothing else of it
 *  is shown anywhere, as its operator asked. */
function optedOutRow(t: Tracker, actions: string): string {
  const note = t.opted_out_note ? ` ${t.opted_out_note}` : '';
  return `<tr class="trk-row" id="trk-row-${esc(t.id)}">
      <td class="trk-td-toggle"></td>
      <td class="trk-td-name" colspan="5">
        <span class="trk-name">${esc(t.name)}</span> <span class="trk-optout-badge">⛔ opted out</span>
        <div class="trk-optout-why">Its operator asked not to be supported by Yata, so Yata no longer contacts it or shows anything from it.${esc(note)} Delete removes it and its history.</div>
      </td>
      <td class="trk-td-actions">${actions}</td>
    </tr>`;
}

export function renderTrackersTable(trackers: Tracker[], deps: TabDeps): void {
  _deps = deps;
  _trackers = trackers;
  const tbody = document.getElementById('trk-tbody');
  if (!tbody) return;
  void loadDefsMeta(); // type labels for the Type column (re-renders on arrival)
  paintSortHeaders();

  if (!trackers.length) {
    tbody.innerHTML = `<tr><td colspan="7" class="trk-empty"><div class="table-note">No trackers configured yet — click “Add Tracker” above or import from Prowlarr below.</div></td></tr>`;
    return;
  }

  // keepFocus: every control in a row is replaced, the one a keyboard user
  // just pressed included; each has a data-focus-key to find it by.
  const rows = sortedTrackers();
  keepFocus(() => { tbody.innerHTML = rows.map((t, i) => {
    const abbr = t.abbr ? `<span class="trk-abbr-badge">${esc(t.abbr)}</span>` : '';
    // A tracker with no def and no type chosen collects nothing at all, which
    // is invisible otherwise — it just looks like a tracker that never
    // returns stats. Say so where the user is already looking.
    const needsType = !t.def_key && (!t.type || t.type === UNKNOWN_TYPE);
    const typeBadge = needsType
      ? ` <span class="trk-def-badge needs-type" title="Yata has no definition for this tracker and no type is set, so nothing is being collected. Open Edit to pick a type or run Detect.">needs type</span>`
      : '';
    // Capabilities moved out of this cell into a column of their own: def keys
    // are all different lengths, so icons trailing them never lined up down
    // the table and could not be compared at a glance, which is the only
    // thing that column is for.
    const defBadge = (t.def_key
      ? `<span class="trk-def-badge" title="Definition file: ${esc(t.def_key)}.json">${esc(t.def_key)}</span>`
      : `<span class="trk-def-badge manual">manual</span>`)
      + typeBadge
      + approvalIcon(t.def_approval, t.def_approval_note);
    const testCell = _testing.has(t.id)
      ? `<span class="trk-test-untested"><i class="fas fa-spinner fa-spin"></i> Testing…</span>`
      : renderTestPills(_testStatus[t.id]);
    const confirming = _pendingRowDelete === t.id;
    // After the confirmation: this row's Delete if the delete failed; once
    // the row is gone, the next one's Edit (or the one before), or Add
    // Tracker when it was the last.
    const neighbour = rows[i + 1] ?? rows[i - 1];
    const afterDelete = `trk-del:${esc(t.id)} ${neighbour ? `trk-edit:${esc(neighbour.id)} ` : ''}trk-add`;
    // Icons only, with the action name on hover: three labelled buttons a row
    // times twenty-odd rows was most of the table's width and all of its
    // noise. Delete is separated and red, so the destructive one is neither
    // adjacent to Edit nor the same colour as it.
    const del = `<button class="trk-act trk-act-danger" data-click="trkAskDelete" data-id="${esc(t.id)}"
           title="Delete — remove this tracker and its history" aria-label="Delete ${esc(t.name)}"
           data-focus-key="trk-del:${esc(t.id)}" data-focus-then="trk-del-no:${esc(t.id)}">
           <i class="fas fa-trash"></i>
         </button>`;
    const actions = confirming
      ? `<span class="trk-del-confirm">Delete <strong>${esc(t.name)}</strong>?</span>
         <button class="btn btn-danger btn-sm" data-click="trkConfirmDelete" data-id="${esc(t.id)}"
           data-focus-key="trk-del-yes:${esc(t.id)}" data-focus-then="${afterDelete}">Delete</button>
         <button class="btn btn-ghost btn-sm" data-click="trkCancelDelete"
           data-focus-key="trk-del-no:${esc(t.id)}" data-focus-then="trk-del:${esc(t.id)}">Cancel</button>`
      // Test stays a focusable button while it runs (aria-disabled, not
      // disabled), so a keyboard user who pressed it isn't dropped; trkTest
      // ignores a second press.
      : t.opted_out ? del
      : `<button class="trk-act" data-click="trkTest" data-id="${esc(t.id)}" ${_testing.has(t.id) ? 'aria-disabled="true"' : ''}
           title="Test — check the API and scrape connection" aria-label="Test ${esc(t.name)}" data-focus-key="trk-test:${esc(t.id)}">
           <i class="fas fa-vial"></i>
         </button>
         <button class="trk-act" data-click="openEditModal" data-id="${esc(t.id)}"
           title="Edit — name, URL, credentials and overrides" aria-label="Edit ${esc(t.name)}" data-focus-key="trk-edit:${esc(t.id)}">
           <i class="fas fa-pen-to-square"></i>
         </button>
         ${del}`;
    if (t.opted_out) return optedOutRow(t, actions);
    return `<tr class="trk-row${t.enabled === false ? ' trk-row-disabled' : ''}" id="trk-row-${esc(t.id)}">
      <td class="trk-td-toggle">
        <button type="button" class="toggle-track trk-toggle ${t.enabled !== false ? 'on' : ''}" role="switch" aria-checked="${t.enabled !== false}"
          title="${t.enabled !== false ? 'Enabled — click to disable' : 'Disabled — click to enable'}"
          aria-label="${esc(t.name)} enabled" data-focus-key="trk-on:${esc(t.id)}"
          data-click="trkToggleEnabled" data-id="${esc(t.id)}"><span class="toggle-thumb"></span></button>
      </td>
      <td class="trk-td-name">
        <div class="trk-id">${favicon(t)}<div class="trk-id-text">
          <div class="trk-id-top"><span class="trk-name">${esc(t.name)}</span>${abbr}</div>
          <a class="trk-id-url" href="${esc(safeUrl(t.url))}" target="_blank" rel="noopener noreferrer" data-focus-key="trk-url:${esc(t.id)}">${esc(t.url)}</a>
        </div></div>
      </td>
      <td class="trk-td-type" title="Type key: ${esc(t.type)}">${esc(typeLabel(t.type))}</td>
      <td class="trk-td-caps">${capabilityRow(t.capabilities, {
        userApiOnly: t.api_only, unsanctioned: !scrapeSanctioned(t.def_approval),
      })}</td>
      <td class="trk-td-def">${defBadge}</td>
      <td class="trk-td-test">${testCell}</td>
      <td class="trk-td-actions">${actions}</td>
    </tr>`;
  }).join(''); });
}

/** Load cached test results from the backend, then re-render the table. */
export async function loadTestStatus(): Promise<void> {
  const { ok, data } = await api.fetchTestStatus();
  if (ok && data) {
    _testStatus = data;
    if (_deps) renderTrackersTable(_trackers, _deps);
  }
}

/** Run a live API + scrape test for one tracker (table "Test" button). */
export async function trkTest(id: string): Promise<void> {
  if (!_deps || _testing.has(id)) return;
  const t = _trackers.find(x => x.id === id);
  _testing.add(id);
  renderTrackersTable(_trackers, _deps);
  const { ok, data } = await api.testTracker(id);
  _testing.delete(id);
  if (ok && data) {
    _testStatus[id] = data;
    const { text, type } = testToast(data);
    _deps.toast(`${t?.name ?? 'Tracker'}: ${text}`, type);
  } else {
    _deps.toast(`Could not test ${t?.name ?? 'tracker'}`, 'error');
  }
  renderTrackersTable(_trackers, _deps);
}

/** Test every configured tracker sequentially ("Test All"). Sequential on
 *  purpose: each test shares the per-tracker locks and the full rate-limit
 *  cascade, so this can never burst-hit the trackers. */
let _testingAll = false;
export async function testAllTrackers(): Promise<void> {
  const trackers = _trackers.filter(t => !t.opted_out);
  if (!_deps || _testingAll || !trackers.length) return;
  const btn = document.getElementById('trk-test-all-btn') as HTMLButtonElement | null;
  _testingAll = true;
  if (btn) btn.disabled = true;
  let i = 0;
  for (const t of trackers) {
    i++;
    if (btn) btn.textContent = `Testing ${i}/${trackers.length}…`;
    await trkTest(t.id);
  }
  _testingAll = false;
  if (btn) { btn.disabled = false; btn.textContent = 'Test All'; }
  _deps.toast('All trackers tested', 'success');
}

/** Enabled toggle — immediate PUT {enabled}. */
export async function trkToggleEnabled(id: string): Promise<void> {
  if (!_deps) return;
  const t = _trackers.find(x => x.id === id);
  if (!t) return;
  const newEnabled = t.enabled === false; // toggling
  const { ok } = await api.updateTracker(id, { enabled: newEnabled });
  if (ok) {
    _deps.toast(`${t.name} ${newEnabled ? 'enabled' : 'disabled'}`, 'success');
    await _deps.loadTrackers();
    await _deps.loadScrapeStatus(); // disabling stops scraping — badges must reflect that now
    redrawDetail(); // no-op unless this tracker's detail page is open
  } else {
    _deps.toast(`Failed to ${newEnabled ? 'enable' : 'disable'} ${t.name}`, 'error');
  }
}

export function trkAskDelete(id: string): void {
  _pendingRowDelete = id;
  if (_deps) renderTrackersTable(_trackers, _deps);
}

export function trkCancelDelete(): void {
  _pendingRowDelete = null;
  if (_deps) renderTrackersTable(_trackers, _deps);
}

export async function trkConfirmDelete(id: string): Promise<void> {
  if (!_deps) return;
  const t = _trackers.find(x => x.id === id);
  _pendingRowDelete = null;
  const { ok, data } = await api.deleteTracker(id);
  if (ok) {
    if (data.history_pending) _deps.toast(`${t?.name ?? 'Tracker'} removed — its history couldn’t be deleted yet; Yata will try again`, 'warning');
    else _deps.toast(`${t?.name ?? 'Tracker'} removed`, 'success');
    await _deps.loadTrackers();
    await _deps.loadScrapeStatus();
    // Redraw an open detail page for this tracker — closing it rather than
    // rendering a "not found" ghost, since it no longer exists in state.
    detailTrackerDeleted(id);
  } else {
    _deps.toast('Failed to remove tracker', 'error');
    renderTrackersTable(_trackers, _deps);
  }
}

// ─────────────────────────────────────────────────────────────────────────────
// Indexer-manager imports (Prowlarr / Jackett)
// One generic implementation; each source has an HTML section whose element
// ids are prefixed with the source key ("prowlarr-url", "jackett-url", …).
// The backend saves the connection (URL + secret) on a successful fetch, so
// prefillImportCreds() can restore the inputs from settings next session.
// ─────────────────────────────────────────────────────────────────────────────

export type ImportKey = 'prowlarr' | 'jackett';

interface ImportSource {
  label: string;
  fetch: (url: string, secret: string) => Promise<{ ok: boolean; data: ProwlarrIndexer[] }>;
  /** Prowlarr needs the API key up front; Jackett's admin password is optional. */
  secretRequired: boolean;
  saved: () => { url: string; secret: string };
  save: (url: string) => void; // persist locally (server already saved)
}

const IMPORT_SOURCES: Record<ImportKey, ImportSource> = {
  prowlarr: {
    label: 'Prowlarr',
    fetch: (u, s) => api.fetchProwlarrIndexers(u, s),
    secretRequired: true,
    saved: () => ({ url: appSettings.prowlarr_url ?? '', secret: appSettings.prowlarr_api_key ?? '' }),
    save: url => { if (url) appSettings.prowlarr_url = url; appSettings.prowlarr_api_key = MASKED_KEY; },
  },
  jackett: {
    label: 'Jackett',
    fetch: (u, s) => api.fetchJackettIndexers(u, s),
    secretRequired: false,
    saved: () => ({ url: appSettings.jackett_url ?? '', secret: appSettings.jackett_admin_password ?? '' }),
    save: url => { if (url) appSettings.jackett_url = url; },
  },
};

const _importLists: Record<ImportKey, ProwlarrIndexer[]> = { prowlarr: [], jackett: [] };
const _importing = new Set<ImportKey>(); // a second import meanwhile would add its trackers twice
let _optOuts: OptOutEntry[] = [];
let _typeLabels: Record<string, string> = {}; // type key → human label
let _defsMetaLoaded = false;
let _defsMetaInFlight: Promise<void> | null = null;

/** Type labels, the opt-out list and the definition problems, all from
 *  /api/defs. They come in the same payload and the labels are needed the
 *  moment the table renders, so one shared in-flight fetch serves every caller
 *  instead of a round trip each. */
function loadDefsMeta(): Promise<void> {
  if (_defsMetaLoaded) return Promise.resolve();
  if (_defsMetaInFlight) return _defsMetaInFlight;
  _defsMetaInFlight = api.fetchDefs().then(({ ok, data }) => {
    _defsMetaInFlight = null;
    if (!ok || !data) return; // stays unloaded — the next render retries
    _defsMetaLoaded = true;
    _optOuts = data.opt_outs ?? [];
    _typeLabels = Object.fromEntries((data.types ?? []).map(ty => [ty.key, ty.label]));
    const list = document.getElementById('trk-def-issues');
    if (list) {
      list.innerHTML = defIssuesHtml(data.issues ?? []);
      list.hidden = !list.innerHTML;
    }
    if (_deps) renderTrackersTable(_trackers, _deps); // labels arrived late
  });
  return _defsMetaInFlight;
}

async function ensureOptOutsLoaded(): Promise<void> {
  await loadDefsMeta();
}

/** A type's display label ("Gazelle (ajax.php)"), falling back to the raw key
 *  for a manually-added tracker whose type isn't in the registry. */
function typeLabel(key: string): string {
  return _typeLabels[key] ?? key;
}

/** Invalidate the cached defs metadata — the def files it came from may have
 *  just changed (Reload Definitions), so the next read must re-fetch instead
 *  of using the stale cache. */
export function resetDefsMeta(): void {
  _defsMetaLoaded = false;
}

/** Prefill the URL/secret inputs from saved settings — only when the user
 *  hasn't typed anything (never clobber in-progress input). The secret shows
 *  the mask sentinel; the backend resolves it to the stored value on fetch. */
export function prefillImportCreds(): void {
  for (const key of Object.keys(IMPORT_SOURCES) as ImportKey[]) {
    const saved = IMPORT_SOURCES[key].saved();
    const urlIn = document.getElementById(`${key}-url`) as HTMLInputElement | null;
    const secIn = document.getElementById(`${key}-key`) as HTMLInputElement | null;
    if (urlIn && !urlIn.value && saved.url) urlIn.value = saved.url;
    if (secIn && !secIn.value && saved.secret) secIn.value = saved.secret;
    renderImportConn(key);
  }
}

/** The collapsed connection line: what is saved, without showing the fields.
 *  Never the secret — only whether one is held. With nothing saved the fields
 *  open themselves, since there is nothing to collapse and filling them in is
 *  the whole job. */
function renderImportConn(key: ImportKey): void {
  const saved = IMPORT_SOURCES[key].saved();
  const summary = document.getElementById(`${key}-conn-summary`);
  const fields = document.getElementById(`${key}-conn`);
  if (summary) {
    summary.textContent = saved.url
      ? `${saved.url}${saved.secret ? ' · key saved' : ''}`
      : 'Not set up';
    summary.classList.toggle('is-unset', !saved.url);
  }
  if (fields && !saved.url) setImportConnOpen(key, true);
}

function setImportConnOpen(key: ImportKey, open: boolean): void {
  const fields = document.getElementById(`${key}-conn`);
  const btn = document.getElementById(`${key}-conn-btn`);
  if (!fields) return;
  fields.hidden = !open;
  btn?.setAttribute('aria-expanded', String(open));
  if (btn) btn.textContent = open ? 'Done' : 'Edit';
}

export function toggleImportConn(key: ImportKey): void {
  const fields = document.getElementById(`${key}-conn`);
  if (!fields) return;
  const open = fields.hidden;
  setImportConnOpen(key, open);
  if (!open) renderImportConn(key); // collapsing — refresh what the line says
}

export function toggleImportSection(key: ImportKey): void {
  const body = document.getElementById(`${key}-body`);
  const chev = document.getElementById(`${key}-chev`);
  if (!body) return;
  const open = body.style.display === 'none';
  body.style.display = open ? '' : 'none';
  if (chev) chev.classList.toggle('open', open);
  localStore.set(`u3d-import-open-${key}`, open ? '1' : '0');
}

/** Restore each import section's remembered open/closed state (idempotent —
 *  called on every trackers-tab render alongside prefillImportCreds). */
export function restoreImportSections(): void {
  for (const key of Object.keys(IMPORT_SOURCES) as ImportKey[]) {
    if (localStore.get(`u3d-import-open-${key}`) !== '1') continue;
    const body = document.getElementById(`${key}-body`);
    const chev = document.getElementById(`${key}-chev`);
    if (body) body.style.display = '';
    if (chev) chev.classList.add('open');
  }
}

export async function fetchImportIndexers(key: ImportKey): Promise<void> {
  if (!_deps) return;
  const src = IMPORT_SOURCES[key];
  const url = (document.getElementById(`${key}-url`) as HTMLInputElement)?.value.trim() ?? '';
  const secret = (document.getElementById(`${key}-key`) as HTMLInputElement)?.value.trim() ?? '';
  const results = document.getElementById(`${key}-results`);
  const btn = document.getElementById(`${key}-fetch-btn`) as HTMLButtonElement | null;
  if (!results) return;

  // Blank fields fall back to the saved connection server-side.
  const saved = src.saved();
  if (!url && !saved.url) {
    _deps.toast(`${src.label} URL is required`, 'error');
    return;
  }
  if (src.secretRequired && !secret && !saved.secret) {
    _deps.toast(`${src.label} URL and API key are required`, 'error');
    return;
  }

  if (btn) { btn.disabled = true; btn.textContent = 'Fetching…'; }
  results.innerHTML = `<span style="font-size:12px;color:var(--text3);font-style:italic">Contacting ${src.label}…</span>`;
  const [{ ok, data }] = await Promise.all([src.fetch(url, secret), ensureOptOutsLoaded()]);
  if (btn) { btn.disabled = false; btn.textContent = 'Fetch indexers'; }

  if (!ok || !Array.isArray(data)) {
    const err = (data as unknown as { error?: string })?.error ?? 'connection_error';
    results.innerHTML = `<span style="font-size:12px;color:var(--red)">Could not fetch indexers — ${esc(err)}</span>`;
    _deps.toast(`${src.label}: ${err}`, 'error');
    return;
  }

  // The backend saved the connection — mirror it locally so a later full
  // settings save round-trips instead of clobbering, and re-mask the secret.
  src.save(url);
  const secIn = document.getElementById(`${key}-key`) as HTMLInputElement | null;
  if (secIn && secIn.value && secIn.value !== MASKED_KEY) secIn.value = MASKED_KEY;
  renderImportConn(key);

  _importLists[key] = data;
  if (!data.length) {
    results.innerHTML = `<span style="font-size:12px;color:var(--text3)">${src.label} returned no torrent indexers</span>`;
    return;
  }
  renderImportResults(key, results);
  updateImportBtn(key);
}

/** Draws the list. A freshly fetched one ticks the private trackers it has a
 *  credential for; after an import, `ticked` is what the user had ticked. */
function renderImportResults(key: ImportKey, results: HTMLElement, ticked?: ProwlarrIndexer[]): void {
  results.innerHTML = _importLists[key].map((ix, i) => {
    const optedOut = !!findOptOut(_optOuts, ix.base_url);
    const disabled = ix.already_added || optedOut;
    const askKey = !disabled && !!ix.api_key_masked;
    const checked = !disabled && (ticked ? ticked.includes(ix)
      : ix.privacy === 'private' && (ix.has_api_key || !!ix.session_cookie));
    const badges: string[] = [];
    if (ix.def_key)        badges.push(`<span class="prowlarr-badge def">✓ ${esc(ix.def_key)} def</span>`);
    if (ix.def_key && approvalWarns(ix.def_approval))
      badges.push(`<span class="prowlarr-badge approval" title="${esc(approvalTitle(ix.def_approval))}">⚠ not approved</span>`);
    if (ix.has_api_key)    badges.push(`<span class="prowlarr-badge key">has API key</span>`);
    if (ix.api_key_masked)
      badges.push(`<span class="prowlarr-badge masked" title="Prowlarr doesn't share this key. ${askKey ? 'Paste it here, or add it via Edit after importing.' : 'Add it via Edit.'}">key masked by Prowlarr</span>`);
    if (ix.session_cookie) badges.push(`<span class="prowlarr-badge key">has cookie</span>`);
    // Public and private are the difference between a tracker worth watching
    // and one anybody can reach, so they should not look identical.
    if (ix.privacy)        badges.push(`<span class="prowlarr-badge privacy privacy-${esc(ix.privacy)}">${esc(ix.privacy)}</span>`);
    if (ix.already_added)  badges.push(`<span class="prowlarr-badge added">✓ added</span>`);
    if (optedOut)          badges.push(`<span class="prowlarr-badge optout">opted out</span>`);
    const row = `<label class="prowlarr-row${disabled ? ' disabled' : ''}">
      <input type="checkbox" class="prowlarr-check" value="${i}" ${checked ? 'checked' : ''} ${disabled ? 'disabled' : ''}
        data-change="updateImportBtn" data-id="${esc(key)}">
      <span class="prowlarr-name">${esc(ix.name)}</span>
      <span class="prowlarr-url">${esc(ix.base_url)}</span>
      <span class="prowlarr-badges">${badges.join('')}</span>
    </label>`;
    if (!askKey) return row;
    return `<div class="prowlarr-ask">${row}
      <input type="password" class="form-input prowlarr-ask-key" value="${esc(ix.api_key ?? '')}" autocomplete="new-password"
        placeholder="Paste its API key" aria-label="API key for ${esc(ix.name)}"
        data-input="importKeyTyped" data-id="${esc(key)}" data-index="${i}">
    </div>`;
  }).join('');
}

/** A key Prowlarr hides, typed into its row. It is kept with the indexer, so it
 *  is imported like any other and is still there if the import fails, and it
 *  ticks the row: nobody pastes a key for a tracker they don't want. */
function importKeyTyped(el: HTMLInputElement): void {
  const key = idOf(el) as ImportKey;
  const ix = _importLists[key][Number(el.dataset['index'])];
  if (!ix) return;
  ix.api_key = el.value.trim();
  const box = el.parentElement?.querySelector<HTMLInputElement>('.prowlarr-check');
  if (box) box.checked = ix.api_key !== '';
  updateImportBtn(key);
}

export function updateImportBtn(key: ImportKey): void {
  const btn = document.getElementById(`${key}-import-btn`) as HTMLButtonElement | null;
  const results = document.getElementById(`${key}-results`);
  if (!btn || !results) return;
  const n = results.querySelectorAll<HTMLInputElement>('.prowlarr-check:checked').length;
  if (_importing.has(key)) return;
  btn.textContent = `Import ${n} selected`;
  btn.disabled = n === 0;
}

export async function importSelected(key: ImportKey): Promise<void> {
  if (!_deps || _importing.has(key)) return;
  const results = document.getElementById(`${key}-results`);
  if (!results) return;
  const checks = [...results.querySelectorAll<HTMLInputElement>('.prowlarr-check:checked')];
  const selected = checks
    .map(cb => _importLists[key][parseInt(cb.value, 10)])
    .filter((ix): ix is ProwlarrIndexer => !!ix);
  if (!selected.length) return;

  const btn = document.getElementById(`${key}-import-btn`) as HTMLButtonElement | null;
  if (btn) { btn.disabled = true; btn.textContent = 'Importing…'; }
  // The list is what is being sent, so it can't be changed or fetched again
  // until that is done. Drawing it again turns its inputs back on.
  _importing.add(key);
  const fetchBtn = document.getElementById(`${key}-fetch-btn`) as HTMLButtonElement | null;
  if (fetchBtn) fetchBtn.disabled = true;
  results.querySelectorAll<HTMLInputElement>('input').forEach(i => { i.disabled = true; });
  try {
    await importAll(selected, _deps);
  } finally {
    _importing.delete(key);
    if (fetchBtn) fetchBtn.disabled = false;
    renderImportResults(key, results, selected); // "already added" rows disabled
    updateImportBtn(key);
  }
}

async function importAll(selected: ProwlarrIndexer[], deps: TabDeps): Promise<void> {
  let imported = 0, failed = 0;
  for (const ix of selected) {
    // Type comes from the def match server-side; manual ones default unit3d.
    // Jackett entries can carry the stored session cookie → scraping works
    // out of the box (cookies expire — user refreshes via Edit when needed).
    const { ok } = await api.addTracker({
      name: ix.name,
      url: ix.base_url,
      api_key: ix.api_key ?? '',
      ...(ix.session_cookie ? { session_cookie: ix.session_cookie } : {}),
    });
    if (ok) { imported++; ix.already_added = true; }
    else failed++;
  }

  deps.toast(
    failed ? `${imported} imported, ${failed} failed` : `${imported} imported`,
    failed ? 'error' : 'success',
  );
  await deps.loadTrackers(); // refreshes trackers table + dashboard state
  await deps.loadScrapeStatus(); // newly-imported trackers' scrape badges start correct, not stale
}

// The actions this tab's markup names (utils/actions.ts).
registerActions('click', {
  trkAskDelete: el => trkAskDelete(idOf(el)),
  trkCancelDelete: () => trkCancelDelete(),
  trkConfirmDelete: el => { void trkConfirmDelete(idOf(el)); },
  trkTest: el => { void trkTest(idOf(el)); },
  trkToggleEnabled: el => { void trkToggleEnabled(idOf(el)); },
});
registerActions('input', {
  importKeyTyped: el => importKeyTyped(el as HTMLInputElement),
});
registerActions('change', {
  updateImportBtn: el => updateImportBtn(idOf(el) as ImportKey),
});
registerActions('error', {
  trkFavFailed: el => trkFavFailed(el as HTMLImageElement),
});
