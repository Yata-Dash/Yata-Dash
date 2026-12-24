// components/trackerPanel.ts — the tracker panel: adding, editing and deleting a
// tracker. It opens on the Settings page (settingsPage.ts); the element IDs
// keep their old "modal-" prefix.
import type {
  AppSettings, DefInfo, DefsPayload, DetectAttempt, GroupRequirements, OptOutEntry, StatsMap, Tracker, TrackerPayload, TrackerTestOverrides,
} from '../types';
import { MANUAL_TYPE, MASKED_KEY, UNKNOWN_TYPE } from '../types';
import * as api from '../api';
import { approvalIcon, approvalWarns, scrapeSanctioned } from '../utils/approval';
import { capabilityRow } from './capabilities';
import { STAT_ROW_DEFS } from './profile';
import { esc, fieldLabel, safeColor, safeIconClass } from '../utils/format';
import { idOf, registerActions } from '../utils/actions';
import { parseSize } from '../utils/parse';
import { buildAvailableTargetSpecs, targetDisplayValue, targetSpecFor } from '../utils/targets';
import type { TargetSpec } from '../utils/targets';
import { displaySize, manualShape, targetShape } from '../utils/units';
import { findGroupDef, groupRequirementsToTargets } from '../utils/group';
import { findOptOut, optOutMessage } from '../utils/optout';
import { Generation } from '../utils/inflight';
import { flipSwitch, setSwitch } from '../utils/controls';
import { getVal, hide, setEl, setPlaceholder, setVal, show } from '../utils/elements';
import {
  checkValue, fillStatPicker, joinDateOf, readDeadlines, readTargets, targetKeys, wireGoalDatePrefill,
} from './targetRows';
import { detailTrackerDeleted } from '../views/detail';
import { leaveFor, NEW_TRACKER, onFormPage } from '../utils/nav';
import type { Route } from '../utils/nav';
import { defaultGoalDeadline } from '../utils/pacing';
import { commonDeadline, fanDeadline, goalDateControlHtml, wireGoalDateUI } from './goalDate';
import { renderTestDetail } from './trackerTest';
import { sameOrigin } from '../utils/origin';
import type { ToastType } from './toast';
import { toast } from './toast';
import { groupDefs, strOf, trackers as shownTrackers } from '../state';

// ─────────────────────────────────────────────────────────────────────────────
// Interfaces
// ─────────────────────────────────────────────────────────────────────────────

interface ModalDeps {
  loadTrackers: () => Promise<void>;
  refreshSingle: (id: string) => Promise<void>;
  loadScrapeStatus: () => Promise<void>;
  // Re-fetches the settings table's cached test-status pills — needed after
  // a save so a just-promoted pending test result (see modalTestTracker /
  // backend promoteOrDiscardPendingTest) shows up without a manual refresh.
  loadTestStatus: () => Promise<void>;
  toast: (msg: string, type?: ToastType) => void;
}

interface EditDeps extends ModalDeps {
  scrapeProfile: (id: string) => Promise<void>;
  loadSettings: () => Promise<unknown>;
  renderTable: () => void;
  renderGrid: () => void;
  renderAggCards: () => void;
}

// ─────────────────────────────────────────────────────────────────────────────
// Module-level state
// ─────────────────────────────────────────────────────────────────────────────

let _modalEnabled  = true;
let _defsCache: DefsPayload | null = null;
let _selectedDef: DefInfo | null   = null;
let _selectedTypeKey: string       = '';
let _requiredFields: string[]      = [];
// Per-tracker scrape-section state (edit mode).
let _scrapeFloor   = 60;     // effective minimum interval = max(60, def request)
let _scrapeCap     = 0;      // operator daily cap from the def (0 = none)
let _apiOnlyLocked = false;  // scraping not allowed or not approved → API-only forced on

// ─────────────────────────────────────────────────────────────────────────────
// Tracker definition helpers
// ─────────────────────────────────────────────────────────────────────────────

async function ensureDefsLoaded(): Promise<DefsPayload> {
  if (_defsCache) return _defsCache;
  const { ok, data } = await api.fetchDefs();
  if (ok) _defsCache = data;
  return _defsCache ?? { types: [], trackers: [], issues: [] };
}

/** Lists the trackers that match filter in the picker, and returns them. */
function populateAddSelect(defs: DefsPayload, filter = ''): DefInfo[] {
  const sel = document.getElementById('modal-add-select') as HTMLSelectElement;
  if (!sel) return [];
  const q = filter.trim().toLowerCase();
  const match = (td: DefInfo) =>
    !q || td.name.toLowerCase().includes(q) || (td.abbr ?? '').toLowerCase().includes(q) || td.key.toLowerCase().includes(q);

  // A retired tracker's def exists so EXISTING users keep their history
  // readable, not so a new one can add a site that has shut down. One that has
  // opted out can't be added either.
  const addable = (td: DefInfo) => !td.retired && !findOptOut(defs.opt_outs, td.url);

  const matches = defs.trackers.filter(td => addable(td) && match(td));
  const byType = new Map<string, DefInfo[]>();
  for (const td of matches) {
    if (!byType.has(td.type)) byType.set(td.type, []);
    byType.get(td.type)!.push(td);
  }
  const typeLabels = new Map(defs.types.map(t => [t.key, t.label]));
  const sortedTypes = [...byType.keys()].sort((a, b) =>
    (typeLabels.get(a) ?? a).localeCompare(typeLabels.get(b) ?? b)
  );

  let html = `<option value="">${q ? `— ${matches.length} match${matches.length === 1 ? '' : 'es'} —` : '— Choose a tracker —'}</option>`;
  html += `<optgroup label="Manual"><option value="__manual__">Add Manually…</option></optgroup>`;
  for (const typeKey of sortedTypes) {
    const label    = typeLabels.get(typeKey) ?? typeKey;
    const trackers = byType.get(typeKey)!.sort((a, b) => a.name.localeCompare(b.name));
    html += `<optgroup label="${esc(label)}">`;
    for (const td of trackers) {
      const abbr = td.abbr ? ` (${esc(td.abbr)})` : '';
      html += `<option value="${esc(td.key)}">${esc(td.name)}${abbr}</option>`;
    }
    html += `</optgroup>`;
  }
  sel.innerHTML = html;
  return matches;
}

/** Live-filter the tracker picker as the user types in the search box. The only
 *  match is chosen; else what was chosen stays so while it is listed. */
export function onAddTrackerFilter() {
  const sel = document.getElementById('modal-add-select') as HTMLSelectElement | null;
  if (!_defsCache || !sel) return;
  const chosen = sel.value;
  const q = getVal('modal-add-search').trim();
  const matches = populateAddSelect(_defsCache, q);
  const next = q && matches.length === 1 ? matches[0].key : chosen;
  sel.value = [...sel.options].some(o => o.value === next) ? next : '';
  if (sel.value !== chosen) onAddTrackerSelect();
}

function populateTypeSelect(defs: DefsPayload) {
  const sel = document.getElementById('modal-add-type') as HTMLSelectElement;
  if (!sel) return;
  const visible = defs.types.sort((a, b) => a.label.localeCompare(b.label));
  sel.innerHTML =
    `<option value="">— Select type —</option>` +
    visible.map(t => `<option value="${esc(t.key)}">${esc(t.label)}</option>`).join('');
}

// ── Type picker for trackers with no definition ──────────────────────────────

/** The tracker being edited, when it has no def and its type is the user's to
 *  set. Empty for every other tracker — which is what hides the control. */
let _editTypeTrackerId = '';

/** Show the type picker only for def-less trackers, and preselect what they
 *  are currently set to. A tracker with a def takes its type from the def, so
 *  offering a choice there would be offering to break it. */
function setupEditTypeSection(t: Tracker): void {
  const group = document.getElementById('modal-edit-type-group');
  const sel = document.getElementById('modal-edit-type') as HTMLSelectElement | null;
  if (!group || !sel) return;

  if (t.def_key) {
    group.style.display = 'none';
    _editTypeTrackerId = '';
    return;
  }
  _editTypeTrackerId = t.id;
  group.style.display = '';
  const hint = document.getElementById('modal-edit-type-hint');
  const undefinedType = !t.type || t.type === UNKNOWN_TYPE;
  if (hint) {
    hint.textContent = undefinedType
      ? "Yata has no definition for this tracker, so its software couldn't be identified. Pick the type it runs, or use Detect to try each one with your API key. Nothing is collected until a type is set."
      : 'Yata has no definition for this tracker, so this type was set by hand. Change it if the stats look wrong, or use Detect to try each type with your API key.';
  }
  const detectResult = document.getElementById('modal-detect-result');
  if (detectResult) { detectResult.style.display = 'none'; detectResult.innerHTML = ''; }

  void ensureDefsLoaded().then(() => {
    const types = (_defsCache?.types ?? []).slice().sort((a, b) => a.label.localeCompare(b.label));
    sel.innerHTML = types.map(ty =>
      `<option value="${esc(ty.key)}" ${ty.key === t.type ? 'selected' : ''}>${esc(ty.label)}</option>`
    ).join('');
    if (t.type) sel.value = t.type;
  });
  // Switching a def-less tracker to (or from) manual entry reveals or hides
  // the stats editor without a save-and-reopen round trip — and, because
  // manual entry hides the credential fields, puts them back on the way out.
  // Only this picker can make that transition, so the restore lives here
  // rather than in applyManualCredentialsUI, which never shows anything.
  sel.onchange = () => {
    const chosen = sel.value;
    setupManualSection(chosen, collectManualRows());
    if (chosen === MANUAL_TYPE) return;
    show('modal-key-group');
    show('modal-session-cookie-group');
    show('modal-test-btn');
    resetStandardCredentialLabels(chosen);
    applyRequiredFieldsUI(typeRequiredFields(chosen));
  };
}

/** Probe each candidate type with the user's own key and adopt the first that
 *  answers. Manual by design — it means several deliberately failing requests
 *  to a tracker, which is not something to do on a timer. */
export async function detectTrackerType(): Promise<void> {
  const id = _editTypeTrackerId;
  const box = document.getElementById('modal-detect-result');
  const btn = document.getElementById('modal-detect-btn') as HTMLButtonElement | null;
  if (!id || !box) return;
  const show = (html: string, color = 'text3') => {
    box.style.display = 'block';
    box.innerHTML = `<span style="color:var(--${color})">${html}</span>`;
  };
  if (btn) { btn.disabled = true; btn.textContent = 'Detecting…'; }
  show('Trying each tracker type with your API key…');
  const { ok, data, status } = await api.detectTrackerType(id);
  if (btn) { btn.disabled = false; btn.textContent = 'Detect'; }

  if (!ok) {
    const msg = status === 400 && data.error === 'no_key'
      ? 'Add and save your API key first — detection works by trying it against each type.'
      : data.error === 'has_definition'
      ? 'This tracker has a definition, so its type is already known.'
      : data.error === 'tracker_opted_out'
      ? 'This tracker has asked not to be contacted by Yata.'
      : 'Detection failed — check the tracker URL and your connection.';
    show(esc(msg), 'red');
    return;
  }
  if (!data.detected) {
    const tried = (data.attempts ?? []).map((a: DetectAttempt) =>
      `<div style="margin-top:3px">· ${esc(a.label)} — ${esc(detectDetailText(a.status, a.detail))}</div>`).join('');
    show(`No type matched. What was tried:${tried}<div style="margin-top:6px">If you know what software this tracker runs, pick it above and save.</div>`, 'amber');
    return;
  }
  const sel = document.getElementById('modal-edit-type') as HTMLSelectElement | null;
  if (sel) sel.value = data.detected;
  // Detection saved the type itself.
  if (_editBaseline) _editBaseline.type = data.detected;
  const hit = (data.attempts ?? []).find((a: DetectAttempt) => a.type === data.detected);
  show(`Detected <strong>${esc(data.label ?? data.detected)}</strong> — ${hit?.fields ?? 0} stats returned. Saved.`, 'green');
  toast(`Type detected: ${data.label ?? data.detected}`, 'success');
}

/** Plain-English rendering of one detection attempt's outcome. */
function detectDetailText(status: string, detail?: string): string {
  if (status === 'ok') return 'answered, but with nothing that looks like account stats';
  if (status === 'not_configured') return detail === 'no_username' ? 'needs a username' : 'needs an API key';
  switch (detail) {
    case 'http_401':
    case 'http_403':        return 'rejected the key';
    case 'http_404':        return 'no such endpoint';
    case 'timeout':         return 'timed out';
    case 'connection_error': return 'could not connect';
    case 'parse_error':     return 'replied in an unexpected format';
    default:                return detail ? detail.replace(/_/g, ' ') : 'no match';
  }
}

