// Run with `npm test` in web/.
// Settings → Account: login protection and two-factor, clicked as a user would
// (the actions are in utils/actions.ts, registered by accountSettings.ts).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { openPage, until } from './page.ts';

const server = { configured: false };
const page = openPage(r => {
  if (r.path === '/api/auth/status') return { body: { configured: server.configured, username: 'alice', totp_enabled: false, min_password_len: 12 } };
  if (r.path === '/api/auth/setup') { server.configured = true; return { body: { ok: true } }; }
  return undefined;
});
const account = await import('../src/components/accountSettings.ts');

const $ = <T extends HTMLElement = HTMLElement>(sel: string) => page.document.querySelector<T>(sel)!;
const click = (sel: string) => {
  const el = page.document.querySelector(sel);
  assert.ok(el, `${sel} is there`);
  el!.dispatchEvent(new MouseEvent('click', { bubbles: true }));
};
const type = (id: string, value: string) => {
  const el = $<HTMLInputElement>(`#${id}`);
  el.value = value;
  el.dispatchEvent(new Event('input', { bubbles: true }));
};

test('login protection is enabled from the form, with a strength meter as the password is typed', async () => {
  server.configured = false;
  await account.renderAccountSection();
  assert.equal($('#s-acct-password-meter').textContent!.trim(), '');
  type('s-acct-username', 'alice');
  type('s-acct-password', 'correct horse battery staple');
  assert.notEqual($('#s-acct-password-meter').textContent!.trim(), '', 'the meter rates the password');
  type('s-acct-password2', 'correct horse battery staple');
  click('[data-click="accountSetup"]');
  await until(() => page.sent.some(r => r.path === '/api/auth/setup'), 'the setup request');
  assert.deepEqual(page.sent.find(r => r.path === '/api/auth/setup')!.body, { username: 'alice', password: 'correct horse battery staple' });
  await until(() => page.document.querySelector('[data-click="accountChangePassword"]') !== null, 'the signed-in section');
});

test('a confirmation panel opens and closes with its buttons, and closing clears it', async () => {
  server.configured = true;
  await account.renderAccountSection();
  const panel = () => $('#s-acct-disable');
  assert.equal(panel().hidden, true);
  click('.acct-danger-btn[data-id="s-acct-disable"]');
  assert.equal(panel().hidden, false);
  $<HTMLInputElement>('#s-acct-disablepw').value = 'typed';
  click('#s-acct-disable [data-click="toggleAcctPanel"]');
  assert.equal(panel().hidden, true);
  assert.equal($<HTMLInputElement>('#s-acct-disablepw').value, '');
  // Opening one closes the others.
  click('[data-id="s-2fa-setup"]');
  click('.acct-danger-btn[data-id="s-acct-disable"]');
  assert.equal($('#s-2fa-setup').hidden, true);
  assert.equal(panel().hidden, false);
});
