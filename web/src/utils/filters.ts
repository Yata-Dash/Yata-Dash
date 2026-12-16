// utils/filters.ts — the dashboard's filters (issue #195): which trackers the
// grid and the table show. One filter for both views, kept in this browser.
// Within a group the choices widen ("Live or No stats"); across groups they
// narrow ("UNIT3D and has unread mail"). Nothing chosen shows what the dashboard
// always showed: every enabled tracker. "Disabled" swaps those for the
// disabled ones, which the other groups then narrow like any others.
import type { ScrapeStatusMap, Tracker, TrackerStatsResponse } from '../types';
import { MANUAL_TYPE } from '../types';
import { loginDue } from './account';
import { localStore } from './storage';

export type TrackerStatus = 'live' | 'nostats' | 'unreachable';
export type TrackerAlert = 'event' | 'mail' | 'notifications' | 'login';

export interface DashFilter {
  status: TrackerStatus[];
  /** Show the disabled trackers instead of the enabled ones. */
  disabled: boolean;
  /** Type labels, as the trackers API names them. */
  type: string[];
  alerts: TrackerAlert[];
}

const STATUSES: TrackerStatus[] = ['live', 'nostats', 'unreachable'];
const ALERTS: TrackerAlert[] = ['event', 'mail', 'notifications', 'login'];
const FILTER_KEY = 'yata.dashboard.filter';

export const emptyFilter = (): DashFilter => ({ status: [], disabled: false, type: [], alerts: [] });

/** The saved filter; anything unreadable in it is dropped, not guessed at. */
export function loadFilter(): DashFilter {
  try {
    const raw = JSON.parse(localStore.get(FILTER_KEY) ?? '{}');
    const list = <T extends string>(v: unknown, allowed?: T[]): T[] => Array.isArray(v)
      ? [...new Set(v.filter((x): x is T => typeof x === 'string' && (!allowed || allowed.includes(x as T))))]
      : [];
    return {
      status: list(raw.status, STATUSES),
      // Disabled was a status until it became its own choice.
      disabled: raw.disabled === true || (Array.isArray(raw.status) && raw.status.includes('disabled')),
      type: list(raw.type),
      // Saved before an event and "needs action" became Alerts: event, action.
      alerts: list([...(raw.event === true ? ['event'] : []), ...list(raw.alerts ?? raw.action)], ALERTS),
    };
  } catch {
    return emptyFilter();
  }
}

export function saveFilter(f: DashFilter): void {
  localStore.set(FILTER_KEY, JSON.stringify(f));
}

export const filterActive = (f: DashFilter): boolean =>
  f.status.length > 0 || f.disabled || f.type.length > 0 || f.alerts.length > 0;

/** Failures before anything is sent: a key, username, cookie or def missing
 *  (isPreflightKind in internal/api/stats.go). Not set up is not unreachable. */
const PREFLIGHT = new Set(['no_key', 'no_username', 'no_cookie', 'no_def']);

/** Whether a tracker counts as disabled: switched off, or shut down. It is in
 *  no total and shows only under the Disabled filter. */
export const isOff = (t: Tracker): boolean => t.enabled === false || t.retired === true;

/** What an off tracker's card and opened row say about its numbers. */
export function offMessage(t: Tracker, hasFields: boolean): string {
  if (t.retired) return hasFields ? 'This tracker has shut down: what Yata last had.' : 'This tracker has shut down, with nothing recorded.';
  return `Disabled${hasFields ? ': what Yata last had' : ', with nothing recorded'}. Enable it in Settings → Trackers.`;
}

/** One status per tracker. "Live" is a tracker Yata gets stats from; "No stats"
 *  one it gets nothing from (entered by hand, opted out, not set up, or nothing
 *  yet); "Can't reach" one whose last contact failed. One that is off (isOff) is
 *  never contacted: it has the stats Yata last had, or none. */
export function trackerStatus(t: Tracker, stats: TrackerStatsResponse | undefined): TrackerStatus {
  const hasFields = Object.keys(stats?.fields ?? {}).length > 0;
  if (t.type === MANUAL_TYPE) return 'nostats';
  // Opted out since makes no difference: its card shows those stats.
  if (isOff(t)) return hasFields ? 'live' : 'nostats';
  if (t.opted_out) return 'nostats';
  if (stats && !stats.ok) return PREFLIGHT.has(stats.error_kind ?? '') ? 'nostats' : 'unreachable';
  return hasFields ? 'live' : 'nostats';
}

/** What a tracker has on that wants the user's eye: an event, or something
 *  waiting for them to do. */
export function trackerAlerts(t: Tracker, stats: TrackerStatsResponse | undefined, scrape: ScrapeStatusMap = {}): TrackerAlert[] {
  const flag = (key: string) => String(stats?.fields?.[key]?.value ?? '') === 'true';
  const out: TrackerAlert[] = [];
  if (String(stats?.fields?.['active_event']?.value ?? '').trim() !== '') out.push('event');
  if (flag('unread_mail')) out.push('mail');
  if (flag('unread_notifications')) out.push('notifications');
  if (loginDue(stats) || scrape[t.id]?.cookie_expired === true) out.push('login');
  return out;
}

export const typeOf = (t: Tracker): string => t.type_label || t.type;

export function matchesFilter(t: Tracker, stats: TrackerStatsResponse | undefined, f: DashFilter, scrape: ScrapeStatusMap = {}): boolean {
  if (isOff(t) !== f.disabled) return false;
  if (f.status.length && !f.status.includes(trackerStatus(t, stats))) return false;
  if (f.type.length && !f.type.includes(typeOf(t))) return false;
  if (f.alerts.length && !trackerAlerts(t, stats, scrape).some(a => f.alerts.includes(a))) return false;
  return true;
}

/** The trackers the dashboard shows, in their own order. */
export function filterTrackers(trackers: Tracker[], statsCache: Record<string, TrackerStatsResponse>, f: DashFilter, scrape: ScrapeStatusMap = {}): Tracker[] {
  return trackers.filter(t => matchesFilter(t, statsCache[t.id], f, scrape));
}