/** Populate the mock-scenario <select> from GET /api/mock/scenarios. */
function populateScenarioSelect(selected?: string, onChange?: () => void) {
  api.fetchMockScenarios().then(({ ok, data }) => {
    if (!ok || !Array.isArray(data)) return;
    const sel = document.getElementById('modal-mock-scenario') as HTMLSelectElement;
    if (!sel) return;
    sel.innerHTML = data.map(k =>
      `<option value="${esc(k)}" ${k === selected ? 'selected' : ''}>${esc(prettyScenario(k))}</option>`
    ).join('');
    sel.onchange = onChange ?? null;
  });
}

function prettyScenario(key: string): string {
  return key.split(/[_-]/).map(w => w.charAt(0).toUpperCase() + w.slice(1)).join(' ');
}

// ─────────────────────────────────────────────────────────────────────────────
// Required fields (e.g. gazelle requires a username for the API call)
// ─────────────────────────────────────────────────────────────────────────────

const DEFAULT_USERNAME_HINT =
  'Used to scrape extended stats from your profile page. Auto-filled when API key is set.';

/** required_fields of a type from the defs registry. */
function typeRequiredFields(typeKey: string): string[] {
  const tt = _defsCache?.types.find(t => t.key === typeKey);
  const fields = tt?.required_fields ?? [];
  // A type whose own API signs in with the cookie needs it as its credential.
  return tt?.needs_session_cookie && !fields.includes('session_cookie') ? [...fields, 'session_cookie'] : fields;
}

const DEFAULT_JOINDATE_LABEL = 'Join Date <span class="opt">(optional)</span>';
/** Mirrors the hint in templates/index.html — restored when the selected
 *  tracker doesn't require a join date, so switching between trackers in one
 *  modal session can't leave the "this tracker doesn't report one" text
 *  standing over a tracker that does. */
// The field is labelled "Join Date" and the panel already says what this
// tracker is; the only non-obvious parts are when it matters and that it is
// a one-off.
const DEFAULT_JOINDATE_HINT = "Only used when the tracker doesn't report one (e.g. MyAnonamouse). Set once — it never changes.";

/** Mark/unmark fields the selected tracker type requires (username for the
 *  API call; join_date for API-only trackers that report no join date). */
function applyRequiredFieldsUI(required: string[]) {
  _requiredFields = required;

  // Username
  const isUser = required.includes('username');
  const uInput = document.getElementById('modal-username') as HTMLInputElement | null;
  const uLabel = document.getElementById('modal-username-label');
  const uHint  = document.getElementById('modal-username-hint');
  if (uInput) uInput.required = isUser;
  if (isUser) {
    if (uLabel) uLabel.innerHTML = 'Username <span style="color:var(--red)">*</span>';
    if (uHint)  uHint.textContent = 'Required by this tracker type — the API call needs it.';
  } else if (uHint) {
    uHint.textContent = DEFAULT_USERNAME_HINT;
  }

  // Join date — required for API-only types that report none (e.g. MAM).
  const isJoin = required.includes('join_date');
  const jInput = document.getElementById('modal-joindate') as HTMLInputElement | null;
  const jLabel = document.getElementById('modal-joindate-label');
  const jHint  = document.getElementById('modal-joindate-hint');
  if (jInput) jInput.required = isJoin;
  if (jLabel) {
    jLabel.innerHTML = isJoin
      ? 'Join Date <span style="color:var(--red)">*</span>'
      : DEFAULT_JOINDATE_LABEL;
  }
  if (jHint) {
    jHint.textContent = isJoin
      ? 'This tracker doesn\'t report a join date, so enter it here for account-age tracking. Set once — it never changes.'
      : DEFAULT_JOINDATE_HINT;
  }

  // Session cookie — the credential itself when the API signs in with it.
  applySessionCookieLabel(required.includes('session_cookie'));
}

// ─────────────────────────────────────────────────────────────────────────────
// Tracker opt-outs (defs/optout.json — adding these trackers is blocked)
// ─────────────────────────────────────────────────────────────────────────────

/**
 * Check the URL currently in the form against the opt-out list: show the
 * blocking notice and disable Save when it matches. Wired to the URL input's
 * oninput and called whenever the URL is set programmatically.
 */
export function checkTrackerOptOut(): void {
  const notice  = document.getElementById('modal-optout-notice');
  const saveBtn = document.getElementById('modal-save-btn') as HTMLButtonElement | null;
  const entry   = findOptOut(_defsCache?.opt_outs, getVal('modal-url'));
  if (entry) {
    if (notice) { notice.textContent = optOutMessage(entry); notice.style.display = ''; }
    if (saveBtn) saveBtn.disabled = true;
  } else {
    if (notice) notice.style.display = 'none';
    if (saveBtn) saveBtn.disabled = false;
  }
  checkUrlCredentialHint(); // same trigger: the URL in the form changed
}
// The key and cookie inputs re-check the hint too (index.html).

/** URL the open Edit panel's tracker is saved with ("" in Add mode). */
let _editStoredUrl = '';
/** The Edit form as it read when it opened, advanced as saves land. A save
 *  sends only the fields that differ from it, so a panel left open while
 *  another tab changed the tracker can't put the old values back, and a key
 *  field that was empty and still is can't clear a key added since. */
let _editBaseline: TrackerPayload | null = null;
/** Opened each time the panel is cleared for an open, so a save's or a Test's
 *  reply can tell whether the panel that sent it is still the one on screen. */
const _panel = new Generation();
/** An add or edit request is in flight. */
let _trackerSaving = false;

/** Warn that moving the tracker to another host drops its saved key and
 *  cookie (the server won't carry them to a new origin). */
export function checkUrlCredentialHint(): void {
  const hint = document.getElementById('modal-url-cred-hint');
  if (!hint) return;
  const url = getVal('modal-url');
  const masked = getVal('modal-key') === MASKED_KEY || getVal('modal-session-cookie') === MASKED_KEY;
  hint.style.display = _editStoredUrl && url && masked && !sameOrigin(url, _editStoredUrl) ? '' : 'none';
}

// ─────────────────────────────────────────────────────────────────────────────
// Add-modal: dropdown handlers (called via window from HTML onchange)
// ─────────────────────────────────────────────────────────────────────────────

export function onAddTrackerSelect() {
  const val = (document.getElementById('modal-add-select') as HTMLSelectElement)?.value ?? '';

  // A key, cookie or test result is one tracker's: never the next one's.
  clearModal();
  hide('modal-test-result');
  _selectedDef     = null;
  _selectedTypeKey = '';
  hide('modal-add-type-group');
  hide('modal-def-header');
  hide('modal-add-divider');
  hide('modal-name-url-group');
  hideFormSections();
  setEl('modal-save-btn', 'Add Tracker');

  if (!val) return;

  if (val === '__manual__') {
    show('modal-add-type-group');
    const tp = document.getElementById('modal-add-type') as HTMLSelectElement;
    if (tp) tp.value = '';
    return;
  }

  const def = _defsCache?.trackers.find(d => d.key === val);
  if (def) applyPredefinedDef(def);
}

export function onAddTypeSelect() {
  const typeKey = (document.getElementById('modal-add-type') as HTMLSelectElement)?.value ?? '';
  _selectedTypeKey = typeKey;

  if (!typeKey) {
    hide('modal-name-url-group');
    hideFormSections();
    return;
  }

  show('modal-name-url-group');
  show('modal-add-divider');
  showFormForType(typeKey);
  // The cookie stays when the type's own API signs in with it: then it's the
  // credential, not a scraping extra.
  if (!_defsCache?.types.find(tt => tt.key === typeKey)?.needs_session_cookie) {
    applyUnapprovedScrapeNotice(typeKey, undefined);
  }
  setupManualSection(typeKey, undefined);
  setEl('modal-save-btn', 'Add Tracker');
  setTimeout(() => (document.getElementById('modal-name') as HTMLInputElement)?.focus(), 50);
}

// ─────────────────────────────────────────────────────────────────────────────
// Add-modal: internal helpers
// ─────────────────────────────────────────────────────────────────────────────

function applyPredefinedDef(def: DefInfo) {
  _selectedDef = def;
  setVal('modal-name', def.name);
  setVal('modal-url',  def.url);
  checkTrackerOptOut();

  const typeLabel = _defsCache?.types.find(t => t.key === def.type)?.label ?? def.type;
  setEl('modal-def-name-text', def.name);
  setEl('modal-def-abbr-text', def.abbr || '');
  setEl('modal-def-type-text', typeLabel);
  setEl('modal-def-url-text',  def.url);
  const abbrEl = document.getElementById('modal-def-abbr-text');
  if (abbrEl) abbrEl.style.display = def.abbr ? '' : 'none';

  // Staff-approval warning — anything but "approved" gets the callout.
  const apEl = document.getElementById('modal-def-approval');
  if (apEl) {
    if (approvalWarns(def.approval_status)) {
      apEl.innerHTML = `${approvalIcon(def.approval_status, def.approval_note)} Not officially approved by this tracker's staff — use at your own risk.`;
      apEl.style.display = '';
    } else {
      apEl.style.display = 'none';
    }
  }

  // Capability row: what this tracker reports, shown while the user is still
  // deciding. Silent when nothing has been declared for it — an empty row
  // would read as "reports nothing".
  const capsEl = document.getElementById('modal-def-caps');
  if (capsEl) {
    const row = capabilityRow(def.capabilities);
    capsEl.innerHTML = row;
    capsEl.style.display = row ? '' : 'none';
  }

  show('modal-def-header');
  show('modal-name-url-group');
  show('modal-add-divider');
  showFormForType(def.type);
  if (def.type === 'custom') applyCustomCredentialLabels(def);
  // Def-level required fields beat the type default showFormForType applied —
  // a field the def's API provides (e.g. HUNO's join_date) isn't demanded.
  applyRequiredFieldsUI(def.required_fields ?? typeRequiredFields(def.type));
  // API-only def → the session cookie does nothing (no profile scraping),
  // unless the def's API itself authenticates with it (auth_method
  // session_cookie) — then the field IS the credential and stays, and there is
  // no scraping decision to put behind a notice either.
  if (!def.needs_session_cookie) {
    if (def.scrape_disabled) hide('modal-session-cookie-group');
    applyUnapprovedScrapeNotice(def.type, def.approval_status);
  }
  setEl('modal-save-btn', `Add ${def.name}`);
}

function showFormForType(typeKey: string) {
  show('modal-credentials-section');
  // Re-shown per type, because the manual branch below (via
  // setupManualSection) hides it — without this, picking manual once would
  // leave Test connection missing for every type chosen afterwards.
  show('modal-test-btn');
  hide('modal-mock-group');
  hide('modal-scrape-section');
  // Add mode keeps to the basics — targets are set later from the dashboard
  // pencil or the edit screen (this function only runs in the add flows).
  hide('modal-targets-section');

  // Join date applies to every real tracker; only demo trackers hide it.
  if (typeKey === 'test') hide('modal-joindate-group'); else show('modal-joindate-group');

  if (typeKey === 'test') {
    hide('modal-username-group');
    hide('modal-key-group');
    hide('modal-session-cookie-group');
    show('modal-mock-group');
    populateScenarioSelect();
  } else if (typeKey === MANUAL_TYPE) {
    // Nothing is ever sent, so there is nothing to authenticate. Handled here
    // as well as in setupManualSection so the fields never appear at all,
    // rather than showing and then being taken away.
    resetStandardCredentialLabels(typeKey);
    show('modal-username-group');
    hide('modal-key-group');
    hide('modal-session-cookie-group');
  } else if (typeKey === 'gazelle_antneb') {
    // The Anthelion/Nebulance family needs the full set: API key + username
    // for the api.php call (the key authenticates, the username selects the
    // account), session cookie for profile scraping (applyPredefinedDef hides
    // the cookie afterwards when the def disables scraping).
    resetStandardCredentialLabels(typeKey);
    show('modal-username-group');
    show('modal-key-group');
    show('modal-session-cookie-group');
  } else if (typeKey === 'gazelle_json') {
    // Scoped ajax.php API keyed by a raw Authorization header — no username
    // needed for the call. Cookie group stays for the (rare) def that also
    // enables profile scraping; applyPredefinedDef hides it otherwise.
    resetStandardCredentialLabels(typeKey);
    hide('modal-username-group');
    show('modal-key-group');
    show('modal-session-cookie-group');
  } else if (typeKey === 'custom') {
    show('modal-username-group');
    show('modal-key-group');
    show('modal-session-cookie-group');
    resetCustomCredentialLabels();
  } else {
    // unit3d + unknown defaults — full credential set
    resetStandardCredentialLabels();
    show('modal-username-group');
    show('modal-key-group');
    show('modal-session-cookie-group');
  }

  // Mark inputs required by this type (e.g. gazelle → username)
  applyRequiredFieldsUI(typeRequiredFields(typeKey));
  // Cleared here rather than per branch: every path through this function
  // decides the cookie's visibility from scratch, and a notice left over from
  // a previous selection would contradict whatever it just decided.
  hide('modal-noapproval-group');
}

