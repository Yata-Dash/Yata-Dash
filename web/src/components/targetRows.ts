// components/targetRows.ts — what the two target editors share: the card's
// popover (targetsPopover.ts) and the tracker panel (trackerPanel.ts). Each draws
// its own rows; these read and check them. A row is an element with
// data-target-key holding a [data-target-input] and, except account age, a
// [data-target-deadline].
import type { Tracker, TrackerStatsResponse } from '../types';
import { esc } from '../utils/format';
import { defaultGoalDeadline } from '../utils/pacing';
import { normalizeTargetValue } from '../utils/targets';
import { normalizeInput } from '../utils/units';
import type { ValueShape } from '../utils/units';
import { strOf } from '../state';

const rowsIn = (wrap: ParentNode) => wrap.querySelectorAll<HTMLElement>('[data-target-key]');

/** The stats that already have a row. */
export function targetKeys(wrap: ParentNode): Set<string> {
  return new Set([...rowsIn(wrap)].map(el => el.dataset['targetKey'] ?? ''));
}

/** Fill a "+ Add" picker with the stats that are not added yet. */
export function fillStatPicker(sel: HTMLSelectElement, specs: { key: string; label: string }[], added: Set<string>): void {
  sel.innerHTML = `<option value="">&#8212; choose a stat &#8212;</option>` +
    specs.filter(s => !added.has(s.key))
      .map(s => `<option value="${esc(s.key)}">${esc(s.label)}</option>`).join('');
}

/** The rows as a targets map. Empty and unreadable values are left out. */
export function readTargets(wrap: ParentNode): Record<string, string> {
  const out: Record<string, string> = {};
  for (const row of rowsIn(wrap)) {
    const key = row.dataset['targetKey'] ?? '';
    const raw = row.querySelector<HTMLInputElement>('[data-target-input]')?.value ?? '';
    const norm = key ? normalizeTargetValue(key, raw) : null;
    if (norm != null) out[key] = norm;
  }
  return out;
}

/** The rows' goal dates. An empty one is left out, which is how clearing a
 *  date removes it. */
export function readDeadlines(wrap: ParentNode): Record<string, string> {
  const out: Record<string, string> = {};
  for (const row of rowsIn(wrap)) {
    const key = row.dataset['targetKey'] ?? '';
    if (!key || key === 'days') continue;
    const val = row.querySelector<HTMLInputElement>('[data-target-deadline]')?.value ?? '';
    if (val) out[key] = val;
  }
  return out;
}

/** Rewrite a typed value in its usual form ("200g" → "200.00 GB"), or say
 *  under it why it can't be read. Empty counts as readable. */
export function checkValue(input: HTMLInputElement, err: HTMLElement | null, shape: ValueShape): boolean {
  const raw = input.value.trim();
  const res = raw ? normalizeInput(shape, raw) : { ok: true as const, value: '' };
  input.classList.toggle('input-error', !res.ok);
  if (err) {
    err.hidden = res.ok;
    err.textContent = res.ok ? '' : res.error;
  }
  if (res.ok && res.value !== input.value) input.value = res.value;
  return res.ok;
}

/** The join date goal dates count from: the tracker's own, or one typed in. */
export function joinDateOf(t: Tracker, resp: TrackerStatsResponse | undefined): string | undefined {
  return strOf(resp, 'join_date') || t.join_date || undefined;
}

/** When an empty goal date under wrap is first opened, fill it with the time
 *  left to the account age target being typed, and at least 30 days. */
export function wireGoalDatePrefill(wrap: HTMLElement, joinDate: () => string | undefined): void {
  if (wrap.dataset['prefillWired']) return;
  wrap.dataset['prefillWired'] = '1';
  wrap.addEventListener('focusin', e => {
    const input = (e.target as HTMLElement).closest<HTMLInputElement>('[data-target-deadline]');
    if (!input || input.value) return;
    const age = wrap.querySelector<HTMLInputElement>('[data-target-key="days"] [data-target-input]')?.value || undefined;
    input.value = defaultGoalDeadline(age, joinDate());
  });
}
