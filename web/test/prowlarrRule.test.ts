// Run with `npm test` in web/.
// An alert rule on Prowlarr says so when Prowlarr isn't connected.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { openPage } from './page.ts';

const rule = (field: string) => ({
  id: field, name: field, enabled: true, tracker_ids: [], tracker_mode: 'include', match: 'all',
  conditions: [{ field, op: 'gte', value: '6' }], destinations: [], cooldown_minutes: 0,
});

test('the note shows only for a rule on Prowlarr without a connection', async () => {
  openPage(() => ({ body: {
    destinations: [], rules: [rule('prowlarr_failing_hours'), rule('ratio')],
    digest: { enabled: false, weekday: 0, hour: 0, destinations: [] },
  } }));
  const { setAppSettings } = await import('../src/state.ts');
  const tab = await import('../src/components/alertsTab.ts');
  const noted = async (url: string, ri: number) => {
    setAppSettings({ prowlarr_url: url } as never);
    await tab.loadAlerts({ toast: () => {} });
    document.querySelector<HTMLElement>(`[data-action="edit-rule"][data-rule="${ri}"]`)!.click();
    return /isn’t connected/.test(document.getElementById('settings-tab-alerts')!.textContent!);
  };
  assert.equal(await noted('', 0), true);
  assert.equal(await noted('', 1), false, 'a rule on something else');
  assert.equal(await noted('http://prowlarr.example', 0), false, 'connected');
});