/** Add mode: scraping needs an approval from the tracker's staff, recorded in
 *  its def, so without one the cookie field is replaced by a short notice that
 *  Yata will use the API only. Covers a tracker with no def and one whose def
 *  nobody has approved. Types that never scrape say nothing: there is no
 *  scraping to approve. Mirrors ResolveScrape in internal/defs/resolve.go. */
function applyUnapprovedScrapeNotice(typeKey: string, approval: string | undefined): void {
  if (typeKey === 'test' || typeKey === MANUAL_TYPE || typeKey === UNKNOWN_TYPE) return;
  if (scrapeSanctioned(approval)) return;
  hide('modal-session-cookie-group');
  show('modal-noapproval-group');
}

/** Session cookie field text: the optional scraping extra, or the credential
 *  itself for an API that signs in with it (auth_method session_cookie). */
function applySessionCookieLabel(required: boolean) {
  const label = document.getElementById('modal-session-cookie-label');
  const hint  = document.getElementById('modal-session-cookie-hint');
  if (label) label.innerHTML = required
    ? 'Session Cookie <span style="color:var(--red)">*</span>'
    : 'Session Cookie <span class="opt">(optional — for extended profile stats)</span>';
  if (hint) hint.innerHTML =
    (required ? 'Required: this tracker\'s API signs in with it. ' : '') +
    'Log in to the tracker → DevTools (F12) → Console → Type <em>document.cookie</em> → copy all cookies <br>-or-\n' +
    '  use the <em>Cookie-Editor</em> extension Export button → Header String\n' +
    (required ? '  Re-paste if the stats stop updating.' : '  Re-paste if profile stats stop working.');
}

function hideFormSections() {
  hide('modal-credentials-section');
  hide('modal-targets-section');
  hide('modal-manual-section');
  hide('modal-mock-group');
  hide('modal-scrape-section');
}

// ─────────────────────────────────────────────────────────────────────────────
// Enabled toggle
// ─────────────────────────────────────────────────────────────────────────────

export function toggleEnabled() {
  _modalEnabled = !_modalEnabled;
  const track = document.getElementById('modal-toggle-track');
  const label = document.getElementById('modal-toggle-label');
  if (track) setSwitch(track, _modalEnabled);
  if (label) label.textContent = _modalEnabled ? 'Enabled' : 'Disabled';
}

// ─────────────────────────────────────────────────────────────────────────────
// Open Add Modal
// ─────────────────────────────────────────────────────────────────────────────

export async function openAddModal(deps: ModalDeps) {
  clearModal();
  _selectedDef     = null;
  _selectedTypeKey = '';
  _modalEnabled    = true;
  void deps;

  setEl('modal-title',    'Add Tracker');
  setEl('modal-save-btn', 'Add Tracker');

  hide('modal-enabled-group');
  hide('modal-delete-btn');
  // Test is available in Add mode too (ad-hoc, unsaved) — modalTestTracker
  // branches on the absence of modal-tracker-id to hit /test-adhoc instead.
  show('modal-test-btn');
  hide('modal-detail-btn');
  hide('modal-test-result');

  show('modal-add-selection');
  hide('modal-add-type-group');
  hide('modal-def-header');
  hide('modal-add-divider');
  hide('modal-name-url-group');
  hideFormSections();

  applyRequiredFieldsUI([]);

  const searchEl = document.getElementById('modal-add-search') as HTMLInputElement | null;
  if (searchEl) searchEl.value = ''; // fresh, unfiltered list each open

  const defs = await ensureDefsLoaded();
  populateAddSelect(defs);
  populateTypeSelect(defs);
  checkTrackerOptOut(); // URL empty → hides any stale notice, re-enables Save

  const sel = document.getElementById('modal-add-select') as HTMLSelectElement;
  if (sel) sel.value = '';

  if (!onFormPage(NEW_TRACKER)) return; // the user went elsewhere while it loaded
  openTrackerPanel();
  // preventScroll: Back and Forward come here too, at a scroll position of their own.
  setTimeout(() => sel?.focus({ preventScroll: true }), 80);
}

// ─────────────────────────────────────────────────────────────────────────────
// Open Edit Modal
// ─────────────────────────────────────────────────────────────────────────────

// ─────────────────────────────────────────────────────────────────────────────
// Target builder (edit mode)
//
// Selecting a target group shows a read-only chip summary of that group's
// requirements (the values are loaded from the def on save — no inputs to
// keep in sync). "— manual —" shows the builder: one row per target, plus a
// picker offering every stat this tracker actually reports.
// ─────────────────────────────────────────────────────────────────────────────

// ── Manual stats (typed in by the user) ──────────────────────────────────────
//
// The same shape as the targets builder below, deliberately: rows of
// field + value with an "add" picker, so a screen that already teaches you how
// to enter a number doesn't teach it twice.

/** Stats offerable for manual entry, in the order the profile panel shows
 *  them. Derived from STAT_ROW_DEFS rather than restated, so a canonical stat
 *  added there can be typed in here without a second edit — plus "group",
 *  which that list renders in the header instead of as a row but which is
 *  worth having on a tracker whose class Yata can't read for itself. */
const MANUAL_STAT_SPECS: { key: string; label: string }[] = [
  { key: 'group', label: 'Group / class' },
  ...STAT_ROW_DEFS.map(d => ({ key: d.key, label: d.label })),
];

/** What a given stat is meant to look like. Sizes and durations are the two
 *  shapes that aren't just a number, and are exactly where a user would
 *  otherwise guess at the format. */
const MANUAL_STAT_PLACEHOLDERS: Record<string, string> = {
  uploaded: 'e.g. 5.5 TiB', downloaded: 'e.g. 1.2 TiB', buffer: 'e.g. 4.3 TiB',
  seed_size: 'e.g. 800 GiB', real_uploaded: 'e.g. 5.5 TiB', real_downloaded: 'e.g. 1.2 TiB',
  ratio: 'e.g. 4.58', real_ratio: 'e.g. 4.58', required_ratio: 'e.g. 1.0',
  avg_seed_time: 'e.g. 3M 6D', total_seedtime: 'e.g. 2Y 4M',
  group: 'e.g. Power User',
};

function manualPlaceholder(key: string): string {
  return MANUAL_STAT_PLACEHOLDERS[key] ?? 'e.g. 100';
}

function manualStatLabel(key: string): string {
  return MANUAL_STAT_SPECS.find(s => s.key === key)?.label ?? fieldLabel(key);
}

/** manual_stats as the modal opened — reseeded into the rows on open. */
let _editManualStats: Record<string, string> = {};

function manualRowHtml(key: string, value: string, editing = false): string {
  return chipItemHtml({
    kind: 'manual', key, label: manualStatLabel(key), value,
    placeholder: manualPlaceholder(key), noun: 'stat',
    removeAction: 'modalRemoveManualRow',
    editing,
  });
}

/** (Re)build the rows from a manual_stats map, in the canonical display order
 *  rather than whatever order the object arrived in. */
function renderManualRows(stats: Record<string, string>) {
  const wrap = document.getElementById('modal-manual-rows');
  if (!wrap) return;
  const order = new Map(MANUAL_STAT_SPECS.map((s, i) => [s.key, i]));
  wrap.innerHTML = Object.entries(stats)
    .filter(([, v]) => v !== '')
    .sort(([a], [b]) => (order.get(a) ?? 999) - (order.get(b) ?? 999))
    .map(([k, v]) => manualRowHtml(k, v))
    .join('');
  refreshManualAddSelect();
  wireChipItems(wrap);
  refreshManualDerived();
}

// ── Derived stats ─────────────────────────────────────────────────────────
//
// Ratio and buffer follow from uploaded and downloaded on nearly every
// tracker, so the form works them out instead of asking. They are previewed
// here and derived again on the server (models.DerivedManualStats) — the two
// formulas must agree. Nothing is saved: a typed value wins by existing, so
// "enter it yourself" just turns the preview into an ordinary row.

const DERIVED_TIPS: Record<string, string> = {
  ratio: 'Uploaded ÷ downloaded. Enter a ratio yourself if this tracker counts it differently.',
  buffer: 'Uploaded − downloaded. Enter a buffer yourself if this tracker counts it differently.',
};

/** The same two formulas as the server, from what the rows currently hold. */
function manualDerived(stats: Record<string, string>): Record<string, string> {
  const up = parseSize(stats['uploaded']);
  const down = parseSize(stats['downloaded']);
  if (up == null || down == null) return {};
  const out: Record<string, string> = {};
  if (!stats['ratio']) {
    if (down > 0) out['ratio'] = (up / down).toFixed(2);
    else if (up > 0) out['ratio'] = '∞';
  }
  if (!stats['buffer']) {
    const gib = up - down;
    const abs = Math.abs(gib);
    const size = abs < 0.005 ? '0.00 GiB' : abs >= 1024 ? `${(abs / 1024).toFixed(2)} TiB` : `${abs.toFixed(2)} GiB`;
    out['buffer'] = (gib < 0 ? '-' : '') + size;
  }
  return out;
}

/** Read the rows without committing open edits — this runs on every Done. */
function peekManualRows(): Record<string, string> {
  const out: Record<string, string> = {};
  for (const row of document.querySelectorAll<HTMLElement>('#modal-manual-rows [data-manual-key]')) {
    const key = row.dataset['manualKey'] ?? '';
    const raw = (row.querySelector<HTMLInputElement>('[data-manual-input]')?.value ?? '').trim();
    if (key && raw) out[key] = raw;
  }
  return out;
}

function refreshManualDerived(): void {
  const wrap = document.getElementById('modal-manual-derived');
  if (!wrap) return;
  const derived = manualDerived(peekManualRows());
  const keys = Object.keys(derived);
  wrap.style.display = keys.length ? '' : 'none';
  wrap.innerHTML = keys.map(k => `<div class="chip-item chip-item--derived" data-derived-key="${esc(k)}">
    <div class="chip-item-view">
      <span class="target-chip" title="${esc(DERIVED_TIPS[k] ?? '')}">
        <span class="target-chip-k">${esc(manualStatLabel(k))}</span>
        <span class="target-chip-v">${esc(derived[k])}</span>
        <span class="chip-item-by">calculated</span>
      </span>
      <span class="chip-item-acts">
        <button type="button" class="trk-act trk-act-xs" data-derived-edit="${esc(k)}" title="Enter a different value" aria-label="Enter ${esc(manualStatLabel(k))} yourself"><i class="fas fa-pen-to-square"></i></button>
      </span>
    </div>
  </div>`).join('');
  if (!wrap.dataset['derivedWired']) {
    wrap.dataset['derivedWired'] = '1';
    wrap.addEventListener('click', e => {
      const btn = (e.target as HTMLElement).closest<HTMLElement>('[data-derived-edit]');
      const key = btn?.dataset['derivedEdit'];
      if (!key) return;
      // Becomes a real row, prefilled with the calculated figure and open for
      // editing; the preview for that key disappears because it now exists.
      const rows = document.getElementById('modal-manual-rows');
      const value = wrap.querySelector<HTMLElement>(`[data-derived-key="${CSS.escape(key)}"] .target-chip-v`)?.textContent ?? '';
      if (!rows) return;
      rows.insertAdjacentHTML('beforeend', manualRowHtml(key, value, true));
      refreshManualAddSelect();
      wireChipItems(rows);
      refreshManualDerived();
      rows.querySelector<HTMLInputElement>(`[data-manual-key="${CSS.escape(key)}"] [data-chip-input]`)?.select();
    });
  }
}

/** Rebuild the "+ Add stat" picker: every offerable stat minus those added. */
function refreshManualAddSelect() {
  const sel = document.getElementById('modal-manual-add-select') as HTMLSelectElement | null;
  if (!sel) return;
  const added = new Set(
    [...document.querySelectorAll<HTMLElement>('#modal-manual-rows [data-manual-key]')]
      .map(el => el.dataset['manualKey'] ?? ''));
  fillStatPicker(sel, MANUAL_STAT_SPECS, added);
}

