// components/accountSettings.ts — Settings → General: login protection (an
// account and its password) and two-factor authentication.
import * as api from '../api';
import { esc } from '../utils/format';
import { idOf, registerActions } from '../utils/actions';
import { toast } from './toast';
import { appSettings } from '../state';

// ── Account / login protection (Settings → General) ──────────────────────────

function acctVal(id: string): string {
  return (document.getElementById(id) as HTMLInputElement | null)?.value ?? '';
}

function acctError(msg: string) {
  const el = document.getElementById('s-acct-error');
  if (el) { el.textContent = msg; el.style.display = msg ? 'block' : 'none'; }
}

/** Minimum password length. The server is authoritative and reports it in
 *  /api/auth/status; this is the fallback before that response arrives. */
let _minPwLen = 12;

/** Length-only strength read-out. Composition rules ("must contain a symbol")
 *  push people towards short predictable passwords that tick every box, so the
 *  meter rewards the one thing that actually helps: more characters. */
export function passwordStrength(pw: string): { label: string; color: string; pct: number } {
  const n = pw.length;
  if (n === 0) return { label: '', color: 'text3', pct: 0 };
  // The too-short range is compressed into the bottom third so the bar only
  // ever grows: filling it further as you approach the floor, then further
  // again once past it. Scaling it across the full width made an invalid
  // password look stronger than a valid one.
  if (n < _minPwLen) {
    const missing = _minPwLen - n;
    return {
      label: `Too short — ${missing} more character${missing === 1 ? '' : 's'}`,
      color: 'red',
      pct: Math.round((n / _minPwLen) * 33),
    };
  }
  if (n < 16) return { label: 'Acceptable', color: 'amber', pct: 55 };
  if (n < 20) return { label: 'Good',       color: 'green', pct: 78 };
  return { label: 'Excellent — a passphrase like this is very hard to crack', color: 'green', pct: 100 };
}

/** Live meter under a new-password field. Wired via oninput. */
export function acctPwMeter(inputId: string, meterId: string): void {
  const pw = (document.getElementById(inputId) as HTMLInputElement | null)?.value ?? '';
  const box = document.getElementById(meterId);
  if (!box) return;
  const s = passwordStrength(pw);
  box.innerHTML = pw
    ? `<div class="pw-meter-track"><div class="pw-meter-fill" style="width:${s.pct}%;background:var(--${s.color})"></div></div>
       <div class="pw-meter-label" style="color:var(--${s.color})">${esc(s.label)}</div>`
    : '';
}

function pwField(id: string, placeholder: string): string {
  return `<input class="form-input" type="password" id="${id}" placeholder="${esc(placeholder)}"
            autocomplete="new-password" data-input="acctPwMeter"/>
          <div class="pw-meter" id="${id}-meter"></div>`;
}

