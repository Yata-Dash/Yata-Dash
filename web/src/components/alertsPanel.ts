// components/alertsPanel.ts — the header flag and the alert list behind it.
//
// This is Yata's own alert DESTINATION, not a view over data that already
// existed: before it, an alert with no webhook configured was evaluated,
// matched and dropped (ALERTS_PANEL_PLAN.md §2). So an empty list on a fresh
// install means "nothing has fired", never "nothing was recorded".
import { clearAlerts, deleteAlert, fetchAlerts, markAlertsRead } from '../api';
import { trackers } from '../state';
import type { AlertSource, AppAlert } from '../types';
import { esc, fmtAgo, safeUrl } from '../utils/format';
import { PopoverFocus } from '../utils/dialog';
import { openUpdateDialog } from './updateDialog';

/** How many rows a page holds. Retention caps the table at 500, so "load
 *  more" is a rare path rather than the normal way to read the list. */
const PAGE = 25;

let open = false;
let search = '';
let filter = '';
/** Bumped on every load AND whenever the query changes. A response whose
 *  ticket is stale is dropped: typing into the search box fires one request per
 *  keystroke-burst, and without this an early slow reply can land after a later
 *  fast one and put the wrong rows on screen.
 *
 *  Bumping on the keystroke, not just on the request it eventually triggers,
 *  is what covers the debounce window: a "show older" page already in flight
 *  when the search text changes would otherwise still hold a current ticket and
 *  append the previous query's rows. */
let reqSeq = 0;

/** Invalidate anything in flight, because the question just changed. */
function newQuery(): void {
  reqSeq++;
  clearing = '';
  renderFoot();
}
let loaded: AppAlert[] = [];
let sources: AlertSource[] = [];
let total = 0;
/** What the list on screen was asked for, which a keystroke can be ahead of. */
let listed = { q: '', tracker: '' };
/** "Clear all" waits for a second click; '' until the first. */
let clearing: '' | 'ask' | 'failed' = '';

function el<T extends HTMLElement>(id: string): T | null {
  return document.getElementById(id) as T | null;
}

/** Refresh just the header bubble. Cheap enough to call on every poll. */
export async function refreshAlertCount(): Promise<void> {
  const res = await fetchAlerts({ limit: 1 });
  if (!res.ok) return;
  setCount(res.data.unread);
}

function setCount(n: number): void {
  const badge = el('alerts-count');
  const btn = el('alerts-btn');
  if (!badge || !btn) return;
  badge.textContent = n > 99 ? '99+' : String(n);
  badge.hidden = n === 0;
  btn.classList.toggle('has-unread', n > 0);
  btn.title = n === 0 ? 'Alerts' : `Alerts — ${n} unread`;
}

/** Reload the list from the top, honouring the current search/filter. */
async function load(): Promise<void> {
  const ticket = ++reqSeq;
  const query = { q: search, tracker: filter };
  const res = await fetchAlerts({ ...query, limit: PAGE });
  if (ticket !== reqSeq) return; // superseded while in flight
  if (!res.ok) {
    const list = el('alerts-list');
    if (list) list.innerHTML = `<div class="alerts-empty">Couldn${'’'}t load alerts.</div>`;
    return;
  }
  loaded = res.data.alerts;
  sources = res.data.sources;
  total = res.data.total;
  listed = query;
  clearing = '';
  setCount(res.data.unread);
  render();
}

async function loadMore(): Promise<void> {
  const ticket = ++reqSeq;
  const res = await fetchAlerts({ q: search, tracker: filter, limit: PAGE, offset: loaded.length });
  // A page appended to a list that has since been re-filtered would mix two
  // different queries' rows together.
  if (ticket !== reqSeq || !res.ok) return;
  loaded = loaded.concat(res.data.alerts);
  total = res.data.total;
  render();
}

/** The filter's options, from the server's UNFILTERED source list.
 *
 *  Built from the loaded page instead, it collapsed to whichever tracker was
 *  already selected — so once you filtered you could not reach any other
 *  tracker without clearing first. The option set has to describe every source,
 *  not the view it is producing. */