export function modalAddManualRow(): void {
  const sel = document.getElementById('modal-manual-add-select') as HTMLSelectElement | null;
  const wrap = document.getElementById('modal-manual-rows');
  if (!sel || !wrap || !sel.value) return;
  wrap.insertAdjacentHTML('beforeend', manualRowHtml(sel.value, '', true));
  const key = sel.value;
  refreshManualAddSelect();
  wireChipItems(wrap);
  wrap.querySelector<HTMLInputElement>(`[data-manual-key="${CSS.escape(key)}"] [data-chip-input]`)?.focus();
}

export function modalRemoveManualRow(key: string): void {
  document.querySelector(`#modal-manual-rows [data-manual-key="${CSS.escape(key)}"]`)?.remove();
  refreshManualAddSelect();
  refreshManualDerived();
}

/** The reason a 400 gives (a refused typed value names its field), or ''. */
function serverError(data: unknown): string {
  const e = (data as { error?: unknown } | undefined)?.error;
  return typeof e === 'string' ? e : '';
}

/** Read the rows back into a manual_stats map. Empty inputs are dropped, so
 *  clearing a value removes the stat — the same gesture as removing the row. */
function collectManualRows(): Record<string, string> {
  closeOpenChipEdits();
  const out: Record<string, string> = {};
  for (const row of document.querySelectorAll<HTMLElement>('#modal-manual-rows [data-manual-key]')) {
    const key = row.dataset['manualKey'] ?? '';
    const raw = (row.querySelector<HTMLInputElement>('[data-manual-input]')?.value ?? '').trim();
    if (key && raw) out[key] = raw;
  }
  return out;
}

/** Credentials for a tracker Yata never contacts: there aren't any.
 *
 *  An API key authenticates a request that is never sent, a session cookie
 *  authenticates a scrape that never runs, and "Test connection" has nothing
 *  to connect to — offering all three invites the user to hunt down tokens
 *  that will sit in the config doing nothing. Username stays: it is a label,
 *  used on the card and for the profile link, not a credential.
 *
 *  Only ever hides for manual trackers. Showing again is left to the callers
 *  that own that decision for real trackers (def cookie requirements, custom
 *  auth methods), so this can't overrule them. */
function applyManualCredentialsUI(isManual: boolean): void {
  if (!isManual) return;
  hide('modal-key-group');
  hide('modal-session-cookie-group');
  hide('modal-test-btn');
  const uHint = document.getElementById('modal-username-hint');
  if (uHint) uHint.textContent = 'Your name on this tracker. Shown on its card — nothing is fetched with it.';
}

/** Show the section for a manual-entry tracker, and for any other tracker
 *  that already has typed-in values — otherwise switching a tracker's type
 *  away from manual would strand its numbers somewhere they can't be reached
 *  or cleared. */
function setupManualSection(typeKey: string, stats: Record<string, string> | undefined) {
  _editManualStats = stats ?? {};
  const isManual = typeKey === MANUAL_TYPE;
  applyManualCredentialsUI(isManual);
  const visible = isManual || Object.keys(_editManualStats).length > 0;
  const section = document.getElementById('modal-manual-section');
  if (section) section.style.display = visible ? '' : 'none';
  if (!visible) return;

  const hint = document.getElementById('modal-manual-hint');
  if (hint) {
    hint.textContent = typeKey === MANUAL_TYPE
      ? 'Yata never contacts this tracker — these are the numbers it shows. Ratio and buffer are worked out from uploaded and downloaded unless you enter them. Each save is recorded, so history and charts build up over time.'
      : "Typed-in values for this tracker. They fill only the stats its API and profile page don't report — anything fetched wins over what you enter here.";
  }
  renderManualRows(_editManualStats);
}

let _targetSpecs: TargetSpec[] = [];             // available for the open tracker
let _editTargets: Record<string, string> = {};   // targets when the modal opened
let _editDeadlines: Record<string, string> = {}; // target_deadlines when the modal opened
let _editJoinDate = '';                          // merged/manual join_date — feeds the default-deadline rule

/** Every target row EXCEPT account age gets an optional goal-date control
 *  (small icon button; the date editor pops on demand so the value stays
 *  readable) — reaching an age by a date is arbitrary (see the plan), so
 *  "days" never gets one. Empty inputs prefill on first focus via
 *  wireTargetDeadlinePrefill; clearing removes the deadline on save. */
/** A goal date as it reads in the chip: "by 3 Mar 2027". */
function goalDateLabel(iso: string): string {
  if (!iso) return '';
  const d = new Date(`${iso}T00:00:00`);
  if (isNaN(d.getTime())) return '';
  return `by ${d.toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' })}`;
}

/**
 * One manual target, in two states that both live in the DOM at once.
 *
 * A set target reads as a chip — the same chip a group's requirements are
 * drawn with, because they are the same kind of fact and looked like two
 * unrelated features when one was chips and the other was a column of text
 * boxes. The boxes only appear for the target being edited.
 *
 * The edit half is never removed, only hidden: collectTargetRows and
 * collectTargetDeadlines read their values straight out of the DOM, and a
 * hidden input still carries its value. That keeps saving untouched by this
 * change.
 */
/**
 * The shared shell for a key/value item that reads as a chip until you edit
 * it. Targets and manual stats are the same shape — a stat, a value you typed,
 * and add/remove — so they get the same treatment rather than one being chips
 * and the other a column of text boxes.
 *
 * `dataAttr` is what identifies the item ("target" / "manual"), and the input
 * carries `data-<dataAttr>-input`, because both collectors read their values
 * straight out of the DOM.
 */
function chipItemHtml(o: {
  kind: 'target' | 'manual';
  key: string;
  label: string;
  hint?: string;
  value: string;
  placeholder: string;
  noun: string;              // "target" / "stat", for the button labels
  removeAction: string;      // what the × and trash name in data-click
  chipExtraHtml?: string;    // trailing chip content (a goal date)
  editExtraHtml?: string;    // extra control in the fields row (the date picker)
  editing: boolean;
}): string {
  const { kind, key, label, value, editing } = o;
  const titleAttr = o.hint ? ` title="${esc(o.hint)}"` : '';
  return `<div class="chip-item" data-${kind}-key="${esc(key)}" data-editing="${editing ? '1' : '0'}">
    <div class="chip-item-view"${editing ? ' hidden' : ''}>
      <span class="target-chip"${titleAttr}>
        <span class="target-chip-k">${esc(label)}</span>
        <span class="target-chip-v" data-chip-value>${esc(value)}</span>
      </span>
      ${o.chipExtraHtml ?? ''}
      <span class="chip-item-acts">
        <button type="button" class="trk-act trk-act-xs" data-chip-edit title="Edit this ${esc(o.noun)}" aria-label="Edit ${esc(label)}"><i class="fas fa-pen-to-square"></i></button>
        <button type="button" class="trk-act trk-act-xs trk-act-danger" title="Remove this ${esc(o.noun)}" aria-label="Remove ${esc(label)}" data-click="${o.removeAction}" data-id="${esc(key)}"><i class="fas fa-trash"></i></button>
      </span>
    </div>
    <div class="chip-item-edit"${editing ? '' : ' hidden'}>
      <span class="target-edit-label"${titleAttr}>${esc(label)}</span>
      <input class="form-input" type="text" data-${kind}-input data-chip-input placeholder="${esc(o.placeholder)}" value="${esc(value)}"/>
      ${o.editExtraHtml ?? ''}
      <button type="button" class="btn btn-ghost btn-sm" data-chip-done title="Done editing">Done</button>
      <button type="button" class="btn btn-ghost btn-icon btn-sm target-edit-remove" title="Remove ${esc(o.noun)}" data-click="${o.removeAction}" data-id="${esc(key)}">&times;</button>
      <span class="chip-item-err" data-chip-err hidden></span>
    </div>
  </div>`;
}

/** Read a chip's typed value against its shape and show the result in place:
 *  a readable value is rewritten in its canonical form ("200g" → "200.00 GB",
 *  "3 months" → "3M"), an unreadable one is flagged under the row. Returns
 *  whether the value can be kept. An empty value is fine here — it means
 *  "remove", and setChipEditing handles that. */
export function normalizeChipInput(item: HTMLElement): boolean {
  const input = item.querySelector<HTMLInputElement>('[data-chip-input]');
  if (!input) return true;
  const shape = 'targetKey' in item.dataset
    ? targetShape(item.dataset['targetKey'] ?? '')
    : manualShape(item.dataset['manualKey'] ?? '');
  return checkValue(input, item.querySelector<HTMLElement>('[data-chip-err]'), shape);
}

function targetRowHtml(key: string, value: string, deadline: string, editing = false): string {
  const spec = targetSpecFor(key, _targetSpecs);
  const dateLabel = goalDateLabel(deadline);
  return chipItemHtml({
    kind: 'target', key, label: spec.label, hint: spec.hint, value,
    placeholder: spec.placeholder, noun: 'target',
    removeAction: 'modalRemoveTargetRow',
    chipExtraHtml: `<span class="chip-item-by" data-chip-date${dateLabel ? '' : ' hidden'}>${esc(dateLabel)}</span>`,
    editExtraHtml: goalDateControlHtml(key, deadline),
    editing,
  });
}

/** Flip one item between its chip and its fields, keeping the chip's text in
 *  step with whatever was typed. Shared by targets and manual stats. Closing
 *  first reads the value against its shape; a value that fails stays open
 *  with the reason under it, and false comes back so a save can stop. */
function setChipEditing(item: HTMLElement, editing: boolean): boolean {
  const view = item.querySelector<HTMLElement>('.chip-item-view');
  const edit = item.querySelector<HTMLElement>('.chip-item-edit');
  if (!view || !edit) return true;
  if (!editing) {
    if (!normalizeChipInput(item)) {
      item.querySelector<HTMLInputElement>('[data-chip-input]')?.focus();
      return false;
    }
    const value = item.querySelector<HTMLInputElement>('[data-chip-input]')?.value.trim() ?? '';
    // An empty value is not a target or a stat, and both collectors drop it
    // anyway — better to drop it where the user can see it happen.
    if (!value) {
      const isTarget = 'targetKey' in item.dataset;
      item.remove();
      if (isTarget) refreshTargetAddSelect(); else { refreshManualAddSelect(); refreshManualDerived(); }
      return true;
    }
    const chip = item.querySelector<HTMLElement>('[data-chip-value]');
    if (chip) chip.textContent = value;
    const iso = item.querySelector<HTMLInputElement>('[data-target-deadline]')?.value ?? '';
    const dateEl = item.querySelector<HTMLElement>('[data-chip-date]');
    if (dateEl) {
      const label = goalDateLabel(iso);
      dateEl.textContent = label;
      dateEl.hidden = !label;
    }
  }
  view.hidden = editing;
  edit.hidden = !editing;
  // The chips flow along a row; the one being edited takes a full row to
  // itself, because a text field and a date picker do not belong in a wrap.
  item.dataset['editing'] = editing ? '1' : '0';
  if (editing) item.querySelector<HTMLInputElement>('[data-chip-input]')?.focus();
  else if ('manualKey' in item.dataset) refreshManualDerived();
  return true;
}

/** Edit / Done, delegated on the container so it survives every rebuild.
 *  Guarded per container, since there are two of them on the panel. */
function wireChipItems(wrap: HTMLElement): void {
  if (wrap.dataset['chipWired']) return;
  wrap.dataset['chipWired'] = '1';
  wrap.addEventListener('click', e => {
    const el = e.target as HTMLElement;
    const editBtn = el.closest<HTMLElement>('[data-chip-edit]');
    if (editBtn) {
      const item = editBtn.closest<HTMLElement>('.chip-item');
      if (item) setChipEditing(item, true);
      return;
    }
    const doneBtn = el.closest<HTMLElement>('[data-chip-done]');
    if (doneBtn) {
      const item = doneBtn.closest<HTMLElement>('.chip-item');
      if (item) setChipEditing(item, false);
    }
  });
  // Enter commits the item rather than submitting the panel.
  wrap.addEventListener('keydown', e => {
    if ((e as KeyboardEvent).key !== 'Enter') return;
    const input = (e.target as HTMLElement).closest<HTMLElement>('[data-chip-input]');
    if (!input) return;
    e.preventDefault();
    const item = input.closest<HTMLElement>('.chip-item');
    if (item) setChipEditing(item, false);
  });
  // Leaving the field rewrites what was typed in its canonical form, or says
  // what was expected — before Done, so the correction is seen while the
  // value is still in front of the user.
  wrap.addEventListener('focusout', e => {
    const input = (e.target as HTMLElement).closest<HTMLElement>('[data-chip-input]');
    const item = input?.closest<HTMLElement>('.chip-item');
    if (item) normalizeChipInput(item);
  });
}

/** Commit every item still open for editing, in both containers. False when
 *  one holds a value that cannot be kept — it stays open, flagged, and the
 *  caller must not save. */
