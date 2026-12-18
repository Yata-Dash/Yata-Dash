// utils/group.ts — helper functions for group styling and target resolution

import type { GroupDef, GroupRequirements, TrackerGroupMap, AppSettings, Tracker, TrackerStatsResponse } from '../types';
import { parseAgeDays, parseSeedTime } from './parse';
import { esc, safeColor, safeIconClass } from './format';

/**
 * Map a group's BASE requirements to tracker target keys — the same mapping
 * the settings form uses (Load from Group → save): min_age is normalised to
 * plain days, the seed times to plain seconds. any_of alternatives are NEVER
 * included (the targets map holds base requirements only).
 */
export function groupRequirementsToTargets(req: GroupRequirements): Record<string, string> {
  const ageDays = parseAgeDays(req.min_age ?? '');
  const seedSec = parseSeedTime(req.min_seedtime ?? '');
  const totalSec = parseSeedTime(req.min_total_seedtime ?? '');
  const raw: Record<string, string> = {
    uploaded:      req.min_uploaded ?? '',
    // Not a core key: grid.ts's generic-key loop compares it as a size.
    real_uploaded: req.min_real_uploaded ?? '',
    downloaded:    req.min_downloaded ?? '',
    total_transfer:req.min_total_transfer ?? '',
    ratio:         req.min_ratio != null ? String(req.min_ratio) : '',
    seed_size:     req.min_seed_size ?? '',
    total_uploads: req.min_uploads != null ? String(req.min_uploads) : '',
    adoptions:     req.min_adoptions != null ? String(req.min_adoptions) : '',
    days:          ageDays != null ? String(ageDays) : '',
    avg_seed:      seedSec != null ? String(seedSec) : '',
    total_seedtime: totalSec != null ? String(totalSec) : '',
    bonus_points:  req.min_bonus_points != null ? String(req.min_bonus_points) : '',
    // Tracked where the tracker reports monthly_uploads; still rendered as an
    // untrackable ("Not available") row via grid.ts's generic-key loop on the
    // trackers that don't.
    monthly_uploads: req.min_monthly_uploads != null ? String(req.min_monthly_uploads) : '',
  };
  const out: Record<string, string> = {};
  for (const [k, v] of Object.entries(raw)) if (v) out[k] = v;
  return out;
}

/**
 * Finds a group definition by tracker key and group name.
 * Tracker key is derived from the tracker URL if not directly available.
 */
/** Whether a group change ("Old → New") moved up or down the def's ladder,
 *  which lists the groups from lowest to highest. A move between tracks (a
 *  rank staff give, a side ladder) is neither. Mirrors defs.RankStep. */
export function groupChangeDirection(groups: GroupDef[] | undefined, detail: string): 'promotion' | 'demotion' | 'neutral' {
  const parts = detail.split('→');
  if (parts.length !== 2 || !groups) return 'neutral';
  const idx = (name: string) => groups.findIndex(g => g.name.toLowerCase() === name.trim().toLowerCase());
  const a = idx(parts[0]), b = idx(parts[1]);
  if (a < 0 || b < 0 || a === b || (groups[a].track ?? '') !== (groups[b].track ?? '')) return 'neutral';
  return b > a ? 'promotion' : 'demotion';
}

export function findGroupDef(
  groupMap: TrackerGroupMap,
  trackerKey: string,
  groupName: string
): GroupDef | undefined {
  const groups = groupMap[trackerKey];
  if (!groups || !groupName) return undefined;
  const lc = groupName.toLowerCase();
  return groups.find(g => g.name.toLowerCase() === lc);
}

/**
 * Renders a username — either plain or styled with the user's group appearance.
 * The blur class is always on the innermost span so it overrides everything.
 */