function renderFilter(): void {
  const sel = el<HTMLSelectElement>('alerts-filter');
  if (!sel) return;
  // Live tracker names win over the stored ones, so a rename shows through;
  // a removed tracker keeps the name its alerts were filed under.
  const opts = [`<option value="">All sources</option>`].concat(
    sources.map(s => s.tracker_id
      ? `<option value="${esc(s.tracker_id)}">${esc(trackers.find(t => t.id === s.tracker_id)?.name || s.tracker_name)}</option>`
      : `<option value="app">Yata itself</option>`));
  const markup = opts.join('');
  // Only touch the DOM when the options actually changed: rewriting innerHTML
  // while the select is open closes it under the user's cursor.
  if (sel.innerHTML !== markup) sel.innerHTML = markup;
  if (sel.value !== filter) sel.value = filter;
}

function row(a: AppAlert): string {
  // The title is "Yata alert: <rule>" — the prefix is for a webhook arriving
  // out of context, and just noise inside Yata's own panel.
  const heading = a.title.replace(/^Yata alert:\s*/, '') || a.rule_name;
  const where = a.tracker_name || 'Yata';
  // The link can carry a tracker-derived URL; only http(s) is rendered.
  const url = safeUrl(a.url);
  // The update notices open Yata's own dialog instead: what is new, and how to
  // update this install or its definitions.
  const update = { yata_update: 'What’s new and how to update', yata_definitions: 'See what changes' }[a.rule_id];
  const more = update
    ? ` <button type="button" class="alert-link link-accent" data-update>${update}</button>`
    : url ? ` <a class="alert-link link-accent" href="${esc(url)}" target="_blank" rel="noopener noreferrer">Open ↗</a>` : '';
  return `<div class="alert-row${a.read_at ? '' : ' unread'}" data-id="${a.id}">
    <div class="alert-row-main">
      <div class="alert-row-top">
        <span class="alert-rule">${esc(heading)}</span>
        <span class="alert-when" title="${esc(new Date(a.at * 1000).toLocaleString())}">${esc(fmtAgo(a.at))}</span>
      </div>
      <div class="alert-body">${esc(a.body)}${more}</div>
      <div class="alert-where">${esc(where)}</div>
    </div>
    <button type="button" class="alert-clear" data-clear="${a.id}" title="Clear this alert" aria-label="Clear">&times;</button>
  </div>`;
}

function render(): void {
  const list = el('alerts-list');
  if (!list) return;
  if (loaded.length === 0) {
    // Two different nothings: no alerts at all, versus none matching a filter.
    list.innerHTML = search || filter
      ? `<div class="alerts-empty">No alerts match that.</div>`
      : `<div class="alerts-empty">No alerts yet.<br><span class="alerts-empty-sub">Rules that fire will appear here, whether or not you${'’'}ve set up a webhook.</span></div>`;
  } else {
    list.innerHTML = loaded.map(row).join('');
  }
  const more = el('alerts-more');
  if (more) {
    more.hidden = loaded.length >= total;
    more.innerHTML = more.hidden ? ''
      : `<button type="button" class="btn btn-ghost btn-sm" id="alerts-load-more">Show older (${total - loaded.length} more)</button>`;
  }
  renderFoot();
  renderFilter();
}

/** "Clear all" and its confirmation. With a search or a source chosen it clears
 *  what that lists, not everything. */
function renderFoot(): void {
  const foot = el('alerts-foot');
  if (!foot) return;
  if (total === 0) clearing = '';
  foot.hidden = total === 0;
  const some = listed.q.trim() || listed.tracker ? 'matching' : '';
  foot.innerHTML = foot.hidden ? ''
    : !clearing ? `<button type="button" class="btn btn-ghost btn-sm" data-clear-all="ask">Clear ${some || 'all'}…</button>`
    : `<span class="alerts-foot-ask" role="status">${clearing === 'failed' ? 'That didn’t work. ' : ''}Delete ${total} ${some} alert${total === 1 ? '' : 's'}? This can’t be undone.</span>
      <button type="button" class="btn btn-ghost btn-sm" data-clear-all="cancel">Cancel</button>
      <button type="button" class="btn btn-danger btn-sm" data-clear-all="delete">Delete</button>`;
}

