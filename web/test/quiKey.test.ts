// Run with `npm test` in web/.
// A qui key qui refuses says why: 401 is a key qui doesn't know, 403 one
// without a permission the route needs. Both used to read as "could not reach".
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { openPage } from './page.ts';
import type { AppSettings } from '../src/types.ts';

const settings = { qui_url: 'http://192.0.2.1:7476', qui_api_key: 'sekrit' } as AppSettings;

// Yata's backend passes qui's refusal on as a 502 with qui's status in the error.
for (const [code, says] of [['http_401', /didn't accept this API key/], ['http_403', /Instances and Torrents at read/]] as const) {
  test(`the instance list says what a ${code} from qui means`, async () => {
    openPage(r => r.path === '/api/qui/instances' ? { status: 502, body: { error: code } } : undefined);
    const { renderQUIInstanceChecklist } = await import('../src/components/qui.ts');
    const res = await renderQUIInstanceChecklist(settings);
    assert.equal(res.ok, false);
    assert.match(document.getElementById('s-qui-instance-list')!.textContent!, says);
  });
}

test("the qui bar names a refused key instead of qui's status code", async () => {
  openPage();
  const { buildQuiBarHTML, updateQuiBar } = await import('../src/components/qui.ts');
  document.body.insertAdjacentHTML('beforeend', buildQuiBarHTML(7, 'Alice'));
  const bar = document.querySelector('.qui-inst-bar[data-inst-id="7"]')!;
  const label = () => bar.querySelector('.qi-conn-label')!.textContent;
  updateQuiBar(bar, { error: 'http_403' });
  assert.equal(label(), 'API key lacks a permission');
  updateQuiBar(bar, { error: 'http_401' });
  assert.equal(label(), 'API key not accepted');
  updateQuiBar(bar, { error: 'connection_error' });
  assert.equal(label(), 'Not reachable');
});

test('the key hint names the permissions qui keys need', () => {
  openPage();
  const hint = document.getElementById('s-qui-key')!.parentElement!.querySelector('.form-hint')!.textContent!;
  assert.match(hint, /Settings → API keys/);
  assert.match(hint, /Instances and Torrents at read/);
});
