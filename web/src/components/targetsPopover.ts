// components/targetsPopover.ts — dashboard "Targets" quick-edit popover.
// The ONE edit that stays on the dashboard (also reached from the Tracker
// Detail page's Targets pencil): a small anchored popover with a "Load from
// group" dropdown listing the tracker's def groups plus "— manual —".
//   • A group → PUTs target_group + that group's BASE requirements mapped to
//     target keys (same mapping as the settings form).
//   • "— manual —" → opens an inline builder (one row per target + a stat
//     picker). It seeds from the tracker's CURRENT manual targets if it's
//     already manual, otherwise from the last manual targets you set here
//     (remembered per tracker) — never from the group you're leaving, so
//     switching group → manual gives a clean slate rather than the group's
//     numbers masquerading as your own.
import type { Tracker, TrackerGroupMap } from '../types';
import * as api from '../api';
import { esc } from '../utils/format';
import { groupRequirementsToTargets } from '../utils/group';
import { targetShape } from '../utils/units';
import { defaultGoalDeadline } from '../utils/pacing';
import { commonDeadline, fanDeadline, goalDateControlHtml, wireGoalDateUI } from './goalDate';
import { statsCache, strOf } from '../state';
import type { ToastType } from './toast';
import { buildAvailableTargetSpecs, targetDisplayValue, targetSpecFor } from '../utils/targets';
import type { TargetSpec } from '../utils/targets';
import { localStore } from '../utils/storage';
import { PopoverFocus } from '../utils/dialog';
import {
  checkValue, fillStatPicker, joinDateOf, readDeadlines, readTargets, targetKeys, wireGoalDatePrefill,
} from './targetRows';

interface PopoverDeps {
  trackers: () => Tracker[];
  groupDefs: () => TrackerGroupMap;
  loadTrackers: () => Promise<void>;
  toast: (msg: string, type?: ToastType) => void;
  // Called after a successful apply (after loadTrackers) so an open Tracker
  // Detail page live-updates its targets + charts. No-op elsewhere.
  afterApply?: () => void;
}

const MANUAL_CACHE_KEY = 'yata.manualTargets'; // Record<trackerId, Record<key,value>>

let _deps: PopoverDeps | null = null;
let _el: HTMLDivElement | null = null;
let _trackerId = '';
let _specs: TargetSpec[] = []; // available target stats for the open tracker

export function initTargetsPopover(deps: PopoverDeps): void {
  _deps = deps;
}

// ── Last-manual cache (per tracker, survives group round-trips) ──────────────

function cachedManual(id: string): Record<string, string> {
  try {
    const all = JSON.parse(localStore.get(MANUAL_CACHE_KEY) ?? '{}');
    const m = all?.[id];
    return m && typeof m === 'object' ? m : {};
  } catch { return {}; }
}

function cacheManual(id: string, targets: Record<string, string>): void {
  try {
    const all = JSON.parse(localStore.get(MANUAL_CACHE_KEY) ?? '{}');
    all[id] = targets;
    localStore.set(MANUAL_CACHE_KEY, JSON.stringify(all));
  } catch { /* private mode */ }
}

function ensureEl(): HTMLDivElement {
  if (_el) return _el;
  const el = document.createElement('div');
  el.id = 'targets-popover';
  el.className = 'targets-popover';
  el.setAttribute('role', 'dialog');
  el.setAttribute('aria-label', 'Edit targets');
  el.style.display = 'none';
  el.addEventListener('mousedown', e => e.stopPropagation());
  el.addEventListener('click', e => e.stopPropagation());
  // Leaving a value field rewrites it in canonical form or flags it — the
  // same treatment as the edit panel's chips.
  el.addEventListener('focusout', e => {
    const input = (e.target as HTMLElement).closest<HTMLElement>('[data-target-input]');
    const row = input?.closest<HTMLElement>('.target-edit-row');
    if (row) normalizeRow(row);
  });
  wireGoalDateUI(el); // icon-button open/clear/state for every goal control inside
  document.body.appendChild(el);

  // Close on outside click / Esc
  document.addEventListener('mousedown', e => {
    if (_el && _el.style.display !== 'none' && !_el.contains(e.target as Node)) closeTargetsPopover();
  });
  document.addEventListener('keydown', e => {
    if (e.key === 'Escape') closeTargetsPopover();
  });
  _el = el;
  return el;
}

