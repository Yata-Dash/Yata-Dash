// utils/filters.ts — the dashboard's filters (issue #195): which trackers the
// grid and the table show. One filter for both views, kept in this browser.
// Within a group the choices widen ("Live or No stats"); across groups they
// narrow ("UNIT3D and has an event"). Nothing chosen shows what the dashboard
// always showed: every enabled tracker. "Disabled" swaps those for the
// disabled ones, which the other groups then narrow like any others.
import type { ScrapeStatusMap, Tracker, TrackerStatsResponse } from '../types';
import { MANUAL_TYPE } from '../types';
import { loginDue } from './account';
import { localStore } from './storage';

export type TrackerStatus = 'live' | 'nostats' | 'unreachable';
export type TrackerAction = 'mail' | 'notifications' | 'login';

export interface DashFilter {
  status: TrackerStatus[];
  /** Show the disabled trackers instead of the enabled ones. */
  disabled: boolean;
  /** Type labels, as the trackers API names them. */
  type: string[];
  event: boolean;
  action: TrackerAction[];
}

const STATUSES: TrackerStatus[] = ['live', 'nostats', 'unreachable'];
const ACTIONS: TrackerAction[] = ['mail', 'notifications', 'login'];
const FILTER_KEY = 'yata.dashboard.filter';

export const emptyFilter = (): DashFilter => ({ status: [], disabled: false, type: [], event: false, action: [] });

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
      event: raw.event === true,
      action: list(raw.action, ACTIONS),
    };
  } catch {
    return emptyFilter();
  }
}

export function saveFilter(f: DashFilter): void {
  localStore.set(FILTER_KEY, JSON.stringify(f));
}

export const filterActive = (f: DashFilter): boolean =>
  f.status.length > 0 || f.disabled || f.type.length > 0 || f.event || f.action.length > 0;

/** Failures before anything is sent: a key, username, cookie or def missing
 *  (isPreflightKind in internal/api/stats.go). Not set up is not unreachable. */
const PREFLIGHT = new Set(['no_key', 'no_username', 'no_cookie', 'no_def']);

/** One status per tracker. "Live" is a tracker Yata gets stats from; "No stats"
 *  one it gets nothing from (entered by hand, shut down, opted out, not set up,
 *  or nothing yet); "Can't reach" one whose last contact failed. A disabled
 *  tracker is never contacted: it has the stats Yata last had, or none. */
export function trackerStatus(t: Tracker, stats: TrackerStatsResponse | undefined): TrackerStatus {
  const hasFields = Object.keys(stats?.fields ?? {}).length > 0;
  if (t.type === MANUAL_TYPE) return 'nostats';
  // Shut down or opted out since makes no difference: its card shows those stats.
  if (t.enabled === false) return hasFields ? 'live' : 'nostats';
  if (t.retired || t.opted_out) return 'nostats';
  if (stats && !stats.ok) return PREFLIGHT.has(stats.error_kind ?? '') ? 'nostats' : 'unreachable';
  return hasFields ? 'live' : 'nostats';
}

/** What a tracker is waiting for the user to do. */
export function trackerActions(t: Tracker, stats: TrackerStatsResponse | undefined, scrape: ScrapeStatusMap = {}): TrackerAction[] {
  const flag = (key: string) => String(stats?.fields?.[key]?.value ?? '') === 'true';
  const out: TrackerAction[] = [];
  if (flag('unread_mail')) out.push('mail');
  if (flag('unread_notifications')) out.push('notifications');
  if (loginDue(stats) || scrape[t.id]?.cookie_expired === true) out.push('login');
  return out;
}

export const typeOf = (t: Tracker): string => t.type_label || t.type;
const hasEvent = (stats: TrackerStatsResponse | undefined) => String(stats?.fields?.['active_event']?.value ?? '').trim() !== '';

export function matchesFilter(t: Tracker, stats: TrackerStatsResponse | undefined, f: DashFilter, scrape: ScrapeStatusMap = {}): boolean {
  if ((t.enabled === false) !== f.disabled) return false;
  if (f.status.length && !f.status.includes(trackerStatus(t, stats))) return false;
  if (f.type.length && !f.type.includes(typeOf(t))) return false;
  if (f.event && !hasEvent(stats)) return false;
  if (f.action.length && !trackerActions(t, stats, scrape).some(a => f.action.includes(a))) return false;
  return true;
}

/** The trackers the dashboard shows, in their own order. */
export function filterTrackers(trackers: Tracker[], statsCache: Record<string, TrackerStatsResponse>, f: DashFilter, scrape: ScrapeStatusMap = {}): Tracker[] {
  return trackers.filter(t => matchesFilter(t, statsCache[t.id], f, scrape));
}
