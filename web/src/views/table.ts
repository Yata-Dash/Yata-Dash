// views/table.ts — sortable tracker table view (reads merged stats fields)
import type { AppSettings, ColDef, ColPref, HistoryPoint, Tracker, TrackerGroupMap, TrackerStatsResponse } from '../types';
import { MANUAL_TYPE, usesAPIKey } from '../types';
import { jsId, esc, errLabel, estMark, fieldFreshness, fmtBonusPoints, fmtBonusPointsExact, fmtRatio, fmtSeedTime, fmtStamp, fmtTrackerName, parseRatio, rateTip, ratioColor, ratioColorFor, safeColor, safeIconClass, safeUrl, srcDot, unreadFlagsHtml } from '../utils/format';
import { getFaviconUrl, memberDur, parseSeedTime } from '../utils/parse';
import { displaySize } from '../utils/units';
import { getSortedTrackers } from '../utils/sort';
import { fieldOf, getVisibleCols, numOf, scrapeStatus, strOf } from '../state';
import { findGroupDef, renderGroupBadge, renderUsername } from '../utils/group';
import { buildStatsPanel } from '../components/profile';
import { buildTargets, fmtDateTime, makeSdot } from './grid';
import { eventGlobeSvg } from '../utils/icons';
import { accountWarningBadges, fmtKeyExpiry, fmtLastLogin, loginRuleText } from '../utils/account';
import { hnrText, hnrView } from '../utils/hnr';
import { filterActive, filterTrackers } from '../utils/filters';
import { dashFilter, renderFilterBar } from './filterBar';

interface TableCallbacks {
  onSort: (col: string) => void;
  onToggleRow: (id: string) => void;
}

export function renderTable(
  trackers: Tracker[],
  statsCache: Record<string, TrackerStatsResponse>,
  historyData: HistoryPoint[],
  settings: AppSettings,
  expandedRows: Set<string>,
  sortCol: string,
  sortDir: 'asc' | 'desc',
  colPrefs: ColPref[],
  callbacks: TableCallbacks,
  groupDefs: TrackerGroupMap = {},
): void {
  const cols = getVisibleCols(colPrefs);

  // Rebuild header
  const head = document.getElementById('table-head');
  if (head) {
    head.innerHTML = buildTableHeader(cols, sortCol, sortDir);
    head.querySelectorAll<HTMLElement>('th.sortable').forEach(th => {
      th.addEventListener('click', () => callbacks.onSort(th.dataset['col']!));
    });
  }

  const tbody = document.getElementById('tracker-tbody');
  if (!tbody) return;
  renderFilterBar('table-filters', trackers, statsCache, scrapeStatus);

  // The filters choose the rows, as on the grid: a disabled tracker only when
  // "Disabled" is chosen. The "N / M active" line follows the visible set.
  const filter = dashFilter();
  const visible = filterTrackers(trackers, statsCache, filter, scrapeStatus);
  if (trackers.length && !visible.length) {
    tbody.innerHTML = `<tr class="table-empty-row"><td colspan="${2 + cols.length + 1}"
      style="color:var(--text3)">${filterActive(filter) ? 'No tracker matches these filters.'
        : 'All trackers are disabled — re-enable them in Settings → Trackers, or choose Disabled above to see them.'}</td></tr>`;
    const statusEl = document.getElementById('t-sum-status');
    if (statusEl) statusEl.textContent = `0 / 0 active`;
    return;
  }
  const sorted = getSortedTrackers(visible, sortCol, sortDir, statsCache);

  if (!sorted.length) {
    tbody.innerHTML = `<tr class="table-empty-row"><td colspan="${2 + cols.length + 1}">
      <svg width="36" height="36" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1"
        style="margin:0 auto 10px;display:block;opacity:.3">
        <circle cx="12" cy="12" r="10"/><line x1="12" y1="8" x2="12" y2="12"/><line x1="12" y1="16" x2="12.01" y2="16"/>
      </svg>No trackers configured.<br>
      <button class="btn btn-primary btn-sm" style="margin-top:12px" onclick="openAddModal()" data-focus-key="add-first">+ Add your first tracker</button>
      <div style="font-size:12px;margin-top:10px;color:var(--text3)">…or import from <strong>Prowlarr / Jackett</strong> in Settings → Trackers.</div>
      </td></tr>`;
    return;
  }

  let active = 0;
  tbody.innerHTML = sorted.map(t => {
    if (statsCache[t.id]?.ok) active++;
    return buildTableRow(t, statsCache, historyData, settings, expandedRows, cols, groupDefs);
  }).join('');

  const statusEl = document.getElementById('t-sum-status');
  if (statusEl) statusEl.textContent = `${active} / ${sorted.length} active`;

}

/** Seven-day reachability strip: one block per UTC day, oldest→newest.
 *  Rendered as blocks rather than a line because the interesting reading is
 *  categorical ("which days broke"), and because a fixed block count keeps
 *  every tracker's strip aligned however long it has been installed. */
