// Run with `npm test` in web/.
//
// Keyboard and screen-reader reach: anything clickable is a control (a
// button, link or input), every on/off switch is a <button role="switch">
// that announces its state, and that state is set in one place. The markup
// is scanned as text: there is no DOM here, and the point is to catch a
// clickable <div> before it ships.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { flipSwitch, keepFocus, setSwitch } from '../src/utils/controls.ts';

const web = fileURLToPath(new URL('..', import.meta.url));
const sources: { file: string; text: string }[] = [
  { file: 'templates/index.html', text: readFileSync(join(web, '..', 'templates', 'index.html'), 'utf8') },
  ...readdirSync(join(web, 'src'), { recursive: true })
    .map(String)
    .filter(f => f.endsWith('.ts'))
    .map(f => ({ file: `web/src/${f.replace(/\\/g, '/')}`, text: readFileSync(join(web, 'src', f), 'utf8') })),
];

/** Every start tag, attributes included, across lines; quoted values and
 *  ${…} substitutions may hold a '>'. */
function* tags(text: string): Generator<{ name: string; attrs: string; line: number }> {
  const re = /<([a-zA-Z][a-zA-Z0-9]*)\b((?:[^<>"'`$]|"[^"]*"|'[^']*'|`[^`]*`|\$\{[^}]*\}|\$)*?)>/g;
  for (const m of text.matchAll(re)) {
    yield { name: m[1].toLowerCase(), attrs: m[2], line: text.slice(0, m.index).split('\n').length };
  }
}

const CONTROLS = new Set(['button', 'a', 'input', 'select', 'textarea', 'label', 'summary', 'option']);

/** Clickable non-controls that are fine, because the same action is a
 *  control inside them. Each says where. */
const POINTER_SHORTCUTS: { file: string; tag: string; cls: string; why: string }[] = [
  { file: 'web/src/views/table.ts', tag: 'tr', cls: 'tr-main', why: 'the row click is the .row-expand button in its first cell' },
  { file: 'web/src/components/alertsTab.ts', tag: 'div', cls: 'ms-control', why: 'the box click is the .ms-caret button inside it' },
];

test('nothing clickable is out of reach of the keyboard', () => {
  const bad: string[] = [];
  for (const { file, text } of sources) {
    for (const t of tags(text)) {
      if (CONTROLS.has(t.name)) continue;
      if (!/\bonclick\s*=|\bdata-action=/.test(t.attrs)) continue;
      // A custom control that declares itself: a role and a tab stop (the
      // pathway chips, which handle Enter and Space).
      if (/\brole="/.test(t.attrs) && /\btabindex="0"/.test(t.attrs)) continue;
      const cls = /class="([^"]*)"/.exec(t.attrs)?.[1] ?? '';
      if (POINTER_SHORTCUTS.some(p => p.file === file && p.tag === t.name && cls.split(/\s+|\$\{/).includes(p.cls))) continue;
      bad.push(`${file}:${t.line} <${t.name} class="${cls.slice(0, 40)}">`);
    }
  }
  assert.deepEqual(bad, [], 'make these buttons (or add the control they mirror to POINTER_SHORTCUTS)');
});

test('every switch is a button that says whether it is on', () => {
  const bad: string[] = [];
  let seen = 0;
  for (const { file, text } of sources) {
    for (const t of tags(text)) {
      const cls = /class="([^"]*)"/.exec(t.attrs)?.[1] ?? '';
      if (!/(^|\s)(toggle-track|col-item-toggle)(\s|$|\$)/.test(cls)) continue;
      seen++;
      if (t.name !== 'button' || !/\btype="button"/.test(t.attrs) || !/\brole="switch"/.test(t.attrs) || !/\baria-checked="/.test(t.attrs)) {
        bad.push(`${file}:${t.line} <${t.name} class="${cls.slice(0, 40)}">`);
      }
    }
  }
  assert.ok(seen >= 20, `found only ${seen} switches; has the markup moved?`);
  assert.deepEqual(bad, []);
});

test("a switch's state is set through setSwitch, so aria-checked follows", () => {
  const bad: string[] = [];
  for (const { file, text } of sources) {
    text.split('\n').forEach((l, i) => {
      if (/className\s*=.*toggle-track/.test(l)) bad.push(`${file}:${i + 1} sets className`);
      if (file.startsWith('web/src/') && file !== 'web/src/utils/controls.ts'
        && /classList\.(toggle|add|remove)\('on'/.test(l)) bad.push(`${file}:${i + 1} sets .on`);
    });
  }
  assert.deepEqual(bad, []);
});

function fakeSwitch(on = false) {
  const classes = new Set(on ? ['toggle-track', 'on'] : ['toggle-track']);
  const attrs: Record<string, string> = {};
  return {
    attrs,
    classList: {
      toggle: (c: string, force?: boolean) => { const v = force ?? !classes.has(c); if (v) classes.add(c); else classes.delete(c); return v; },
      contains: (c: string) => classes.has(c),
    },
    setAttribute: (n: string, v: string) => { attrs[n] = v; },
  };
}

test('setSwitch and flipSwitch keep the look and aria-checked together', () => {
  const s = fakeSwitch();
  setSwitch(s, true);
  assert.equal(s.classList.contains('on'), true);
  assert.equal(s.attrs['aria-checked'], 'true');
  assert.equal(flipSwitch(s), false);
  assert.equal(s.classList.contains('on'), false);
  assert.equal(s.attrs['aria-checked'], 'false');
  setSwitch(s, undefined);
  assert.equal(s.attrs['aria-checked'], 'false');
  setSwitch(null, true); // a switch not on the page is a no-op
});

test('keepFocus moves focus to the control that replaced the focused one', () => {
  type El = { dataset: Record<string, string>; focus(): void };
  const doc = { activeElement: null as El | null, els: [] as El[], querySelectorAll: () => doc.els };
  const el = (key: string): El => {
    const e: El = { dataset: { focusKey: key }, focus: () => { doc.activeElement = e; } };
    return e;
  };
  const old = el('expand:a');
  doc.els = [old, el('expand:b')];
  doc.activeElement = old;
  const fresh = el('expand:a');
  keepFocus(() => { doc.els = [el('expand:b'), fresh]; doc.activeElement = null; }, doc);
  assert.equal(doc.activeElement, fresh);

  // Focus elsewhere: a render leaves it alone.
  const other = { dataset: {}, focus() {} } as El;
  doc.activeElement = other;
  keepFocus(() => { doc.els = [el('expand:a')]; }, doc);
  assert.equal(doc.activeElement, other);
});
