// Run with `npm test` in web/.
// Settings → Integrations → API access: choosing what a token may do.
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { openPage, until } from './page.ts';

/** The stored tokens, and what changes are refused with. */
const server = { tokens: [] as any[], refuse: '' };
const page = openPage(r => {
  if (r.method === 'GET' && r.path === '/api/tokens') return { body: server.tokens };
  if (server.refuse) return { status: 400, body: { error: server.refuse } };
  if (r.method === 'POST') {
    const info = { id: 'new', name: r.body.name, prefix: 'yata_00000000…', created_at: 1, last_used_at: 0, access: r.body.access };
    server.tokens.push(info);
    return { body: { token: 'yata_0000', info } };
  }
  const token = server.tokens.find(t => r.path === `/api/tokens/${t.id}`);
  if (r.method === 'PATCH' && token) {
    token.access = r.body.access;
    return { body: { ok: true, access: token.access } };
  }
  if (r.method === 'DELETE' && token) {
    server.tokens = server.tokens.filter(t => t !== token);
    return { body: { ok: true } };
  }
  return undefined;
});
const tokens = await import('../src/components/tokensTab.ts');

const $ = <T extends HTMLElement>(sel: string) => page.document.querySelector<T>(sel)!;
const boxes = (within: string) => Object.fromEntries([...page.document.querySelectorAll<HTMLInputElement>(`${within} input`)].map(i => [i.value, i.checked]));
const tick = (within: string, ...want: string[]) => page.document.querySelectorAll<HTMLInputElement>(`${within} input`).forEach(i => { i.checked = want.includes(i.value); });
const row = (id: string) => `[data-token-id="${id}"]`;
const click = (el: Element | null) => { assert.ok(el, 'the button is there'); el!.dispatchEvent(new MouseEvent('click', { bubbles: true })); };
const writes = () => page.sent.filter(r => r.method !== 'GET').map(r => [r.method, r.path, r.body]);
const save = async (id: string) => {
  const btn = $<HTMLButtonElement>(`${row(id)} .token-row-access button`);
  await tokens.saveApiTokenAccess(id, btn);
  return btn;
};

beforeEach(async () => {
  server.tokens = [
    { id: 'a', name: 'Widget', prefix: 'yata_aaaaaaaa…', created_at: 1, last_used_at: 0, access: ['summary', 'history'] },
    { id: "b'\"<", name: 'Script', prefix: 'yata_bbbbbbbb…', created_at: 1, last_used_at: 0, access: ['logins'] },
  ];
  server.refuse = '';
  page.sent.length = 0;
  await tokens.loadApiTokens();
});

test('a new token reads by default, and records logins only if asked to', async () => {
  assert.deepEqual(boxes('#s-token-access'), { summary: true, highlights: true, history: true, standing: true, logins: false });
  $<HTMLInputElement>('#s-token-name').value = 'Logins';
  tick('#s-token-access', 'logins');
  await tokens.createApiToken();
  assert.deepEqual(writes(), [['POST', '/api/tokens', { name: 'Logins', access: ['logins'] }]]);
  assert.match($('#s-token-list').textContent!, /Logins/);
  // The list redrawing leaves the next token's ticks alone.
  assert.deepEqual(boxes('#s-token-access'), { summary: false, highlights: false, history: false, standing: false, logins: true });
  tick('#s-token-access');
  $<HTMLInputElement>('#s-token-name').value = 'Nothing';
  await tokens.createApiToken();
  assert.equal(writes().length, 1, 'a token that may do nothing is not sent');
  assert.equal($<HTMLInputElement>('#s-token-name').value, 'Nothing');
});

test("the new token's box closes with its button", async () => {
  $<HTMLInputElement>('#s-token-name').value = 'Widget 2';
  await tokens.createApiToken();
  assert.match($('#s-token-new').textContent!, /yata_0000/);
  click($('#s-token-new [aria-label="Dismiss"]'));
  assert.equal($('#s-token-new').style.display, 'none');
  assert.equal($('#s-token-new').textContent, '');
});

test('each token says what it can use', () => {
  assert.equal($(`${row('a')} .token-row-access`).textContent, 'Can use: Summary, History');
  assert.equal(page.document.querySelectorAll('.token-row')[1].querySelector('.token-row-access')!.textContent, 'Can use: Record logins');
});

test("a token's access can be changed, or left", async () => {
  tokens.editApiTokenAccess('a');
  assert.deepEqual(boxes(row('a')), { summary: true, highlights: false, history: true, standing: false, logins: false });
  assert.equal(page.document.activeElement, $(`${row('a')} input`));
  tick(row('a'), 'logins');
  tokens.editApiTokenAccess('a');
  assert.deepEqual(boxes(row('a')), {}, 'closed unsaved');
  assert.deepEqual(writes(), []);
  assert.equal(page.document.activeElement, $(`${row('a')} [data-token-edit]`));

  tokens.editApiTokenAccess('a');
  assert.deepEqual(boxes(row('a')), { summary: true, highlights: false, history: true, standing: false, logins: false });
  tick(row('a'), 'history', 'logins');
  await save('a');
  assert.deepEqual(writes(), [['PATCH', '/api/tokens/a', { access: ['history', 'logins'] }]]);
  assert.equal($(`${row('a')} .token-row-access`).textContent, 'Can use: History, Record logins');
  assert.equal(page.document.activeElement, $(`${row('a')} [data-token-edit]`));
});

test('a refused change keeps the ticks to try again', async () => {
  tokens.editApiTokenAccess('a');
  tick(row('a'));
  await save('a');
  assert.deepEqual(writes(), [], 'nothing ticked is not sent');
  tick(row('a'), 'logins');
  server.refuse = 'store_error';
  const btn = await save('a');
  assert.equal(btn.disabled, false);
  assert.deepEqual(boxes(row('a')), { summary: false, highlights: false, history: false, standing: false, logins: true });
  server.refuse = '';
  await save('a');
  await until(() => /Can use: Record logins/.test($(row('a')).textContent!), 'the saved access');
});

test("a token's own buttons reach it whatever its ID", async () => {
  const odd = "b'\"<";
  const second = () => page.document.querySelectorAll<HTMLElement>('.token-row')[1];
  assert.equal(second().dataset.tokenId, odd);
  click(second().querySelector('[data-token-edit]'));
  assert.equal(second().querySelectorAll('input').length, 5);
  tick(`.token-row:nth-child(2)`, 'summary');
  click(second().querySelector('.token-row-access button'));
  await until(() => writes().length > 0, 'the saved access');
  assert.deepEqual(writes(), [['PATCH', `/api/tokens/${odd}`, { access: ['summary'] }]]);

  const ask = globalThis.confirm;
  globalThis.confirm = () => true;
  try {
    await until(() => !second().querySelector('input'), 'the saved row');
    click(second().querySelector('.btn-danger'));
    await until(() => writes().length > 1, 'the revoke');
  } finally {
    globalThis.confirm = ask;
  }
  assert.deepEqual(writes()[1], ['DELETE', `/api/tokens/${odd}`, undefined]);
});
