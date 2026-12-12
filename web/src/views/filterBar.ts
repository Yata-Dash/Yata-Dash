// views/filterBar.ts — the row of filters above the grid and the table.
// Both views draw the same bar from the same filter (utils/filters.ts); a
// change redraws both through the callback main.ts sets. Settings → Display
// can hide the bar; hidden, it filters nothing.
import { appSettings } from '../state';
import type { ScrapeStatusMap, Tracker, TrackerStatsResponse } from '../types';
import { esc } from '../utils/format';
import {
  emptyFilter, filterActive, filterTrackers, loadFilter, saveFilter, trackerAlerts, trackerStatus, typeOf,
} from '../utils/filters';
import type { DashFilter, TrackerAlert, TrackerStatus } from '../utils/filters';

let filter: DashFilter = loadFilter();
let rerender: () => void = () => {};

/** Set by main.ts: redraw the grid and the table. */
export function setFilterRerender(fn: () => void): void { rerender = fn; }

/** Whether the bar is on (Settings → Display). */
export const filterBarShown = (): boolean => appSettings.show_filter_bar !== false;

/** The filter as it stands, for the views to apply: none while the bar is
 *  hidden, so nothing is filtered out of sight. */
export function dashFilter(): DashFilter { return filterBarShown() ? filter : emptyFilter(); }

/** What the grid and the table say when the filter leaves them nothing. */
export function emptyMessage(): string {
  if (filterActive(dashFilter())) return 'No tracker matches these filters.';
  return 'All trackers are disabled — re-enable them in Settings → Trackers'
    + (filterBarShown() ? ', or choose Disabled above to see them.' : '.');
}

type Choice<T> = { value: T; label: string; tip: string };

const STATUS_CHOICES: Choice<TrackerStatus>[] = [
  { value: 'live', label: 'Live', tip: 'Yata gets its stats from the tracker' },
  { value: 'nostats', label: 'No stats', tip: 'Yata gets nothing from the tracker: entered by hand, not set up, or nothing yet' },
  { value: 'unreachable', label: "Can't reach", tip: 'The last contact with the tracker failed' },
];
// The same choices while Disabled is chosen: nothing is contacted then.
const DISABLED_STATUS: Partial<Record<TrackerStatus, { label: string; tip: string }>> = {
  live: { label: 'Has stats', tip: 'What Yata had when the tracker was disabled' },
  nostats: { label: 'No stats', tip: 'Yata had nothing from the tracker: entered by hand, or nothing recorded' },
};
const ALERT_CHOICES: Choice<TrackerAlert>[] = [
  { value: 'event', label: 'Event', tip: 'The tracker has an event on now' },
  { value: 'mail', label: 'Mail', tip: 'Unread mail in your inbox' },
  { value: 'notifications', label: 'Notifications', tip: 'Unread notifications' },
  { value: 'login', label: 'Login due', tip: "A login deadline the card warns about, or Yata's session cookie has expired" },
];

/** A choice's button, or nothing when it would match no tracker; a chosen one
 *  always shows, so it can be turned off. */
function chip(group: string, value: string, label: string, tip: string, on: boolean, n: number): string {
  if (!n && !on) return '';
  return `<button type="button" class="df-chip${on ? ' active' : ''}" aria-pressed="${on}"
    data-filter="${esc(group)}" data-value="${esc(value)}" data-focus-key="df:${esc(group)}:${esc(value)}"
    title="${esc(tip)}">${esc(label)}<span class="df-n">${n}</span></button>`;
}

/** A titled group of buttons, or nothing when none are left to show. */
function group(label: string, chips: string): string {
  return chips ? `<div class="df-group" role="group" aria-label="${esc(label)}">
    <span class="df-label">${esc(label)}</span><span class="df-set">${chips}</span></div>` : '';
}

/** Draw the bar into one view's container. */
export function renderFilterBar(containerId: string, trackers: Tracker[], statsCache: Record<string, TrackerStatsResponse>, scrape: ScrapeStatusMap): void {
  const el = document.getElementById(containerId);
  if (!el) return;
  if (!trackers.length || !filterBarShown()) { el.innerHTML = ''; return; }

  // What every other button counts: the enabled trackers, or with Disabled
  // chosen the disabled ones, as those are what the dashboard shows.
  const pool = trackers.filter(t => (t.enabled === false) === filter.disabled);
  const count = (pred: (t: Tracker) => boolean) => pool.filter(pred).length;
  const shown = filterTrackers(trackers, statsCache, filter, scrape).length;

  // Disabled sits with the statuses, as the one that stops a tracker having
  // any; choosing it swaps the trackers the others count.
  const status = STATUS_CHOICES.map(c => {
    const { label, tip } = (filter.disabled && DISABLED_STATUS[c.value]) || c;
    return chip('status', c.value, label, tip, filter.status.includes(c.value), count(t => trackerStatus(t, statsCache[t.id]) === c.value));
  }).join('') + chip('status', 'disabled', 'Disabled', 'Show the disabled trackers instead: kept as a record and never contacted',
    filter.disabled, trackers.filter(t => t.enabled === false).length);
  // A type is listed while some tracker has it or it is chosen; the group
  // shows once there are two to choose between.
  const types = [...new Set([...pool.map(typeOf), ...filter.type])].sort((a, b) => a.localeCompare(b));
  const type = types.length > 1 || filter.type.length
    ? types.map(ty => chip('type', ty, ty, `Trackers of type ${ty}`, filter.type.includes(ty), count(t => typeOf(t) === ty))).join('')
    : '';
  const alerts = ALERT_CHOICES.map(c => chip('alerts', c.value, c.label, c.tip, filter.alerts.includes(c.value),
    count(t => trackerAlerts(t, statsCache[t.id], scrape).includes(c.value)))).join('');

  el.innerHTML = group('Status', status) + group('Type', type) + group('Alerts', alerts)
    + (filterActive(filter) ? `<span class="df-summary">Showing ${shown} of ${pool.length}
      <button type="button" class="df-clear" data-focus-key="df:clear">Clear</button></span>` : '');

  el.querySelectorAll<HTMLElement>('.df-chip').forEach(b => {
    b.onclick = () => toggle(b.dataset['filter']!, b.dataset['value']!);
  });
  const clear = el.querySelector<HTMLElement>('.df-clear');
  if (clear) clear.onclick = () => apply(emptyFilter());
}

function toggle(group: string, value: string): void {
  const flip = <T extends string>(list: T[], v: T) => list.includes(v) ? list.filter(x => x !== v) : [...list, v];
  const next = { ...filter };
  if (group === 'status' && value === 'disabled') next.disabled = !filter.disabled;
  else if (group === 'status') next.status = flip(filter.status, value as TrackerStatus);
  else if (group === 'type') next.type = flip(filter.type, value);
  else if (group === 'alerts') next.alerts = flip(filter.alerts, value as TrackerAlert);
  apply(next);
}

function apply(next: DashFilter): void {
  filter = next;
  saveFilter(filter);
  rerender();
}
