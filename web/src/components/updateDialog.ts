// components/updateDialog.ts — what a newer version brings, and how to update
// this install; and what newer definitions change, with the button that uses
// them. Opened from Settings → General → About and from the update alerts. It
// contacts GitHub only when its own Check button is clicked.
import * as api from '../api';
import type { UpdateStatus } from '../types';
import { esc, safeUrl } from '../utils/format';
import { registerActions } from '../utils/actions';
import { modalFocusFor } from '../utils/dialog';
import { REPO_FILE, renderNotes } from '../utils/releaseNotes';
import { toast } from './toast';

const RELEASES = 'https://github.com/Yata-Dash/Yata-Dash/releases';

const link = (href: string, text: string) =>
  `<a class="link-accent" href="${esc(safeUrl(href))}" target="_blank" rel="noopener noreferrer">${text}</a>`;

/** The steps for the way this Yata was installed. */
export function updateSteps(s: UpdateStatus): string {
  const latest = esc(s.app.latest ?? '');
  const { kind, os, download } = s.install;
  if (kind === 'docker') {
    return `<ol>
      <li>If the <code>image:</code> line in your <code>docker-compose.yml</code> names a release, change it to <code>${latest}</code>.</li>
      <li>In that file's folder, run:<pre>docker compose pull\ndocker compose up -d</pre></li>
    </ol>
    <p>With Unraid, Portainer or another manager, update the container there instead.</p>`;
  }
  if (kind === 'source') {
    return `<ol>
      <li>Stop Yata.</li>
      <li>In its folder, run:<pre>git pull\n${os === 'windows' ? '.\\build.ps1' : 'make build'}</pre></li>
      <li>Start Yata again.</li>
    </ol>`;
  }
  const zip = download ? link(download, esc(download.split('/').pop())) : `the zip for your system from ${link(RELEASES, 'the releases page')}`;
  return `<ol>
    <li>Download ${zip} and unzip it.</li>
    <li>Stop Yata.</li>
    <li>In your Yata folder, delete the <code>defs</code> folder. If you changed any definitions, keep a copy.</li>
    <li>Copy everything from the unzipped folder into your Yata folder, replacing what is there. Your settings, history, themes and Font Awesome files aren't in the zip, so they stay.</li>
    <li>Start Yata again.</li>
  </ol>`;
}

function whatsNew(s: UpdateStatus): string {
  if (!s.releases?.length) {
    return `<p>The release notes couldn't be loaded. They are on ${link(RELEASES, 'the releases page')}.</p>`;
  }
  // The newest is open; the ones in between are a click away.
  return s.releases.map((r, i) =>
    `<details class="update-release"${i ? '' : ' open'}><summary>${esc(r.version)}</summary>${renderNotes(r.notes)}</details>`).join('');
}

/** What newer definitions change here, and the button. */
function definitionChanges({ changes: c, published, moved_keys }: NonNullable<UpdateStatus['definitions']>): string {
  const item = (label: string, names: string[] = []) => names.length ? `<li><strong>${label}:</strong> ${esc(names.join(', '))}</li>` : '';
  const trackers = (change: string) => (c.trackers ?? []).filter(t => t.change === change).map(t => t.name);
  const moved = (moved_keys ?? [])
    .map(k => `<p class="update-warn">After this update, your key or cookie for ${esc(k.tracker)} is sent to <code>${esc(k.address)}</code>.</p>`).join('');
  const kept = c.kept?.length ? `<p>You have your own version of ${esc(c.kept.join(', '))}, so that stays as it is.</p>` : '';
  const held = c.held?.length ? `<p>These need a newer Yata, so they stay as they are: ${esc(c.held.join(', '))}.</p>` : '';
  const needed = c.needed?.length ? `<p>One of your own definitions only works with these as they are, so they stay: ${esc(c.needed.join(', '))}.</p>` : '';
  return `<ul>
    ${item('New', trackers('added'))}
    ${item('Changed', trackers('changed'))}
    ${item('Removed', trackers('removed'))}
    ${item('Asked not to be supported', c.opt_outs)}
    ${item('Supported again', c.opted_in)}
    ${item('Platforms changed', c.types)}
    ${c.pathways ? '<li>Newer invite pathways</li>' : ''}
  </ul>
  ${moved}${kept}${held}${needed}
  <div><button type="button" class="btn btn-primary btn-sm" data-click="updateDefinitions" data-published="${published}">Update definitions</button></div>`;
}