function buildUptimeStrip(trackerId: string): string {
  const ss = scrapeStatus[trackerId];
  const up = ss?.uptime ?? [];
  if (!up.some(v => v >= 0)) return ''; // nothing recorded yet — show nothing

  const today = new Date();
  const blocks = up.map((v, i) => {
    const d = new Date(today);
    d.setDate(d.getDate() - (up.length - 1 - i));
    const when = d.toLocaleDateString(undefined, { month: 'short', day: 'numeric' });
    // -1 is "no contact attempted", which must not read as an outage: it is
    // the normal state for a paused tracker or one added mid-week.
    const cls = v < 0 ? 'none' : v >= 1 ? 'ok' : v > 0 ? 'partial' : 'down';
    const label = v < 0 ? 'no contact' : v >= 1 ? 'all contact succeeded'
      : v > 0 ? `${Math.round(v * 100)}% succeeded` : 'all contact failed';
    return `<span class="uptime-block uptime-block--${cls}" title="${esc(`${when} — ${label}`)}"></span>`;
  }).join('');

  const kind = ss?.last_down_kind ? ` · ${errLabel(ss.last_down_kind)}` : '';
  const apiKind = ss?.api_down_kind ? ` · ${errLabel(ss.api_down_kind)}` : '';
  const verdict = ss?.unreachable ? `<span style="color:var(--red)">Unreachable${esc(kind)}</span>`
    : ss?.cookie_expired ? '<span style="color:var(--amber)">Session cookie expired</span>'
    // Blocks stay mostly green here — the scrape fallback is succeeding — so
    // say plainly that the stats are coming from the fallback, not the API.
    : ss?.api_down ? `<span style="color:var(--amber)">API failing${esc(apiKind)} — using scrape fallback</span>`
    : '<span style="color:var(--green)">Reachable</span>';

  return `<div class="exp-section-title" title="Whether Yata could reach this tracker each day — API fetches and profile scrapes combined. Charted stats live in History and on the tracker's Detail page.">Connection (7d)</div>
    <div class="uptime-strip">${blocks}</div>
    <div class="uptime-legend">${verdict}</div>`;
}

function buildTableHeader(cols: ColDef[], sortCol: string, sortDir: string): string {
  const sortIcon = () => `<span class="sort-icon"><span class="up"></span><span class="dn"></span></span>`;
  let html = `<tr><th style="min-width:28px"></th><th></th>`;
  cols.forEach(col => {
    const sorted = sortCol === col.key;
    const cls = ['sortable', sorted ? 'sorted' : '', sorted ? `sort-${sortDir}` : '', col.center ? 'c-center' : '']
      .filter(Boolean).join(' ');
    // The button makes the sort reachable from the keyboard; the click still
    // lands on the th's listener. aria-sort says which way it is sorted.
    const ariaSort = sorted ? (sortDir === 'asc' ? 'ascending' : 'descending') : 'none';
    html += `<th class="${cls}" data-col="${col.key}" aria-sort="${ariaSort}" style="min-width:${col.minWidth}px"><button type="button" class="th-sort" data-focus-key="sort:${col.key}">${col.label}${sortIcon()}</button></th>`;
  });
  html += `<th style="text-align:right;padding-right:6px;min-width:36px">
    <button type="button" class="btn btn-ghost btn-icon btn-sm" title="Customize columns" aria-label="Customize columns" data-focus-key="cols" onclick="openColCustomizer()" style="font-size:10px;padding:4px 6px">
      <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round">
        <line x1="4" y1="6" x2="16" y2="6"/><line x1="8" y1="12" x2="20" y2="12"/><line x1="4" y1="18" x2="16" y2="18"/>
        <circle cx="19" cy="6" r="3"/><circle cx="3" cy="12" r="3"/><circle cx="19" cy="18" r="3"/>
      </svg>
    </button>
  </th>`;

  // Set min-width on the table itself: sum of all column min-widths + fixed chrome
  // Fixed: 28px (chevron) + ~8px (status dot) + 36px (gear) + 40px padding buffer
  const FIXED_PX = 112;
  const tableMinW = cols.reduce((sum, c) => sum + c.minWidth, FIXED_PX);
  const table = document.querySelector<HTMLElement>('.tracker-table');
  if (table) table.style.minWidth = `${tableMinW}px`;

  return html + '</tr>';
}

