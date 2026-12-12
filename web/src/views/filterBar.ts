// views/filterBar.ts — the row of filter chips above the grid and the table.
// Both views draw the same bar from the same filter (utils/filters.ts); a
// change redraws both through the callback main.ts sets.
import type { ScrapeStatusMap, Tracker, TrackerStatsResponse } from '../types';
import { esc } from '../utils/format';
import {
  emptyFilter, filterActive, filterTrackers, loadFilter, saveFilter, trackerActions, trackerStatus, typeOf,
} from '../utils/filters';
import type { DashFilter, TrackerAction, TrackerStatus } from '../utils/filters';

let filter: DashFilter = loadFilter();
let rerender: () => void = () => {};

/** Set by main.ts: redraw the grid and the table. */
export function setFilterRerender(fn: () => void): void { rerender = fn; }

/** The filter as it stands, for the views to apply. */
export function dashFilter(): DashFilter { return filter; }

const STATUS_CHIPS: { value: TrackerStatus; label: string; tip: string }[] = [
  { value: 'live', label: 'Live', tip: 'Yata gets its stats from the tracker' },
  { value: 'nostats', label: 'No stats', tip: 'Yata gets nothing from the tracker: entered by hand, not set up, or nothing yet' },
  { value: 'unreachable', label: "Can't reach", tip: 'The last contact with the tracker failed' },
  { value: 'disabled', label: 'Disabled', tip: 'Kept as a record: never contacted, and shown only when this is chosen' },
];
const ACTION_CHIPS: { value: TrackerAction; label: string; tip: string }[] = [
  { value: 'mail', label: 'Mail', tip: 'Unread mail in your inbox' },
  { value: 'notifications', label: 'Notifications', tip: 'Unread notifications' },
  { value: 'login', label: 'Login due', tip: "A login deadline the card warns about, or Yata's session cookie has expired" },
];

function chip(group: string, value: string, label: string, tip: string, on: boolean, n: number): string {
  return `<button type="button" class="df-chip${on ? ' active' : ''}${n ? '' : ' is-empty'}" aria-pressed="${on}"
    data-filter="${esc(group)}" data-value="${esc(value)}" data-focus-key="df:${esc(group)}:${esc(value)}" title="${esc(tip)}">${esc(label)}<span class="df-n">${n}</span></button>`;
}

/** Draw the bar into one view's container. */
export function renderFilterBar(containerId: string, trackers: Tracker[], statsCache: Record<string, TrackerStatsResponse>, scrape: ScrapeStatusMap): void {
  const el = document.getElementById(containerId);
  if (!el) return;
  if (!trackers.length) { el.innerHTML = ''; return; }

  const status = new Map(trackers.map(t => [t.id, trackerStatus(t, statsCache[t.id])]));
  // What the other groups count: the trackers the dashboard can show at all.
  const pool = trackers.filter(t => status.get(t.id) !== 'disabled' || filter.status.includes('disabled'));
  const count = (pred: (t: Tracker) => boolean, from = pool) => from.filter(pred).length;
  // A chosen type stays listed after its last tracker goes, so it can be turned off.
  const types = [...new Set([...trackers.map(typeOf), ...filter.type])].sort((a, b) => a.localeCompare(b));
  const shown = filterTrackers(trackers, statsCache, filter, scrape).length;

  el.innerHTML = `
    <span class="df-group"><span class="df-label">Status</span>
      ${STATUS_CHIPS.map(c => chip('status', c.value, c.label, c.tip, filter.status.includes(c.value),
        count(t => status.get(t.id) === c.value, trackers))).join('')}</span>
    ${types.length > 1 || filter.type.length ? `<span class="df-group"><span class="df-label">Type</span>
      ${types.map(ty => chip('type', ty, ty, `Trackers of type ${ty}`, filter.type.includes(ty), count(t => typeOf(t) === ty))).join('')}</span>` : ''}
    <span class="df-group">${chip('event', 'on', 'Event on', 'The tracker has an event on now', filter.event,
      count(t => String(statsCache[t.id]?.fields?.['active_event']?.value ?? '').trim() !== ''))}</span>
    <span class="df-group"><span class="df-label">Needs action</span>
      ${ACTION_CHIPS.map(c => chip('action', c.value, c.label, c.tip, filter.action.includes(c.value),
        count(t => trackerActions(t, statsCache[t.id], scrape).includes(c.value)))).join('')}</span>
    ${filterActive(filter) ? `<span class="df-summary">Showing ${shown} of ${pool.length}
      · <button type="button" class="df-clear" data-focus-key="df:clear">Clear</button></span>` : ''}`;

  el.querySelectorAll<HTMLElement>('.df-chip').forEach(b => {
    b.onclick = () => toggle(b.dataset['filter']!, b.dataset['value']!);
  });
  const clear = el.querySelector<HTMLElement>('.df-clear');
  if (clear) clear.onclick = () => apply(emptyFilter());
}

function toggle(group: string, value: string): void {
  const flip = <T extends string>(list: T[], v: T) => list.includes(v) ? list.filter(x => x !== v) : [...list, v];
  const next = { ...filter };
  if (group === 'status') next.status = flip(filter.status, value as TrackerStatus);
  else if (group === 'type') next.type = flip(filter.type, value);
  else if (group === 'event') next.event = !filter.event;
  else if (group === 'action') next.action = flip(filter.action, value as TrackerAction);
  apply(next);
}

function apply(next: DashFilter): void {
  filter = next;
  saveFilter(filter);
  rerender();
}