function closeOpenChipEdits(): boolean {
  let ok = true;
  for (const item of document.querySelectorAll<HTMLElement>('#modal-target-rows .chip-item, #modal-manual-rows .chip-item')) {
    const edit = item.querySelector<HTMLElement>('.chip-item-edit');
    if (edit && !edit.hidden && !setChipEditing(item, false)) ok = false;
  }
  return ok;
}

/** (Re)build the manual rows from a targets map. */
function renderTargetRows(targets: Record<string, string>) {
  const wrap = document.getElementById('modal-target-rows');
  if (!wrap) return;
  wrap.innerHTML = Object.entries(targets)
    .filter(([k, v]) => v !== '' && !k.startsWith('count:'))
    .map(([k, v]) => targetRowHtml(k, targetDisplayValue(k, v), _editDeadlines[k] ?? ''))
    .join('');
  refreshTargetAddSelect();
  wireGoalDatePrefill(wrap, () => _editJoinDate || undefined);
  wireChipItems(wrap);
  wireGoalDateUI(wrap);
}

/** Rebuild the "+ Add target" picker: available specs minus rows already added. */
function refreshTargetAddSelect() {
  const sel = document.getElementById('modal-target-add-select') as HTMLSelectElement | null;
  const rows = document.getElementById('modal-target-rows');
  if (sel && rows) fillStatPicker(sel, _targetSpecs, targetKeys(rows));
}

export function modalAddTargetRow(): void {
  const sel = document.getElementById('modal-target-add-select') as HTMLSelectElement | null;
  const wrap = document.getElementById('modal-target-rows');
  if (!sel || !wrap || !sel.value) return;
  wrap.insertAdjacentHTML('beforeend', targetRowHtml(sel.value, '', '', true));
  refreshTargetAddSelect();
  wireChipItems(wrap);
  wrap.querySelector<HTMLInputElement>(`[data-target-key="${CSS.escape(sel.value)}"] [data-target-input]`)?.focus();
}

export function modalRemoveTargetRow(key: string): void {
  document.querySelector(`#modal-target-rows [data-target-key="${CSS.escape(key)}"]`)?.remove();
  refreshTargetAddSelect();
}



/** Switch the targets section between group-summary and manual-builder mode. */
function setTargetsMode(groupName: string, trackerKey: string) {
  const builder = document.getElementById('modal-target-builder');
  if (groupName) {
    renderGroupHint(trackerKey, groupName);
    if (builder) builder.style.display = 'none';
  } else {
    renderGroupHint('', '');
    if (builder) builder.style.display = '';
    // Only seed rows when the builder is empty, so toggling group ↔ manual
    // doesn't wipe in-progress edits.
    if (!document.querySelector('#modal-target-rows [data-target-key]')) {
      renderTargetRows(_editTargets);
    } else {
      refreshTargetAddSelect();
    }
  }
}

export function openEditModal(
  id: string,
  trackers: Tracker[],
  statsMap: StatsMap,
  settings: AppSettings,
  deps: EditDeps,
) {
  const t = trackers.find(x => x.id === id);
  if (!t) return;
  void settings;
  clearModal();

  setEl('modal-title',    'Edit Tracker');
  setEl('modal-save-btn', 'Save Changes');
  setVal('modal-tracker-id', t.id);
  setVal('modal-name', t.name);
  setVal('modal-url',  t.url);
  _editStoredUrl = t.url;
  setVal('modal-username', t.username ?? '');
  setVal('modal-joindate', t.join_date ?? '');

  // Required fields (e.g. gazelle username) + opt-out check for this URL.
  applyRequiredFieldsUI(t.required_fields ?? typeRequiredFields(t.type));
  setupEditTypeSection(t);
  setupManualSection(t.type, t.manual_stats);

  // API key — the mask sentinel means "unchanged"; clearing the field removes the key.
  setVal('modal-key', t.has_key ? (t.api_key_masked || MASKED_KEY) : '');
  setPlaceholder('modal-key', t.has_key ? `${MASKED_KEY} = keep current key` : 'Your API token');

  setVal('modal-session-cookie', t.has_session ? MASKED_KEY : '');
  setPlaceholder('modal-session-cookie',
    t.has_session ? `${MASKED_KEY} = keep current cookie` : 'Paste cookie string from browser DevTools');
  // Best-effort default before defs are confirmed loaded: visible unless
  // this is a known API-only tracker. Settled authoritatively below once
  // defs.needs_session_cookie is available — in BOTH directions, so a wrong
  // initial guess (a custom def whose API authenticates by cookie) gets
  // corrected instead of staying stuck hidden.
  // required_fields carries the API's own need for the cookie, from the def or
  // the type, so a tracker that is never scraped still shows its credential.
  const apiNeedsCookie = !!t.required_fields?.includes('session_cookie');
  if ((t.supports_html_scrape === false && !apiNeedsCookie) || t.type === MANUAL_TYPE) hide('modal-session-cookie-group');
  else show('modal-session-cookie-group');

  void ensureDefsLoaded().then(() => {
    checkTrackerOptOut();
    // A manual tracker has no def to consult and nothing to send a cookie to,
    // so this pass must not be allowed to hand it one back.
    if (t.type === MANUAL_TYPE) return;
    if (t.supports_html_scrape === false) {
      const editDefInfo = _defsCache?.trackers.find(dd => dd.key === t.def_key);
      if (editDefInfo?.needs_session_cookie || apiNeedsCookie) show('modal-session-cookie-group');
      else hide('modal-session-cookie-group');
    }
  });

  // Tracker-specific API key label/hint — only for custom-type trackers.
  if (t.type === 'custom') {
    const editDef = _defsCache?.trackers.find(d => d.key === t.def_key);
    if (editDef) applyCustomCredentialLabels(editDef, t.api_key_hint);
    else resetCustomCredentialLabels(t.api_key_hint);
  } else {
    resetStandardCredentialLabels(t.type);
  }

  // Per-tracker scraping section (interval, daily cap, auto-calc, API-only).
  setupScrapeSection(t);

  // Targets — group summary vs manual builder. The builder's stat picker
  // offers whatever this tracker actually reports.
  const tKey = t.def_key;
  _editTargets = { ...(t.targets ?? {}) };
  _editDeadlines = { ...(t.target_deadlines ?? {}) };
  // join_date feeds the default-deadline rule: merged (API/scrape) first,
  // falling back to the tracker's own manually-entered fallback.
  _editJoinDate = joinDateOf(t, statsMap[t.id]) ?? '';
  _targetSpecs = buildAvailableTargetSpecs(t, statsMap[t.id]);
  const rowsWrap = document.getElementById('modal-target-rows');
  if (rowsWrap) rowsWrap.innerHTML = ''; // fresh per tracker — setTargetsMode reseeds

  const tKeyGroups = tKey ? (groupDefs[tKey] ?? []) : [];
  const groupRow = document.getElementById('modal-target-group-row');
  const groupSel = document.getElementById('modal-target-group-select') as HTMLSelectElement | null;
  if (groupRow && groupSel && tKeyGroups.length) {
    groupRow.style.display = '';
    groupRow.dataset['trackerKey'] = tKey;
    // Resolve live group from the merged stats fields
    const liveGroup = strOf(statsMap[t.id], 'group');
    // Rebuild options
    while (groupSel.options.length > 1) groupSel.remove(1);
    for (const g of tKeyGroups) {
      const opt = document.createElement('option');
      opt.value = g.name;
      const isCurrent = !!(liveGroup && g.name === liveGroup);
      opt.style.color = isCurrent ? 'var(--amber)' : '';
      opt.textContent = isCurrent ? `★ ${g.name} (current)` : g.name;
      if (g.name === t.target_group) opt.selected = true;
      groupSel.appendChild(opt);
    }
    if (!t.target_group) groupSel.value = '';
    groupSel.onchange = () => setTargetsMode(groupSel.value, tKey);
    setTargetsMode(t.target_group ?? '', tKey);
  } else {
    // No group defs — manual builder only.
    if (groupRow) groupRow.style.display = 'none';
    setTargetsMode('', tKey);
  }

  // Edit mode: hide add-selection, show everything directly
  hide('modal-add-selection');
  show('modal-name-url-group');
  show('modal-credentials-section');
  show('modal-targets-section');
  show('modal-enabled-group');
  show('modal-delete-btn');
  show('modal-test-btn');
  show('modal-detail-btn');
  hide('modal-test-result'); // clear any stale result from a previous tracker

  _modalEnabled = t.enabled;
  const track = document.getElementById('modal-toggle-track');
  const label = document.getElementById('modal-toggle-label');
  if (track) setSwitch(track, _modalEnabled);
  if (label) label.textContent = _modalEnabled ? 'Enabled' : 'Disabled';

  if (t.type === 'test') {
    show('modal-mock-group');
    hide('modal-username-group');
    hide('modal-joindate-group');
    hide('modal-key-group');
    hide('modal-session-cookie-group');
    populateScenarioSelect(t.mock_scenario, () => switchMockScenario(t.id, trackers, deps));
  } else {
    hide('modal-mock-group');
    show('modal-joindate-group');
    // Re-show the key field explicitly — a prior add-flow visit (test type,
    // or a def that hid it) leaves it display:none otherwise.
    show('modal-key-group');
    show('modal-username-group');
  }

  // Genuinely the last word on credentials: the blocks above re-show the key
  // field and Test connection unconditionally, so a manual tracker has to be
  // stripped of them after all of that, not before.
  applyManualCredentialsUI(t.type === MANUAL_TYPE);

  _editBaseline = readTrackerForm(false, false, getVal('modal-name'), getVal('modal-url'));
  // These two pickers fill in after a fetch, so read what they will show.
  if (_editTypeTrackerId && t.type) _editBaseline.type = t.type;
  else delete _editBaseline.type;
  if (_editBaseline.mock_scenario !== undefined) _editBaseline.mock_scenario = t.mock_scenario || 'healthy';

  openTrackerPanel();
  setTimeout(() => (document.getElementById('modal-name') as HTMLInputElement)?.focus({ preventScroll: true }), 80);
}

/** Configure the per-tracker scraping section for the tracker being edited. */
function setupScrapeSection(t: Tracker) {
  // Demo/test trackers never scrape — no section. Nor do manual-entry
  // trackers, which Yata never contacts at all: showing them a greyed-out
  // API-only toggle and two scrape-limit boxes implies there is traffic to
  // limit. Hiding it also keeps saveTracker from sending api_only and the
  // interval fields, which are meaningless on a tracker with no requests.
  if (t.type === 'test' || t.type === MANUAL_TYPE) { hide('modal-scrape-section'); return; }
  show('modal-scrape-section');

  // Effective floor the user can't go below = max(60, operator request).
  _scrapeFloor = Math.max(60, t.tracker_min_interval || 0);
  _scrapeCap   = t.tracker_max_per_day || 0;
  // A def that forbids scraping (skip/disable) makes the tracker API-only —
  // force the toggle on and lock it.
  _apiOnlyLocked = t.supports_html_scrape === false;

  setVal('modal-min-scrape-interval', t.min_scrape_interval_minutes ? String(t.min_scrape_interval_minutes) : '');
  setVal('modal-max-scrapes', t.max_scrapes_per_day ? String(t.max_scrapes_per_day) : '');
  const autoCb = document.getElementById('modal-auto-interval') as HTMLInputElement | null;
  if (autoCb) autoCb.checked = !!t.auto_interval;

  const intervalInput = document.getElementById('modal-min-scrape-interval') as HTMLInputElement | null;
  if (intervalInput) intervalInput.min = String(_scrapeFloor);
  const maxScrapesInput = document.getElementById('modal-max-scrapes') as HTMLInputElement | null;
  if (maxScrapesInput) {
    if (_scrapeCap > 0) maxScrapesInput.max = String(_scrapeCap);
    else maxScrapesInput.removeAttribute('max');
  }

  const apiOnlyOn = _apiOnlyLocked || !!t.api_only;
  const track = document.getElementById('modal-api-only-track');
  if (track) setSwitch(track, apiOnlyOn);
  const apiHint = document.getElementById('modal-api-only-hint');
  if (apiHint) {
    apiHint.textContent = t.scrape_not_approved
      ? 'This tracker is API-only — its staff haven’t approved scraping.'
      : _apiOnlyLocked
      ? 'This tracker is API-only — its definition does not support profile scraping.'
      : 'Only use the tracker API for this tracker — never scrape the profile page.';
  }
  const apiLabel = document.getElementById('modal-api-only-label');
  if (apiLabel) apiLabel.style.opacity = _apiOnlyLocked ? '0.7' : '';

  renderScrapeReq(t);
  applyScrapeLockState();
  modalValidateInterval();
  modalValidateMaxScrapes();
}

