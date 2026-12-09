import assert from 'node:assert/strict';
import { test } from 'node:test';
import { defIssuesHtml } from '../src/utils/defIssues.ts';

test('no definition problems, no list', () => {
  assert.equal(defIssuesHtml([]), '');
});

test('definition problems are listed, the files that did not load first', () => {
  const html = defIssuesHtml([
    { file: 'a.json', error: 'a warning', warning: true },
    { file: 'b.json', error: 'bad JSON' },
  ]);
  assert.match(html, /2 definition problems/);
  assert.ok(html.indexOf('b.json') < html.indexOf('a.json'), html);
  assert.match(html, /Not loaded<\/span> <code>b\.json<\/code> bad JSON/);
  assert.match(html, /Warning<\/span> <code>a\.json<\/code> a warning/);
  assert.match(defIssuesHtml([{ file: 'a.json', error: 'x' }]), /1 definition problem</);
});

// A definition file is anyone's text: its errors quote what is in it.
test('what a definition says is escaped', () => {
  const html = defIssuesHtml([{ file: '<b>.json', error: 'unknown <img src=x onerror=alert(1)>', warning: true }]);
  assert.doesNotMatch(html, /<img|<b>/);
});
