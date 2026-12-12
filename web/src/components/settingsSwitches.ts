// components/settingsSwitches.ts — the Settings page's switches, and the
// scrape fields whose state depends on them.
import { flipSwitch } from '../utils/controls';

const byId = <T extends HTMLElement = HTMLElement>(id: string) => document.getElementById(id) as T | null;
const isOn = (id: string) => !!byId(id)?.classList.contains('on');

/** Flips any `.toggle-track[data-switch]` clicked inside root, then calls
 *  onSwitch with its id and new state. It listens in the capture phase, so the
 *  switch has flipped before the page's other listeners (the preview,
 *  auto-save) read it. */
export function wireSettingsSwitches(root: HTMLElement, onSwitch: (id: string, on: boolean) => void): void {
  root.addEventListener('click', e => {
    const sw = (e.target as HTMLElement).closest<HTMLElement>('.toggle-track[data-switch]');
    if (sw) onSwitch(sw.id, flipSwitch(sw));
  }, true);
}

/** Greys out and disables the scrape fields while API-only mode is on, and
 *  locks the interval while Auto computes it. Saved values are kept. */
export function applyScrapeLockouts(): void {
  const apiOnly = isOn('s-api-only-track');
  const autoCb = byId<HTMLInputElement>('s-auto-interval');
  const autoOn = !!autoCb?.checked;
  const intInput = byId<HTMLInputElement>('s-scrape-interval');
  const maxInput = byId<HTMLInputElement>('s-max-scrapes');

  for (const id of ['s-scrape-interval-group', 's-max-scrapes-group', 's-auto-interval-group']) {
    const g = byId(id);
    if (g) g.style.opacity = apiOnly ? '0.5' : '';
  }
  const lock = (el: HTMLInputElement | null, locked: boolean) => {
    if (!el) return;
    el.disabled = locked;
    el.style.cursor = locked ? 'not-allowed' : '';
  };
  lock(maxInput, apiOnly);
  lock(autoCb, apiOnly);
  lock(intInput, apiOnly || autoOn);

  const locked = autoOn && !apiOnly;
  if (intInput) intInput.style.opacity = locked ? '0.6' : '';
  const lockHint = byId('s-scrape-interval-lock');
  const normalHint = byId('s-scrape-interval-hint');
  if (lockHint) lockHint.style.display = locked ? '' : 'none';
  if (normalHint) normalHint.style.display = locked ? 'none' : 'block';
}

/** The backup options apply only while backups are on. */
export function applyBackupLock(): void {
  const on = isOn('s-backup-track');
  const opts = byId('s-backup-opts');
  if (opts) opts.style.opacity = on ? '' : '0.5';
  for (const id of ['s-backup-frequency', 's-backup-keep']) {
    const el = byId<HTMLInputElement>(id);
    if (el) el.disabled = !on;
  }
}

/** With Auto on, the interval spreads the daily cap over the day (at least 60 minutes). */
function updateAutoInterval(): void {
  const maxEl = byId<HTMLInputElement>('s-max-scrapes');
  const intEl = byId<HTMLInputElement>('s-scrape-interval');
  if (!maxEl || !intEl) return;
  const max = parseInt(maxEl.value, 10) || 0;
  if (max > 0) { intEl.value = String(Math.max(60, Math.floor(1440 / max))); intEl.disabled = true; }
  else intEl.disabled = false;
}

/** The interval is never clamped while typing: "120" starts with a "1".
 *  Under 60 it shows red until the value is committed; the server clamps
 *  again on save. */
function softValidateInterval(): void {
  const el = byId<HTMLInputElement>('s-scrape-interval');
  if (!el) return;
  const bad = (parseInt(el.value, 10) || 0) < 60;
  el.classList.toggle('input-error', bad);
  const err = byId('s-scrape-interval-error');
  if (err) err.style.display = bad ? 'block' : 'none';
}

function commitInterval(): void {
  const el = byId<HTMLInputElement>('s-scrape-interval');
  if (!el) return;
  el.value = String(Math.max(60, parseInt(el.value, 10) || 60));
  softValidateInterval();
}

/** Listens on the scrape fields: the interval, the daily cap and Auto. */
export function wireScrapeFields(): void {
  const interval = byId('s-scrape-interval');
  interval?.addEventListener('input', softValidateInterval);
  interval?.addEventListener('change', commitInterval);
  byId('s-max-scrapes')?.addEventListener('input', () => {
    if (byId<HTMLInputElement>('s-auto-interval')?.checked) updateAutoInterval();
  });
  byId('s-auto-interval')?.addEventListener('change', () => {
    if (byId<HTMLInputElement>('s-auto-interval')?.checked) updateAutoInterval();
    else { const el = byId<HTMLInputElement>('s-scrape-interval'); if (el) el.disabled = false; }
    applyScrapeLockouts();
  });
}
