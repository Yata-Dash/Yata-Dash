// The delegated actions that replace inline handlers (utils/actions.ts).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { openPage } from './page.ts';

const { document } = openPage();
const { registerActions } = await import('../src/utils/actions.ts');

const ran: string[] = [];
registerActions('click', {
  outer: el => ran.push(`outer:${el.dataset['id']}`),
  inner: el => ran.push(`inner:${el.dataset['id']}`),
});
registerActions('error', { hide: el => { el.style.display = 'none'; } });

function html(markup: string): HTMLElement {
  const box = document.createElement('div');
  box.innerHTML = markup;
  document.body.appendChild(box);
  return box;
}
const click = (el: Element) => el.dispatchEvent(new MouseEvent('click', { bubbles: true }));

test('a click runs the action its nearest named element registers, with that element', () => {
  ran.length = 0;
  const box = html('<div data-click="outer" data-id="row"><span class="cell">x</span><button data-click="inner" data-id="b">y</button></div>');
  click(box.querySelector('.cell')!);
  click(box.querySelector('button')!);
  assert.deepEqual(ran, ['outer:row', 'inner:b']);
});

test('data-stop keeps the click from the listeners after it, as stopPropagation did', () => {
  let outside = 0;
  const onOutside = () => { outside++; };
  document.addEventListener('click', onOutside);
  const box = html('<button data-click="inner" data-id="s" data-stop>a</button><button data-click="inner" data-id="t">b</button>');
  click(box.querySelector('[data-stop]')!);
  assert.equal(outside, 0);
  click(box.querySelector('[data-id="t"]')!);
  assert.equal(outside, 1);
  document.removeEventListener('click', onOutside);
});

test("an image's error, which doesn't bubble, still reaches its action", () => {
  const img = html('<img data-error="hide" alt="">').querySelector('img')!;
  img.dispatchEvent(new Event('error'));
  assert.equal(img.style.display, 'none');
});

test('an unknown name does nothing, and a name registered twice throws', () => {
  ran.length = 0;
  click(html('<button data-click="nope">n</button>').querySelector('button')!);
  assert.deepEqual(ran, []);
  assert.throws(() => registerActions('click', { inner: () => {} }), /registered twice/);
});
