// components/modals.ts — Add/Edit/Delete tracker panel + Settings page logic (v2 API)
// The tracker form and settings UI live on the full-page Settings view
// (#settings-page); the historical "modal" naming is kept for the element IDs
// and exported function names so existing wiring keeps working.
import type {
  AppSettings, DefInfo, DefsPayload, DetectAttempt, GroupDef, GroupRequirements, OptOutEntry, StatsMap,
  Tracker, TrackerPayload, TrackerStatsResponse, TrackerTestOverrides, UpdateStatus,
} from '../types';
import { MANUAL_TYPE, MASKED_KEY, UNKNOWN_TYPE } from '../types';
import * as api from '../api';
import { approvalIcon, approvalWarns, scrapeSanctioned } from '../utils/approval';
import { capabilityRow } from './capabilities';
import { STAT_ROW_DEFS } from './profile';
import { eventGlobeSvg } from '../utils/icons';
import { jsId, esc, fieldLabel, fmtAgeDays, fmtBytes, fmtEtaDays, fmtSeedTime, fmtTrackerName, safeColor, safeIconClass } from '../utils/format';
import { parseAgeDays, parseSeedTime, parseSize } from '../utils/parse';
import { displaySize, manualShape, normalizeInput, targetShape } from '../utils/units';
import { findGroupDef, groupRequirementsToTargets, renderGroupBadge, renderUsername } from '../utils/group';
import { findOptOut, optOutMessage } from '../utils/optout';
import { addHosts, parseHosts, removeHost } from '../utils/hostList';
import { defaultGoalDeadline } from '../utils/pacing';
import { commonDeadline, fanDeadline, goalDateControlHtml, wireGoalDateUI } from './goalDate';
import { renderTestDetail } from './trackerTest';
import { sameOrigin } from './qui';
import type { ToastType } from './toast';
import { appSettings, groupDefs, strOf } from '../state';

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
  loadSettings: () => Promise<void>;
  renderTable: () => void;
  renderGrid: () => void;
  renderAggCards: () => void;
  updateSummary: () => void;
}

