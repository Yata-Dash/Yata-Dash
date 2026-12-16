// Run with `npm test` in web/.
//
// Keyboard and screen-reader reach: anything clickable is a control (a
// button, link or input), every on/off switch is a <button role="switch">
// that announces its state, and that state is set in one place. The markup
// is scanned as text: there is no DOM here, and the point is to catch a
// clickable <div> before it ships.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { flipSwitch, keepFocus, setSwitch } from '../src/utils/controls.ts';
import { classes, sources, tags } from './markup.ts';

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
      if (!/\bonclick\s*=|\bdata-action=|\bdata-click=/.test(t.attrs)) continue;
      // A custom control that declares itself: a role and a tab stop (the
      // pathway chips, which handle Enter and Space).
      if (/\brole="/.test(t.attrs) && /\btabindex="0"/.test(t.attrs)) continue;
      const cls = classes(t.attrs);
      if (POINTER_SHORTCUTS.some(p => p.file === file && p.tag === t.name && cls.includes(p.cls))) continue;
      bad.push(`${file}:${t.line} <${t.name} class="${cls.join(' ').slice(0, 40)}">`);
    }
  }
  assert.deepEqual(bad, [], 'make these buttons (or add the control they mirror to POINTER_SHORTCUTS)');
});

test('every switch is a button that says whether it is on', () => {
  const bad: string[] = [];
  let seen = 0;
  for (const { file, text } of sources) {
    for (const t of tags(text)) {
      const cls = classes(t.attrs);
      if (!cls.includes('toggle-track') && !cls.includes('col-item-toggle')) continue;
      seen++;
      if (t.name !== 'button' || !/\btype="button"/.test(t.attrs) || !/\brole="switch"/.test(t.attrs) || !/\baria-checked="/.test(t.attrs)) {
        bad.push(`${file}:${t.line} <${t.name} class="${cls.join(' ').slice(0, 40)}">`);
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

/** Renders that rebuild controls a keyboard user may be on: the dashboard
 *  table and its expanded rows, the grid's cards and toolbar, and the
 *  trackers tab. Each control needs a data-focus-key for keepFocus to find
 *  its replacement by. */
const REBUILT = ['web/src/views/table.ts', 'web/src/views/grid.ts',
  'web/src/components/trackersTab.ts', 'web/src/components/profile.ts'];
const NOT_REBUILT: { file: string; cls: string; why: string }[] = [
  { file: 'web/src/components/trackersTab.ts', cls: 'prowlarr-check', why: 'the import list, rebuilt only when it is fetched again' },
  { file: 'web/src/components/trackersTab.ts', cls: 'prowlarr-ask-key', why: 'in the same list' },
];

test('every control a refresh rebuilds can be found again by keepFocus', () => {
  const bad: string[] = [];
  for (const { file, text } of sources) {
    if (!REBUILT.includes(file)) continue;
    for (const t of tags(text)) {
      const control = ['button', 'a', 'input', 'select', 'textarea'].includes(t.name)
        || (/\brole="/.test(t.attrs) && /\btabindex="0"/.test(t.attrs));
      if (!control || /\bdata-focus-key=/.test(t.attrs)) continue;
      const cls = classes(t.attrs);
      if (NOT_REBUILT.some(n => n.file === file && cls.includes(n.cls))) continue;
      bad.push(`${file}:${t.line} <${t.name} class="${cls.join(' ').slice(0, 40)}">`);
    }
  }
  assert.deepEqual(bad, [], 'give these a data-focus-key (or list them in NOT_REBUILT, with why)');
});

test('keepFocus falls back to data-focus-then, and past controls that can’t take focus', () => {
  type El = { dataset: Record<string, string>; focus(): void };
  const doc = { activeElement: null as El | null, els: [] as El[], querySelectorAll: () => doc.els };
  const el = (key: string, then = '', focusable = true): El => {
    const e: El = { dataset: then ? { focusKey: key, focusThen: then } : { focusKey: key },
      focus: () => { if (focusable) doc.activeElement = e; } };
    return e;
  };

  // Delete becomes a confirmation: focus goes to its Cancel.
  doc.activeElement = el('trk-del:a', 'trk-del-no:a');
  const cancel = el('trk-del-no:a', 'trk-del:a');
  keepFocus(() => { doc.els = [el('trk-del-yes:a'), cancel]; doc.activeElement = null; }, doc);
  assert.equal(doc.activeElement, cancel);

  // The row is gone: the first then-key on the page wins, in order.
  doc.activeElement = el('trk-del-yes:a', 'trk-del:a trk-edit:b trk-add');
  const editB = el('trk-edit:b');
  keepFocus(() => { doc.els = [el('trk-add'), editB]; doc.activeElement = null; }, doc);
  assert.equal(doc.activeElement, editB);

  // The same key in a hidden view (or a disabled control) is passed over.
  doc.activeElement = el('targets:a', 'expand:a card-name:a');
  const card = el('card-name:a');
  keepFocus(() => { doc.els = [el('targets:a', '', false), el('expand:a', '', false), card]; doc.activeElement = null; }, doc);
  assert.equal(doc.activeElement, card);
});