/** Render the Account section based on whether login protection is configured. */
export async function renderAccountSection(): Promise<void> {
  const box = document.getElementById('s-account-section');
  if (!box) return;
  const { ok, data } = await api.fetchAuthStatus();
  if (!ok) {
    box.innerHTML = `<div style="font-size:12px;color:var(--text3)">Could not load account status.</div>`;
    return;
  }
  if (data.min_password_len) _minPwLen = data.min_password_len;
  const errBox = `<div id="s-acct-error" class="login-error" style="display:none;margin-top:10px"></div>`;

  if (!data.configured) {
    box.innerHTML = `
      <div style="font-size:12px;color:var(--text3);margin-bottom:12px">Protect this instance with a username and password. Recommended if Yata is reachable beyond <code>localhost</code> (an open port). Once enabled, signing in is required.</div>
      <div style="display:flex;flex-direction:column;gap:8px;max-width:320px">
        <input class="form-input" type="text" id="s-acct-username" placeholder="Username" autocomplete="username"/>
        ${pwField('s-acct-password', `Password (min ${_minPwLen} characters)`)}
        <input class="form-input" type="password" id="s-acct-password2" placeholder="Confirm password" autocomplete="new-password"/>
      </div>
      ${errBox}
      <button type="button" class="btn btn-primary btn-sm" style="margin-top:12px" data-click="accountSetup">Enable login protection</button>
      <label style="display:flex;align-items:center;gap:8px;cursor:pointer;font-size:12px;color:var(--text3);margin-top:16px">
        <input type="checkbox" id="s-login-warn" ${appSettings.hide_login_warning ? '' : 'checked'} data-change="setLoginWarnVisible" style="accent-color:var(--accent)"/>
        Warn me on the dashboard while login protection is off
      </label>`;
    return;
  }

  // Grandfathered account: the password predates the current floor. A nudge,
  // never a forced reset — locking someone out of their own dashboard over a
  // policy change would be worse than the password.
  const weakNote = data.password_weak
    ? `<div class="acct-nudge">
         <i class="fas fa-triangle-exclamation" style="color:var(--amber)"></i>
         <div>Your password is shorter than the current ${_minPwLen}-character minimum. It still works, but a longer one is worth the minute it takes — especially as Yata holds your tracker API keys.</div>
       </div>`
    : '';

  box.innerHTML = `
    <div style="font-size:12px;color:var(--text);margin-bottom:4px"><i class="fas fa-lock" style="margin-right:6px;color:var(--green)"></i>Login protection is <strong>on</strong> — signed in as <strong>${esc(data.username ?? '')}</strong>.</div>
    ${weakNote}
    <div style="font-size:13px;font-weight:600;color:var(--text);margin:14px 0 8px">Change password</div>
    <div style="display:flex;flex-direction:column;gap:8px;max-width:320px">
      <input class="form-input" type="password" id="s-acct-curpw" placeholder="Current password" autocomplete="current-password"/>
      ${pwField('s-acct-newpw', `New password (min ${_minPwLen} characters)`)}
      <input class="form-input" type="password" id="s-acct-newpw2" placeholder="Confirm new password" autocomplete="new-password"/>
    </div>
    ${errBox}
    <div style="display:flex;gap:8px;margin-top:12px;flex-wrap:wrap">
      <button type="button" class="btn btn-primary btn-sm" data-click="accountChangePassword">Change password</button>
      <button type="button" class="btn btn-ghost btn-sm" data-click="doLogout">Log out</button>
    </div>

    <div style="font-size:13px;font-weight:600;color:var(--text);margin:20px 0 6px">Two-factor authentication</div>
    <div id="s-2fa-section"></div>

    <div class="acct-danger-row">
      <button type="button" class="btn btn-ghost btn-sm acct-danger-btn" data-click="toggleAcctPanel" data-id="s-acct-disable">Disable login protection</button>
      <span class="form-hint">Removes the account and turns login off.</span>
    </div>
    <div class="acct-panel" id="s-acct-disable" hidden>
      <input class="form-input" type="password" id="s-acct-disablepw" placeholder="Current password" autocomplete="current-password" style="max-width:220px"/>
      ${data.totp_enabled ? codeField('s-acct-disablecode') : ''}
      <button type="button" class="btn btn-danger btn-sm" data-click="accountDisable">Confirm &mdash; turn login off</button>
      <button type="button" class="btn btn-ghost btn-sm" data-click="toggleAcctPanel" data-id="s-acct-disable">Cancel</button>
    </div>`;

  render2FASection(data.totp_enabled === true, data.recovery_codes_left);
}

// ── Two-factor authentication (Settings → General → Account) ─────────────────

/** A second-factor field. It takes a recovery code too, which has letters, so
 *  it must not ask a phone for its number pad. */
const codeField = (id: string): string =>
  `<input class="form-input" type="text" id="${id}" placeholder="2FA or recovery code" autocomplete="one-time-code" maxlength="16" autocapitalize="off" autocorrect="off" spellcheck="false" style="max-width:180px"/>`;