/** Operator-requested limits above the fields. Informational (amber, info
 *  icon) — NOT an error: nothing here blocks saving. Red is reserved for the
 *  blocking validation messages under the inputs, so users don't read a
 *  def-level request as "my save is being rejected". */
function renderScrapeReq(t: Tracker) {
  const el = document.getElementById('modal-scrape-req');
  if (!el) return;
  const parts: string[] = [];
  if (t.tracker_min_interval) parts.push(`requests ≥ ${t.tracker_min_interval} min between scrapes`);
  if (t.tracker_max_per_day)  parts.push(`max ${t.tracker_max_per_day} scrapes/day`);
  if (!parts.length) { el.style.display = 'none'; return; }
  el.innerHTML = `<i class="fas fa-circle-info" style="margin-right:6px"></i>This tracker operator ${parts.join(' · ')}. Applied automatically — your values below can only add further limits.`;
  el.style.display = '';
}

/** Grey out + disable the scrape options when API-only is on; lock the interval
 *  input when auto-calculate is checked. */
function applyScrapeLockState() {
  const apiOnly = document.getElementById('modal-api-only-track')?.classList.contains('on') ?? false;
  const opts = document.getElementById('modal-scrape-opts');
  if (opts) opts.style.opacity = apiOnly ? '0.45' : '';

  const autoCb = document.getElementById('modal-auto-interval') as HTMLInputElement | null;
  const autoOn = !!autoCb?.checked;
  const intervalInput = document.getElementById('modal-min-scrape-interval') as HTMLInputElement | null;
  const maxInput = document.getElementById('modal-max-scrapes') as HTMLInputElement | null;
  const lock = document.getElementById('modal-min-scrape-lock');

  if (maxInput) maxInput.disabled = apiOnly;
  if (autoCb) autoCb.disabled = apiOnly;
  if (intervalInput) intervalInput.disabled = apiOnly || autoOn;
  if (lock) lock.style.display = (autoOn && !apiOnly) ? '' : 'none';

  if (autoOn && !apiOnly) recomputeAutoInterval();
}

/** Derive the interval from the per-tracker daily cap (1440/cap, floored). */
function recomputeAutoInterval() {
  const max = parseInt(getVal('modal-max-scrapes'), 10) || 0;
  const intervalInput = document.getElementById('modal-min-scrape-interval') as HTMLInputElement | null;
  if (!intervalInput) return;
  if (max > 0) intervalInput.value = String(Math.max(_scrapeFloor, Math.floor(1440 / max)));
  modalValidateInterval();
}

/** Toggle the per-tracker API-only setting (no-op when locked by the def). */
export function modalToggleApiOnly() {
  if (_apiOnlyLocked) return;
  const track = document.getElementById('modal-api-only-track');
  if (!track) return;
  flipSwitch(track);
  applyScrapeLockState();
  modalValidateInterval();
  modalValidateMaxScrapes();
}

export function modalOnAutoIntervalChange() { applyScrapeLockState(); }
export function modalOnMaxScrapesChange() {
  const autoOn = (document.getElementById('modal-auto-interval') as HTMLInputElement | null)?.checked;
  if (autoOn) recomputeAutoInterval();
  modalValidateMaxScrapes();
}

/** Disable Save while either scrape field is red-flagged. */
function updateScrapeSaveLock() {
  const saveBtn = document.getElementById('modal-save-btn') as HTMLButtonElement | null;
  if (!saveBtn) return;
  saveBtn.disabled = ['modal-min-scrape-interval', 'modal-max-scrapes']
    .some(id => document.getElementById(id)?.classList.contains('input-error'));
}

/** Validate the interval against the floor; red + blocks save when too low.
 *  Returns true when valid (or not applicable). */
export function modalValidateInterval(): boolean {
  const input = document.getElementById('modal-min-scrape-interval') as HTMLInputElement | null;
  const errEl = document.getElementById('modal-min-scrape-error');
  if (!input) return true;
  const apiOnly = document.getElementById('modal-api-only-track')?.classList.contains('on') ?? false;
  const v = parseInt(input.value, 10);
  // Invalid only when a non-zero interval below the floor is entered while
  // scraping is active (0 = use global, API-only = not applicable).
  const invalid = !apiOnly && !isNaN(v) && v > 0 && v < _scrapeFloor;
  input.classList.toggle('input-error', invalid);
  if (errEl) {
    if (invalid) { errEl.textContent = `Must be at least ${_scrapeFloor} min (tracker minimum). Use 0 for the global default.`; errEl.style.display = ''; }
    else errEl.style.display = 'none';
  }
  updateScrapeSaveLock();
  return !invalid;
}

/** Validate the daily cap against the operator maximum; red + blocks save when
 *  above it. Returns true when valid (or not applicable). */
export function modalValidateMaxScrapes(): boolean {
  const input = document.getElementById('modal-max-scrapes') as HTMLInputElement | null;
  const errEl = document.getElementById('modal-max-scrapes-error');
  if (!input) return true;
  const apiOnly = document.getElementById('modal-api-only-track')?.classList.contains('on') ?? false;
  const v = parseInt(input.value, 10);
  // Invalid only when a non-zero cap above the operator maximum is entered
  // while scraping is active (0 = no extra cap, API-only = not applicable).
  const invalid = !apiOnly && _scrapeCap > 0 && !isNaN(v) && v > _scrapeCap;
  input.classList.toggle('input-error', invalid);
  if (errEl) {
    if (invalid) { errEl.textContent = `Must be at most ${_scrapeCap} per day (tracker maximum). Use 0 to follow the tracker's cap.`; errEl.style.display = ''; }
    else errEl.style.display = 'none';
  }
  updateScrapeSaveLock();
  return !invalid;
}

// ─────────────────────────────────────────────────────────────────────────────
// Connectivity test (edit panel "Test connection" button)
// ─────────────────────────────────────────────────────────────────────────────

/** Build the test-body overrides from the CURRENT edit-panel form values, so
 *  Test checks what's about to be saved rather than only what's stored. A
 *  field still showing the MASKED_KEY sentinel means the user hasn't
 *  touched it — omit it so the backend falls back to the stored value; any
 *  other value (including "") is a live override. */
function gatherTestOverrides(): TrackerTestOverrides {
  const overrides: TrackerTestOverrides = {
    username: getVal('modal-username'),
    url: getVal('modal-url'),
  };
  const key = getVal('modal-key');
  if (key !== MASKED_KEY) overrides.api_key = key;
  const cookie = getVal('modal-session-cookie');
  if (cookie !== MASKED_KEY) overrides.session_cookie = cookie;
  return overrides;
}

/** Build the /test-adhoc payload from the Add-tracker form — no tracker
 *  exists yet, so there's no masked sentinel to worry about; everything
 *  currently typed is sent as-is. */
function gatherAdhocPayload(): TrackerPayload {
  const type = _selectedDef?.type || _selectedTypeKey || undefined;
  return {
    url: getVal('modal-url'),
    api_key: getVal('modal-key'),
    session_cookie: getVal('modal-session-cookie'),
    username: getVal('modal-username'),
    ...(type ? { type } : {}),
  };
}

/** Run a live API + profile-scrape test and render the detailed per-method
 *  result inline above the footer, so the user can see exactly whether the
 *  API, the scrape cookie, or both are working. Edit mode tests the CURRENT
 *  form values against the saved tracker (gatherTestOverrides); Add mode
 *  (no modal-tracker-id yet) runs an ad-hoc test of the whole form — nothing
 *  is saved either way. */
export async function modalTestTracker(): Promise<void> {
  const id = getVal('modal-tracker-id');
  const panel = document.getElementById('modal-test-result');
  const btn = document.getElementById('modal-test-btn') as HTMLButtonElement | null;
  if (!panel) return;

  if (!id && !getVal('modal-url')) {
    panel.style.display = '';
    panel.innerHTML = `<div class="trk-test-row fail"><i class="fas fa-circle-xmark"></i> <span class="trk-test-word">Enter a URL first.</span></div>`;
    return;
  }

  panel.style.display = '';
  panel.innerHTML = `<div class="trk-test-row"><i class="fas fa-spinner fa-spin"></i> <span class="trk-test-word">Testing API &amp; profile scrape…</span></div>`;
  if (btn) btn.disabled = true;
  const ticket = _panel.ticket();
  const { ok, data } = id
    ? await api.testTracker(id, gatherTestOverrides())
    : await api.testTrackerAdhoc(gatherAdhocPayload());
  // Closed, or another tracker opened, while it ran: the result is not this
  // panel's, and its button already belongs to the new one.
  if (!_panel.current(ticket)) return;
  if (btn) btn.disabled = false;
  panel.innerHTML = (ok && data)
    ? renderTestDetail(data)
    : `<div class="trk-test-row fail"><i class="fas fa-circle-xmark"></i> <span class="trk-test-word">Could not run the test.</span></div>`;
}

// ─────────────────────────────────────────────────────────────────────────────
// Save Tracker
// ─────────────────────────────────────────────────────────────────────────────

/** Confirm a save on the button itself. The panel no longer closes, so the
 *  toast is the only other signal and it is easy to miss when your eyes are on
 *  the field you just changed. */
function markSaved(): void {
  const btn = document.getElementById('modal-save-btn');
  if (!btn) return;
  const original = btn.dataset['label'] ?? btn.textContent ?? 'Save Changes';
  btn.dataset['label'] = original;
  btn.textContent = 'Saved ✓';
  btn.classList.add('is-saved');
  window.clearTimeout(Number(btn.dataset['savedTimer'] ?? 0));
  btn.dataset['savedTimer'] = String(window.setTimeout(() => {
    btn.textContent = btn.dataset['label'] ?? 'Save Changes';
    btn.classList.remove('is-saved');
  }, 1600));
}

/** After a save the stored key and cookie are what was sent, so put the
 *  panel back into the state a fresh open would give it: the mask sentinel,
 *  meaning "unchanged". Without this a second save re-sends the plaintext, and
 *  the panel keeps a secret on screen for as long as it is left open. A secret
 *  the server no longer holds (`saved`) empties its field. A field edited while
 *  the save was in flight keeps the new edit. Returns each field's new
 *  "unchanged" value, for the baseline. */
function remaskSecrets(saved: Tracker | undefined, sent: { key: string; cookie: string }): { key: string; cookie: string } {
  const fields: [string, boolean | undefined, string, string][] = [
    ['modal-key', saved?.has_key, 'Your API token', sent.key],
    ['modal-session-cookie', saved?.has_session, 'Paste cookie string from browser DevTools', sent.cookie],
  ];
  const now: string[] = [];
  for (const [id, stored, emptyPlaceholder, submitted] of fields) {
    const v = stored === false ? '' : (submitted ? MASKED_KEY : '');
    now.push(v);
    const el = document.getElementById(id) as HTMLInputElement | null;
    if (!el || el.value !== submitted) continue;
    el.value = v;
    if (stored === false) el.placeholder = emptyPlaceholder;
  }
  if (saved) _editStoredUrl = saved.url;
  checkUrlCredentialHint();
  return { key: now[0] ?? '', cookie: now[1] ?? '' };
}

/** The tracker form as a request body: every field it shows. Reads only;
 *  saveTracker does the checks and messages first. */
