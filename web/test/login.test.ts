// Run with `npm test` in web/.
// The sign-in form's second step: a full authenticator code signs in by itself.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { openPage, until } from './page.ts';

const server = { authenticated: false };
let answer = () => {};
const page = openPage(async r => {
  if (r.path === '/api/auth/status') return { body: { configured: true, authenticated: server.authenticated, username: 'alice', min_password_len: 12 } };
  if (r.path === '/api/auth/login') {
    if (!r.body.code) return { status: 401, body: { error: 'totp_required' } };
    await new Promise<void>(go => { answer = go; });
    if (r.body.code !== '123456') return { status: 401, body: { error: 'totp_invalid' } };
    server.authenticated = true;
    return { body: { ok: true } };
  }
  if (!server.authenticated) return { status: 401 };
  if (r.path === '/api/settings') return { body: { torrent_clients: [] } };
  if (r.path === '/api/trackers') return { body: [] };
  return { body: {} };
});
// The page's timers would keep this process alive after the tests.
const realSetInterval = globalThis.setInterval;
globalThis.setInterval = ((fn: () => void, ms?: number) => realSetInterval(fn, ms).unref()) as unknown as typeof setInterval;
await import('../src/main.ts');
page.document.dispatchEvent(new Event('DOMContentLoaded', { bubbles: true }));

const el = <T extends HTMLElement = HTMLInputElement>(id: string) => page.document.getElementById(id) as unknown as T;
const enter = (value: string) => { el('login-code').value = value; el('login-code').dispatchEvent(new Event('input', { bubbles: true })); };
const codes = () => page.sent.filter(r => r.path === '/api/auth/login' && r.body.code).map(r => r.body.code);
const idle = () => until(() => !el<HTMLButtonElement>('login-submit').disabled, 'the answer');

test('an authenticator code signs in once all six digits are in; a recovery code waits for the button', async () => {
  await until(() => el('login-overlay').style.display === 'flex', 'the sign-in form');
  enter('123456'); // filled in before it was asked for
  assert.equal(page.sent.some(r => r.path === '/api/auth/login'), false);
  enter('');
  el('login-username').value = 'alice';
  el('login-password').value = 'correct horse battery staple';
  el('login-submit').click();
  await until(() => el('login-2fa-group').style.display !== 'none', 'the code field');

  for (const partial of ['1', '12345', '1234567', '12345-', 'K4M9P-2XQ7B', '48291-30576', '48291 3', '4829130576']) enter(partial);
  assert.deepEqual(codes(), []);

  enter('000000');
  enter('000000'); // the answer to the first is still on its way
  assert.deepEqual(codes(), ['000000']);
  answer();
  await until(() => /not valid/.test(el('login-error').textContent!), 'the refusal');
  assert.equal(el('login-code').value, '', 'ready for the next one');

  // A recovery code typed without its dash: its first six digits are sent, and
  // the refusal leaves the rest alone.
  await idle();
  enter('482913');
  enter('4829130');
  answer();
  await idle();
  assert.equal(el('login-code').value, '4829130');
  enter('4829130576');
  assert.deepEqual(codes(), ['000000', '482913']);

  enter('123 456');
  assert.deepEqual(codes(), ['000000', '482913', '123456']);
  answer();
  await until(() => el('login-overlay').style.display === 'none', 'the page behind it');
});