export function renderUsername(
  username: string,
  groupDef: GroupDef | undefined,
  settings: AppSettings,
  classes = ''
): string {
  // Strip blur class out — we'll re-apply it on the inner content span
  const blurClasses = classes.split(' ').filter(c => c === 'private-blur');
  const outerClasses = classes.split(' ').filter(c => c !== 'private-blur').join(' ');
  const blurClass = blurClasses.length ? ' private-blur' : '';

  const useGroupStyle = (settings.username_style || 'plain') === 'group';
  if (!useGroupStyle || !groupDef) {
    return `<span class="${outerClasses}${blurClass}">${escHtml(username)}</span>`;
  }
  const { sparkle } = groupDef.style;
  // Tracker/def-supplied — validated, not trusted.
  const color = safeColor(groupDef.style.color);
  const icon = safeIconClass(groupDef.style.icon);
  const colorStyle = color ? ` style="color:${esc(color)}"` : '';
  const iconHtml = icon ? `<i class="${esc(icon)}" aria-hidden="true"></i> ` : '';
  const sparkleClass = sparkle ? ' group-sparkle' : '';
  // Color on outer, blur on inner content so blur is never overridden
  return `<span class="${outerClasses}${sparkleClass}"${colorStyle}><span class="username-inner${blurClass}">${iconHtml}${escHtml(username)}</span></span>`;
}

/**
 * Renders a styled group badge HTML string.
 * In "styled" mode: colored icon + colored name.
 * In "plain" mode: plain text only using the accent badge style.
 */
export function renderGroupBadge(
  groupDef: GroupDef | undefined,
  groupName: string,
  settings: AppSettings,
  classes = '',
  title = ''
): string {
  const titleAttr = title ? ` title="${esc(title)}"` : '';
  const styled = (settings.group_name_style || 'plain') === 'styled';
  if (!styled || !groupDef) {
    return `<span class="${classes}"${titleAttr}>${escHtml(groupName)}</span>`;
  }
  const { sparkle } = groupDef.style;
  // Tracker/def-supplied — validated, not trusted.
  const color = safeColor(groupDef.style.color);
  const icon = safeIconClass(groupDef.style.icon);
  const colorStyle = color ? ` style="color:${esc(color)}"` : '';
  const iconHtml = icon ? `<i class="${esc(icon)}" aria-hidden="true"></i> ` : '';
  const sparkleClass = sparkle ? ' group-sparkle' : '';
  return `<span class="badge-group-styled ${classes}${sparkleClass}"${colorStyle}${titleAttr}>${iconHtml}${escHtml(groupName)}</span>`;
}

/** A lowercase slug made readable ("swarm_keeper" → "Swarm Keeper"). Any
 *  other value is the tracker's own spelling and is kept as it is. */
export function readableValue(raw: string): string {
  if (!/^[a-z0-9]+([_-][a-z0-9]+)*$/.test(raw)) return raw;
  return raw.split(/[_-]/).map(w => w.charAt(0).toUpperCase() + w.slice(1)).join(' ');
}

/** The tracker's second rank (its def's second_rank) as a badge, or '' when
 *  it has none or hasn't reported it. */
export function renderSecondRank(t: Tracker, stats: TrackerStatsResponse | undefined, settings: AppSettings): string {
  const sr = t.second_rank;
  if (!sr?.field) return '';
  const raw = String(stats?.fields?.[sr.field]?.value ?? '').trim();
  if (!raw) return '';
  const lc = raw.toLowerCase();
  const v = sr.values?.find(x => (x.match ?? '').toLowerCase() === lc);
  const name = v?.name || readableValue(raw);
  const def: GroupDef = { name, style: v?.style ?? sr.style ?? {}, requirements: {} };
  return renderGroupBadge(def, name, settings, 'badge-group badge-second-rank', sr.label ? `${sr.label}: ${name}` : '');
}

/** The rank's badge (with its perk icons) and the second rank's, in the
 *  order the def gives. */
export function withSecondRank(t: Tracker, rankHtml: string, secondHtml: string): string {
  return t.second_rank?.before_rank ? secondHtml + rankHtml : rankHtml + secondHtml;
}

/** The stats not to list as rows, plus the second rank's: its badge shows it. */
export function hideSecondRankRow(t: Tracker, exclude?: Set<string>): Set<string> | undefined {
  const f = t.second_rank?.field;
  return f ? new Set([...(exclude ?? []), f]) : exclude;
}

function escHtml(s: string): string {
  return s.replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;').replace(/"/g,'&quot;');
}
