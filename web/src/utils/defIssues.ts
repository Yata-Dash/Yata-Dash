// utils/defIssues.ts — the Trackers tab's list of definition files with
// something wrong, kept free of the page so it can be tested.
import type { DefIssue } from '../types';
import { esc } from './format';

/** The list, or '' when there is nothing to say. The files that didn't load
 *  come first: their trackers have no definition at all, while a warning's
 *  def works apart from the part it names. */
export function defIssuesHtml(issues: DefIssue[]): string {
  if (!issues.length) return '';
  const sorted = [...issues].sort((a, b) => Number(!!a.warning) - Number(!!b.warning));
  return `<div class="def-issues-title">${issues.length} definition problem${issues.length === 1 ? '' : 's'}</div>
    <ul class="def-issues-list">${sorted.map(i =>
      `<li><span class="def-issue-tag${i.warning ? '' : ' def-issue-tag--skipped'}">${i.warning ? 'Warning' : 'Not loaded'}</span> <code>${esc(i.file)}</code> ${esc(i.error)}</li>`,
    ).join('')}</ul>`;
}