function readTrackerForm(isNew: boolean, isDemo: boolean, name: string, url: string): TrackerPayload {
  // Build the targets map. Group selected → the group's base requirements
  // from the def (nothing to type); manual → the builder rows. In add mode
  // the section is hidden and targets start empty — set them later from the
  // dashboard pencil or the edit screen.
  const targetsVisible = document.getElementById('modal-targets-section')?.style.display !== 'none';
  const groupRowEl = document.getElementById('modal-target-group-row');
  const groupSelEl = document.getElementById('modal-target-group-select') as HTMLSelectElement | null;
  const chosenGroup = (targetsVisible && groupRowEl?.style.display !== 'none')
    ? (groupSelEl?.value ?? '') : '';
  let targets: Record<string, string> | undefined = {};
  // Manual mode reads per-row deadline inputs; group mode reads the ONE
  // whole-group goal date from the hint panel and fans it out per key —
  // empty means no goal (clears old per-key deadlines: the control shows
  // the state, so what you see is what gets saved).
  let targetDeadlines: Record<string, string> | undefined;
  if (chosenGroup) {
    const g = findGroupDef(groupDefs, groupRowEl?.dataset?.['trackerKey'] ?? '', chosenGroup);
    // Def group missing (renamed/removed) → omit targets, keeping the stored
    // values rather than wiping them.
    targets = g ? groupRequirementsToTargets(g.requirements) : undefined;
    if (g && targets) {
      const date = document.querySelector<HTMLInputElement>('#modal-target-group-hint [data-target-deadline]')?.value ?? '';
      targetDeadlines = date ? fanDeadline(targets, date) : {};
    }
  } else if (targetsVisible) {
    const rows = document.getElementById('modal-target-rows')!;
    closeOpenChipEdits();
    targets = readTargets(rows);
    targetDeadlines = readDeadlines(rows);
  }

  const cookieVal   = getVal('modal-session-cookie');
  // On add, the type comes from the chosen def or the type dropdown. On edit
  // it is only sent for def-less trackers, where the picker is shown — the
  // backend re-asserts the def's type for everything else regardless.
  const trackerType = isNew
    ? (_selectedDef?.type || _selectedTypeKey || undefined)
    : (_editTypeTrackerId ? (getVal('modal-edit-type') || undefined) : undefined);
  const minScrape   = parseInt(getVal('modal-min-scrape-interval'), 10);
  const scrapeVisible = document.getElementById('modal-scrape-section')?.style.display !== 'none';
  // Only send manual stats when the editor is on screen. A hidden section has
  // no rows, and sending an empty map would wipe stored values for every
  // tracker that doesn't show it.
  const manualVisible = document.getElementById('modal-manual-section')?.style.display !== 'none';

  const payload: TrackerPayload = {
    name, url, enabled: _modalEnabled,
    api_key:  getVal('modal-key'),        // MASKED_KEY sentinel = unchanged
    username: getVal('modal-username'),
    // MASKED_KEY = unchanged; '' clears. On edit the field is always read and
    // the baseline decides whether it is sent.
    ...(cookieVal || !isNew ? { session_cookie: cookieVal } : {}),
    min_scrape_interval_minutes: !isNaN(minScrape) && minScrape > 0 ? minScrape : 0,
    ...(targets !== undefined ? { targets } : {}),
    target_group: chosenGroup,
    ...(targetDeadlines !== undefined ? { target_deadlines: targetDeadlines } : {}),
    join_date: getVal('modal-joindate'),
    ...(trackerType ? { type: trackerType } : {}),
    ...(manualVisible ? { manual_stats: collectManualRows() } : {}),
  };

  // Per-tracker scrape options (only when the section is shown — edit mode).
  if (scrapeVisible) {
    const maxScrape = parseInt(getVal('modal-max-scrapes'), 10);
    payload.max_scrapes_per_day = !isNaN(maxScrape) && maxScrape > 0 ? maxScrape : 0;
    payload.auto_interval = !!(document.getElementById('modal-auto-interval') as HTMLInputElement | null)?.checked;
    // When the def forbids scraping the toggle is forced ON for display only —
    // don't persist that visual state (omit → backend keeps the stored value).
    // Persisting it would bake api_only=true into the tracker, which outlives
    // a later def change that re-allows scraping.
    if (!_apiOnlyLocked) {
      payload.api_only = document.getElementById('modal-api-only-track')?.classList.contains('on') ?? false;
    }
  }

  if (isDemo || (!isNew && document.getElementById('modal-mock-group')?.style.display !== 'none')) {
    payload.mock_scenario =
      (document.getElementById('modal-mock-scenario') as HTMLSelectElement)?.value || 'healthy';
  }
  return payload;
}

/** The fields of `form` that differ from `base` (all of them without one).
 *  Fields left out are kept as stored, whoever changed them last. */
function changedTrackerFields(form: TrackerPayload, base: TrackerPayload | null): TrackerPayload {
  if (!base) return form;
  const out: Record<string, unknown> = {};
  for (const [k, v] of Object.entries(form)) {
    if (JSON.stringify(v) !== JSON.stringify((base as Record<string, unknown>)[k])) out[k] = v;
  }
  return out as TrackerPayload;
}

export async function saveTracker(deps: ModalDeps) {
  // One save at a time: each builds on the baseline the one before it left.
  if (_trackerSaving) return;
  const id    = getVal('modal-tracker-id');
  const isNew = !id;
  const isDemo = isNew
    ? (_selectedDef?.type === 'test' || _selectedTypeKey === 'test')
    : false;

  const name = getVal('modal-name') || (_selectedDef?.name ?? '');
  let url  = getVal('modal-url');
  if (isDemo && !url) url = '//test.local'; // backend requires a URL; demo trackers never call it

  if (!name)           { deps.toast('Name is required', 'error'); return; }
  if (!isNew && !url)  { deps.toast('URL is required',  'error'); return; }
  if (isNew && !url)   { deps.toast('URL is required',  'error'); return; }

  // Required fields enforcement (e.g. gazelle: the API call needs a username)
  if (!isDemo && _requiredFields.includes('username') && !getVal('modal-username')) {
    deps.toast('Username is required by this tracker type', 'error');
    return;
  }
  if (!isDemo && _requiredFields.includes('join_date') && !getVal('modal-joindate')) {
    deps.toast('Join date is required — this tracker doesn\'t report one', 'error');
    return;
  }

  // Opt-out backstop — the notice/disabled Save already block this normally
  const optEntry = findOptOut(_defsCache?.opt_outs, url);
  if (optEntry) { deps.toast(optOutMessage(optEntry), 'error'); return; }

  // A target or stat still open with a value that failed its shape: it is
  // flagged under its row, and the server would refuse it anyway.
  if (!closeOpenChipEdits()) {
    deps.toast('Fix the highlighted value first', 'error');
    return;
  }

  // Block a too-low scrape interval (also red-flagged on the field).
  const scrapeVisible = document.getElementById('modal-scrape-section')?.style.display !== 'none';
  if (scrapeVisible && !modalValidateInterval()) {
    deps.toast(`Scrape interval must be at least ${_scrapeFloor} min`, 'error');
    return;
  }
  // Block a daily cap above the tracker operator's maximum.
  if (scrapeVisible && !modalValidateMaxScrapes()) {
    deps.toast(`Max scrapes must be at most ${_scrapeCap} per day`, 'error');
    return;
  }

  const form = readTrackerForm(isNew, isDemo, name, url);
  const keyVal = form.api_key ?? '';
  const cookieVal = form.session_cookie ?? '';
  // An edit sends only what changed since the panel opened or last saved.
  // Nothing changed still saves: that is what promotes a pending test result.
  const payload = isNew ? form : changedTrackerFields(form, _editBaseline);

  if (!isNew) {
    const ticket = _panel.ticket();
    _trackerSaving = true;
    let res: Awaited<ReturnType<typeof api.updateTracker>>;
    // The address this panel shows: a typed key or cookie is meant for it,
    // and the server refuses one if another tab has moved the tracker.
    const sent = _editBaseline?.url ? { ...payload, expected_url: _editBaseline.url } : payload;
    try { res = await api.updateTracker(id, sent); } finally { _trackerSaving = false; }
    const { ok, status, data } = res;
    // The reply belongs to the panel that sent it, not one opened since.
    const samePanel = _panel.current(ticket);
    if (ok) {
      deps.toast(`${name} updated`, 'success');
      // Saving is not the same as being finished. Editing a tracker is a
      // several-things-at-once job — a key, then a target, then a limit — and
      // closing on every save made Save mean "save and leave", so the only way
      // to keep a change was to postpone it. Adding a tracker still closes:
      // that one IS finished, and the next thing to do is look at the list.
      // A move to another host cleared masked secrets; say so, it's easy to miss.
      if (data && ((keyVal === MASKED_KEY && !data.has_key)
        || (cookieVal === MASKED_KEY && !data.has_session))) {
        deps.toast('The new address is a different host, so the saved key/cookie were cleared — re-enter them', 'warning');
      }
      if (samePanel) {
        markSaved();
        // What was sent is now stored; the secrets' "unchanged" is the mask
        // or nothing.
        const secrets = remaskSecrets(data ?? undefined, { key: keyVal, cookie: cookieVal });
        _editBaseline = {
          ...(_editBaseline ?? {}), ...payload,
          api_key: secrets.key, session_cookie: secrets.cookie,
        };
      }
      await deps.loadTrackers();
      await deps.refreshSingle(id);
      await deps.loadScrapeStatus(); // a saved cookie/key/enabled change can flip scrape-blocked badges
      await deps.loadTestStatus(); // a pending test (unsaved-value test, see modalTestTracker) may have just been promoted
    }
    else if (status === 409) {
      // Moved elsewhere: what was typed stays in the panel; the list catches up.
      deps.toast(serverError(data) || 'This tracker changed elsewhere — reopen it', 'error');
      await deps.loadTrackers();
    }
    else    { deps.toast(status === 400 && serverError(data) ? serverError(data) : 'Failed to update tracker', 'error'); }
  } else {
    const ticket = _panel.ticket();
    _trackerSaving = true;
    // After the first tracker comes the dashboard: its card is what it was
    // added for. Loaded before going there, which would still show the welcome.
    const first = shownTrackers.length === 0;
    let res: Awaited<ReturnType<typeof api.addTracker>>;
    try {
      res = await api.addTracker(payload);
      if (res.ok && first) await deps.loadTrackers();
    } finally { _trackerSaving = false; }
    const { ok, status, data } = res;
    if (ok) {
      deps.toast(`${name} added`, 'success');
      if (_panel.current(ticket)) closeModal(first ? { page: 'dashboard' } : undefined); // not a form opened since
      if (!first) await deps.loadTrackers();
      if (data?.id && (payload.api_key || isDemo)) await deps.refreshSingle(data.id);
      await deps.loadScrapeStatus();
    } else if (status === 403 && (data as unknown as { error?: string })?.error === 'tracker_opted_out') {
      // Backend backstop for opted-out trackers
      const entry = (data as unknown as { opt_out?: OptOutEntry }).opt_out;
      deps.toast(entry ? optOutMessage(entry) : 'This tracker has asked not to be supported by Yata', 'error');
    } else {
      deps.toast(status === 400 && serverError(data) ? serverError(data) : 'Failed to add tracker', 'error');
    }
  }
}

// ─────────────────────────────────────────────────────────────────────────────
// Delete
// ─────────────────────────────────────────────────────────────────────────────

let _pendingDeleteId: string | null = null;

/** Inline confirm strip inside the tracker panel (no popup). */
export function showDeleteConfirm() {
  _pendingDeleteId = getVal('modal-tracker-id');
  setEl('delete-popup-name', getVal('modal-name') || 'this tracker');
  show('tracker-delete-confirm');
  hide('modal-delete-btn');
  document.getElementById('tracker-delete-confirm')?.scrollIntoView({ block: 'nearest' });
}

export function closeDeletePopup() {
  hide('tracker-delete-confirm');
  // Only re-show the delete button when we're in edit mode (it has an id).
  if (getVal('modal-tracker-id')) show('modal-delete-btn');
}

export async function confirmDeletePopup(
  trackers: Tracker[],
  statsMap: StatsMap,
  expandedRows: Set<string>,
  deps: { loadTrackers: () => Promise<void>; loadScrapeStatus: () => Promise<void>; toast: (msg: string, type?: ToastType) => void },
) {
  if (!_pendingDeleteId) return;
  const deletedId = _pendingDeleteId;
  const ticket = _panel.ticket();
  const t = trackers.find(x => x.id === deletedId);
  const { ok, data } = await api.deleteTracker(deletedId);
  if (ok) {
    if (data.history_pending) deps.toast(`${t?.name ?? 'Tracker'} removed — its history couldn’t be deleted yet; Yata will try again`, 'warning');
    else deps.toast(`${t?.name ?? 'Tracker'} removed`, 'success');
    delete statsMap[deletedId];
    expandedRows.delete(deletedId);
    if (_panel.current(ticket)) closeModal(); // not a form opened since
    await deps.loadTrackers();
    await deps.loadScrapeStatus();
    // Redraw an open detail page for this tracker — closing it rather than
    // rendering a "not found" ghost, since it no longer exists in state.
    detailTrackerDeleted(deletedId);
  } else {
    deps.toast('Failed to remove tracker', 'error');
    closeDeletePopup();
  }
}

// ─────────────────────────────────────────────────────────────────────────────
// Open / close the inline tracker panel (Settings → Trackers tab)
// ─────────────────────────────────────────────────────────────────────────────

function openTrackerPanel() {
  hide('tracker-delete-confirm');
  hide('trackers-list-section');
  show('tracker-panel');
  document.getElementById('settings-page')?.scrollIntoView({ block: 'start' });
}

/** The form that is open: a tracker's id, NEW_TRACKER, or null. It stays open,
 *  with what was typed, while the user looks at another page or tab. */