function buildTableRow(
  t: Tracker,
  statsCache: Record<string, TrackerStatsResponse>,
  historyData: HistoryPoint[],
  settings: AppSettings,
  expandedRows: Set<string>,
  cols: ColDef[],
  groupDefs: TrackerGroupMap = {},
): string {
  const s = statsCache[t.id];
  const hnr = hnrView(s, settings);
  const isExp = expandedRows.has(t.id);
  const colspan = 2 + cols.length + 1;

  // def_key comes from the server-side defs registry (URL + alias match) —
  // the only source of tracker identity. "" = manual tracker, no group data.
  const tKey = t.def_key;
  const userGroupDef = findGroupDef(groupDefs, tKey, strOf(s, 'group'));

  let cells = '';
  cols.forEach(col => {
    cells += buildCell(col.key, t, s, settings, userGroupDef);
  });

  // esc() on the id attribute and jsId() in the handler: the same value, two
  // contexts, two different rules. The handler's jsId() does nothing for the
  // attribute — a quote there closes it and opens an onmouseover of the
  // author's choosing, before any JavaScript is parsed.
  // A click anywhere on the row expands it; the chevron is the same action as
  // a button, so the keyboard and a screen reader have it too. Its click
  // bubbles to the row's handler.
  const mainTr = `<tr class="tr-main${hnr.attention ? ' hnr-row' : ''}${t.enabled === false ? ' row-disabled' : ''}" id="trow-${esc(t.id)}" onclick="toggleRow('${jsId(t.id)}')">
    <td style="text-align:center;padding-left:10px">
      <button type="button" class="row-expand" aria-expanded="${isExp}" data-focus-key="expand:${esc(t.id)}"
        aria-label="${isExp ? 'Hide' : 'Show'} details for ${esc(t.name)}">
      <svg class="expand-chev ${isExp ? 'open' : ''}" width="14" height="14" viewBox="0 0 24 24"
        fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" aria-hidden="true">
        <polyline points="9 18 15 12 9 6"/>
      </svg></button>
    </td>
    <td style="text-align:center">${makeSdot(t, s)}</td>
    ${cells}
    <td style="text-align:right;padding-right:6px"></td>
  </tr>`;

  const expTr = `<tr class="tr-expanded ${isExp ? 'visible' : ''}" id="trow-exp-${esc(t.id)}">
    <td colspan="${colspan}"><div class="tr-expanded-inner">${isExp ? buildExpanded(t, s, historyData, settings, groupDefs, userGroupDef, tKey) : ''}</div></td>
  </tr>`;

  return mainTr + expTr;
}