/** Renders the 2FA block in one of its three states: off, mid-enrolment, on. */
function render2FASection(enabled: boolean, codesLeft?: number): void {
  const box = document.getElementById('s-2fa-section');
  if (!box) return;

  if (!enabled) {
    box.innerHTML = `
      <div style="font-size:12px;color:var(--text3);margin-bottom:10px">A code from your phone on top of your password. Worth turning on if Yata is reachable from outside your network — a password alone is one leak away from someone else's hands. Works with any authenticator app.</div>
      <button type="button" class="btn btn-primary btn-sm" data-click="toggleAcctPanel" data-id="s-2fa-setup">Set up two-factor</button>
      <div class="acct-panel" id="s-2fa-setup" hidden>
        <input class="form-input" type="password" id="s-2fa-pw" placeholder="Current password" autocomplete="current-password" style="max-width:220px"/>
        <button type="button" class="btn btn-primary btn-sm" data-click="twoFactorStart">Continue</button>
        <button type="button" class="btn btn-ghost btn-sm" data-click="toggleAcctPanel" data-id="s-2fa-setup">Cancel</button>
      </div>
      <div id="s-2fa-error" class="login-error" style="display:none;margin-top:10px"></div>
      <div id="s-2fa-enrol"></div>`;
    return;
  }

  const low = (codesLeft ?? 0) <= 2;
  box.innerHTML = `
    <div style="font-size:12px;color:var(--text);margin-bottom:6px"><i class="fas fa-shield-halved" style="margin-right:6px;color:var(--green)"></i>Two-factor authentication is <strong>on</strong>.</div>
    <div style="font-size:11px;color:var(--${low ? 'amber' : 'text3'});margin-bottom:10px">
      ${codesLeft ?? 0} recovery code${codesLeft === 1 ? '' : 's'} remaining${low ? ' — generate a new set before you run out, or losing your phone locks you out.' : '.'}
    </div>
    <div class="acct-danger-row">
      <button type="button" class="btn btn-ghost btn-sm" data-click="toggleAcctPanel" data-id="s-2fa-regen">New recovery codes</button>
      <button type="button" class="btn btn-ghost btn-sm acct-danger-btn" data-click="toggleAcctPanel" data-id="s-2fa-off">Turn two-factor off</button>
    </div>
    <div class="acct-panel" id="s-2fa-regen" hidden>
      <input class="form-input" type="password" id="s-2fa-pw" placeholder="Current password" autocomplete="current-password" style="max-width:200px"/>
      ${codeField('s-2fa-regencode')}
      <button type="button" class="btn btn-primary btn-sm" data-click="twoFactorRegenerate">Generate new codes</button>
      <button type="button" class="btn btn-ghost btn-sm" data-click="toggleAcctPanel" data-id="s-2fa-regen">Cancel</button>
    </div>
    <div class="acct-panel" id="s-2fa-off" hidden>
      <input class="form-input" type="password" id="s-2fa-offpw" placeholder="Current password" autocomplete="current-password" style="max-width:180px"/>
      ${codeField('s-2fa-code')}
      <button type="button" class="btn btn-danger btn-sm" data-click="twoFactorDisable">Confirm &mdash; turn off</button>
      <button type="button" class="btn btn-ghost btn-sm" data-click="toggleAcctPanel" data-id="s-2fa-off">Cancel</button>
    </div>
    <div id="s-2fa-error" class="login-error" style="display:none;margin-top:10px"></div>
    <div id="s-2fa-enrol"></div>`;
}

/** Show or hide one of the Account section's confirm panels.
 *
 *  A password box sitting on screen for an action nobody is taking is both
 *  noise and an invitation to type a password into the wrong one — there were
 *  three of them, for three different actions, all visible at once. The field
 *  now appears when the action is asked for, and closing clears it so a typed
 *  password does not linger. Opening one closes the others. */
export function toggleAcctPanel(id: string): void {
  const panel = document.getElementById(id);
  if (!panel) return;
  const opening = panel.hidden;
  for (const other of document.querySelectorAll<HTMLElement>('#s-account-section .acct-panel')) {
    if (other !== panel) { other.hidden = true; clearPanelInputs(other); }
  }
  panel.hidden = !opening;
  if (opening) panel.querySelector<HTMLInputElement>('input')?.focus();
  else clearPanelInputs(panel);
}

function clearPanelInputs(panel: HTMLElement): void {
  for (const input of panel.querySelectorAll<HTMLInputElement>('input')) input.value = '';
}

function twoFactorError(msg: string) {
  const el = document.getElementById('s-2fa-error');
  if (el) { el.textContent = msg; el.style.display = msg ? 'block' : 'none'; }
}

