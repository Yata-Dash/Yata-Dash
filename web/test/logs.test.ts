// Run with `npm test` in web/.
// Settings → Logs: the level chips filter what is shown.
import { after, test } from 'node:test';
import assert from 'node:assert/strict';
import { openPage, until } from './page.ts';

const page = openPage(r => (r.path.startsWith('/api/logs') ? { body: { entries: [
  { time: 1797156000000, level: 'info', msg: 'alice fetched' },
  { time: 1797156001000, level: 'warn', msg: 'bob slow' },
] } } : undefined));
const logs = await import('../src/components/logs.ts');
after(() => logs.stopLogsAuto());

test('a level chip shows or hides that level', async () => {
  logs.startLogsAuto();
  const text = () => page.document.getElementById('s-log-view')?.textContent ?? '';
  await until(() => /bob slow/.test(text()), 'the entries');
  const chip = () => page.document.querySelector<HTMLElement>('[data-click="toggleLogLevel"][data-id="warn"]')!;
  const was = chip().classList.contains('selected');
  chip().dispatchEvent(new MouseEvent('click', { bubbles: true }));
  assert.equal(chip().classList.contains('selected'), !was);
  assert.equal(/bob slow/.test(text()), !was);
  chip().dispatchEvent(new MouseEvent('click', { bubbles: true }));
  assert.equal(chip().classList.contains('selected'), was);
});