// STALE DATA RULE: cells render whatever fields exist regardless of resp.ok.
// A missing field shows '—'; an error never blanks previously stored values.
function buildCell(
  key: string,
  t: Tracker,
  s: TrackerStatsResponse | undefined,
  settings: AppSettings,
  userGroupDef?: ReturnType<typeof findGroupDef>,
): string {
  const dash = '<span style="color:var(--text3)">—</span>';
  const dot = (k: string) => srcDot(fieldOf(s, k), settings);
  // Per-day trend rollover as a title attribute ("≈ 245.3 GiB per day").
  const rtip = (f: string) => {
    const tip = rateTip(s?.rates, f, settings);
    return tip ? ` title="${esc(tip)}"` : '';
  };

  switch (key) {
    case 'name': {
      const activeEvent = strOf(s, 'active_event');
      // Unread mail/notification flags — same at-a-glance icons as the grid
      // cards, sitting next to the event beacon.
      const unreadFlags = unreadFlagsHtml(
        t.name, fieldOf(s, 'unread_mail'), fieldOf(s, 'unread_notifications'), settings);
      return `<td>
      <div class="td-tracker-wrap">
        ${settings.show_favicons && t.url ? `<img class="tracker-favicon" src="${getFaviconUrl(t.url)}" alt="" onerror="this.style.display='none'">` : ''}
        <span class="td-tracker-name"><button type="button" class="td-name-text tracker-name-link" title="Open tracker detail" data-focus-key="name:${esc(t.id)}" onclick="event.stopPropagation();openTrackerDetail('${jsId(t.id)}')">${esc(fmtTrackerName(t.name, t.abbr, settings.tracker_name_mode))}</button>${t.type === 'test' ? '<span class="mock-badge">TEST</span>' : ''}${activeEvent ? `<span class="event-beacon event-beacon-tip">${eventGlobeSvg()}<span class="event-tip">${esc(activeEvent)}</span></span>` : ''}${unreadFlags}</span>
        <a class="td-tracker-url" href="${esc(safeUrl(t.url))}" target="_blank" rel="noopener" data-focus-key="url:${esc(t.id)}" onclick="event.stopPropagation();trackerLinkOpened('${jsId(t.id)}')">${esc(t.url)}</a>
        ${accountWarningBadges(s)}
      </div></td>`;
    }
    case 'username': {
      const groupName = strOf(s, 'group');
      // Use stats username when available; fall back to tracker.username from config
      // so it displays even when the API is down or stats haven't loaded yet.
      const displayUsername = strOf(s, 'username') || t.username || '';
      const usernameEl = displayUsername
        ? renderUsername(displayUsername, userGroupDef, settings, 'td-username private-blur')
        : dash;

      // Perk icons popover on group badge hover
      const perkPopover = (() => {
        if (!userGroupDef?.perks?.length) return '';
        const iconColor = safeColor(userGroupDef.style?.color) || 'var(--text3)';
        const icons = userGroupDef.perks
          .filter(p => p.icon)
          .map(p => `<span class="perk-icon-wrap" data-tip="${esc(p.label)}"><i class="${esc(safeIconClass(p.icon))}" style="color:${esc(iconColor)};font-size:11px;opacity:.85"></i><span class="perk-tip">${esc(p.label)}</span></span>`)
          .join('');
        return icons ? `<span class="card-perk-icons td-perk-icons">${icons}</span>` : '';
      })();

      const groupEl = groupName
        ? `<span class="td-group-wrap" style="margin-top:2px">${renderGroupBadge(userGroupDef, groupName, settings, 'badge-group')}${perkPopover}</span>`
        : '';
      return `<td>
        <div class="td-user-wrap">
          ${usernameEl}
          ${groupEl}
        </div></td>`;
    }
    case 'uploaded': {
      const v = displaySize(strOf(s, 'uploaded'));
      return `<td class="td-mono"${rtip('uploaded')} style="color:var(--green)">${v ? esc(v) + dot('uploaded') : dash}</td>`;
    }
    case 'downloaded': {
      const v = displaySize(strOf(s, 'downloaded'));
      return `<td class="td-mono"${rtip('downloaded')} style="color:var(--purple)">${v ? esc(v) + dot('downloaded') : dash}</td>`;
    }
    case 'ratio': {
      const r = parseRatio(strOf(s, 'ratio'));
      const requiredRatio = parseRatio(strOf(s, 'required_ratio'));
      const effectiveMinRatio = !isNaN(requiredRatio) && requiredRatio > 0 ? requiredRatio : t.min_ratio;
      const rc = ratioColorFor(isNaN(r) ? 0 : r, effectiveMinRatio);
      const tip = !isNaN(requiredRatio) && requiredRatio > 0
        ? ` title="Your required ratio: ${requiredRatio}"`
        : t.min_ratio && t.min_ratio > 0 ? ` title="Tracker minimum: ${t.min_ratio}"` : '';
      return `<td class="td-mono"${tip} style="color:var(--${rc})">${!isNaN(r) ? fmtRatio(r) + dot('ratio') : dash}</td>`;
    }
    case 'buffer': {
      const v = displaySize(strOf(s, 'buffer'));
      return `<td class="td-mono"${rtip('buffer')} style="color:var(--blue)">${v ? esc(v) + dot('buffer') : dash}</td>`;
    }
    case 'seed_size': {
      const v = displaySize(strOf(s, 'seed_size'));
      return `<td class="td-mono td-center" style="color:var(--teal)">${v ? esc(v) + dot('seed_size') : dash}</td>`;
    }
    case 'avg_seed_time': {
      const ast = parseSeedTime(strOf(s, 'avg_seed_time'));
      return `<td class="td-mono td-center" style="color:var(--pink)">${ast !== null ? estMark('avg_seed_time', fieldOf(s, 'avg_seed_time')) + fmtSeedTime(ast) + dot('avg_seed_time') : dash}</td>`;
    }
    case 'total_seedtime': {
      const tst = parseSeedTime(strOf(s, 'total_seedtime'));
      return `<td class="td-mono td-center" style="color:var(--pink)">${tst !== null ? fmtSeedTime(tst) + dot('total_seedtime') : dash}</td>`;
    }
    case 'seeding': {
      const v = numOf(s, 'seeding');
      return `<td class="td-mono td-center" style="color:var(--blue)">${v !== null ? String(v) + dot('seeding') : dash}</td>`;
    }
    case 'leeching': {
      const v = numOf(s, 'leeching');
      return `<td class="td-mono td-center" style="color:var(--amber)">${v !== null ? String(v) + dot('leeching') : dash}</td>`;
    }
    case 'hit_and_runs': {
      const v = hnrView(s, settings);
      return `<td class="td-center td-mono" style="color:var(--${v.color})"${v.tip ? ` title="${esc(v.tip)}"` : ''}>
      ${v.total !== null ? esc(hnrText(v)) + dot('hit_and_runs') : dash}</td>`;
    }
    case 'account_age': {
      const jd = strOf(s, 'join_date');
      return `<td class="td-mono" style="color:var(--text2)">${jd ? memberDur(jd) + dot('join_date') : dash}</td>`;
    }
    case 'bonus_points': {
      const raw = strOf(s, 'bonus_points');
      const v = fmtBonusPoints(raw);
      // The exact figure shares the hover text with the per-day trend, so
      // nothing the flooring or the abbreviation drops is unreachable.
      const tips = [fmtBonusPointsExact(raw), rateTip(s?.rates, 'bonus_points', settings)].filter(Boolean);
      const tip = tips.length ? ` title="${esc(tips.join('\n'))}"` : '';
      return `<td class="td-mono td-center"${tip} style="color:var(--orange)">${v ? esc(v) + dot('bonus_points') : dash}</td>`;
    }
    case 'snatched': {
      const v = strOf(s, 'snatched');
      return `<td class="td-mono td-center" style="color:var(--amber)">${v ? esc(v) + dot('snatched') : dash}</td>`;
    }
    case 'upload_snatches': {
      const v = strOf(s, 'upload_snatches');
      return `<td class="td-mono td-center" style="color:var(--green)">${v ? esc(v) + dot('upload_snatches') : dash}</td>`;
    }
    case 'real_ratio': {
      const rr = parseRatio(strOf(s, 'real_ratio'));
      const rrc = !isNaN(rr) ? ratioColor(rr) : 'text3';
      return `<td class="td-mono td-center" style="color:var(--${rrc})">${!isNaN(rr) ? fmtRatio(rr) + dot('real_ratio') : dash}</td>`;
    }
    // Pre-freeleech transfer. Same colours as Uploaded/Downloaded so the pair
    // reads as the same quantity measured differently, not a separate stat.
    case 'real_uploaded': {
      const v = displaySize(strOf(s, 'real_uploaded'));
      return `<td class="td-mono" style="color:var(--green)">${v ? esc(v) + dot('real_uploaded') : dash}</td>`;
    }
    case 'real_downloaded': {
      const v = displaySize(strOf(s, 'real_downloaded'));
      return `<td class="td-mono" style="color:var(--purple)">${v ? esc(v) + dot('real_downloaded') : dash}</td>`;
    }
    case 'fl_tokens': {
      const v = strOf(s, 'fl_tokens');
      return `<td class="td-mono td-center" style="color:var(--teal)">${v ? esc(v) + dot('fl_tokens') : dash}</td>`;
    }
    case 'invites': {
      const v = strOf(s, 'invites');
      return `<td class="td-mono td-center" style="color:var(--blue)">${v ? esc(v) + dot('invites') : dash}</td>`;
    }
    case 'warnings': {
      const w = numOf(s, 'warnings');
      return `<td class="td-mono td-center" style="color:${w !== null && w > 0 ? 'var(--red)' : 'var(--text3)'}">${w !== null ? String(w) + dot('warnings') : '—'}</td>`;
    }
    case 'total_uploads': {
      const v = strOf(s, 'uploads_approved');
      return `<td class="td-mono td-center"${rtip('uploads_approved')} style="color:var(--green)">${v ? esc(v) + dot('uploads_approved') : dash}</td>`;
    }
    case 'adoptions': {
      const v = strOf(s, 'adoptions');
      return `<td class="td-mono td-center" style="color:var(--teal)">${v ? esc(v) + dot('adoptions') : dash}</td>`;
    }
    case 'reqs_filled': {
      const v = strOf(s, 'requests_filled');
      return `<td class="td-mono td-center" style="color:var(--purple)">${v ? esc(v) + dot('requests_filled') : dash}</td>`;
    }
    case 'forum_posts': {
      const v = numOf(s, 'forum_posts');
      return `<td class="td-mono td-center" style="color:var(--text2)">${v !== null ? String(v) + dot('forum_posts') : dash}</td>`;
    }
    // ── Freshness columns ──
    // Metadata about the last contact, not a stat, so neither carries a source
    // dot: the whole cell IS the source. Both show a compact time (today →
    // HH:MM, older → the date) with the exact timestamp on hover.
    // Last time the API actually RETURNED DATA — not the last time Yata tried.
    // Those diverge exactly when it matters: a tracker whose API has been
    // failing for a week is still polled every few minutes, and showing the
    // attempt would report week-old numbers as five minutes fresh. The attempt
    // isn't lost, it moves to the hover text, and the value turns amber while
    // the API is currently failing so the staleness is visible without it.
    case 'last_api_update': {
      // Nothing is ever fetched for a manual tracker, so there is no API
      // freshness to report. This used to print a time and call it the moment
      // the numbers were entered; it was neither — see the note in
      // internal/api/stats.go. The expanded row says "Stats Source: Entered by
      // hand", which is the real answer to what this column is asking.
      if (s?.manual_entry) {
        return `<td class="td-center" title="Entered by hand — Yata never contacts this tracker, so there is no API update to report">${dash}</td>`;
      }
      if (t.no_api) {
        return `<td class="td-center" title="This tracker type has no API to update from">${dash}</td>`;
      }
      const ok = s?.api_updated_at ?? 0;
      const tried = s?.fetched_at ?? 0;
      const failing = scrapeStatus[t.id]?.api_down;
      const tip = [
        ok ? `Last successful API update: ${fmtStamp(ok)}` : 'The API has never returned data for this tracker',
        tried ? `Attempted: ${fmtStamp(tried)}` : '',
        failing ? 'The API is failing right now — these numbers are not being refreshed by it' : '',
      ].filter(Boolean).join('\n');
      if (!ok) return `<td class="td-center" title="${esc(tip)}">${dash}</td>`;
      const color = failing ? 'var(--amber)' : 'var(--text2)';
      return `<td class="td-mono td-center" title="${esc(tip)}" style="color:${color}">${esc(fmtDateTime(ok))}</td>`;
    }
    case 'last_scrape': {
      const ss = scrapeStatus[t.id];
      // A tracker Yata never scrapes has no "last scrape" to be stale — say
      // why in one word rather than showing a bare dash that reads as a fault.
      if (ss?.reason === 'retired')
        return `<td class="td-center" title="This tracker has shut down — Yata no longer contacts it. Your history is kept." style="color:var(--text3);font-size:12px">Retired</td>`;
      if (ss?.reason === 'opted_out')
        return `<td class="td-center" title="Operator opted out — Yata no longer contacts this tracker" style="color:var(--text3);font-size:12px">Opted out</td>`;
      if (ss?.reason === 'api_only' || ss?.reason === 'scrape_disabled' || ss?.reason === 'no_scrape_support')
        return `<td class="td-center" title="This tracker is not scraped — stats come from its API" style="color:var(--text3);font-size:12px">API only</td>`;
      if (!ss?.last_scrape_at) return `<td class="td-center">${dash}</td>`;
      return `<td class="td-mono td-center" title="${esc(fmtStamp(ss.last_scrape_at))}" style="color:var(--text2)">${esc(fmtDateTime(ss.last_scrape_at))}</td>`;
    }
    case 'scrape_health': {
      // Reads scrapeStatus, not the merged stats — this column is about the
      // scrape pipeline itself (failure streaks / dead cookies), not a stat.
      const ss = scrapeStatus[t.id];
      if (!ss || !ss.supports_html_scrape) return `<td class="td-center">${dash}</td>`;
      if (ss.cookie_expired) {
        const tip = 'Session cookie expired — re-copy your session cookie (Settings → Trackers)';
        return `<td class="td-center" title="${esc(tip)}" style="color:var(--amber);font-size:12px">Cookie expired</td>`;
      }
      if (ss.last_error_kind) {
        const n = ss.consecutive_failures ?? 1;
        return `<td class="td-mono td-center" title="${esc(errLabel(ss.last_error_kind))}" style="color:var(--amber)">✗ ${n}</td>`;
      }
      if (ss.last_scrape_at) return `<td class="td-center" style="color:var(--green)">✓</td>`;
      return `<td class="td-center">${dash}</td>`;
    }
    default: return '<td>—</td>';
  }
}

