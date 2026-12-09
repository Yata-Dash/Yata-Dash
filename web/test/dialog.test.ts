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

// Just enough of a page for ModalFocus and PopoverFocus: elements that take
// focus while they are on the page, a body, and the document's own lookups.
class FakeEl {
  isConnected = true;
  inert = false;
  id = '';
  tagName = 'DIV';
  dataset: Record<string, string> = {};
  children: FakeEl[] = [];
  constructor(init: Partial<FakeEl> = {}) { Object.assign(this, init); }
  contains(o: unknown): boolean { return o === this || this.children.some(c => c.contains(o)); }
  focus(): void { if (this.isConnected) page.activeElement = this; }
  querySelectorAll(): FakeEl[] { return []; }
}
const page = {
  activeElement: null as FakeEl | null,
  body: new FakeEl({ tagName: 'BODY' }),
  keyed: [] as FakeEl[],
  querySelectorAll: () => page.keyed,
  addEventListener() {},
  removeEventListener() {},
};

test('closing a dialog gives focus to its opener, or to the control that replaced it', async () => {
  const g = globalThis as Record<string, unknown>;
  const saved = { document: g.document, HTMLElement: g.HTMLElement };
  g.document = page;
  g.HTMLElement = FakeEl;
  try {
    const { ModalFocus, PopoverFocus } = await import('../src/utils/dialog.ts');
    const customize = () => new FakeEl({ tagName: 'BUTTON', dataset: { focusKey: 'cols' } });
    const firstInDialog = new FakeEl({ tagName: 'BUTTON' });
    const dialog = new FakeEl({ children: [firstInDialog] });
    const table = new FakeEl();
    page.body.children = [table, dialog];

    // Nothing replaced the opener: it gets focus back.
    let opener = customize();
    page.keyed = [opener];
    page.activeElement = opener;
    const modal = new ModalFocus(dialog as unknown as HTMLElement);
    modal.open(firstInDialog as unknown as HTMLElement);
    assert.equal(page.activeElement, firstInDialog);
    assert.equal(table.inert, true, 'the page behind is inert while the dialog is open');
    modal.close();
    assert.equal(page.activeElement, opener);
    assert.equal(table.inert, false);

    // A refresh rebuilt the table while the dialog was open.
    modal.open(firstInDialog as unknown as HTMLElement);
    opener.isConnected = false;
    const rebuilt = customize();
    page.keyed = [rebuilt];
    modal.close();
    assert.equal(page.activeElement, rebuilt, 'focus went to the replaced opener, i.e. nowhere');

    // The same for a popover whose opener (a targets pencil) was rebuilt.
    opener = new FakeEl({ tagName: 'BUTTON', dataset: { focusKey: 'targets:a' } });
    const inPopover = new FakeEl({ tagName: 'BUTTON' });
    const popover = new FakeEl({ children: [inPopover] });
    const pop = new PopoverFocus(() => popover as unknown as HTMLElement);
    pop.open(opener as unknown as HTMLElement, inPopover as unknown as HTMLElement);
    assert.equal(page.activeElement, inPopover);
    opener.isConnected = false;
    const pencil = new FakeEl({ tagName: 'BUTTON', dataset: { focusKey: 'targets:a' } });
    page.keyed = [pencil];
    pop.close();
    assert.equal(page.activeElement, pencil);
  } finally {
    g.document = saved.document;
    g.HTMLElement = saved.HTMLElement;
  }
});
