// utils/approval.ts — def staff-approval status → UI warning bits.
// Status comes from the def's approved_by block (server-derived):
// approved | informal | pending | unknown. Anything but "approved" warns;
// official refusals never reach here (they live in the opt-out list, which
// blocks instead of warning).
import { esc } from './format';

export function approvalWarns(status?: string): boolean {
  return (status ?? 'unknown') !== 'approved';
}

/** Tooltip text for a non-approved def (or manual tracker). */
export function approvalTitle(status?: string, note?: string): string {
  if (status === 'informal') {
    return `Staff gave an informal OK — not an official approval.${note ? ` "${note}"` : ''} Use at your own risk.`;
  }
  if (status === 'pending') {
    return 'Approval has been requested from this tracker’s staff — awaiting a reply. Use at your own risk.';
  }
  // Deliberately says nothing about scraping. Most defs are API-only, and an
  // API-only tracker reading "scraping has not been approved" looks like a
  // fault in Yata — worst on a tracker whose every endpoint works. The claim
  // that matters is the same either way: no staff has signed this off.
  return 'Not officially approved by staff — use at your own risk.';
}

/** Small inline warning icon (FA triangle) with the tooltip. */
export function approvalIcon(status?: string, note?: string): string {
  if (!approvalWarns(status)) return '';
  return `<i class="fas fa-triangle-exclamation approval-warn${status === 'informal' ? ' informal' : ''}" title="${esc(approvalTitle(status, note))}"></i>`;
}

/** Whether the tracker's staff have approved scraping. Without that Yata
 *  never scrapes it: no def, a def nobody has asked, one still waiting and an
 *  informal OK all count as no. Mirrors ResolveScrape in
 *  internal/defs/resolve.go. */
export function scrapeSanctioned(status?: string): boolean {
  return status === 'approved';
}