/** Open the popover anchored to the pencil button that was clicked. */
export function openTargetsPopover(trackerId: string, anchor: HTMLElement): void {
  if (!_deps) return;
  const t = _deps.trackers().find(x => x.id === trackerId);
  if (!t) return;
  const groups = _deps.groupDefs()[t.def_key] ?? [];
  if (!groups.length && !buildAvailableTargetSpecs(t, statsCache[trackerId]).length) return;

  const el = ensureEl();
  _trackerId = trackerId;
  _specs = buildAvailableTargetSpecs(t, statsCache[trackerId]);

  // Live group from merged stats — highlighted so the user can see at a
  // glance where they currently sit when choosing a target group.
  const liveGroup = strOf(statsCache[trackerId], 'group');
  const startManual = !t.target_group;
  el.innerHTML = `
    <div class="targets-popover-title">Edit targets</div>
    <label class="form-label" style="font-size:11px" for="targets-popover-select">Load from group</label>
    <select class="form-input" id="targets-popover-select" style="margin:4px 0 10px">
      <option value="">&#8212; manual &#8212;</option>
      ${groups.map(g => {
        const isCurrent = !!liveGroup && g.name === liveGroup;
        const style = isCurrent ? ' style="color:var(--amber)"' : '';
        const label = isCurrent ? `★ ${esc(g.name)} (current)` : esc(g.name);
        return `<option value="${esc(g.name)}"${style} ${g.name === t.target_group ? 'selected' : ''}>${label}</option>`;
      }).join('')}
    </select>
    <div id="targets-popover-groupgoal" class="targets-popover-groupgoal" style="display:${startManual ? 'none' : 'flex'}">
      <span class="target-edit-label">Goal date <span class="targets-popover-groupgoal-hint">(whole group)</span></span>
      ${goalDateControlHtml('group', commonDeadline(t.target_group ? t.target_deadlines : undefined))}
    </div>
    <div id="targets-popover-manual" style="display:${startManual ? 'block' : 'none'}">
      <div id="targets-popover-rows" class="targets-popover-rows"></div>
      <div class="targets-popover-add">
        <select class="form-input" id="targets-popover-add-select"></select>
        <button type="button" class="btn btn-ghost btn-sm" id="targets-popover-add-btn">+ Add</button>
      </div>
    </div>
    <div class="targets-popover-actions">
      <button type="button" class="btn btn-ghost btn-sm" id="targets-popover-cancel">Cancel</button>
      <button type="button" class="btn btn-primary btn-sm" id="targets-popover-apply">Apply</button>
    </div>`;

  const sel = el.querySelector('#targets-popover-select') as HTMLSelectElement;
  sel.addEventListener('change', () => onGroupSelectChange(t));
  el.querySelector('#targets-popover-cancel')?.addEventListener('click', closeTargetsPopover);
  el.querySelector('#targets-popover-apply')?.addEventListener('click', () => { void applyTargetsPopover(); });
  el.querySelector('#targets-popover-add-btn')?.addEventListener('click', () => addRow());
  const rows = el.querySelector<HTMLElement>('#targets-popover-rows')!;
  rows.addEventListener('click', e => {
    const btn = (e.target as HTMLElement).closest<HTMLElement>('[data-remove]');
    if (btn) { btn.closest('.target-edit-row')?.remove(); refreshAddSelect(); }
  });
  wireGoalDatePrefill(rows, () => joinDateOf(t, statsCache[t.id]));

  // Seed the manual builder when opening already-manual (current targets).
  if (startManual) renderRows(seedManual(t), seedManualDeadlines(t));
  refreshAddSelect();
  if (!startManual) updateGroupGoalDefault(t, t.target_group);

  positionPopover(el, anchor);
  _focus.open(anchor, startManual ? el.querySelector<HTMLElement>('#targets-popover-add-select') : sel);
}