function buildExpanded(
  tracker: Tracker,
  stats: TrackerStatsResponse | undefined,
  historyData: HistoryPoint[],
  settings: AppSettings,
  groupDefs: TrackerGroupMap = {},
  userGroupDef?: ReturnType<typeof findGroupDef>,
  tKey = '',
): string {
  const hasFields = !!stats && Object.keys(stats.fields ?? {}).length > 0;

  if (!hasFields && tracker.type === MANUAL_TYPE) {
    // Nothing typed in yet — the one thing this tracker is waiting for. It has
    // no API key to be missing.
    return `<div style="padding:8px 0;color:var(--text3);font-size:13px">No stats entered yet. <button class="btn btn-ghost btn-sm" data-focus-key="edit:${esc(tracker.id)}" data-focus-then="expand:${esc(tracker.id)}" onclick="openEditModal('${jsId(tracker.id)}')">Add stats</button></div>`;
  }
  if (!stats && !tracker.has_key && usesAPIKey(tracker)) {
    return `<div style="padding:8px 0;color:var(--text3);font-size:13px">No API key. <button class="btn btn-ghost btn-sm" data-focus-key="edit:${esc(tracker.id)}" data-focus-then="expand:${esc(tracker.id)}" onclick="openEditModal('${jsId(tracker.id)}')">Configure</button></div>`;
  }
  if (!stats) return `<div style="padding:8px 0;color:var(--text3);font-size:13px">Loading…</div>`;

  // STALE DATA RULE: on error show an inline banner but render everything else
  // from the last stored fields — never hide previously displayed stats.
  const errorBanner = tracker.enabled === false
    ? `<div class="card-disabled-msg" style="margin-bottom:10px">Disabled: what Yata last had. Enable it in Settings → Trackers.</div>`
    : !stats.ok
    ? `<div style="padding:6px 0 10px;display:flex;align-items:center;gap:10px">`
    + `<span style="color:var(--red);font-size:13px">${esc(errLabel(stats.error_kind || stats.error || 'error'))}${hasFields ? ' — showing last known stats' : ''}</span>`
    + `<button class="btn btn-ghost btn-sm" data-focus-key="retry:${esc(tracker.id)}" data-focus-then="expand:${esc(tracker.id)}" onclick="refreshSingle('${jsId(tracker.id)}')">Retry</button></div>`
    : '';

  const joinDate = strOf(stats, 'join_date');
  const keyExpiry = strOf(stats, 'api_key_expires_at');
  // Amber inside 30 days or already past — the same threshold the header badge
  // uses, so a row and a badge never disagree about urgency.
  const keyExpiryDays = numOf(stats, 'api_key_expiry_days');
  const keyExpiryWarn = keyExpiryDays !== null && keyExpiryDays <= 30;
  const ss = scrapeStatus[tracker.id];
  const infoList: { l: string; v: string; warn?: boolean }[] = [
    { l: 'Join Date',    v: joinDate || '—' },
    { l: 'Account Age',  v: joinDate ? memberDur(joinDate) : '—' },
    ...(stats.manual_entry
      ? [{ l: 'Stats Source', v: 'Entered by hand' }]
      // Same number as the column above: the last data, not the last attempt.
      : [{ l: 'Last API Update', v: tracker.no_api ? 'No API' : stats.api_updated_at ? fmtDateTime(stats.api_updated_at) : '—' }]),
    // Directly under the API's own freshness, because it is the thing that
    // will silently END it: a lapsed key stops the stats and just looks like a
    // broken tracker. Only LST issues expiring keys, so this is normally absent.
    ...(keyExpiry
      ? [{ l: 'API Key Expires', v: fmtKeyExpiry(keyExpiry), warn: keyExpiryWarn }]
      : []),
    { l: 'Last Scrape Update', v: (() => {
        if (stats.manual_entry) return 'Never contacted';
        if (ss?.reason === 'retired') return 'Tracker shut down';
        if (ss?.reason === 'opted_out') return 'Operator opted out';
        // Same unified label as the grid footer — cause doesn't matter here.
        if (ss?.reason === 'api_only' || ss?.reason === 'scrape_disabled' || ss?.reason === 'no_scrape_support')
          return 'API only';
        if (ss?.last_scrape_at) return fmtDateTime(ss.last_scrape_at);
        return '—';
      })() },
    { l: 'Next Scrape Update', v: (() => {
        if (!ss || ss.reason === 'opted_out' || ss.reason === 'api_only' || ss.reason === 'scrape_disabled' || ss.reason === 'no_scrape_support')
          return '—';
        if (ss.allowed) return 'Now';
        if (ss.next_allowed_at) return fmtDateTime(ss.next_allowed_at);
        return '—';
      })() },
  ];
  // Scrape health — only rendered once there's an outcome to report, and
  // amber when the failures look like a dead session cookie (the stale data
  // and its cause belong on the same screen).
  if (ss?.last_error_kind) {
    const n = ss.consecutive_failures ?? 1;
    infoList.push({
      l: 'Scrape Health',
      v: ss.cookie_expired
        ? `Session cookie expired — ${n} consecutive failure${n > 1 ? 's' : ''} (re-copy it in Settings → Trackers)`
        : `${n} consecutive failure${n > 1 ? 's' : ''} (${errLabel(ss.last_error_kind)})`,
      warn: true,
    });
  } else if (ss?.last_scrape_at && ss.supports_html_scrape) {
    infoList.push({ l: 'Scrape Health', v: 'OK' });
  }
  if (ss && ss.effective_max_per_day > 0) {
    infoList.push({ l: 'Scrapes Today', v: `${ss.scrapes_today} / ${ss.effective_max_per_day}` });
  }

  // Unread mail/notification flags. Only rendered when the flag was actually
  // reported — unknown is omitted, never "No". Each row follows its own
  // Display toggle, and the hover says where the answer came from and when,
  // read from the field itself rather than assumed.
  const unreadRow = (label: string, field: string, icon: string, enabled: boolean) => {
    if (!enabled) return '';
    const v = strOf(stats, field);
    if (v !== 'true' && v !== 'false') return '';
    const fresh = fieldFreshness(fieldOf(stats, field));
    return `<div class="exp-stat"${fresh ? ` title="${esc(fresh)}"` : ''}>
      <span class="exp-stat-label">${label}</span>
      <span class="exp-stat-value">${v === 'true'
        ? `<span class="unread-flag" style="margin-left:0;margin-right:4px"><i class="fas fa-${icon}"></i></span>Yes`
        : 'No'}</span>
    </div>`;
  };
  const unreadRows =
    unreadRow('Unread Mail', 'unread_mail', 'envelope', settings.show_unread_mail !== false)
    + unreadRow('Unread Notifications', 'unread_notifications', 'bell', settings.show_unread_notifications !== false);

  // Profile link — direct link to the user's profile page when known
  const profileLinkRow = tracker.profile_url
    ? `<div class="exp-stat">
        <span class="exp-stat-label">Profile</span>
        <span class="exp-stat-value"><a class="exp-profile-link" href="${esc(safeUrl(tracker.profile_url))}" target="_blank" rel="noopener noreferrer" data-focus-key="profile:${esc(tracker.id)}" data-focus-then="expand:${esc(tracker.id)}" onclick="event.stopPropagation();trackerLinkOpened('${jsId(tracker.id)}')">Open profile&nbsp;&#8599;</a></span>
      </div>`
    : '';

  // Last login — account information rather than a stat, so it sits with Join
  // Date and the profile link rather than among the numbers. The tooltip names
  // the source, since "the tracker told us" and "you told us" are very
  // different claims and this section carries no provenance dots.
  const lastLoginRaw = strOf(stats, 'last_login');
  const lastLoginRow = lastLoginRaw
    ? (() => {
        const src = stats.fields?.['last_login']?.source;
        const tip = src === 'manual'
          ? 'You recorded this login — Yata never observes one'
          : src === 'scrape'
            ? "Read from the tracker's profile page"
            : "Reported by the tracker's API";
        return `<div class="exp-stat">
        <span class="exp-stat-label" title="${esc(tip)}">Last Login</span>
        <span class="exp-stat-value">${esc(fmtLastLogin(lastLoginRaw))}</span>
      </div>`;
      })()
    : '';

  // Missing-credential scrape hints — setup states, muted (not errors)
  const scrapeSetupHint = (ss?.reason === 'no_cookie' || ss?.reason === 'no_username')
    ? `<div class="scrape-setup-hint">${esc(ss.reason === 'no_cookie'
        ? 'Profile scraping off — add your session cookie (Settings → Trackers)'
        : 'Profile scraping off — add your username (Settings → Trackers)')}</div>`
    : '';

  // Perks for current group — icon-tooltip style matching grid view
  const currentGroup = strOf(stats, 'group');
  const perksHtml = (() => {
    if (!userGroupDef?.perks?.length) return '';
    // Tracker-supplied; esc() alone can't stop an extra style declaration.
    const grouped = settings.group_name_style === 'styled' && safeColor(userGroupDef.style?.color);
    const groupColor  = grouped || undefined;
    const iconColor   = groupColor ?? 'var(--text3)';
    const groupIcon   = safeIconClass(userGroupDef.style?.icon);
    const groupIconHtml = groupIcon ? `<i class="${esc(groupIcon)}" style="margin-right:4px;font-size:10px"></i>` : '';
    const icons = userGroupDef.perks
      .filter(p => p.icon)
      .map(p => `<span class="perk-icon-wrap" data-tip="${esc(p.label)}"><i class="${esc(safeIconClass(p.icon))}" style="color:${esc(iconColor)};font-size:12px;opacity:.85"></i><span class="perk-tip">${esc(p.label)}</span></span>`)
      .join('');
    if (!icons) return '';
    return `<div style="margin-top:10px">
      <div class="exp-section-title" style="margin-bottom:6px">Perks <span style="font-size:10px;color:${esc(groupColor ?? 'var(--text3)')};font-weight:400">${groupIconHtml}${esc(currentGroup)}</span></div>
      <span class="card-perk-icons" style="flex-wrap:wrap">${icons}</span>
    </div>`;
  })();

  // Connection strip (7d) — replaces the old 48h upload/download sparklines.
  // Those duplicated History and the Tracker Detail page, which both chart the
  // same numbers far better; reachability is the one thing neither shows at a
  // glance, and it belongs next to "Last scrape" where a stale value is read.
  const uptimeHTML = buildUptimeStrip(tracker.id);

  // Event banner — from merged fields (active_event / active_event_ends_at)
  const evText   = strOf(stats, 'active_event') || null;
  const evEndsAt = numOf(stats, 'active_event_ends_at');
  const endsLabel = evEndsAt ? new Date(evEndsAt * 1000).toLocaleString(undefined, { month: 'short', day: 'numeric', year: 'numeric', hour: 'numeric', minute: '2-digit' }) : '';
  const eventBanner = evText ? `<div class="exp-event-banner">
    ${eventGlobeSvg('flex-shrink:0')}
    <span class="exp-event-text">${esc(evText)}</span>
    ${evEndsAt ? `<span class="exp-event-timer-wrap"><span class="event-countdown" data-ends-at="${evEndsAt}">…</span><span class="exp-event-ends">ends ${esc(endsLabel)}</span></span>` : ''}
  </div>` : '';

  const targetsHtml = buildTargets(tracker, stats, settings, groupDefs, tKey);

  // Rules — display-only reference from the def (account-wide rules page).
  // Always shown in the detail view; the grid card's compact line follows the
  // Display toggle instead.
  const rulesRows: Array<[string, string]> = [];
  if (tracker.min_ratio && tracker.min_ratio > 0) rulesRows.push(['Min Ratio', String(tracker.min_ratio)]);
  if (tracker.min_seed_days_episode && tracker.min_seed_days_episode > 0)
    rulesRows.push(['Episode Seed Time', `${tracker.min_seed_days_episode} day${tracker.min_seed_days_episode === 1 ? '' : 's'}`]);
  if (tracker.min_seed_days_season && tracker.min_seed_days_season > 0)
    rulesRows.push(['Season Seed Time', `${tracker.min_seed_days_season} day${tracker.min_seed_days_season === 1 ? '' : 's'}`]);
  if (tracker.min_seed_hours && tracker.min_seed_hours > 0)
    rulesRows.push(['Min Seed Time', `${tracker.min_seed_hours} hours`]);
  if (!tracker.min_seed_hours && !tracker.min_seed_days_episode && !tracker.min_seed_days_season && tracker.min_seed_days && tracker.min_seed_days > 0)
    rulesRows.push(['Min Seed Time', `${tracker.min_seed_days} day${tracker.min_seed_days === 1 ? '' : 's'}`]);
  const loginRule = loginRuleText(tracker, stats);
  if (loginRule) rulesRows.push(['Login Required', loginRule]);
  if (tracker.rule_note) rulesRows.push(['Details', tracker.rule_note]);
  const rulesHtml = rulesRows.length ? `<div style="margin-top:10px">
      <div class="exp-section-title" title="Reference from the tracker's rules page — full details stay on the tracker">Rules</div>
      <div class="exp-stat-list">${rulesRows.map(([l, v]) => `<div class="exp-stat">
        <span class="exp-stat-label">${esc(l)}</span>
        <span class="exp-stat-value">${esc(v)}</span>
      </div>`).join('')}</div>
    </div>` : '';

  return `${errorBanner}${eventBanner}<div class="expanded-cols">
    <div>
      <div class="exp-section-title">Stats</div>
      ${buildStatsPanel(tracker, stats, settings)}
    </div>
    <div>
      <div class="exp-section-title">Info</div>
      <div class="exp-stat-list">${infoList.map(r => `<div class="exp-stat">
        <span class="exp-stat-label">${esc(r.l)}</span>
        <span class="exp-stat-value"${r.warn ? ' style="color:var(--amber)"' : ''}>${esc(r.v)}</span>
      </div>`).join('')}${unreadRows}${profileLinkRow}${lastLoginRow}</div>
      ${scrapeSetupHint}
      ${rulesHtml}
      ${perksHtml}
    </div>
    ${targetsHtml ? `<div>${targetsHtml}</div>` : ''}
    ${uptimeHTML ? `<div class="expanded-full">${uptimeHTML}</div>` : ''}
  </div>`;
}