function render(s: UpdateStatus | null): void {
  const title = document.getElementById('update-modal-title');
  const body = document.getElementById('update-modal-body');
  if (!title || !body) return;
  const newer = s?.definitions?.update_available ? definitionChanges(s.definitions) : '';
  if (s?.app.update_available) {
    title.textContent = `Yata ${s.app.latest} is available`;
    body.innerHTML = `
      <p>You have ${esc(s.app.current)}.</p>
      <h3>How to update</h3>
      ${updateSteps(s)}
      <p>When it first starts, the new version copies your settings and history to <code>backups/before-${esc(s.app.latest)}</code>, so you can ${link(REPO_FILE + 'docs/SETUP.md#going-back', 'go back')}.</p>
      ${newer && `<h3>Tracker definitions</h3><p>These you can have now, without updating Yata:</p>${newer}`}
      <h3>What's new</h3>
      ${whatsNew(s)}`;
    return;
  }
  if (newer) {
    title.textContent = 'New tracker definitions';
    body.innerHTML = `<p>These work with the Yata you have, and are used at once: no restart. Nothing in your <code>defs</code> folder is changed.</p>${newer}`;
    return;
  }
  // From an alert: raised before Yata was updated, or before it restarted,
  // which forgets what the last check found.
  title.textContent = 'Yata updates';
  const said = !s ? `Yata didn't answer.`
    : s.error ? `The last check failed: ${esc(s.error)}.`
    : s.checked_at ? `You have ${esc(s.app.current)}, the newest version.`
    : `You have ${esc(s.app.current)}. Yata hasn't checked for a newer version since it started.`;
  body.innerHTML = `<p>${said}</p>
    <div><button type="button" class="btn btn-ghost btn-sm" data-click="checkInUpdateDialog">Check for updates</button></div>`;
}

export async function openUpdateDialog(): Promise<void> {
  const { ok, data } = await api.fetchUpdateStatus();
  render(ok ? data : null);
  const modal = document.getElementById('update-modal');
  modal?.classList.add('open');
  modalFocusFor(modal)?.open();
}

async function checkInUpdateDialog(btn: HTMLButtonElement): Promise<void> {
  btn.disabled = true;
  btn.textContent = 'Checking…';
  const { ok, data } = await api.runUpdateCheck();
  render(ok ? data : null);
  // The button that had focus is gone.
  document.querySelector<HTMLElement>('#update-modal .modal')?.focus();
}

// What to do on the page once other definitions are in use (see main.ts).
let onDefinitions: (s: UpdateStatus) => void = () => {};
export function whenDefinitionsUpdate(fn: (s: UpdateStatus) => void): void { onDefinitions = fn; }

async function updateDefinitions(btn: HTMLButtonElement): Promise<void> {
  btn.disabled = true;
  btn.textContent = 'Updating…';
  const { ok, data } = await api.updateDefinitions(Number(btn.dataset['published']));
  if (!ok) {
    btn.disabled = false;
    btn.textContent = 'Update definitions';
    const why = (data as unknown as { error?: string })?.error;
    if (why === 'changed_since') {
      const now = await api.fetchUpdateStatus();
      render(now.ok ? now.data : null);
      document.querySelector<HTMLElement>('#update-modal .modal')?.focus(); // the button is gone
      toast('Newer definitions were found since. This is what they change.', 'warning');
      return;
    }
    toast(why === 'check_first' ? 'Check for updates again first' : `The definitions were not updated${why ? `: ${why}` : ''}`, 'error');
    return;
  }
  toast('Definitions updated', 'success');
  onDefinitions(data);
  if (data.app.update_available) render(data); // the rest is still news
  else closeUpdateDialog();
}

/** False when it wasn't open. */
export function closeUpdateDialog(): boolean {
  const modal = document.getElementById('update-modal');
  if (!modal?.classList.contains('open')) return false;
  modalFocusFor(modal)?.close();
  modal.classList.remove('open');
  return true;
}

registerActions('click', {
  openUpdateDialog: () => { void openUpdateDialog(); },
  checkInUpdateDialog: el => { void checkInUpdateDialog(el as HTMLButtonElement); },
  updateDefinitions: el => { void updateDefinitions(el as HTMLButtonElement); },
  closeUpdateDialog: () => { closeUpdateDialog(); },
});