export function openForm(): string | null {
  if (document.getElementById('tracker-panel')?.style.display === 'none') return null;
  return getVal('modal-tracker-id') || NEW_TRACKER;
}

/** Escape: closes the form on screen, not one left open behind another page. */
export function escapeForm() {
  const form = openForm();
  if (form !== null && onFormPage(form)) closeModal();
}

/** Close the inline tracker form panel and return to the trackers table. */
export function closeModal(next: Route = { page: 'settings', tab: 'trackers', form: '' }) {
  const form = openForm();
  hidePanel();
  if (form !== null && onFormPage(form)) leaveFor(next);
}

/** Hides the form, for a page change that has already happened. */
export function hidePanel() {
  _panel.close(); // a Test or save still running answers a panel that's gone
  hide('tracker-panel');
  show('trackers-list-section');
  closeDeletePopup();
}

// ── Custom tracker credential helpers ─────────────────────────────────────────

/** Reset API key label/hint to generic custom-tracker language. */
function resetCustomCredentialLabels(apiKeyHint?: string) {
  const lbl  = document.getElementById('modal-key-label');
  const hint = document.getElementById('modal-key-hint');
  const uLbl = document.getElementById('modal-username-label');
  if (lbl)  lbl.textContent = 'API Key / Session Token';
  if (hint) hint.textContent = apiKeyHint || 'Session token or API key as required by this tracker';
  if (uLbl) uLbl.innerHTML  = 'Username <span class="opt">(optional — auto-filled from API)</span>';
}

/** Reset to standard Unit3D labels when switching away from custom type. */
function resetStandardCredentialLabels(typeKey?: string) {
  const lbl  = document.getElementById('modal-key-label');
  const hint = document.getElementById('modal-key-hint');
  const uLbl = document.getElementById('modal-username-label');
  if (lbl)  lbl.textContent = 'API Key';
  if (hint) hint.textContent = typeKey === 'gazelle_antneb'
    ? 'Settings → Access Settings → API Keys (user profile scope)'
    : 'Profile → API Token settings';
  if (uLbl) uLbl.innerHTML  = 'Username';
}

/** Adapt credential labels for a custom tracker def using its api_key_hint. */
function applyCustomCredentialLabels(def: DefInfo, fallbackHint?: string) {
  const lbl  = document.getElementById('modal-key-label');
  const hint = document.getElementById('modal-key-hint');
  const uLbl = document.getElementById('modal-username-label');
  if (uLbl) uLbl.innerHTML = 'Username <span class="opt">(optional — auto-filled from API)</span>';
  if (lbl)  lbl.textContent = 'API Key / Session Token';
  const h = def.api_key_hint || fallbackHint;
  if (hint) hint.textContent = h
    ? `${def.name}: ${h}`
    : `Session token or API key required by ${def.name} — check tracker preferences/security settings`;
}

/** Other definitions are in use: read them again when the form next opens. */
export function forgetDefs(): void { _defsCache = null; }

/** POST /api/defs/reload — re-read tracker definition files at runtime.
 *  Returns whether the reload succeeded, so the caller (main.ts) knows
 *  whether it's safe to chain the follow-up full refresh. */
export async function reloadDefs(): Promise<boolean> {
  const btn = document.getElementById('s-reload-defs-btn') as HTMLButtonElement | null;
  if (btn) btn.disabled = true;
  const { ok, data } = await api.reloadDefs();
  if (btn) btn.disabled = false;
  const success = ok && data.ok;
  if (success) {
    toast(`Definitions reloaded — ${data.trackers} trackers, ${data.types} types`, 'success');
  } else {
    toast('Failed to reload definitions', 'error');
  }
  for (const issue of data?.issues ?? []) {
    // A warning means the def loaded with something in it ignored — worth
    // seeing, but not the same as a def that was thrown away.
    toast(`${issue.file}: ${issue.error}`, issue.warning ? 'warning' : 'error');
  }
  return success;
}

// ─────────────────────────────────────────────────────────────────────────────
// Mock scenario switcher
// ─────────────────────────────────────────────────────────────────────────────

export async function switchMockScenario(
  trackerId: string,
  trackers: Tracker[],
  deps: {
    refreshSingle: (id: string) => Promise<void>;
    toast: (msg: string, type?: ToastType) => void;
  },
) {
  const sel = document.getElementById('modal-mock-scenario') as HTMLSelectElement;
  if (!sel) return;
  const scenario = sel.value;
  const { ok } = await api.updateTracker(trackerId, { mock_scenario: scenario });
  if (ok) {
    deps.toast(`Scenario → ${prettyScenario(scenario)}`, 'success');
    const t = trackers.find(x => x.id === trackerId);
    if (t) t.mock_scenario = scenario;
    if (_editBaseline && getVal('modal-tracker-id') === trackerId) _editBaseline.mock_scenario = scenario;
    await deps.refreshSingle(trackerId);
  } else {
    deps.toast('Failed to switch scenario', 'error');
  }
}

// ─────────────────────────────────────────────────────────────────────────────
// DOM helpers
// ─────────────────────────────────────────────────────────────────────────────

const MODAL_INPUT_IDS = [
  'modal-tracker-id', 'modal-name', 'modal-url', 'modal-username', 'modal-joindate',
  'modal-key', 'modal-session-cookie', 'modal-min-scrape-interval', 'modal-max-scrapes',
];

function clearModal() {
  MODAL_INPUT_IDS.forEach(id => {
    const el = document.getElementById(id) as HTMLInputElement;
    if (el) el.value = '';
  });
  _editStoredUrl = ''; // Add mode has no saved secrets to warn about
  _editBaseline = null;
  _panel.open();
  // A Test still running for the panel before this one no longer owns it.
  const testBtn = document.getElementById('modal-test-btn') as HTMLButtonElement | null;
  if (testBtn) testBtn.disabled = false;
  hide('modal-noapproval-group');
  hide('modal-url-cred-hint');
  // Reset the target builder + group summary between trackers.
  _editTargets = {};
  _editDeadlines = {};
  _editJoinDate = '';
  _targetSpecs = [];
  const rows = document.getElementById('modal-target-rows');
  if (rows) rows.innerHTML = '';
  renderGroupHint('', '');
  hide('modal-target-builder');
  // Likewise the manual stats editor: one tracker's typed-in numbers must
  // never be left on screen for the next one to save as its own.
  _editManualStats = {};
  const manualRows = document.getElementById('modal-manual-rows');
  if (manualRows) manualRows.innerHTML = '';
  hide('modal-manual-section');
  // The type picker belongs to one specific def-less tracker — it must never
  // survive into the next tracker's modal.
  _editTypeTrackerId = '';
  hide('modal-edit-type-group');
}


// ── Target group summary (chips) ──────────────────────────────────────────

/** [label, value] pairs for a requirements set — drives the chip summary. */
function requirementPairs(req: GroupRequirements): [string, string][] {
  const pairs: [string, string][] = [];
  if (req.min_uploaded)     pairs.push(['Uploaded', displaySize(req.min_uploaded)]);
  if (req.min_real_uploaded) pairs.push(['Real Uploaded', displaySize(req.min_real_uploaded)]);
  if (req.min_downloaded)   pairs.push(['Downloaded', displaySize(req.min_downloaded)]);
  if (req.min_total_transfer) pairs.push(['Total Transfer', displaySize(req.min_total_transfer)]);
  if (req.min_ratio)        pairs.push(['Ratio', String(req.min_ratio)]);
  if (req.min_seedtime)     pairs.push(['Seedtime', req.min_seedtime]);
  if (req.min_total_seedtime) pairs.push(['Total Seed Time', req.min_total_seedtime]);
  if (req.min_seed_size)    pairs.push(['Seed Size', displaySize(req.min_seed_size)]);
  if (req.min_uploads)      pairs.push(['Uploads', String(req.min_uploads)]);
  if (req.min_adoptions)    pairs.push(['Adoptions', String(req.min_adoptions)]);
  if (req.min_bonus_points) pairs.push(['Bonus', req.min_bonus_points.toLocaleString()]);
  if (req.min_age)          pairs.push(['Age', req.min_age]);
  for (const mc of req.min_counts ?? []) {
    if (mc.count > 0) pairs.push([mc.label || fieldLabel(mc.field), String(mc.count)]);
  }
  return pairs;
}

function chipRow(pairs: [string, string][]): string {
  if (!pairs.length) return '';
  return `<div class="target-chip-row">${pairs.map(([k, v]) =>
    `<span class="target-chip"><span class="target-chip-k">${esc(k)}</span><span class="target-chip-v">${esc(v)}</span></span>`
  ).join('')}</div>`;
}

/** Render the group hint panel for a given trackerKey + groupName.
 *  Pass groupName='' to clear the hint. */
function renderGroupHint(trackerKey: string, groupName: string): void {
  const hintEl = document.getElementById('modal-target-group-hint');
  if (!hintEl) return;

  if (!groupName) {
    hintEl.textContent = '';
    hintEl.style.display = 'none';
    return;
  }

  const groups = groupDefs[trackerKey] ?? [];
  const g = groups.find(gd => gd.name === groupName);
  if (!g) { hintEl.textContent = ''; hintEl.style.display = 'none'; return; }

  const req = g.requirements;
  // Tracker- and def-supplied — validated before they reach an attribute.
  const color   = safeColor(g.style?.color);
  const icon    = safeIconClass(g.style?.icon);
  const sparkle = g.style?.sparkle ?? false;
  const colorStyle   = color ? ` style="color:${esc(color)}"` : '';
  const iconHtml     = icon  ? `<i class="${esc(icon)}" aria-hidden="true"></i> ` : '';
  // sparkle class goes on the NAME SPAN only, not the outer flex div
  const sparkleAttr  = sparkle ? ' class="group-sparkle"' : '';

  // Perk icons with tooltips shown inline next to the group name
  const iconColor = color || 'var(--text3)';
  const perkIconsHtml = (g.perks ?? [])
    .filter(p => p.icon)
    .map(p =>
      `<span class="perk-icon-wrap" data-tip="${esc(p.label)}">` +
      `<i class="${esc(safeIconClass(p.icon))}" style="color:${esc(iconColor)};font-size:11px;opacity:.85"></i>` +
      `<span class="perk-tip">${esc(p.label)}</span></span>`
    ).join('');

  const namePart =
    `<div class="target-group-hint-name" style="display:flex;align-items:center;gap:8px;flex-wrap:wrap">` +
    `<span${sparkleAttr}${colorStyle}>${iconHtml}${esc(g.name)}</span>` +
    (perkIconsHtml ? `<span class="card-perk-icons">${perkIconsHtml}</span>` : '') +
    `</div>`;

  let bodyPart = '';
  if (req.description) {
    bodyPart = `<div class="target-group-hint-desc">${esc(req.description)}</div>`;
  } else {
    const pairs = requirementPairs(req);
    bodyPart = pairs.length
      ? chipRow(pairs)
      : `<div class="target-group-hint-desc">No stat requirements for this group.</div>`;
    if (req.note) bodyPart += `<div class="target-group-hint-desc">${esc(req.note)}</div>`;
    // any_of alternatives — base requirements above PLUS at least one of these
    if (req.any_of?.length) {
      bodyPart += `<div class="target-chip-anyof"><span class="target-chip-anyof-label">plus one of</span>${
        req.any_of.map(a => chipRow(requirementPairs(a)))
          .join(`<span class="target-chip-anyof-label">or</span>`)
      }</div>`;
    }
  }
  // ONE optional goal date for the whole group's requirement set (fanned out
  // per key on save). Rebuilding the hint on a group switch must not lose an
  // in-progress date — carry the current input's value over; first render
  // seeds from stored deadlines when they all share one date.
  const prevDate = hintEl.querySelector<HTMLInputElement>('[data-target-deadline]')?.value;
  const seedDate = prevDate ?? commonDeadline(_editDeadlines);
  const ageRaw = groupRequirementsToTargets(req)['days'];
  const goalDefault = defaultGoalDeadline(ageRaw, _editJoinDate || undefined);
  const goalPart = `<div class="modal-group-goal">
    <span class="target-edit-label">Goal date <span class="targets-popover-groupgoal-hint">(whole group)</span></span>
    ${goalDateControlHtml('group', seedDate, goalDefault)}
  </div>`;
  hintEl.innerHTML = `<div class="target-group-hint-wrap">${namePart}${bodyPart}${goalPart}</div>`;
  hintEl.style.display = '';
  wireGoalDateUI(hintEl);
}

// The actions this panel's markup names (utils/actions.ts).
registerActions('click', {
  modalRemoveManualRow: el => modalRemoveManualRow(idOf(el)),
  modalRemoveTargetRow: el => modalRemoveTargetRow(idOf(el)),
});
