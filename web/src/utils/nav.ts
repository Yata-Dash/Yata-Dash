// utils/nav.ts — the page's addresses. Each view, tracker page, Settings tab and
// tracker form has its own, after the #, so the browser's Back and Forward move
// between them, a reload stays put, and a link can open any of them.
//
// main.ts shows what an address names (startNav). Everything else asks for a
// page with go(), or returns from one with back() or leaveFor().
import type { ViewMode } from '../types';

export type Route =
  | { page: 'start' }                    // no address: the view that was up last time
  | { page: 'dashboard' }                // #/ — Grid or Detail, whichever was used last
  | { page: 'view'; view: ViewMode }     // #/grid, #/detail, #/history, #/pathways
  | { page: 'tracker'; id: string }      // #/tracker/<id>
  | { page: 'settings'; tab: string; form: string }; // #/settings/<tab>; '' is the tab last open

/** The form that adds a tracker, where an edit form has the tracker's id. */
export const NEW_TRACKER = 'new';

// Addresses use the names the buttons show, not the code's.
const VIEW_PATHS: Record<ViewMode, string> = {
  grid: 'grid', table: 'detail', history: 'history', pathways: 'pathways',
};
const TAB_PATHS: Record<string, string> = {
  general: 'general', display: 'display', scraping: 'data-sources', trackers: 'trackers',
  qui: 'integrations', alerts: 'alerts', logs: 'logs',
};

const keyOf = <K extends string>(paths: Record<K, string>, path: string): K | undefined =>
  (Object.keys(paths) as K[]).find(k => paths[k] === path);

function decode(part: string): string {
  try { return decodeURIComponent(part); } catch { return ''; }
}

/** What an address names; one that names nothing is the dashboard. */
export function parseRoute(hash: string): Route {
  const path = hash.replace(/^#/, '');
  if (!path) return { page: 'start' };
  const [page = '', name = '', form = ''] = path.replace(/^\//, '').split('/').map(decode);
  if (page === 'tracker' && name) return { page, id: name };
  if (page === 'settings') {
    const tab = keyOf(TAB_PATHS, name) ?? '';
    return { page, tab, form: tab === 'trackers' ? form : '' };
  }
  const view = keyOf(VIEW_PATHS, page);
  return view ? { page: 'view', view } : { page: 'dashboard' };
}

/** A route's address. */
export function addressOf(r: Route): string {
  switch (r.page) {
    case 'start': return '';
    case 'dashboard': return '#/';
    case 'view': return `#/${VIEW_PATHS[r.view]}`;
    case 'tracker': return `#/tracker/${encodeURIComponent(r.id)}`;
    case 'settings':
      return ['#/settings', TAB_PATHS[r.tab], r.form && encodeURIComponent(r.form)].filter(Boolean).join('/');
  }
}

type Deps = {
  /** Settles a route that depends on what was used last ('start', 'dashboard',
   *  Settings without a tab), or whose page isn't available. */
  resolve: (r: Route) => Route;
  show: (r: Route) => void;
};
let deps: Deps;
/** The address on screen; null before the first. */
let shown: string | null = null;
/** The address back() is on its way from, so a double click goes back once. */
let leaving: string | null = null;

/** The address this one was reached from, '' when it is the tab's first page
 *  in Yata. Kept in the history entry, so it survives a reload. */
const from = (): string => (history.state as { from?: string } | null)?.from ?? '';

/** Shows the page the browser is at, and every one it goes to by itself: Back,
 *  Forward, or an address typed in. */
export function startNav(d: Deps): void {
  deps = d;
  // popstate comes before the browser restores the scroll position, so the
  // page must be back by then; hashchange covers a browser that sends only that.
  window.addEventListener('popstate', arrive);
  window.addEventListener('hashchange', arrive);
  document.addEventListener('click', followLink);
  arrive();
}

function arrive(): void {
  if (location.hash === shown) return; // both events report one move
  const r = deps.resolve(parseRoute(location.hash));
  const address = addressOf(r);
  // An entry without a state is new: a typed address, or a link opened in a new tab.
  if (!history.state) history.replaceState({ from: shown ?? '' }, '', address);
  else if (address !== location.hash) history.replaceState({ from: from() }, '', address);
  shown = location.hash;
  leaving = null;
  deps.show(r);
}

/** A plain click on a link to a page goes there without a second entry when it
 *  is the page on screen. One for a new tab is the browser's. */
function followLink(e: MouseEvent): void {
  if (e.defaultPrevented || e.button !== 0 || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return;
  const a = (e.target as Element | null)?.closest?.('a[href^="#/"]');
  if (!a) return;
  e.preventDefault();
  go(parseRoute(a.getAttribute('href')!));
}

/** Opens a page, at its top. `replace` puts it in place of the current one, for
 *  a page there is no going back to. */
export function go(to: Route, how: 'push' | 'replace' = 'push'): void {
  const r = deps.resolve(to);
  const address = addressOf(r);
  if (address !== shown) {
    // Before the page changes: the browser keeps the old one's scroll position.
    if (how === 'replace') history.replaceState({ from: from() }, '', address);
    else history.pushState({ from: shown ?? '' }, '', address);
    shown = location.hash;
    leaving = null;
  }
  deps.show(r);
  window.scrollTo(0, 0);
}

/** Back to the page this one was opened from; to the dashboard when it is the
 *  first one in the tab, where the browser's Back would leave Yata. */
export function back(): void {
  if (leaving !== null) return;
  if (!from()) { go({ page: 'dashboard' }, 'replace'); return; }
  leaving = shown;
  history.back();
}

/** Whether a tracker's form is the page on screen, rather than left open behind it. */
export function onFormPage(form: string): boolean {
  return shown === addressOf({ page: 'settings', tab: 'trackers', form });
}

/** Leaves a finished page for the one it belongs to: back to it if it came from
 *  there, or in its place, so Back never returns to a form that is done. */
export function leaveFor(parent: Route): void {
  if (from() === addressOf(deps.resolve(parent))) back();
  else go(parent, 'replace');
}