/** Focus back on the card's pencil when the popover closes from inside. */
const _focus = new PopoverFocus(() => _el);

function positionPopover(el: HTMLDivElement, anchor: HTMLElement): void {
  el.style.display = 'block';
  el.style.visibility = 'hidden';
  const r = anchor.getBoundingClientRect();
  const w = el.offsetWidth, h = el.offsetHeight;
  let left = r.left;
  let top  = r.bottom + 6;
  if (left + w > window.innerWidth - 8)  left = Math.max(8, window.innerWidth - w - 8);
  if (top + h > window.innerHeight - 8)  top  = Math.max(8, r.top - h - 6);
  el.style.left = `${left}px`;
  el.style.top  = `${top}px`;
  el.style.visibility = '';
}

/** Which manual targets to show when entering manual mode: the tracker's own
 *  values if it's already manual, else the last manual set here, else none —
 *  deliberately NOT the group's requirement values. */
function seedManual(t: Tracker): Record<string, string> {
  if (!t.target_group) return { ...(t.targets ?? {}) };
  return cachedManual(t.id);
}

/** Deadlines to seed alongside seedManual's targets — only when the tracker
 *  is ALREADY manual (its own target_deadlines); the local last-manual cache
 *  never carried deadlines, so switching from a group starts with none. */
function seedManualDeadlines(t: Tracker): Record<string, string> {
  return t.target_group ? {} : { ...(t.target_deadlines ?? {}) };
}

/** Point the group-goal control's empty-input default at the SELECTED
 *  group's remaining min_age (the "beat my age requirement" rule) — the
 *  manual rows' focusin prefill can't see a group's age requirement. */
function updateGroupGoalDefault(t: Tracker, groupName: string): void {
  const input = document.querySelector<HTMLInputElement>('#targets-popover-groupgoal [data-target-deadline]');
  if (!input) return;
  const g = (_deps?.groupDefs()[t.def_key] ?? []).find(x => x.name === groupName);
  const ageRaw = g ? groupRequirementsToTargets(g.requirements)['days'] : undefined;
  input.dataset['goalDefault'] = defaultGoalDeadline(ageRaw, joinDateOf(t, statsCache[t.id]));
}

function onGroupSelectChange(t: Tracker): void {
  const sel = document.getElementById('targets-popover-select') as HTMLSelectElement | null;
  const manual = document.getElementById('targets-popover-manual');
  const groupGoal = document.getElementById('targets-popover-groupgoal');
  if (!sel || !manual) return;
  if (groupGoal) groupGoal.style.display = sel.value ? 'flex' : 'none';
  if (sel.value) {
    manual.style.display = 'none';
    updateGroupGoalDefault(t, sel.value);
  } else {
    manual.style.display = 'block';
    // Reseed only when empty, so an accidental toggle doesn't wipe edits.
    if (!document.querySelector('#targets-popover-rows [data-target-key]')) renderRows(seedManual(t), seedManualDeadlines(t));
    refreshAddSelect();
    if (_el) positionPopover(_el, _el); // no-op reposition keeps it on-screen after growth
  }
}

/** Every target row EXCEPT account age gets an optional goal-date control
 *  (a small icon button; the date editor pops on demand so the value stays
 *  readable) — reaching an age by a date is arbitrary, so "days" never gets
 *  one. */
function rowHtml(key: string, value: string, deadline: string): string {
  const spec = targetSpecFor(key, _specs);
  return `<div class="target-edit-row" data-target-key="${esc(key)}">
    <span class="target-edit-label" title="${esc(spec.hint ?? '')}">${esc(spec.label)}</span>
    <input class="form-input" type="text" data-target-input placeholder="${esc(spec.placeholder)}" value="${esc(value)}"/>
    ${goalDateControlHtml(key, deadline)}
    <button type="button" class="btn btn-ghost btn-icon btn-sm target-edit-remove" data-remove="${esc(key)}" title="Remove target">&times;</button>
    <span class="target-edit-err" data-target-err hidden></span>
  </div>`;
}