/** Step one: get a secret + QR, and show them until a code proves it works. */
export async function twoFactorStart(): Promise<void> {
  twoFactorError('');
  const pw = acctVal('s-2fa-pw');
  if (!pw) { twoFactorError('Enter your current password to continue.'); return; }
  const { ok, data, status } = await api.authTOTPStart(pw);
  if (!ok) {
    if (status === 409) { // turned on in another tab: show that
      await renderAccountSection();
      twoFactorError('Two-factor authentication was already turned on, in another tab or window.');
      return;
    }
    twoFactorError(status === 401 ? 'That password is not correct.' : 'Could not start two-factor setup.');
    return;
  }
  const panel = document.getElementById('s-2fa-enrol');
  if (!panel) return;
  panel.innerHTML = `
    <div class="totp-enrol">
      <div class="totp-enrol-steps">
        <div style="font-weight:600;color:var(--text);margin-bottom:8px">1. Scan this with your authenticator app</div>
        <div style="font-size:11px;color:var(--text3);margin-bottom:10px">Google Authenticator, Microsoft Authenticator, Aegis, 1Password — any of them.</div>
        <div style="font-weight:600;color:var(--text);margin:14px 0 6px">Can't scan it?</div>
        <div style="font-size:11px;color:var(--text3);margin-bottom:6px">Add an account manually and type this key in:</div>
        <code class="totp-secret" id="s-2fa-secret">${esc(data.secret)}</code>
        <button type="button" class="btn btn-ghost btn-sm" style="margin-top:6px" data-click="copyTOTPSecret">Copy key</button>
        <div style="font-weight:600;color:var(--text);margin:16px 0 6px">2. Enter the code it shows</div>
        <div style="display:flex;gap:8px;align-items:center;flex-wrap:wrap">
          <input class="form-input" type="text" id="s-2fa-verify" placeholder="6-digit code" inputmode="numeric"
                 autocomplete="one-time-code" maxlength="6" style="max-width:140px"/>
          <button type="button" class="btn btn-primary btn-sm" data-click="twoFactorEnable">Verify &amp; turn on</button>
        </div>
        <div style="font-size:11px;color:var(--text3);margin-top:8px">Nothing changes until this code checks out — so a mistyped key can't lock you out.</div>
      </div>
      <div class="totp-qr">${data.qr_svg || '<div style="font-size:11px;color:var(--text3)">QR unavailable — use the key on the left.</div>'}</div>
    </div>`;
  _pendingSecret = data.secret_compact;
  (document.getElementById('s-2fa-verify') as HTMLInputElement | null)?.focus();
}

/** The secret being enrolled, held here rather than passed through an inline
 *  handler — attribute escaping happens before the JS parser sees the value,
 *  so a string in an onclick can never be made safe by escaping alone. */
let _pendingSecret = '';

export async function copyTOTPSecret(): Promise<void> {
  try {
    await navigator.clipboard.writeText(_pendingSecret);
    toast('Setup key copied', 'success');
  } catch {
    toast('Could not copy — select the key and copy it manually', 'error');
  }
}

/** Step two: verify a generated code, which switches 2FA on and issues the
 *  recovery codes. */
export async function twoFactorEnable(): Promise<void> {
  twoFactorError('');
  const code = acctVal('s-2fa-verify').trim();
  if (!code) { twoFactorError('Enter the code from your authenticator app.'); return; }
  const { ok, data } = await api.authTOTPEnable(code);
  if (!ok || !data.ok) {
    // Another tab got there first: redraw the section so it shows the real
    // state, then say what happened (the redraw clears the old message).
    if (data.error === 'totp_already_enabled' || data.error === 'totp_setup_changed') {
      await renderAccountSection();
      twoFactorError(data.error === 'totp_already_enabled'
        ? 'Two-factor authentication was already turned on, in another tab or window.'
        : 'Setup was restarted or cancelled in another tab, so this key no longer applies. Two-factor authentication is still off.');
      return;
    }
    twoFactorError(data.error === 'totp_invalid'
      ? 'That code did not match. Codes change every 30 seconds — try the one showing now.'
      : 'Could not enable two-factor authentication.');
    return;
  }
  toast('Two-factor authentication enabled', 'success');
  await renderAccountSection();
  showRecoveryCodes(data.recovery_codes ?? []);
}

