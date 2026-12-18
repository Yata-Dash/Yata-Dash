// components/trackerTest.ts — shared rendering for the tracker connectivity
// test (API + scrape). Used by the trackers table (compact pills) and the
// edit-tracker panel (detailed result rows). Pure helpers only — the actual
// test requests live in trackersTab.ts (table) and trackerPanel.ts (edit panel).
import type { CheckResult, TrackerTestResult } from '../types';
import { esc, fmtAgo, fmtStamp } from '../utils/format';
import { notStored } from '../utils/checkStatus';

/** Human-readable explanation for a check's detail code (error or reason). */
export function friendlyDetail(detail?: string): string {
  if (!detail) return '';
  const map: Record<string, string> = {
    // Not configured
    no_key: 'No API key set',
    no_cookie: 'No session cookie set',
    no_username: 'No username set',
    // Not applicable
    scrape_only: 'This tracker has no API — profile scrape only',
    no_scrape_support: 'This tracker type can’t be scraped',
    opted_out: 'The tracker operator opted out — Yata no longer contacts this tracker',
    retired: 'This tracker has shut down — Yata no longer contacts it',
    scrape_disabled: 'The tracker operator disabled scraping',
    not_approved: 'This tracker’s staff haven’t approved scraping, so Yata uses its API only',
    api_only: 'API-only mode is on for this tracker',
    // Blocked (rate limits — no request was sent)
    cooldown: 'Scrape cooldown active — testing now would exceed the tracker’s rate limit',
    daily_limit: 'Daily scrape cap reached — try again tomorrow',
    ledger_error: 'The scrape log can’t be read or written, so no request was sent — scraping resumes once it can',
    // Not tried
    save_to_test: 'Not requested until the tracker is added — Test it then, so the request counts toward its scrape limits',
    // Failures
    session_expired: 'Session cookie expired — log in again and re-copy it',
    empty_scrape: 'Profile page returned no recognisable stats — likely an anti-bot or maintenance page',
    forbidden: 'Forbidden (403) — cookie likely invalid or expired',
    user_not_found: 'Profile page not found — check the username',
    timeout: 'Request timed out',
    connection_error: 'Could not connect to the tracker',
    parse_error: 'Unexpected response — could not parse',
    api_error: 'The tracker API returned an error',
    read_error: 'Could not read the response',
    no_def: 'No matching tracker definition',
    // With Working: the tracker answered, Yata's own storage failed
    store_error: 'the tracker answered, but Yata couldn’t store the result — check the disk and the server log',
    blocked_destination:
      'Refused — this tracker’s definition points its API at an address that is not on the public internet. That is a bug in the definition, not in your setup; please report it.',
  };
  if (map[detail]) return map[detail];
  const http = detail.match(/^http_(\d+)$/);
  if (http) return `HTTP ${http[1]} from the tracker`;
  return detail.replace(/_/g, ' ');
}

interface PillMeta { cls: string; icon: string; word: string; }

function pillMeta(c: CheckResult): PillMeta {
  // The tracker works, but Yata's storage doesn't: amber like "Not set up",
  // since it wants action, with its own word and icon.
  if (notStored(c)) return { cls: 'cfg', icon: 'fa-triangle-exclamation', word: 'Not stored' };
  switch (c.status) {
    case 'ok':             return { cls: 'ok',   icon: 'fa-circle-check',  word: 'Working' };
    case 'fail':           return { cls: 'fail', icon: 'fa-circle-xmark',  word: 'Failed' };
    // Two different amber pills reading "Not set up" and "Rate-limited" were
    // indistinguishable at a glance, which matters because they call for
    // opposite responses: one needs a credential, the other needs patience.
    // Amber keeps the one that wants action; yellow takes the one that only
    // wants time, and the hourglass is not another circle.
    case 'not_configured': return { cls: 'cfg',  icon: 'fa-circle-minus',    word: 'Not set up' };
    case 'blocked':        return { cls: 'wait', icon: 'fa-hourglass-half',  word: 'Rate-limited' };
    // Nothing recorded and nothing to say statically: the channel would be
    // tried, and has not been yet.
    case 'untested':       return { cls: 'na',   icon: 'fa-circle-question', word: 'Not tried yet' };
    default:               return { cls: 'na',   icon: 'fa-minus',         word: 'N/A' };
  }
}

/** "from the last refresh, 12m ago (2026-09-20 09:52)" — where a recorded
 *  outcome came from and when. Empty for a static state. */
function provenance(c: CheckResult): string {
  if (!c.at) return '';
  const how = c.source === 'test' ? 'from a Test' : 'from the last refresh';
  return `${how}, ${fmtAgo(c.at)} (${fmtStamp(c.at)})`;
}

/** A compact labelled pill ("API ✓" / "Scrape ✗") for the trackers table. */
function pill(label: string, c: CheckResult): string {
  const m = pillMeta(c);
  const detail = friendlyDetail(c.detail);
  const when = provenance(c);
  const title = `${label}: ${m.word}${detail ? ` — ${detail}` : ''}${when ? ` · ${when}` : ''}`;
  return `<span class="trk-test-pill ${m.cls}" title="${esc(title)}"><i class="fas ${m.icon}"></i>${esc(label)}</span>`;
}

/** Render the two-pill status indicator shown in the trackers table cell,
 *  with the age of the newer recorded outcome under it. The result comes
 *  from Tests and ordinary refreshes alike (and is stored), so this is the
 *  last thing that happened, not the last time someone pressed Test. */
export function renderTestPills(res: TrackerTestResult | undefined): string {
  if (!res) return `<span class="trk-test-untested">No contact yet</span>`;
  const newest = [res.api, res.scrape].filter(c => c.at).sort((a, b) => (b.at ?? 0) - (a.at ?? 0))[0];
  const when = newest
    ? `<span class="trk-test-when" title="${esc(provenance(newest))}">${newest.source === 'test' ? 'tested' : 'refreshed'} ${esc(fmtAgo(newest.at ?? 0))}</span>`
    : '';
  return `<span class="trk-test-pills">${pill('API', res.api)}${pill('Scrape', res.scrape)}</span>${when}`;
}

/** A detailed result row ("API — Working / Failed — reason") for the edit panel. */
function detailRow(label: string, c: CheckResult): string {
  const m = pillMeta(c);
  const detail = friendlyDetail(c.detail);
  const fields = c.status === 'ok' && c.fields ? ` <span class="trk-test-fields">(${c.fields} fields)</span>` : '';
  const reason = detail ? ` <span class="trk-test-reason">— ${esc(detail)}</span>` : '';
  return `<div class="trk-test-row ${m.cls}">
    <i class="fas ${m.icon}"></i>
    <span class="trk-test-label">${esc(label)}</span>
    <span class="trk-test-word">${m.word}</span>${fields}${reason}
  </div>`;
}

/** Render the detailed two-row result block shown in the edit-tracker panel. */
export function renderTestDetail(res: TrackerTestResult): string {
  return `${detailRow('API', res.api)}${detailRow('Profile scrape', res.scrape)}`;
}