async function onFootClick(e: Event): Promise<void> {
  const btn = (e.target as HTMLElement).closest<HTMLButtonElement>('[data-clear-all]');
  if (!btn) return;
  e.stopPropagation(); // the button is replaced, so the click would count as outside
  const foot = el('alerts-foot')!;
  if (btn.dataset['clearAll'] !== 'delete') {
    const asking = btn.dataset['clearAll'] === 'ask';
    clearing = asking ? 'ask' : '';
    renderFoot();
    foot.querySelector<HTMLElement>(`[data-clear-all="${asking ? 'cancel' : 'ask'}"]`)?.focus();
    return;
  }
  foot.querySelectorAll('button').forEach(b => { b.disabled = true; });
  const res = await clearAlerts({ ...listed, newest: Math.max(...loaded.map(a => a.id)) });
  if (!res.ok) {
    clearing = 'failed';
    renderFoot();
    return;
  }
  setCount(res.data.unread);
  if (!open) return;
  // Then what is left: the other alerts, and any that have come since.
  search = filter = '';
  const box = el<HTMLInputElement>('alerts-search');
  if (box) { box.value = ''; box.focus(); }
  await load();
}

function toggle(force?: boolean): void {
  const panel = el('alerts-panel');
  const btn = el('alerts-btn');
  if (!panel || !btn) return;
  open = force ?? !open;
  if (!open) panelFocus.close(); // before hiding, while it can tell focus was inside
  panel.hidden = !open;
  btn.setAttribute('aria-expanded', String(open));
  clearing = '';
  renderFoot();
  if (open) {
    void load();
    panelFocus.open(btn, el('alerts-search'));
  }
}

export function closeAlertsPanel(): void { if (open) toggle(false); }

/** Escape gives focus back to the bell rather than dropping it. */
const panelFocus = new PopoverFocus(() => el('alerts-panel'));

/** boot() reruns after every sign-in; wiring twice made one bell click open and shut the panel. */
let wired = false;

/** Wire the panel up once, at startup. */
export function initAlertsPanel(): void {
  if (wired) { void refreshAlertCount(); return; }
  wired = true;
  el('alerts-btn')?.addEventListener('click', e => { e.stopPropagation(); toggle(); });

  // Click-away and Escape close it — it overlays the dashboard, so leaving it
  // open would sit on top of the thing the user just went back to reading.
  document.addEventListener('click', e => {
    if (!open) return;
    const panel = el('alerts-panel');
    if (panel && !panel.contains(e.target as Node)) toggle(false);
  });
  document.addEventListener('keydown', e => {
    if (e.key === 'Escape' && open) toggle(false);
  });

  let timer: number | undefined;
  el<HTMLInputElement>('alerts-search')?.addEventListener('input', ev => {
    search = (ev.target as HTMLInputElement).value;
    newQuery();
    window.clearTimeout(timer);
    timer = window.setTimeout(() => { void load(); }, 200);
  });

  el<HTMLSelectElement>('alerts-filter')?.addEventListener('change', ev => {
    filter = (ev.target as HTMLSelectElement).value;
    newQuery();
    void load();
  });

  el('alerts-read-all')?.addEventListener('click', async () => {
    const res = await markAlertsRead();
    if (res.ok) setCount(res.data.unread);
    // Reload rather than just restyling: read_at now has a value, and the row
    // classes come from it.
    void load();
  });

  el('alerts-list')?.addEventListener('click', async e => {
    if ((e.target as HTMLElement).closest('[data-update]')) {
      toggle(false); // gives focus back to the bell, where closing the dialog returns it
      void openUpdateDialog();
      return;
    }
    const clear = (e.target as HTMLElement).closest<HTMLElement>('[data-clear]');
    if (!clear) return;
    e.stopPropagation();
    const id = Number(clear.dataset['clear']);
    const res = await deleteAlert(id);
    // Only drop the row if the server actually dropped it. Removing it anyway
    // told the user the alert was cleared when it was still there, and it came
    // back on the next open with no explanation.
    if (!res.ok) return;
    setCount(res.data.unread);
    loaded = loaded.filter(a => a.id !== id);
    total = Math.max(0, total - 1);
    render();
  });

  el('alerts-more')?.addEventListener('click', e => {
    if ((e.target as HTMLElement).id === 'alerts-load-more') void loadMore();
  });
  el('alerts-foot')?.addEventListener('click', e => { void onFootClick(e); });

  void refreshAlertCount();
}