/** Turn 2FA off — needs the password and a current second factor. */
export async function twoFactorDisable(): Promise<void> {
  twoFactorError('');
  const pw = acctVal('s-2fa-offpw');
  const code = acctVal('s-2fa-code').trim();
  if (!pw || !code) { twoFactorError('Enter your password and a current code.'); return; }
  if (!confirm('Turn off two-factor authentication?\n\nYour account will be protected by its password alone, and your recovery codes will stop working.')) return;
  const { ok, data, status } = await api.authTOTPDisable(pw, code);
  if (!ok || !data.ok) {
    twoFactorError(status === 401 && data.error === 'totp_invalid'
      ? 'That code is not valid.'
      : status === 401 ? 'That password is not correct.'
      : 'Could not turn off two-factor authentication.');
    return;
  }
  toast('Two-factor authentication turned off', 'success');
  await renderAccountSection();
}

/** Issue a fresh set of recovery codes, invalidating the old ones. Needs a
 *  code: each new one works as a second factor. */
export async function twoFactorRegenerate(): Promise<void> {
  twoFactorError('');
  const pw = acctVal('s-2fa-pw');
  const code = acctVal('s-2fa-regencode').trim();
  if (!pw || !code) { twoFactorError('Enter your password and a current code.'); return; }
  if (!confirm('Generate new recovery codes?\n\nYour existing codes will stop working immediately.')) return;
  const { ok, data, status } = await api.authTOTPRegenerateRecovery(pw, code);
  if (!ok || !data.ok) {
    twoFactorError(status === 401 && data.error === 'totp_invalid' ? 'That code is not valid.'
      : status === 401 ? 'That password is not correct.'
      : status === 429 ? 'Too many failed attempts. Try again later.'
      : 'Could not generate new recovery codes.');
    return;
  }
  await renderAccountSection();
  showRecoveryCodes(data.recovery_codes ?? []);
}

/** Show the codes once. Only their hashes are stored, so this is the single
 *  opportunity to save them — hence the deliberately obstructive panel. */
function showRecoveryCodes(codes: string[]): void {
  const panel = document.getElementById('s-2fa-enrol');
  if (!panel || !codes.length) return;
  panel.innerHTML = `
    <div class="recovery-codes">
      <div style="font-weight:600;color:var(--text);margin-bottom:4px"><i class="fas fa-key" style="margin-right:6px;color:var(--amber)"></i>Save your recovery codes</div>
      <div style="font-size:11px;color:var(--text3);margin-bottom:10px">Each works once, in place of a code from your app — this is how you get back in if you lose your phone. They are shown now and never again.</div>
      <div class="recovery-code-grid">${codes.map(c => `<code>${esc(c)}</code>`).join('')}</div>
      <div style="display:flex;gap:8px;margin-top:12px;flex-wrap:wrap">
        <button type="button" class="btn btn-ghost btn-sm" data-click="copyRecoveryCodes">Copy all</button>
        <button type="button" class="btn btn-ghost btn-sm" data-click="downloadRecoveryCodes">Download</button>
        <button type="button" class="btn btn-primary btn-sm" data-click="dismissRecoveryCodes">I've saved them</button>
      </div>
    </div>`;
  _recoveryCodes = codes;
}

let _recoveryCodes: string[] = [];

export async function copyRecoveryCodes(): Promise<void> {
  try {
    await navigator.clipboard.writeText(_recoveryCodes.join('\n'));
    toast('Recovery codes copied', 'success');
  } catch {
    toast('Could not copy — select the codes and copy them manually', 'error');
  }
}

export function downloadRecoveryCodes(): void {
  const body = [
    'Yata two-factor recovery codes',
    'Each code can be used once, in place of a code from your authenticator app.',
    '', ..._recoveryCodes, '',
  ].join('\n');
  const url = URL.createObjectURL(new Blob([body], { type: 'text/plain' }));
  const a = document.createElement('a');
  a.href = url;
  a.download = 'yata-recovery-codes.txt';
  a.click();
  URL.revokeObjectURL(url);
}

