// Run with `npm test` in web/.
// Settings → Account: login protection and two-factor, clicked as a user would
// (the actions are in utils/actions.ts, registered by accountSettings.ts).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { openPage, until } from './page.ts';

const server = { configured: false, totp: false };
const page = openPage(r => {
  if (r.path === '/api/auth/status') return { body: { configured: server.configured, username: 'alice', totp_enabled: server.totp, recovery_codes_left: 1, min_password_len: 12 } };
  if (r.path === '/api/auth/setup') { server.configured = true; return { body: { ok: true } }; }
  if (r.path === '/api/auth/totp/recovery') {
    return r.body.code === '123456'
      ? { body: { ok: true, recovery_codes: ['AAAAA-AAAAA'] } }
      : { status: 401, body: { error: 'totp_invalid' } };
  }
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
  $('#auth-nudge').style.display = 'flex';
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
  assert.equal($('#auth-nudge').style.display, 'none', 'no banner saying it is off');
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

// Recovery codes have letters, which a phone's number pad can't type.
test('a field that takes a recovery code never asks for a number pad', async () => {
  Object.assign(server, { configured: true, totp: true });
  try {
    await account.renderAccountSection();
    const fields = [...page.document.querySelectorAll<HTMLInputElement>('input[autocomplete="one-time-code"]')];
    assert.deepEqual(fields.map(f => f.id).sort(), ['login-code', 's-2fa-code', 's-2fa-regencode', 's-acct-disablecode', 's-export-code']);
    for (const f of fields) {
      assert.equal(f.getAttribute('inputmode'), null, f.id);
      assert.ok(f.maxLength >= 'K4M9P-2XQ7B'.length, `${f.id} has room for a recovery code`);
    }
  } finally {
    server.totp = false;
  }
});

test('new recovery codes need a code as well as the password', async () => {
  Object.assign(server, { configured: true, totp: true });
  await account.renderAccountSection();
  const asked = () => page.sent.filter(r => r.path === '/api/auth/totp/recovery').map(r => r.body);
  const generate = () => click('[data-click="twoFactorRegenerate"]');
  const error = () => $('#s-2fa-error').textContent!;
  const ask = globalThis.confirm;
  globalThis.confirm = () => true;
  try {
    click('[data-id="s-2fa-regen"]');
    type('s-2fa-pw', 'correct horse battery staple');
    generate();
    assert.match(error(), /current code/);
    assert.deepEqual(asked(), [], 'not sent without a code');

    type('s-2fa-regencode', '000000');
    generate();
    await until(() => /code is not valid/.test(error()), 'the refusal');

    type('s-2fa-regencode', '123456');
    generate();
    await until(() => /AAAAA-AAAAA/.test($('#s-2fa-section').textContent!), 'the new codes');
    assert.deepEqual(asked()[1], { password: 'correct horse battery staple', code: '123456' });
  } finally {
    globalThis.confirm = ask;
    server.totp = false;
  }
});