/** Check one row's value, as the edit panel's chips do. */
function normalizeRow(row: HTMLElement): boolean {
  const input = row.querySelector<HTMLInputElement>('[data-target-input]');
  if (!input) return true;
  return checkValue(input, row.querySelector<HTMLElement>('[data-target-err]'), targetShape(row.dataset['targetKey'] ?? ''));
}

/** Every row readable — flags the ones that are not. */
function normalizeAllRows(): boolean {
  let ok = true;
  for (const row of document.querySelectorAll<HTMLElement>('#targets-popover-rows [data-target-key]')) {
    if (!normalizeRow(row)) ok = false;
  }
  return ok;
}

function renderRows(targets: Record<string, string>, deadlines: Record<string, string> = {}): void {
  const wrap = document.getElementById('targets-popover-rows');
  if (!wrap) return;
  wrap.innerHTML = Object.entries(targets)
    .filter(([k, v]) => v !== '' && !k.startsWith('count:'))
    .map(([k, v]) => rowHtml(k, targetDisplayValue(k, v), deadlines[k] ?? ''))
    .join('');
  refreshAddSelect();
}

function refreshAddSelect(): void {
  const sel = document.getElementById('targets-popover-add-select') as HTMLSelectElement | null;
  const rows = document.getElementById('targets-popover-rows');
  if (sel && rows) fillStatPicker(sel, _specs, targetKeys(rows));
}

function addRow(): void {
  const sel = document.getElementById('targets-popover-add-select') as HTMLSelectElement | null;
  const wrap = document.getElementById('targets-popover-rows');
  if (!sel || !wrap || !sel.value) return;
  wrap.insertAdjacentHTML('beforeend', rowHtml(sel.value, '', ''));
  refreshAddSelect();
  wrap.querySelector<HTMLInputElement>(`[data-target-key="${CSS.escape(sel.value)}"] input`)?.focus();
}

export function closeTargetsPopover(): void {
  _focus.close();
  if (_el) _el.style.display = 'none';
  _trackerId = '';
}

async function applyTargetsPopover(): Promise<void> {
  if (!_deps || !_trackerId) return;
  const t = _deps.trackers().find(x => x.id === _trackerId);
  const sel = document.getElementById('targets-popover-select') as HTMLSelectElement | null;
  if (!t || !sel) return;
  const groupName = sel.value;

  let payload;
  if (!groupName) {
    if (!normalizeAllRows()) {
      _deps.toast('Fix the highlighted value first', 'error');
      return;
    }
    // "— manual —": replace targets with the builder rows and clear the group.
    const rows = document.getElementById('targets-popover-rows')!;
    const targets = readTargets(rows);
    const target_deadlines = readDeadlines(rows);
    cacheManual(t.id, targets); // remember for next time
    payload = { target_group: '', targets, target_deadlines };
  } else {
    // A group carries ONE optional goal date for the whole requirement set —
    // fanned out per key on save, since that's the storage the pacing/alert
    // layer already understands. Empty control = no goal (clears any old
    // per-key deadlines: the control shows the state, so what you see is
    // what gets saved).
    const g = (_deps.groupDefs()[t.def_key] ?? []).find(x => x.name === groupName);
    if (!g) return;
    const targets = groupRequirementsToTargets(g.requirements);
    const date = document.querySelector<HTMLInputElement>('#targets-popover-groupgoal [data-target-deadline]')?.value ?? '';
    payload = { target_group: groupName, targets, target_deadlines: date ? fanDeadline(targets, date) : {} };
  }

  const btn = document.getElementById('targets-popover-apply') as HTMLButtonElement | null;
  if (btn) btn.disabled = true;
  const { ok } = await api.updateTracker(_trackerId, payload);
  if (btn) btn.disabled = false;
  if (ok) {
    closeTargetsPopover();
    _deps.toast(groupName ? `Targets loaded from ${groupName}` : 'Manual targets saved', 'success');
    await _deps.loadTrackers(); // re-renders the row/card with fresh targets
    _deps.afterApply?.();        // live-update an open Tracker Detail page
  } else {
    _deps.toast('Failed to update targets', 'error');
  }
}
