// Run with `npm test` in web/.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { renderNotes } from '../src/utils/releaseNotes.ts';

const same = (markdown: string, html: string) => assert.equal(renderNotes(markdown), html);

test('headings, lists, wrapped lines and paragraphs', () => {
  same('### Added\n\n- One,\n  on two lines\n- Two\n\n### Fixed\n\nPlain\ntext\n\nMore',
    '<h4>Added</h4><ul><li>One, on two lines</li><li>Two</li></ul><h4>Fixed</h4><p>Plain text</p><p>More</p>');
  same('- One\r\n- Two\r\n', '<ul><li>One</li><li>Two</li></ul>');
});

test('a list inside a list', () => {
  same('- A\n  - B\n  - C,\n    wrapped\n- D', '<ul><li>A<ul><li>B</li><li>C, wrapped</li></ul></li><li>D</li></ul>');
  same('  - B\n- D', '<ul><li>B</li><li>D</li></ul>');
});

test('bold, italic, code and links', () => {
  same('**`GET /x`, for apps**: see *Test* and `a*b*c`',
    '<p><strong><code>GET /x</code>, for apps</strong>: see <em>Test</em> and <code>a*b*c</code></p>');
  same('2 * 3 * 4', '<p>2 * 3 * 4</p>');
  same('[`one`](docs/SETUP.md#going-back)',
    '<p><a class="link-accent" href="https://github.com/Yata-Dash/Yata-Dash/blob/main/docs/SETUP.md#going-back" target="_blank" rel="noopener noreferrer"><code>one</code></a></p>');
  same('[two](https://example.com/?a=1&b=2)',
    '<p><a class="link-accent" href="https://example.com/?a=1&amp;b=2" target="_blank" rel="noopener noreferrer">two</a></p>');
});

test('nothing in the text becomes markup of its own', () => {
  same('<img src=x onerror=alert(1)> `<b>` **<i>**', '<p>&lt;img src=x onerror=alert(1)&gt; <code>&lt;b&gt;</code> <strong>&lt;i&gt;</strong></p>');
  same('[x](javascript:alert(1))', '<p>x)</p>');
  same('[x](data:text/html,hi) [y"onclick=z](https://example.com/"onclick=z)',
    '<p>x <a class="link-accent" href="https://example.com/%22onclick=z" target="_blank" rel="noopener noreferrer">y&quot;onclick=z</a></p>');
  same('a\u00000\u0000b `c`', '<p>a0b <code>c</code></p>');
  same('- One\n<!-- hidden\nlines -->', '<ul><li>One</li></ul>');
});
