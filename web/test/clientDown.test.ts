// Run with `npm test` in web/.
// The torrent client notice in Settings → Alerts: what a save sends.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { openPage } from './page.ts';

const stored = {
  destinations: [{ id: 'in-app', name: 'Notification centre', type: 'in_app', enabled: true }, { id: 'hook', name: 'Hook', type: 'discord', enabled: true }],
  rules: [], digest: { enabled: false, weekday: 0, hour: 0, destinations: [] }, // happy-dom misreads a later hour
  client_down: { enabled: true, destinations: ['in-app'], down: ['deluge'] },
};

test('a save sends only what changed of the client notice', async () => {
  const { sent } = openPage(() => ({ body: stored }));
  const tab = await import('../src/components/alertsTab.ts');
  await tab.loadAlerts({ toast: () => {} });
  const box = () => document.getElementById('client-down-enabled') as HTMLInputElement;
  const picker = () => document.querySelector('.ms[data-kind="client-dest"]')!;
  assert.equal(box().checked, true);
  assert.match(picker().querySelector('.ms-chips')!.textContent!, /^Notification centre/);
  assert.equal(picker().querySelectorAll('.ms-option').length, 2, 'the notification centre can be picked, unlike for the digest');

  const saved = async () => {
    sent.length = 0;
    await tab.saveAlerts();
    return sent.find(r => r.method === 'PATCH')?.body;
  };
  assert.deepEqual(await saved(), {});
  box().checked = false;
  assert.deepEqual(await saved(), { client_down: { enabled: false } });
  assert.deepEqual(await saved(), {}, 'saved already');
  picker().querySelector<HTMLElement>('.ms-option[data-id="hook"]')!.click();
  assert.deepEqual(await saved(), { client_down: { destinations: ['in-app', 'hook'] } });
});
