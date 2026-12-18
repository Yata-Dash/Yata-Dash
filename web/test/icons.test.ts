// Run with `npm test` in web/.
// What an icon shows without Font Awesome Pro. The browser decides which
// classes draw; here a made-up free set stands in for it.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { Window } from 'happy-dom';
import { fixupIcons, freeAlternatives, resolveIcon } from '../src/utils/icons.ts';

// Free has the upload and crown icons in Solid only, the star in Solid and
// Regular, and the logo in Brands; the squirrel is Pro-only.
const FREE = new Set(['fas fa-upload text-blue', 'fas fa-upload', 'fas fa-crown', 'far fa-star', 'fas fa-star', 'fab fa-android']);
const free = (cls: string) => FREE.has(cls);

test('a Pro style tries the same icon in Regular, then Solid', () => {
  assert.deepEqual(freeAlternatives('fal fa-upload text-blue'), ['far fa-upload text-blue', 'fas fa-upload text-blue']);
  assert.deepEqual(freeAlternatives('fa-sharp fa-thin fa-star'), ['far fa-star', 'fas fa-star']);
  assert.deepEqual(freeAlternatives('far fa-upload'), ['fas fa-upload']);
  assert.deepEqual(freeAlternatives('fad fa-crown'), ['fas fa-crown']);
  assert.deepEqual(freeAlternatives('fass fa-crown fa-fw'), ['fas fa-crown fa-fw']);
});

test('a logo or a Solid icon has no other free style', () => {
  assert.deepEqual(freeAlternatives('fab fa-android'), []);
  assert.deepEqual(freeAlternatives('fa-brands fa-wpforms'), []);
  assert.deepEqual(freeAlternatives('fas fa-squirrel'), []);
  assert.deepEqual(freeAlternatives('fas'), []);
});

test('an icon shows its own class, else its free version, else the star', () => {
  assert.equal(resolveIcon('fas fa-upload', free), 'fas fa-upload');
  assert.equal(resolveIcon('fab fa-android', free), 'fab fa-android');
  assert.equal(resolveIcon('fal fa-star', free), 'far fa-star');
  assert.equal(resolveIcon('fal fa-upload text-blue', free), 'fas fa-upload text-blue');
  assert.equal(resolveIcon('far fa-crown', free), 'fas fa-crown');
  assert.equal(resolveIcon('fal fa-squirrel', free), 'fas fa-star');
  assert.equal(resolveIcon('fas fa-wpforms', free), 'fas fa-star');
});

test('a sweep after the fonts settle starts again from the class asked for', () => {
  const doc = new Window().document;
  const box = doc.createElement('div');
  box.innerHTML = '<i class="fal fa-star"></i><i class="fab fa-android"></i>';
  const [star, logo] = [...box.querySelectorAll('i')];
  fixupIcons(box as unknown as ParentNode, free);
  assert.equal(star.className, 'far fa-star');
  assert.equal(logo.className, 'fab fa-android');
  // The fonts settle and free Regular turns out to lack the star.
  fixupIcons(box as unknown as ParentNode, c => free(c) && c !== 'far fa-star');
  assert.equal(star.className, 'fas fa-star');
  // A class the app sets afterwards is a new ask, not undone.
  star.className = 'fal fa-upload';
  fixupIcons(box as unknown as ParentNode, free);
  assert.equal(star.className, 'fas fa-upload');
});

test('an icon added on its own is fixed too', () => {
  const doc = new Window().document;
  const icon = doc.createElement('i');
  icon.className = 'fal fa-crown';
  fixupIcons(icon as unknown as ParentNode, free);
  assert.equal(icon.className, 'fas fa-crown');
});
