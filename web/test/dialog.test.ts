// Run with `npm test` in web/.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { nextInCycle } from '../src/utils/dialog.ts';
import { classes, sources, tags } from './markup.ts';

test('Tab wraps at the ends of a dialog and stays out of the way between', () => {
  const items = ['close', 'name', 'save'];
  assert.equal(nextInCycle(items, 'save', false), 'close');  // Tab on the last
  assert.equal(nextInCycle(items, 'close', true), 'save');   // Shift+Tab on the first
  assert.equal(nextInCycle(items, 'name', false), null);     // the browser's own order
  assert.equal(nextInCycle(items, 'name', true), null);
  assert.equal(nextInCycle(items, null, false), 'close');    // focus on the dialog itself
  assert.equal(nextInCycle(items, 'outside', true), 'save');
  assert.equal(nextInCycle([], 'x', false), null);
});

test('every modal is a dialog, named and modal', () => {
  const bad: string[] = [];
  let seen = 0;
  for (const { file, text } of sources) {
    for (const t of tags(text)) {
      const cls = classes(t.attrs);
      const modal = cls.includes('modal') || /\bid="login-overlay"/.test(t.attrs);
      if (!modal) continue;
      seen++;
      if (!/\brole="dialog"/.test(t.attrs) || !/\baria-modal="true"/.test(t.attrs)
        || !/\baria-(labelledby|label)="/.test(t.attrs)) bad.push(`${file}:${t.line} <${t.name} class="${cls.join(' ')}">`);
    }
  }
  assert.ok(seen >= 2, `found only ${seen} modals; has the markup moved?`);
  assert.deepEqual(bad, []);
});

test('every dialog has a name, and every close button says what it does', () => {
  const bad: string[] = [];
  for (const { file, text } of sources) {
    for (const t of tags(text)) {
      if (/\brole="dialog"/.test(t.attrs) && !/\baria-(labelledby|label)="/.test(t.attrs)) bad.push(`${file}:${t.line} unnamed dialog`);
      // "×" alone is read out as "times".
      if (t.name === 'button' && classes(t.attrs).includes('modal-close') && !/\baria-label="/.test(t.attrs)) {
        bad.push(`${file}:${t.line} close button without aria-label`);
      }
    }
  }
  assert.deepEqual(bad, []);
});
