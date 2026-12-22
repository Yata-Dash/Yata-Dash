// Run with `npm test` in web/.
// What an icon shows without Font Awesome Pro. The browser decides which
// classes draw; here a made-up free set stands in for it.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { Window } from 'happy-dom';
import { FREE_REGULAR, FREE_VERSION, LOGOS } from '../src/utils/freeIcons.ts';
import { fixupIcons, fontHasIcon, freeAlternatives, resolveIcon } from '../src/utils/icons.ts';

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

test('the list of free icons is for the Font Awesome the page loads', () => {
  const html = readFileSync(new URL('../../templates/index.html', import.meta.url), 'utf8');
  const loaded = /\/font-awesome\/([\d.]+)\/css\/all\.min\.css/.exec(html)?.[1];
  assert.equal(FREE_VERSION, loaded, 'run node tools/freeicons.mjs');
  assert.ok(FREE_REGULAR.size > 100 && LOGOS.size > 400);
});

test("free Regular draws only the icons its font has, and logos only Brands", () => {
  // As a browser gives them: the glyph itself, then the text for screen readers.
  const draws = (glyph: string, family: string, weight: string) => fontHasIcon({ content: `"${glyph}" / ""`, family, weight });
  const free = '"Font Awesome 7 Free"', pro = '"Font Awesome 7 Pro"', brands = '"Font Awesome 7 Brands"';
  const star = '\uf005', astronaut = '\uf4fb', android = '\uf17b';
  assert.equal(draws(star, free, '400'), true);
  assert.equal(draws(astronaut, free, '400'), false);
  assert.equal(draws(astronaut, free, '900'), true);
  assert.equal(draws(astronaut, pro, '400'), true);
  assert.equal(draws(android, brands, '400'), true);
  assert.equal(draws(android, free, '900'), false);
  assert.equal(draws(android, pro, '400'), false);
});

test('a later sweep starts again from the class asked for', () => {
  const doc = new Window().document;
  const box = doc.createElement('div');
  box.innerHTML = '<i class="fal fa-star"></i><i class="fab fa-android"></i>';
  const [star, logo] = [...box.querySelectorAll('i')];
  fixupIcons(box as unknown as ParentNode, free);
  assert.equal(star.className, 'far fa-star');
  assert.equal(logo.className, 'fab fa-android');
  // Regular's font turns out not to load.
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