export function dismissRecoveryCodes(): void {
  _recoveryCodes = [];
  const panel = document.getElementById('s-2fa-enrol');
  if (panel) panel.innerHTML = '';
}

/** Create the first account (enable login protection). */
export async function accountSetup(): Promise<void> {
  acctError('');
  const username = acctVal('s-acct-username').trim();
  const pw = acctVal('s-acct-password');
  const pw2 = acctVal('s-acct-password2');
  if (!username) { acctError('Enter a username.'); return; }
  if (pw.length < _minPwLen) { acctError(`Password must be at least ${_minPwLen} characters.`); return; }
  if (pw !== pw2) { acctError('Passwords do not match.'); return; }
  const { ok, data } = await api.authSetup(username, pw);
  if (ok && data.ok) {
    toast('Login protection enabled', 'success');
    document.getElementById('auth-nudge')!.style.display = 'none'; // "Login protection is off"
    await renderAccountSection();
  } else {
    acctError(pwErrorText(data.error) ?? 'Could not enable login protection.');
  }
}

/** Maps the server's password-policy error codes to something readable. */
function pwErrorText(err?: string): string | null {
  if (err === 'password_too_short') return `Password must be at least ${_minPwLen} characters.`;
  // bcrypt ignores anything past 72 bytes, so a longer one is refused rather
  // than silently half-checked.
  if (err === 'password_too_long') return 'Password is too long — 72 characters maximum.';
  return null;
}

/** Change the account password. */
export async function accountChangePassword(): Promise<void> {
  acctError('');
  const cur = acctVal('s-acct-curpw');
  const nw = acctVal('s-acct-newpw');
  const nw2 = acctVal('s-acct-newpw2');
  if (nw.length < _minPwLen) { acctError(`New password must be at least ${_minPwLen} characters.`); return; }
  if (nw !== nw2) { acctError('New passwords do not match.'); return; }
  const { ok, data, status } = await api.authChangePassword(cur, nw);
  if (ok && data.ok) {
    toast('Password changed', 'success');
    await renderAccountSection();
  } else {
    acctError(pwErrorText(data.error) ?? (status === 401 ? 'Current password is incorrect.' : 'Could not change password.'));
  }
}

/** Disable login protection (remove the account). Needs a code when 2FA is on. */
export async function accountDisable(): Promise<void> {
  acctError('');
  const pw = acctVal('s-acct-disablepw');
  const needsCode = document.getElementById('s-acct-disablecode') !== null;
  const code = acctVal('s-acct-disablecode').trim();
  if (!pw) { acctError('Enter your current password to confirm.'); return; }
  if (needsCode && !code) { acctError('Enter your password and a current code.'); return; }
  const { ok, data, status } = await api.authDisable(pw, code || undefined);
  if (ok && data.ok) {
    toast('Login protection disabled', 'success');
    await renderAccountSection();
  } else {
    acctError(status === 401 && data.error === 'totp_invalid' ? 'That code is not valid.'
      : status === 401 ? 'Current password is incorrect.'
      : status === 429 ? 'Too many failed attempts. Try again later.'
      : 'Could not disable login protection.');
  }
}

// The actions this section's markup names (utils/actions.ts); logging out
// and the login warning's checkbox are main.ts's.
registerActions('click', {
  accountChangePassword: () => { void accountChangePassword(); },
  accountDisable: () => { void accountDisable(); },
  accountSetup: () => { void accountSetup(); },
  copyRecoveryCodes: () => { void copyRecoveryCodes(); },
  copyTOTPSecret: () => { void copyTOTPSecret(); },
  dismissRecoveryCodes: () => dismissRecoveryCodes(),
  downloadRecoveryCodes: () => downloadRecoveryCodes(),
  toggleAcctPanel: el => toggleAcctPanel(idOf(el)),
  twoFactorDisable: () => { void twoFactorDisable(); },
  twoFactorEnable: () => { void twoFactorEnable(); },
  twoFactorRegenerate: () => { void twoFactorRegenerate(); },
  twoFactorStart: () => { void twoFactorStart(); },
});
registerActions('input', {
  acctPwMeter: el => acctPwMeter(el.id, `${el.id}-meter`),
});