interface SettingsDeps {
  loadSettings: () => Promise<void>;
  loadQUIInstances: () => Promise<void>;
  renderQuiBarsWrapper: () => void;
  refreshQuiStatsWrapper: () => Promise<void>;
  renderQUIInstanceChecklist: () => Promise<void>;
  renderTable: () => void;
  renderGrid: () => void;
  applyQuiInstances: (ids: number[]) => void;
  applyFavicon: (on: boolean) => void;
  applyNameMode: (mode: string) => void;
  applyQuiBarsVisible: (on: boolean) => void;
  applyStatSources: (on: boolean) => void;
  rescheduleTimers: () => void;
  toast: (msg: string, type?: ToastType) => void;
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
let _apiOnlyLocked = false;  // def forbids scraping → API-only forced on
/** Add mode: the user pressed through the "not approved" notice and wants to
 *  scrape after all, so the save has to say so — otherwise the server's
 *  API-only default would leave the cookie they just pasted unused. */
let _scrapeAllowedAtAdd = false;
/** Edit mode: nothing from this tracker's staff sanctions scraping (no def, or
 *  a def nobody has heard back on), so API-only carries a warning and puts the
 *  session cookie away while it is on. */
let _scrapeUnsanctioned = false;

// ─────────────────────────────────────────────────────────────────────────────
// Tracker definition helpers
// ─────────────────────────────────────────────────────────────────────────────

async function ensureDefsLoaded(): Promise<DefsPayload> {
  if (_defsCache) return _defsCache;
  const { ok, data } = await api.fetchDefs();
  if (ok) _defsCache = data;
  return _defsCache ?? { types: [], trackers: [], issues: [] };
}

function populateAddSelect(defs: DefsPayload, filter = '') {
  const sel = document.getElementById('modal-add-select') as HTMLSelectElement;
  if (!sel) return;
  const q = filter.trim().toLowerCase();
  const match = (td: DefInfo) =>
    !q || td.name.toLowerCase().includes(q) || (td.abbr ?? '').toLowerCase().includes(q) || td.key.toLowerCase().includes(q);

  const byType = new Map<string, DefInfo[]>();
  for (const td of defs.trackers) {
    // A retired tracker's def exists so EXISTING users keep their history
    // readable, not so a new one can add a site that has shut down.
    if (td.retired) continue;
    if (!match(td)) continue;
    if (!byType.has(td.type)) byType.set(td.type, []);
    byType.get(td.type)!.push(td);
  }
  const typeLabels = new Map(defs.types.map(t => [t.key, t.label]));
  const sortedTypes = [...byType.keys()].sort((a, b) =>
    (typeLabels.get(a) ?? a).localeCompare(typeLabels.get(b) ?? b)
  );

  // Retired defs are excluded from the list above, so they must not be counted
  // here either — searching a shut-down tracker otherwise reported a match and
  // then showed nothing to select.
  const matched = defs.trackers.filter(td => !td.retired && match(td)).length;
  let html = `<option value="">${q ? `— ${matched} match${matched === 1 ? '' : 'es'} —` : '— Choose a tracker —'}</option>`;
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
}

/** Live-filter the tracker picker as the user types in the search box. */
export function onAddTrackerFilter() {
  if (!_defsCache) return;
  const q = (document.getElementById('modal-add-search') as HTMLInputElement | null)?.value ?? '';
  populateAddSelect(_defsCache, q);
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
    applySessionCookieLabel();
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
  _sd?.toast(`Type detected: ${data.label ?? data.detected}`, 'success');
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
  return _defsCache?.types.find(t => t.key === typeKey)?.required_fields ?? [];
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
/** Bumped each time the panel is cleared for an open, so a save's reply can
 *  tell whether the panel that sent it is still the one on screen. */
let _editPanel = 0;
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

  _selectedDef     = null;
  _selectedTypeKey = '';
  hide('modal-add-type-group');
  hide('modal-def-header');
  hide('modal-add-divider');
  hide('modal-name-url-group');
  hideFormSections();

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
  applyUnapprovedScrapeNotice(typeKey, undefined);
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
    else applyUnapprovedScrapeNotice(def.type, def.approval_status);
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
  applySessionCookieLabel();
  // Cleared here rather than per branch: every path through this function
  // decides the cookie's visibility from scratch, and a notice left over from
  // a previous selection would contradict whatever it just decided.
  hide('modal-noapproval-group');
  _scrapeAllowedAtAdd = false;
}

/** Add mode: until someone from a tracker's staff has sanctioned scraping,
 *  the cookie field is put away behind a short notice instead of being offered
 *  as an ordinary credential — the server starts such a tracker API-only, so a
 *  cookie pasted here would sit unused. Covers both a tracker with no def at
 *  all and one whose def nobody has heard back on. Types that never scrape say
 *  nothing: there is no scraping to approve. */
function applyUnapprovedScrapeNotice(typeKey: string, approval: string | undefined): void {
  if (typeKey === 'test' || typeKey === MANUAL_TYPE || typeKey === UNKNOWN_TYPE) return;
  if (scrapeSanctioned(approval)) return;
  hide('modal-session-cookie-group');
  show('modal-noapproval-group');
}

/** "Add session cookie anyway" — the user has checked the tracker's rules and
 *  wants to scrape. Revealing the field is not enough on its own: the save
 *  must also send api_only:false, or the server default would file the cookie
 *  away against a tracker it has been told never to scrape. */
export function allowUnapprovedScrape(): void {
  _scrapeAllowedAtAdd = true;
  hide('modal-noapproval-group');
  show('modal-session-cookie-group');
  (document.getElementById('modal-session-cookie') as HTMLInputElement | null)?.focus();
}

/** Session cookie field text. The cookie is always the optional scraping
 *  extra — API access is key-based for every supported type. */
function applySessionCookieLabel() {
  const label = document.getElementById('modal-session-cookie-label');
  const hint  = document.getElementById('modal-session-cookie-hint');
  if (label) label.innerHTML = 'Session Cookie <span class="opt">(optional — for extended profile stats)</span>';
  if (hint) hint.innerHTML =
    'Log in to the tracker → DevTools (F12) → Console → Type <em>document.cookie</em> → copy all cookies <br>-or-\n' +
    '  use the <em>Cookie-Editor</em> extension Export button → Header String\n' +
    '  Re-paste if profile stats stop working.';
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
  if (track) track.className = `toggle-track ${_modalEnabled ? 'on' : ''}`;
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

  openTrackerPanel();
  setTimeout(() => sel?.focus(), 80);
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

export interface TargetSpec {
  key: string;         // targets-map key
  label: string;
  placeholder: string;
  hint?: string;
}

/** The classic targets with friendly labels/formats. Availability is still
 *  gated on the tracker reporting the backing stat. */
const CORE_TARGET_SPECS: TargetSpec[] = [
  { key: 'uploaded',      label: 'Uploaded',      placeholder: 'e.g. 500 GiB' },
  { key: 'downloaded',    label: 'Downloaded',    placeholder: 'e.g. 100 GiB' },
  { key: 'ratio',         label: 'Ratio',         placeholder: 'e.g. 5.00' },
  { key: 'seed_size',     label: 'Seed Size',     placeholder: 'e.g. 5 TiB' },
  { key: 'total_uploads', label: 'Total Uploads', placeholder: 'e.g. 50' },
  { key: 'avg_seed',      label: 'Avg Seed Time', placeholder: 'e.g. 3M or 90D' },
  { key: 'days',          label: 'Account Age',   placeholder: 'e.g. 1Y 6M or 365', hint: 'Y M W D or plain days — needs a join date' },
  { key: 'bonus_points',  label: 'Bonus Points',  placeholder: 'e.g. 25000' },
  { key: 'snatched',      label: 'Snatched',      placeholder: 'e.g. 100' },
  { key: 'adoptions',     label: 'Adoptions',     placeholder: 'e.g. 10' },
  // Backed by the monthly_uploads stat where a tracker reports it (Aither's
  // torrent_uploads_month); still offered where none does, so the requirement
  // can be recorded — it just renders as an untrackable row there.
  { key: 'monthly_uploads', label: 'Monthly Uploads', placeholder: 'e.g. 4', hint: 'Uploads this month, where the tracker reports it' },
];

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
    removeCall: `modalRemoveManualRow('${jsId(key)}')`,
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
  sel.innerHTML = `<option value="">&#8212; choose a stat &#8212;</option>` +
    MANUAL_STAT_SPECS.filter(s => !added.has(s.key))
      .map(s => `<option value="${esc(s.key)}">${esc(s.label)}</option>`).join('');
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

/** Merged stat field that backs each core target key. */
const TARGET_BACKING_FIELD: Record<string, string> = {
  uploaded: 'uploaded', downloaded: 'downloaded', ratio: 'ratio',
  seed_size: 'seed_size', total_uploads: 'uploads_approved',
  avg_seed: 'avg_seed_time', days: 'join_date', bonus_points: 'bonus_points',
  snatched: 'snatched', adoptions: 'adoptions', monthly_uploads: 'monthly_uploads',
};

/** Fields that never make sense as numeric targets (identity/meta/duration
 *  strings the generic compare can't handle). */
const TARGET_EXCLUDED_FIELDS = new Set([
  'username', 'group', 'join_date', 'user_id', 'active_event',
  'active_event_ends_at', 'active_events', 'unread_mail', 'unread_notifications',
  'total_seedtime',
]);

let _targetSpecs: TargetSpec[] = [];             // available for the open tracker
let _editTargets: Record<string, string> = {};   // targets when the modal opened
let _editDeadlines: Record<string, string> = {}; // target_deadlines when the modal opened
let _editJoinDate = '';                          // merged/manual join_date — feeds the default-deadline rule

function targetSpecFor(key: string): TargetSpec {
  return _targetSpecs.find(s => s.key === key)
    ?? CORE_TARGET_SPECS.find(s => s.key === key)
    ?? { key, label: fieldLabel(key), placeholder: 'e.g. 100' };
}

/** Stats this tracker can target: the core set (where the backing stat is
 *  reported — or all of it before any stats exist) plus every numeric
 *  tracker-specific extra (fl_tokens, upload_snatches, HUNO's *_seeds, …). */
export function buildAvailableTargetSpecs(t: Tracker, resp: TrackerStatsResponse | undefined): TargetSpec[] {
  const fields = resp?.fields ?? {};
  const noStats = Object.keys(fields).length === 0;
  const have = (f: string) =>
    fields[f]?.value != null || (f === 'join_date' && !!t.join_date);

  const out: TargetSpec[] = [];
  for (const spec of CORE_TARGET_SPECS) {
    // monthly_uploads stays offered even where the tracker doesn't report it,
    // so the requirement can still be recorded against a ladder that uses it.
    if (spec.key === 'monthly_uploads' || noStats || have(TARGET_BACKING_FIELD[spec.key])) out.push(spec);
  }
  const coreBacked = new Set(Object.values(TARGET_BACKING_FIELD));
  for (const key of Object.keys(fields).sort()) {
    if (coreBacked.has(key) || TARGET_EXCLUDED_FIELDS.has(key)) continue;
    const n = parseFloat(String(fields[key]?.value ?? '').replace(/,/g, ''));
    if (isNaN(n)) continue;
    out.push({ key, label: fieldLabel(key), placeholder: 'e.g. 100' });
  }
  return out;
}

/** Stored value → what the input shows (days/avg_seed are stored normalized). */
export function targetDisplayValue(key: string, stored: string): string {
  if (key === 'days') {
    const d = parseAgeDays(stored);
    return d != null ? fmtAgeDays(d) : stored;
  }
  if (key === 'avg_seed') {
    const s = parseSeedTime(stored);
    return s !== null ? fmtSeedTime(s) : stored;
  }
  return stored;
}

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
  removeCall: string;        // the global the × and trash call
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
        <button type="button" class="trk-act trk-act-xs trk-act-danger" title="Remove this ${esc(o.noun)}" aria-label="Remove ${esc(label)}" onclick="${o.removeCall}"><i class="fas fa-trash"></i></button>
      </span>
    </div>
    <div class="chip-item-edit"${editing ? '' : ' hidden'}>
      <span class="target-edit-label"${titleAttr}>${esc(label)}</span>
      <input class="form-input" type="text" data-${kind}-input data-chip-input placeholder="${esc(o.placeholder)}" value="${esc(value)}"/>
      ${o.editExtraHtml ?? ''}
      <button type="button" class="btn btn-ghost btn-sm" data-chip-done title="Done editing">Done</button>
      <button type="button" class="btn btn-ghost btn-icon btn-sm target-edit-remove" title="Remove ${esc(o.noun)}" onclick="${o.removeCall}">&times;</button>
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
  const err = item.querySelector<HTMLElement>('[data-chip-err]');
  if (!input) return true;
  const raw = input.value.trim();
  const shape = 'targetKey' in item.dataset
    ? targetShape(item.dataset['targetKey'] ?? '')
    : manualShape(item.dataset['manualKey'] ?? '');
  const res = raw ? normalizeInput(shape, raw) : { ok: true as const, value: '' };
  input.classList.toggle('input-error', !res.ok);
  if (err) {
    err.hidden = res.ok;
    err.textContent = res.ok ? '' : res.error;
  }
  if (res.ok && res.value !== input.value) input.value = res.value;
  return res.ok;
}

function targetRowHtml(key: string, value: string, deadline: string, editing = false): string {
  const spec = targetSpecFor(key);
  const dateLabel = goalDateLabel(deadline);
  return chipItemHtml({
    kind: 'target', key, label: spec.label, hint: spec.hint, value,
    placeholder: spec.placeholder, noun: 'target',
    removeCall: `modalRemoveTargetRow('${jsId(key)}')`,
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
  wireTargetDeadlinePrefill();
  wireChipItems(wrap);
  wireGoalDateUI(wrap);
}

/** The live "days" (account age) row's raw target value, if one is in the
 *  builder right now — feeds the default-deadline rule below. Reads the
 *  CURRENT edit, not the saved tracker, so adding/typing an age target before
 *  dating another row picks it up immediately. */
function currentAgeTargetRaw(): string | undefined {
  const input = document.querySelector<HTMLInputElement>('#modal-target-rows [data-target-key="days"] [data-target-input]');
  return input?.value || undefined;
}

let _targetDeadlineListenerWired = false;

/** Prefill a deadline input the first time it's focused (still empty) with
 *  today + max(remaining days on an unmet account-age target, 30). Wired
 *  once (delegated on the rows container, which survives innerHTML rebuilds)
 *  since renderTargetRows recreates the actual <input> elements each time. */
function wireTargetDeadlinePrefill(): void {
  if (_targetDeadlineListenerWired) return;
  _targetDeadlineListenerWired = true;
  document.getElementById('modal-target-rows')?.addEventListener('focusin', e => {
    const input = (e.target as HTMLElement).closest<HTMLInputElement>('[data-target-deadline]');
    if (!input || input.value) return;
    input.value = defaultGoalDeadline(currentAgeTargetRaw(), _editJoinDate || undefined);
  });
}

/** Rebuild the "+ Add target" picker: available specs minus rows already added. */
function refreshTargetAddSelect() {
  const sel = document.getElementById('modal-target-add-select') as HTMLSelectElement | null;
  if (!sel) return;
  const added = new Set(
    [...document.querySelectorAll<HTMLElement>('#modal-target-rows [data-target-key]')]
      .map(el => el.dataset['targetKey'] ?? ''));
  sel.innerHTML = `<option value="">&#8212; choose a stat &#8212;</option>` +
    _targetSpecs.filter(s => !added.has(s.key))
      .map(s => `<option value="${esc(s.key)}">${esc(s.label)}</option>`).join('');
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



/** Normalize a raw target input to its stored form (days/avg_seed parse to a
 *  number string; everything else is passed through). Returns null when the
 *  value is empty or unparseable, so the caller can drop the row. Shared with
 *  the dashboard targets popover. */
export function normalizeTargetValue(key: string, raw: string): string | null {
  const v = raw.trim();
  if (!v) return null;
  if (key === 'days')     { const d = parseAgeDays(v);  return d != null ? String(d) : null; }
  if (key === 'avg_seed') { const s = parseSeedTime(v); return s !== null ? String(s) : null; }
  return v;
}

/** Read the builder rows back into a targets map (normalizing days/avg_seed). */
function collectTargetRows(): Record<string, string> {
  closeOpenChipEdits();
  const out: Record<string, string> = {};
  for (const row of document.querySelectorAll<HTMLElement>('#modal-target-rows [data-target-key]')) {
    const key = row.dataset['targetKey'] ?? '';
    const raw = row.querySelector<HTMLInputElement>('[data-target-input]')?.value ?? '';
    const norm = key ? normalizeTargetValue(key, raw) : null;
    if (norm != null) out[key] = norm;
  }
  return out;
}

/** Read the builder rows' deadline inputs back into a target_deadlines map.
 *  An empty date input (including "days", which never has one) is simply
 *  omitted — that's how clearing a deadline removes it. */
function collectTargetDeadlines(): Record<string, string> {
  const out: Record<string, string> = {};
  for (const row of document.querySelectorAll<HTMLElement>('#modal-target-rows [data-target-key]')) {
    const key = row.dataset['targetKey'] ?? '';
    if (!key || key === 'days') continue;
    const val = row.querySelector<HTMLInputElement>('[data-target-deadline]')?.value ?? '';
    if (val) out[key] = val;
  }
  return out;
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
  applySessionCookieLabel();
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
  if (t.supports_html_scrape === false || t.type === MANUAL_TYPE) hide('modal-session-cookie-group');
  else show('modal-session-cookie-group');

  void ensureDefsLoaded().then(() => {
    checkTrackerOptOut();
    // A manual tracker has no def to consult and nothing to send a cookie to,
    // so this pass must not be allowed to hand it one back.
    if (t.type === MANUAL_TYPE) return;
    if (t.supports_html_scrape === false) {
      const editDefInfo = _defsCache?.trackers.find(dd => dd.key === t.def_key);
      if (editDefInfo?.needs_session_cookie) show('modal-session-cookie-group');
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
  _editJoinDate = strOf(statsMap[t.id], 'join_date') || t.join_date || '';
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
  if (track) track.className = `toggle-track ${_modalEnabled ? 'on' : ''}`;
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
  setTimeout(() => (document.getElementById('modal-name') as HTMLInputElement)?.focus(), 80);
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

  _scrapeUnsanctioned = !_apiOnlyLocked && !scrapeSanctioned(t.def_approval);

  const apiOnlyOn = _apiOnlyLocked || !!t.api_only;
  const track = document.getElementById('modal-api-only-track');
  if (track) track.className = `toggle-track ${apiOnlyOn ? 'on' : ''}`;
  const apiHint = document.getElementById('modal-api-only-hint');
  if (apiHint) {
    // The unsanctioned wording replaces the neutral one rather than joining it:
    // what the toggle does is obvious from its name, what turning it off means
    // for this particular tracker is not.
    apiHint.textContent = _apiOnlyLocked
      ? 'This tracker is API-only — its definition does not support profile scraping.'
      : _scrapeUnsanctioned
      ? 'Scraping has not been approved by this tracker — check its rules or ask staff before turning this off.'
      : 'Only use the tracker API for this tracker — never scrape the profile page.';
    // Named explicitly in both directions: the template sets this colour
    // inline, so clearing the property would strip the default rather than
    // fall back to it.
    apiHint.style.color = _scrapeUnsanctioned && !_apiOnlyLocked ? 'var(--amber)' : 'var(--text3)';
  }
  const apiLabel = document.getElementById('modal-api-only-label');
  if (apiLabel) apiLabel.style.opacity = _apiOnlyLocked ? '0.7' : '';

  renderScrapeReq(t);
  applyScrapeLockState();
  applyUnsanctionedCookieState();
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

/** The session cookie is a scraping credential and nothing else, so on a
 *  tracker whose staff have never sanctioned scraping it appears only once the
 *  user has turned API-only off. Left alone on sanctioned trackers: a stored
 *  cookie vanishing from a form it has always been part of reads as data loss.
 *  The input itself stays in the DOM either way, so the "keep current" mask
 *  still round-trips through save. */
function applyUnsanctionedCookieState(): void {
  if (!_scrapeUnsanctioned) return;
  const apiOnly = document.getElementById('modal-api-only-track')?.classList.contains('on') ?? false;
  if (apiOnly) hide('modal-session-cookie-group');
  else show('modal-session-cookie-group');
}

/** Toggle the per-tracker API-only setting (no-op when locked by the def). */
export function modalToggleApiOnly() {
  if (_apiOnlyLocked) return;
  const track = document.getElementById('modal-api-only-track');
  if (!track) return;
  track.className = `toggle-track ${track.classList.contains('on') ? '' : 'on'}`;
  applyScrapeLockState();
  applyUnsanctionedCookieState();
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
  const { ok, data } = id
    ? await api.testTracker(id, gatherTestOverrides())
    : await api.testTrackerAdhoc(gatherAdhocPayload());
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
    targets = collectTargetRows();
    targetDeadlines = collectTargetDeadlines();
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
  } else if (_scrapeAllowedAtAdd) {
    // Add mode has no scraping section, so the only way to say "scrape this
    // one" is here — without it the server's API-only default for an unknown
    // tracker would silently outrank the cookie the user just pasted.
    payload.api_only = false;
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
    const panel = _editPanel;
    _trackerSaving = true;
    let res: Awaited<ReturnType<typeof api.updateTracker>>;
    // The address this panel shows: a typed key or cookie is meant for it,
    // and the server refuses one if another tab has moved the tracker.
    const sent = _editBaseline?.url ? { ...payload, expected_url: _editBaseline.url } : payload;
    try { res = await api.updateTracker(id, sent); } finally { _trackerSaving = false; }
    const { ok, status, data } = res;
    // The reply belongs to the panel that sent it, not one opened since.
    const samePanel = panel === _editPanel;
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
    _trackerSaving = true;
    let res: Awaited<ReturnType<typeof api.addTracker>>;
    try { res = await api.addTracker(payload); } finally { _trackerSaving = false; }
    const { ok, status, data } = res;
    if (ok) {
      deps.toast(`${name} added`, 'success');
      closeModal();
      await deps.loadTrackers();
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
  const t = trackers.find(x => x.id === deletedId);
  const { ok, data } = await api.deleteTracker(deletedId);
  if (ok) {
    if (data.history_kept) deps.toast(`${t?.name ?? 'Tracker'} removed, but its stored history couldn’t be deleted — see the log`, 'warning');
    else deps.toast(`${t?.name ?? 'Tracker'} removed`, 'success');
    delete statsMap[deletedId];
    expandedRows.delete(deletedId);
    closeDeletePopup();
    closeModal();
    await deps.loadTrackers();
    await deps.loadScrapeStatus();
    // Redraw an open detail page for this tracker — closing it rather than
    // rendering a "not found" ghost, since it no longer exists in state.
    void import('../views/detail').then(m => m.detailTrackerDeleted(deletedId));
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

/** Close the inline tracker form panel and return to the trackers table. */
export function closeModal() {
  hide('tracker-panel');
  show('trackers-list-section');
  closeDeletePopup();
}

/** True while the inline add/edit tracker panel is open. */
export function isTrackerPanelOpen(): boolean {
  const el = document.getElementById('tracker-panel');
  return !!el && el.style.display !== 'none';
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
        <div class="theme-option ${active}" data-theme-id="${esc(t.id)}" onclick="selectTheme('${jsId(t.id)}')">
          <div class="theme-swatch" style="background:${esc(swatch(sw[0]))}">
            <div class="theme-swatch-col" style="background:${esc(swatch(sw[1]))}"></div>
            <div class="theme-swatch-col" style="background:${esc(swatch(sw[2]))}"></div>
            <div class="theme-swatch-col" style="background:${esc(swatch(sw[3]))}"></div>
          </div>
          <span class="theme-option-name">${esc(t.name)}</span>
        </div>`;
    }).join('');
  });
}

export function selectTheme(themeId: string) {
  _selectedThemeId = themeId;
  // Update active state in grid
  document.querySelectorAll<HTMLElement>('.theme-option').forEach(el => {
    el.classList.toggle('active', el.dataset['themeId'] === themeId);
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
 *  Pathways toggles are the only ones left out: they change the Pathways
 *  view, and a tracker card has nothing to show for them. Hover-only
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

// ── Account / login protection (Settings → General) ──────────────────────────

function acctVal(id: string): string {
  return (document.getElementById(id) as HTMLInputElement | null)?.value ?? '';
}

function acctError(msg: string) {
  const el = document.getElementById('s-acct-error');
  if (el) { el.textContent = msg; el.style.display = msg ? 'block' : 'none'; }
}

/** Minimum password length. The server is authoritative and reports it in
 *  /api/auth/status; this is the fallback before that response arrives. */
let _minPwLen = 12;

/** Length-only strength read-out. Composition rules ("must contain a symbol")
 *  push people towards short predictable passwords that tick every box, so the
 *  meter rewards the one thing that actually helps: more characters. */
export function passwordStrength(pw: string): { label: string; color: string; pct: number } {
  const n = pw.length;
  if (n === 0) return { label: '', color: 'text3', pct: 0 };
  // The too-short range is compressed into the bottom third so the bar only
  // ever grows: filling it further as you approach the floor, then further
  // again once past it. Scaling it across the full width made an invalid
  // password look stronger than a valid one.
  if (n < _minPwLen) {
    const missing = _minPwLen - n;
    return {
      label: `Too short — ${missing} more character${missing === 1 ? '' : 's'}`,
      color: 'red',
      pct: Math.round((n / _minPwLen) * 33),
    };
  }
  if (n < 16) return { label: 'Acceptable', color: 'amber', pct: 55 };
  if (n < 20) return { label: 'Good',       color: 'green', pct: 78 };
  return { label: 'Excellent — a passphrase like this is very hard to crack', color: 'green', pct: 100 };
}

/** Live meter under a new-password field. Wired via oninput. */
export function acctPwMeter(inputId: string, meterId: string): void {
  const pw = (document.getElementById(inputId) as HTMLInputElement | null)?.value ?? '';
  const box = document.getElementById(meterId);
  if (!box) return;
  const s = passwordStrength(pw);
  box.innerHTML = pw
    ? `<div class="pw-meter-track"><div class="pw-meter-fill" style="width:${s.pct}%;background:var(--${s.color})"></div></div>
       <div class="pw-meter-label" style="color:var(--${s.color})">${esc(s.label)}</div>`
    : '';
}

function pwField(id: string, placeholder: string): string {
  return `<input class="form-input" type="password" id="${id}" placeholder="${esc(placeholder)}"
            autocomplete="new-password" oninput="acctPwMeter('${id}','${id}-meter')"/>
          <div class="pw-meter" id="${id}-meter"></div>`;
}

/** Render the Account section based on whether login protection is configured. */
export async function renderAccountSection(): Promise<void> {
  const box = document.getElementById('s-account-section');
  if (!box) return;
  const { ok, data } = await api.fetchAuthStatus();
  if (!ok) {
    box.innerHTML = `<div style="font-size:12px;color:var(--text3)">Could not load account status.</div>`;
    return;
  }
  if (data.min_password_len) _minPwLen = data.min_password_len;
  const errBox = `<div id="s-acct-error" class="login-error" style="display:none;margin-top:10px"></div>`;

  if (!data.configured) {
    box.innerHTML = `
      <div style="font-size:12px;color:var(--text3);margin-bottom:12px">Protect this instance with a username and password. Recommended if Yata is reachable beyond <code>localhost</code> (an open port). Once enabled, signing in is required.</div>
      <div style="display:flex;flex-direction:column;gap:8px;max-width:320px">
        <input class="form-input" type="text" id="s-acct-username" placeholder="Username" autocomplete="username"/>
        ${pwField('s-acct-password', `Password (min ${_minPwLen} characters)`)}
        <input class="form-input" type="password" id="s-acct-password2" placeholder="Confirm password" autocomplete="new-password"/>
      </div>
      ${errBox}
      <button type="button" class="btn btn-primary btn-sm" style="margin-top:12px" onclick="accountSetup()">Enable login protection</button>
      <label style="display:flex;align-items:center;gap:8px;cursor:pointer;font-size:12px;color:var(--text3);margin-top:16px">
        <input type="checkbox" id="s-login-warn" ${appSettings.hide_login_warning ? '' : 'checked'} onchange="setLoginWarnVisible(this.checked)" style="accent-color:var(--accent)"/>
        Warn me on the dashboard while login protection is off
      </label>`;
    return;
  }

  // Grandfathered account: the password predates the current floor. A nudge,
  // never a forced reset — locking someone out of their own dashboard over a
  // policy change would be worse than the password.
  const weakNote = data.password_weak
    ? `<div class="acct-nudge">
         <i class="fas fa-triangle-exclamation" style="color:var(--amber)"></i>
         <div>Your password is shorter than the current ${_minPwLen}-character minimum. It still works, but a longer one is worth the minute it takes — especially as Yata holds your tracker API keys.</div>
       </div>`
    : '';

  box.innerHTML = `
    <div style="font-size:12px;color:var(--text);margin-bottom:4px"><i class="fas fa-lock" style="margin-right:6px;color:var(--green)"></i>Login protection is <strong>on</strong> — signed in as <strong>${esc(data.username ?? '')}</strong>.</div>
    ${weakNote}
    <div style="font-size:13px;font-weight:600;color:var(--text);margin:14px 0 8px">Change password</div>
    <div style="display:flex;flex-direction:column;gap:8px;max-width:320px">
      <input class="form-input" type="password" id="s-acct-curpw" placeholder="Current password" autocomplete="current-password"/>
      ${pwField('s-acct-newpw', `New password (min ${_minPwLen} characters)`)}
      <input class="form-input" type="password" id="s-acct-newpw2" placeholder="Confirm new password" autocomplete="new-password"/>
    </div>
    ${errBox}
    <div style="display:flex;gap:8px;margin-top:12px;flex-wrap:wrap">
      <button type="button" class="btn btn-primary btn-sm" onclick="accountChangePassword()">Change password</button>
      <button type="button" class="btn btn-ghost btn-sm" onclick="doLogout()">Log out</button>
    </div>

    <div style="font-size:13px;font-weight:600;color:var(--text);margin:20px 0 6px">Two-factor authentication</div>
    <div id="s-2fa-section"></div>

    <div class="acct-danger-row">
      <button type="button" class="btn btn-ghost btn-sm acct-danger-btn" onclick="toggleAcctPanel('s-acct-disable')">Disable login protection</button>
      <span class="form-hint">Removes the account and turns login off.</span>
    </div>
    <div class="acct-panel" id="s-acct-disable" hidden>
      <input class="form-input" type="password" id="s-acct-disablepw" placeholder="Current password" autocomplete="current-password" style="max-width:220px"/>
      ${data.totp_enabled ? `<input class="form-input" type="text" id="s-acct-disablecode" placeholder="Code" inputmode="numeric" autocomplete="one-time-code" maxlength="16" style="max-width:120px"/>` : ''}
      <button type="button" class="btn btn-danger btn-sm" onclick="accountDisable()">Confirm &mdash; turn login off</button>
      <button type="button" class="btn btn-ghost btn-sm" onclick="toggleAcctPanel('s-acct-disable')">Cancel</button>
    </div>`;

  render2FASection(data.totp_enabled === true, data.recovery_codes_left);
}

// ── Two-factor authentication (Settings → General → Account) ─────────────────

/** Renders the 2FA block in one of its three states: off, mid-enrolment, on. */
function render2FASection(enabled: boolean, codesLeft?: number): void {
  const box = document.getElementById('s-2fa-section');
  if (!box) return;

  if (!enabled) {
    box.innerHTML = `
      <div style="font-size:12px;color:var(--text3);margin-bottom:10px">A code from your phone on top of your password. Worth turning on if Yata is reachable from outside your network — a password alone is one leak away from someone else's hands. Works with any authenticator app.</div>
      <button type="button" class="btn btn-primary btn-sm" onclick="toggleAcctPanel('s-2fa-setup')">Set up two-factor</button>
      <div class="acct-panel" id="s-2fa-setup" hidden>
        <input class="form-input" type="password" id="s-2fa-pw" placeholder="Current password" autocomplete="current-password" style="max-width:220px"/>
        <button type="button" class="btn btn-primary btn-sm" onclick="twoFactorStart()">Continue</button>
        <button type="button" class="btn btn-ghost btn-sm" onclick="toggleAcctPanel('s-2fa-setup')">Cancel</button>
      </div>
      <div id="s-2fa-error" class="login-error" style="display:none;margin-top:10px"></div>
      <div id="s-2fa-enrol"></div>`;
    return;
  }

  const low = (codesLeft ?? 0) <= 2;
  box.innerHTML = `
    <div style="font-size:12px;color:var(--text);margin-bottom:6px"><i class="fas fa-shield-halved" style="margin-right:6px;color:var(--green)"></i>Two-factor authentication is <strong>on</strong>.</div>
    <div style="font-size:11px;color:var(--${low ? 'amber' : 'text3'});margin-bottom:10px">
      ${codesLeft ?? 0} recovery code${codesLeft === 1 ? '' : 's'} remaining${low ? ' — generate a new set before you run out, or losing your phone locks you out.' : '.'}
    </div>
    <div class="acct-danger-row">
      <button type="button" class="btn btn-ghost btn-sm" onclick="toggleAcctPanel('s-2fa-regen')">New recovery codes</button>
      <button type="button" class="btn btn-ghost btn-sm acct-danger-btn" onclick="toggleAcctPanel('s-2fa-off')">Turn two-factor off</button>
    </div>
    <div class="acct-panel" id="s-2fa-regen" hidden>
      <input class="form-input" type="password" id="s-2fa-pw" placeholder="Current password" autocomplete="current-password" style="max-width:200px"/>
      <button type="button" class="btn btn-primary btn-sm" onclick="twoFactorRegenerate()">Generate new codes</button>
      <button type="button" class="btn btn-ghost btn-sm" onclick="toggleAcctPanel('s-2fa-regen')">Cancel</button>
    </div>
    <div class="acct-panel" id="s-2fa-off" hidden>
      <input class="form-input" type="password" id="s-2fa-offpw" placeholder="Current password" autocomplete="current-password" style="max-width:180px"/>
      <input class="form-input" type="text" id="s-2fa-code" placeholder="Code" inputmode="numeric" autocomplete="one-time-code" maxlength="16" style="max-width:120px"/>
      <button type="button" class="btn btn-danger btn-sm" onclick="twoFactorDisable()">Confirm &mdash; turn off</button>
      <button type="button" class="btn btn-ghost btn-sm" onclick="toggleAcctPanel('s-2fa-off')">Cancel</button>
    </div>
    <div id="s-2fa-error" class="login-error" style="display:none;margin-top:10px"></div>
    <div id="s-2fa-enrol"></div>`;
}

/** Show or hide one of the Account section's confirm panels.
 *
 *  A password box sitting on screen for an action nobody is taking is both
 *  noise and an invitation to type a password into the wrong one — there were
 *  three of them, for three different actions, all visible at once. The field
 *  now appears when the action is asked for, and closing clears it so a typed
 *  password does not linger. Opening one closes the others. */
export function toggleAcctPanel(id: string): void {
  const panel = document.getElementById(id);
  if (!panel) return;
  const opening = panel.hidden;
  for (const other of document.querySelectorAll<HTMLElement>('#s-account-section .acct-panel')) {
    if (other !== panel) { other.hidden = true; clearPanelInputs(other); }
  }
  panel.hidden = !opening;
  if (opening) panel.querySelector<HTMLInputElement>('input')?.focus();
  else clearPanelInputs(panel);
}

function clearPanelInputs(panel: HTMLElement): void {
  for (const input of panel.querySelectorAll<HTMLInputElement>('input')) input.value = '';
}

function twoFactorError(msg: string) {
  const el = document.getElementById('s-2fa-error');
  if (el) { el.textContent = msg; el.style.display = msg ? 'block' : 'none'; }
}

/** Step one: get a secret + QR, and show them until a code proves it works. */
export async function twoFactorStart(): Promise<void> {
  twoFactorError('');
  const pw = acctVal('s-2fa-pw');
  if (!pw) { twoFactorError('Enter your current password to continue.'); return; }
  const { ok, data, status } = await api.authTOTPStart(pw);
  if (!ok) {
    twoFactorError(status === 401 ? 'That password is not correct.' : 'Could not start two-factor setup.');
    return;
  }
  const panel = document.getElementById('s-2fa-enrol');
  if (!panel) return;
  panel.innerHTML = `
    <div class="totp-enrol">
      <div class="totp-enrol-steps">
        <div style="font-weight:600;color:var(--text);margin-bottom:8px">1. Scan this with your authenticator app</div>
        <div style="font-size:11px;color:var(--text3);margin-bottom:10px">Google Authenticator, Microsoft Authenticator, Aegis, 1Password — any of them.</div>
        <div style="font-weight:600;color:var(--text);margin:14px 0 6px">Can't scan it?</div>
        <div style="font-size:11px;color:var(--text3);margin-bottom:6px">Add an account manually and type this key in:</div>
        <code class="totp-secret" id="s-2fa-secret">${esc(data.secret)}</code>
        <button type="button" class="btn btn-ghost btn-sm" style="margin-top:6px" onclick="copyTOTPSecret()">Copy key</button>
        <div style="font-weight:600;color:var(--text);margin:16px 0 6px">2. Enter the code it shows</div>
        <div style="display:flex;gap:8px;align-items:center;flex-wrap:wrap">
          <input class="form-input" type="text" id="s-2fa-verify" placeholder="6-digit code" inputmode="numeric"
                 autocomplete="one-time-code" maxlength="6" style="max-width:140px"/>
          <button type="button" class="btn btn-primary btn-sm" onclick="twoFactorEnable()">Verify &amp; turn on</button>
        </div>
        <div style="font-size:11px;color:var(--text3);margin-top:8px">Nothing changes until this code checks out — so a mistyped key can't lock you out.</div>
      </div>
      <div class="totp-qr">${data.qr_svg || '<div style="font-size:11px;color:var(--text3)">QR unavailable — use the key on the left.</div>'}</div>
    </div>`;
  _pendingSecret = data.secret_compact;
  (document.getElementById('s-2fa-verify') as HTMLInputElement | null)?.focus();
}

/** The secret being enrolled, held here rather than passed through an inline
 *  handler — attribute escaping happens before the JS parser sees the value,
 *  so a string in an onclick can never be made safe by escaping alone. */
let _pendingSecret = '';

export async function copyTOTPSecret(): Promise<void> {
  try {
    await navigator.clipboard.writeText(_pendingSecret);
    _sd?.toast('Setup key copied', 'success');
  } catch {
    _sd?.toast('Could not copy — select the key and copy it manually', 'error');
  }
}

/** Step two: verify a generated code, which switches 2FA on and issues the
 *  recovery codes. */
export async function twoFactorEnable(): Promise<void> {
  twoFactorError('');
  const code = acctVal('s-2fa-verify').trim();
  if (!code) { twoFactorError('Enter the code from your authenticator app.'); return; }
  const { ok, data } = await api.authTOTPEnable(code);
  if (!ok || !data.ok) {
    // Another tab got there first: redraw the section so it shows the real
    // state, then say what happened (the redraw clears the old message).
    if (data.error === 'totp_already_enabled' || data.error === 'totp_setup_changed') {
      await renderAccountSection();
      twoFactorError(data.error === 'totp_already_enabled'
        ? 'Two-factor authentication was already turned on, in another tab or window.'
        : 'Setup was restarted or cancelled in another tab, so this key no longer applies. Two-factor authentication is still off.');
      return;
    }
    twoFactorError(data.error === 'totp_invalid'
      ? 'That code did not match. Codes change every 30 seconds — try the one showing now.'
      : 'Could not enable two-factor authentication.');
    return;
  }
  _sd?.toast('Two-factor authentication enabled', 'success');
  await renderAccountSection();
  showRecoveryCodes(data.recovery_codes ?? []);
}

/** Turn 2FA off — needs the password and a current second factor. */
export async function twoFactorDisable(): Promise<void> {
  twoFactorError('');
  const pw = acctVal('s-2fa-offpw');
  const code = acctVal('s-2fa-code').trim();
  if (!pw || !code) { twoFactorError('Enter your password and a current code.'); return; }
  if (!confirm('Turn off two-factor authentication?\n\nYour account will be protected by its password alone, and your recovery codes will stop working.')) return;
  const { ok, data, status } = await api.authTOTPDisable(pw, code);
  if (!ok || !data.ok) {
    twoFactorError(status === 401 && data.error === 'totp_invalid'
      ? 'That code is not valid.'
      : status === 401 ? 'That password is not correct.'
      : 'Could not turn off two-factor authentication.');
    return;
  }
  _sd?.toast('Two-factor authentication turned off', 'success');
  await renderAccountSection();
}

/** Issue a fresh set of recovery codes, invalidating the old ones. */
export async function twoFactorRegenerate(): Promise<void> {
  twoFactorError('');
  const pw = acctVal('s-2fa-pw');
  if (!pw) { twoFactorError('Enter your current password to continue.'); return; }
  if (!confirm('Generate new recovery codes?\n\nYour existing codes will stop working immediately.')) return;
  const { ok, data, status } = await api.authTOTPRegenerateRecovery(pw);
  if (!ok || !data.ok) {
    twoFactorError(status === 401 ? 'That password is not correct.' : 'Could not generate new recovery codes.');
    return;
  }
  await renderAccountSection();
  showRecoveryCodes(data.recovery_codes ?? []);
}

/** Show the codes once. Only their hashes are stored, so this is the single
 *  opportunity to save them — hence the deliberately obstructive panel. */
function showRecoveryCodes(codes: string[]): void {
  const panel = document.getElementById('s-2fa-enrol');
  if (!panel || !codes.length) return;
  panel.innerHTML = `
    <div class="recovery-codes">
      <div style="font-weight:600;color:var(--text);margin-bottom:4px"><i class="fas fa-key" style="margin-right:6px;color:var(--amber)"></i>Save your recovery codes</div>
      <div style="font-size:11px;color:var(--text3);margin-bottom:10px">Each works once, in place of a code from your app — this is how you get back in if you lose your phone. They are shown now and never again.</div>
      <div class="recovery-code-grid">${codes.map(c => `<code>${esc(c)}</code>`).join('')}</div>
      <div style="display:flex;gap:8px;margin-top:12px;flex-wrap:wrap">
        <button type="button" class="btn btn-ghost btn-sm" onclick="copyRecoveryCodes()">Copy all</button>
        <button type="button" class="btn btn-ghost btn-sm" onclick="downloadRecoveryCodes()">Download</button>
        <button type="button" class="btn btn-primary btn-sm" onclick="dismissRecoveryCodes()">I've saved them</button>
      </div>
    </div>`;
  _recoveryCodes = codes;
}

let _recoveryCodes: string[] = [];

export async function copyRecoveryCodes(): Promise<void> {
  try {
    await navigator.clipboard.writeText(_recoveryCodes.join('\n'));
    _sd?.toast('Recovery codes copied', 'success');
  } catch {
    _sd?.toast('Could not copy — select the codes and copy them manually', 'error');
  }
}

export function downloadRecoveryCodes(): void {
  const body = [
    'Yata two-factor recovery codes',
    'Each code can be used once, in place of a code from your authenticator app.',
    '', ..._recoveryCodes, '',
  ].join('\n');
  const url = URL.createObjectURL(new Blob([body], { type: 'text/plain' }));
  const a = document.createElement('a');
  a.href = url;
  a.download = 'yata-recovery-codes.txt';
  a.click();
  URL.revokeObjectURL(url);
}

export function dismissRecoveryCodes(): void {
  _recoveryCodes = [];
  const panel = document.getElementById('s-2fa-enrol');
  if (panel) panel.innerHTML = '';
}

/** Create the first account (enable login protection). */
export async function accountSetup(): Promise<void> {
  acctError('');
  const username = acctVal('s-acct-username').trim();
  const pw = acctVal('s-acct-password');
  const pw2 = acctVal('s-acct-password2');
  if (!username) { acctError('Enter a username.'); return; }
  if (pw.length < _minPwLen) { acctError(`Password must be at least ${_minPwLen} characters.`); return; }
  if (pw !== pw2) { acctError('Passwords do not match.'); return; }
  const { ok, data } = await api.authSetup(username, pw);
  if (ok && data.ok) {
    _sd?.toast('Login protection enabled', 'success');
    await renderAccountSection();
  } else {
    acctError(pwErrorText(data.error) ?? 'Could not enable login protection.');
  }
}

/** Maps the server's password-policy error codes to something readable. */
function pwErrorText(err?: string): string | null {
  if (err === 'password_too_short') return `Password must be at least ${_minPwLen} characters.`;
  // bcrypt ignores anything past 72 bytes, so a longer one is refused rather
  // than silently half-checked.
  if (err === 'password_too_long') return 'Password is too long — 72 characters maximum.';
  return null;
}

/** Change the account password. */
export async function accountChangePassword(): Promise<void> {
  acctError('');
  const cur = acctVal('s-acct-curpw');
  const nw = acctVal('s-acct-newpw');
  const nw2 = acctVal('s-acct-newpw2');
  if (nw.length < _minPwLen) { acctError(`New password must be at least ${_minPwLen} characters.`); return; }
  if (nw !== nw2) { acctError('New passwords do not match.'); return; }
  const { ok, data, status } = await api.authChangePassword(cur, nw);
  if (ok && data.ok) {
    _sd?.toast('Password changed', 'success');
    await renderAccountSection();
  } else {
    acctError(pwErrorText(data.error) ?? (status === 401 ? 'Current password is incorrect.' : 'Could not change password.'));
  }
}

/** Disable login protection (remove the account). Needs a code when 2FA is on. */
export async function accountDisable(): Promise<void> {
  acctError('');
  const pw = acctVal('s-acct-disablepw');
  const needsCode = document.getElementById('s-acct-disablecode') !== null;
  const code = acctVal('s-acct-disablecode').trim();
  if (!pw) { acctError('Enter your current password to confirm.'); return; }
  if (needsCode && !code) { acctError('Enter your password and a current code.'); return; }
  const { ok, data, status } = await api.authDisable(pw, code || undefined);
  if (ok && data.ok) {
    _sd?.toast('Login protection disabled', 'success');
    await renderAccountSection();
  } else {
    acctError(status === 401 && data.error === 'totp_invalid' ? 'That code is not valid.'
      : status === 401 ? 'Current password is incorrect.'
      : status === 429 ? 'Too many failed attempts. Try again later.'
      : 'Could not disable login protection.');
  }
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
    setVal2(`s-ver-${id}`, comp.current || '—');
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
      setVal2('s-ver-commit', s.commit);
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
      setVal2('s-ver-built', isNaN(d.getTime()) ? s.build_date : d.toLocaleString());
    }
  }

  const status = document.getElementById('s-update-status');
  if (status) {
    if (s.error) status.textContent = `Check failed: ${s.error}`;
    else if (s.checked_at) status.textContent = `Last checked ${new Date(s.checked_at * 1000).toLocaleString()}`;
    else status.textContent = '';
  }
}

function setVal2(id: string, text: string) { const el = document.getElementById(id); if (el) el.textContent = text; }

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

/** Persist the reverse-proxy header opt-in immediately (like the other toggles).
 *  On failure, revert appSettings AND the checkbox — mirrors togglePrivacyQuick
 *  (main.ts) — so the UI never claims a setting persisted when it didn't. */
/** The hostnames currently on screen, in order.
 *
 *  The stored shape has always been a list — the commas only ever existed in
 *  the old single input, so drawing one chip per host changes nothing on disk
 *  and nothing for anyone upgrading. */
function readAllowedHostsField(): string[] {
  const list = document.getElementById('s-host-list');
  if (!list) return appSettings.allowed_hosts ?? [];
  return [...list.querySelectorAll<HTMLElement>('[data-host]')]
    .map(el => el.dataset['host'] ?? '').filter(Boolean);
}

/** Draw the chips from the saved list.
 *
 *  The remove button carries no inline handler. It used to interpolate the
 *  hostname into an onclick through jsId(), whose allowlist is
 *  [A-Za-z0-9_-] — so every name containing a dot became the empty string and
 *  no × worked at all. Reaching for a stronger escape would have fixed the
 *  symptom; not building code out of user text is the actual answer, and it
 *  closes the "paste this in here" shape of problem for good. The click is
 *  delegated below and reads data-host, which is data and stays data. */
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
  // Whether a name is new is decided at this save's turn, on the list the
  // saves queued before it left: a removal still in flight is not on it.
  const saved = await commitAllowedHosts(list => addHosts(list, parts));
  if (saved === null) _sd?.toast('Already on the list', 'error');
  if (saved !== false) input.value = '';
  input.focus();
}

export async function removeAllowedHost(host: string): Promise<void> {
  await commitAllowedHosts(list => removeHost(list, host));
}

/** Save a hostname list, redrawing from whatever actually stuck. Resolves
 *  true when saved, false when refused, null when the edit had nothing to do.
 *
 *  Worth getting right: someone typing their domain here is usually doing it
 *  BEFORE they travel, and will not find out it failed until they are away
 *  from the machine. So a rejection has to be visible now, not silent. */
async function commitAllowedHosts(edit: (current: string[]) => string[] | null): Promise<boolean | null> {
  if (!_sd) return false;
  // The edit is applied when this save's turn comes, to the list as the saves
  // before it left it: removing a then b from [a, b] quickly must end at [].
  // An edit returning null changes nothing, and nothing is sent.
  const res = await patchSettingsNow(() => {
    const next = edit(appSettings.allowed_hosts ?? []);
    return next ? { allowed_hosts: next } : null;
  });
  if (!res) return null;
  const { ok, data } = res;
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
export function openSettingsPage(settings: AppSettings, _meta: unknown[], deps: SettingsDeps) {
  _sd = deps;
  (document.getElementById('s-qui-url') as HTMLInputElement).value = settings.qui_url ?? 'http://localhost:7476';
  // Mask round-trip: show the mask sentinel (NOT a blank field) when a key is
  // stored — saving sends it back unchanged; typing replaces; clearing clears.
  (document.getElementById('s-qui-key') as HTMLInputElement).value = settings.qui_api_key ?? '';
  setPlaceholder('s-qui-key', settings.qui_api_key ? `${MASKED_KEY} = keep current key` : 'Your qui API key');
  (document.getElementById('s-qui-seedsize-mode') as HTMLSelectElement).value = settings.qui_seedsize_mode ?? 'off';
  const quiAlertsTrack = document.getElementById('s-qui-alerts-track');
  if (quiAlertsTrack) quiAlertsTrack.className = `toggle-track ${settings.qui_alerts_enabled ? 'on' : ''}`;

  const faviconTrack = document.getElementById('s-favicon-track');
  const privateTrack = document.getElementById('s-private-track');
  const quiBarsTrack = document.getElementById('s-qui-bars-track');
  const statSrcTrack = document.getElementById('s-stat-src-track');
  if (faviconTrack) faviconTrack.className = `toggle-track ${settings.show_favicons ? 'on' : ''}`;
  if (privateTrack) privateTrack.className = `toggle-track ${settings.private_mode ? 'on' : ''}`;
  if (quiBarsTrack) quiBarsTrack.className = `toggle-track ${settings.qui_bars_visible !== false ? 'on' : ''}`;
  applyQuiOptionsEnabled(settings.qui_bars_visible !== false);
  if (statSrcTrack) statSrcTrack.className = `toggle-track ${settings.show_stat_sources ? 'on' : ''}`;
  const pwEtaTrack = document.getElementById('s-pw-eta-track');
  if (pwEtaTrack) pwEtaTrack.className = `toggle-track ${settings.show_pathway_etas !== false ? 'on' : ''}`;
  const pwDisabledTrack = document.getElementById('s-pw-disabled-track');
  if (pwDisabledTrack) pwDisabledTrack.className = `toggle-track ${settings.pathways_include_disabled ? 'on' : ''}`;
  const trendTrack = document.getElementById('s-trend-est-track');
  if (trendTrack) trendTrack.className = `toggle-track ${settings.show_trend_estimates !== false ? 'on' : ''}`;
  const targetEtaTrack = document.getElementById('s-target-eta-track');
  if (targetEtaTrack) targetEtaTrack.className = `toggle-track ${settings.show_target_etas !== false ? 'on' : ''}`;
  const rateHoverTrack = document.getElementById('s-rate-hover-track');
  if (rateHoverTrack) rateHoverTrack.className = `toggle-track ${settings.show_rate_hovers !== false ? 'on' : ''}`;
  const trackerRulesTrack = document.getElementById('s-tracker-rules-track');
  if (trackerRulesTrack) trackerRulesTrack.className = `toggle-track ${settings.show_tracker_rules !== false ? 'on' : ''}`;
  const unreadMailTrack = document.getElementById('s-unread-mail-track');
  if (unreadMailTrack) unreadMailTrack.className = `toggle-track ${settings.show_unread_mail !== false ? 'on' : ''}`;
  const unreadNotifTrack = document.getElementById('s-unread-notif-track');
  if (unreadNotifTrack) unreadNotifTrack.className = `toggle-track ${settings.show_unread_notifications !== false ? 'on' : ''}`;
  const hnrHighlightTrack = document.getElementById('s-hnr-highlight-track');
  if (hnrHighlightTrack) hnrHighlightTrack.className = `toggle-track ${settings.highlight_hnr !== false ? 'on' : ''}`;
  const loginClickTrack = document.getElementById('s-login-click-track');
  // Off by default, so this reads truthiness rather than "!== false".
  if (loginClickTrack) loginClickTrack.className = `toggle-track ${settings.login_reset_on_link_click ? 'on' : ''}`;
  const goalPacingTrack = document.getElementById('s-goal-pacing-track');
  if (goalPacingTrack) goalPacingTrack.className = `toggle-track ${settings.show_goal_pacing !== false ? 'on' : ''}`;
  const goalChipsTrack = document.getElementById('s-goal-chips-track');
  if (goalChipsTrack) goalChipsTrack.className = `toggle-track ${settings.show_goal_chips !== false ? 'on' : ''}`;
  const durFmt = settings.duration_format || 'ym';
  document.querySelectorAll<HTMLInputElement>('input[name="s-duration-format"]').forEach(r => {
    r.checked = r.value === durFmt;
  });

  // Scrape rate-limit settings
  const apiOnlyTrack = document.getElementById('s-api-only-track');
  if (apiOnlyTrack) apiOnlyTrack.className = `toggle-track ${settings.api_only_mode ? 'on' : ''}`;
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

  // Every toggle the preview can demonstrate re-renders it on click.
  //
  // Only the radios did this before, so a toggle changed the saved setting and
  // the card sat there unchanged — including the two the preview already read.
  // The card is the page's explanation of what these do; it has to move when
  // they do. The inline onclick flips the class first (it is an attribute
  // handler, so it runs before listeners added here), and previewSettings()
  // then reads the new state.
  for (const id of PREVIEW_TOGGLE_IDS) {
    document.getElementById(id)?.addEventListener('click', () => renderThemePreview());
  }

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
  if (backupTrack) backupTrack.className = `toggle-track ${settings.backup_enabled ? 'on' : ''}`;
  const freqSel = document.getElementById('s-backup-frequency') as HTMLSelectElement | null;
  if (freqSel) freqSel.value = settings.backup_frequency || 'weekly';
  const keepInput = document.getElementById('s-backup-keep') as HTMLInputElement | null;
  if (keepInput) keepInput.value = String(settings.backup_keep || 5);
  (window as unknown as { _applyBackupLock?: () => void })._applyBackupLock?.();
  void renderBackupList();

  // Initial preview render reflecting the saved settings.
  renderThemePreview();

  // Reflect API-only / auto-calc lock state on the scrape inputs (defined as
  // an inline fallback in index.html and registered on window by the bundle).
  (window as unknown as { _applyScrapeLockouts?: () => void })._applyScrapeLockouts?.();

  // What the form showed when it opened: saves send only what differs.
  _formBaseline = { ...readSettingsForm(), qui_enabled_instances: [...(settings.qui_enabled_instances ?? [])].sort((a, b) => a - b) };

  setTimeout(() => deps.renderQUIInstanceChecklist(), 80);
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

export function toggleSettingsFavicon() {
  const t = document.getElementById('s-favicon-track');
  if (!t) return;
  const on = !t.classList.contains('on');
  t.className = `toggle-track ${on ? 'on' : ''}`;
  _sd?.applyFavicon(on);
}

export function toggleSettingsPrivate() {
  const t = document.getElementById('s-private-track');
  if (!t) return;
  const on = !t.classList.contains('on');
  t.className = `toggle-track ${on ? 'on' : ''}`;
  document.body.classList.toggle('private-mode', on);
  renderThemePreview();
}

export function toggleSettingsQuiAlerts() {
  const t = document.getElementById('s-qui-alerts-track');
  if (!t) return;
  t.className = `toggle-track ${t.classList.contains('on') ? '' : 'on'}`;
}

export function toggleSettingsQuiBars() {
  const t = document.getElementById('s-qui-bars-track');
  if (!_sd) return;
  const on = !t?.classList.contains('on');
  if (t) t.className = `toggle-track ${on ? 'on' : ''}`;
  applyQuiOptionsEnabled(on);
  _sd.applyQuiBarsVisible(on);
}

/** Grey out + deactivate the qui connection/instance options while the
 *  integration is toggled off (they'd have no visible effect anyway). */
function applyQuiOptionsEnabled(on: boolean) {
  document.getElementById('s-qui-options')?.classList.toggle('qui-options-disabled', !on);
}

export function toggleSettingsStatSources() {
  const t = document.getElementById('s-stat-src-track');
  if (!t) return;
  const on = !t.classList.contains('on');
  t.className = `toggle-track ${on ? 'on' : ''}`;
  _sd?.applyStatSources(on);
  renderThemePreview();
}

export function onQuiInstanceToggle() {
  if (!_sd) return;
  const enabledIds: number[] = [];
  document.querySelectorAll<HTMLInputElement>('.qui-inst-toggle:checked')
    .forEach(cb => enabledIds.push(parseInt(cb.value)));
  _sd.applyQuiInstances(enabledIds);
}

/** POST /api/defs/reload — re-read tracker definition files at runtime.
 *  Returns whether the reload succeeded, so the caller (main.ts) knows
 *  whether it's safe to chain the follow-up full refresh. */
export async function reloadDefs(toastFn?: (msg: string, type?: ToastType) => void): Promise<boolean> {
  const notify = toastFn ?? _sd?.toast;
  const btn = document.getElementById('s-reload-defs-btn') as HTMLButtonElement | null;
  if (btn) btn.disabled = true;
  const { ok, data } = await api.reloadDefs();
  if (btn) btn.disabled = false;
  const success = ok && data.ok;
  if (success) {
    _defsCache = null; // force re-fetch next time the add modal opens
    notify?.(`Definitions reloaded — ${data.trackers} trackers, ${data.types} types`, 'success');
  } else {
    notify?.('Failed to reload definitions', 'error');
  }
  for (const issue of data?.issues ?? []) {
    // A warning means the def loaded with something in it ignored — worth
    // seeing, but not the same as a def that was thrown away.
    notify?.(`${issue.file}: ${issue.error}`, issue.warning ? 'warning' : 'error');
  }
  return success;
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
    qui_seedsize_mode:     ((document.getElementById('s-qui-seedsize-mode') as HTMLSelectElement)?.value ?? 'off') as AppSettings['qui_seedsize_mode'],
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
    highlight_hnr:             isOn('s-hnr-highlight-track', true),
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
    allowed_hosts:            readAllowedHostsField(),
  };
  // The instance list is drawn after a qui round trip; until it is on screen
  // there is nothing to read, and reading [] would switch every instance off.
  if (document.querySelector('.qui-inst-toggle')) form.qui_enabled_instances = enabledIds.sort((a, b) => a - b);
  return form;
}


/** The form's values when it opened, advanced as saves land. A save sends
 *  only the settings that differ from it, so a tab open since before another
 *  tab (or a restart with an edited config) changed something can't put the
 *  old value back (#94). */
let _formBaseline: Partial<AppSettings> | null = null;
/** Saves from this tab run one at a time, in order. */
let _saveChain: Promise<void> = Promise.resolve();

export function saveSettings(deps: SettingsDeps): Promise<void> {
  _saveChain = _saveChain.then(() => saveSettingsNow(deps), () => saveSettingsNow(deps));
  return _saveChain;
}

/** Save a few settings straight away (a toggle, the hostname list), queued
 *  behind this tab's form saves. On success they join the baseline, so a later
 *  save of something else doesn't resend them over another tab's change.
 *  A function returning null at its turn has nothing left to change: no
 *  request is sent, and the result is null. */
export function patchSettingsNow(changes: Partial<AppSettings>): ReturnType<typeof api.patchSettings>;
export function patchSettingsNow(
  changes: () => Partial<AppSettings> | null,
): Promise<Awaited<ReturnType<typeof api.patchSettings>> | null>;
export function patchSettingsNow(
  changes: Partial<AppSettings> | (() => Partial<AppSettings> | null),
): Promise<Awaited<ReturnType<typeof api.patchSettings>> | null> {
  const run = async () => {
    // A function is evaluated now, at this save's turn, so an edit builds on
    // the saves queued before it rather than on what the page showed earlier.
    const c = typeof changes === 'function' ? changes() : changes;
    if (c === null) return null;
    const res = await api.patchSettings(c);
    if (res.ok) {
      // Applied here, before the next queued save runs, not by the caller.
      Object.assign(appSettings, JSON.parse(JSON.stringify(c)));
      if (_formBaseline) Object.assign(_formBaseline, JSON.parse(JSON.stringify(c)));
    }
    return res;
  };
  const result = _saveChain.then(run, run);
  _saveChain = result.then(() => undefined, () => undefined);
  return result;
}

async function saveSettingsNow(deps: SettingsDeps) {
  const btn = document.getElementById('s-save-btn') as HTMLButtonElement | null;
  const form = readSettingsForm();
  const base = _formBaseline ?? {};
  const changes: Partial<AppSettings> = {};
  for (const [k, v] of Object.entries(form)) {
    if (JSON.stringify(v) !== JSON.stringify((base as Record<string, unknown>)[k])) {
      (changes as Record<string, unknown>)[k] = v;
    }
  }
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
    _formBaseline = { ...(_formBaseline ?? base), ...changes };
    deps.toast('Settings saved', 'success');
    await deps.loadSettings();
    // Re-sync the key field with the (re)masked value so a second save
    // round-trips safely instead of wiping the stored key.
    setVal('s-qui-key', appSettings.qui_api_key ?? '');
    if (_formBaseline) _formBaseline.qui_api_key = appSettings.qui_api_key ?? '';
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
  _editPanel++;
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

function setEl(id: string, text: string)        { const el = document.getElementById(id);                     if (el) el.textContent = text; }
function setVal(id: string, val: string)         { const el = document.getElementById(id) as HTMLInputElement; if (el) el.value = val; }
function getVal(id: string): string             { return (document.getElementById(id) as HTMLInputElement)?.value?.trim() ?? ''; }
function setPlaceholder(id: string, ph: string) { const el = document.getElementById(id) as HTMLInputElement; if (el) el.placeholder = ph; }
function show(id: string) { const el = document.getElementById(id); if (el) el.style.display = ''; }
function hide(id: string) { const el = document.getElementById(id); if (el) el.style.display = 'none'; }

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
