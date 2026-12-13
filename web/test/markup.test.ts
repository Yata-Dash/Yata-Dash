// Run with `npm test` in web/.
// The start-tag scanner the markup tests share (markup.ts).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { tags } from './markup.ts';

const names = (text: string) => [...tags(text)].map(t => t.name);

test('an attribute added by a nested template stays inside its tag', () => {
  // Read as `${tip ? ` title="${esc(tip)}` and then a string, the rest of
  // the file is out of step, and the tag ran on to the `>` in `count > 0`.
  const text = [
    "return `<span${tip ? ` title=\"${esc(tip)}\"` : ''}>${label}</span>`;",
    'const g = "it\'s";',
    "// it's a note",
    'if (count > 0) count--;',
  ].join('\n');
  assert.deepEqual([...tags(text)].map(t => t.attrs), ["${tip ? ` title=\"${esc(tip)}\"` : ''}"]);
});

test('a tag that never closes is passed over quickly, however many ${…} follow it', () => {
  const text = `<td style="color:var(--\${c})"\${tip ? \` title="\${esc(tip)}"\` : ''}` + ' ${a} ${b}'.repeat(40);
  assert.deepEqual(names(text), []);
});

test('a $ that starts no substitution is plain text', () => {
  assert.deepEqual(names('<span data-price="$5" title=x$y>'), ['span']);
});
