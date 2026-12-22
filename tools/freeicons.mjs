// Writes web/src/utils/freeIcons.ts: which icons the free Font Awesome that
// templates/index.html loads has in Regular, and which are logos. Run it after
// changing that version (web/test/icons.test.ts fails until then):
//
//   node tools/freeicons.mjs
//
// The names come from Font Awesome's repository, their codepoints from the
// stylesheet itself.
import { readFileSync, writeFileSync } from 'node:fs';

const root = new URL('../', import.meta.url);
const html = readFileSync(new URL('templates/index.html', root), 'utf8');
const link = /https:\/\/[^"]+\/font-awesome\/([\d.]+)\/css\/all\.min\.css/.exec(html);
if (!link) throw new Error('templates/index.html loads no free Font Awesome');
const [cssUrl, version] = link;

async function get(url) {
  const res = await fetch(url, { headers: { 'User-Agent': 'freeicons' } });
  if (!res.ok) throw new Error(`${url}: ${res.status}`);
  return res;
}

/** The icon names in one style, from its folder of SVGs. */
async function names(style) {
  const tree = await (await get(`https://api.github.com/repos/FortAwesome/Font-Awesome/git/trees/${version}:svgs/${style}`)).json();
  if (tree.truncated) throw new Error(`${style}: GitHub cut the list short`);
  return tree.tree.filter(f => f.path.endsWith('.svg')).map(f => f.path.slice(0, -4));
}

/** Icon name → codepoint in hex, from rules like .fa-star{--fa:"\f005"}. */
const codes = new Map();
const css = await (await get(cssUrl)).text();
for (const [, selectors, value] of css.matchAll(/((?:\.fa-[a-z0-9-]+,?)+)\{--fa:"((?:\\.|[^"\\])+)"\}/g)) {
  const hex = /^\\([0-9a-f]+)$/.exec(value);
  const code = hex ? hex[1] : value.replace(/^\\/, '').codePointAt(0).toString(16);
  for (const s of selectors.split(',')) codes.set(s.slice(4), code);
}

const codesOf = list => new Set(list.map(n => {
  if (!codes.has(n)) throw new Error(`the stylesheet has no fa-${n}`);
  return codes.get(n);
}));
const [regular, brands, solid] = await Promise.all(['regular', 'brands', 'solid'].map(async s => codesOf(await names(s))));

/** Codepoints as lines of a template literal. */
function lines(set) {
  const all = [...set].sort();
  const out = [];
  for (let i = 0; i < all.length; i += 19) out.push('  ' + all.slice(i, i + 19).join(' '));
  return out.join('\n');
}

writeFileSync(new URL('web/src/utils/freeIcons.ts', root), `// Written by tools/freeicons.mjs from Font Awesome Free ${version}. Don't edit it.
export const FREE_VERSION = '${version}';

const set = (codes: string) => new Set(codes.trim().split(/\\s+/));

/** Codepoints free Regular's font has: a fraction of what the stylesheet names. */
export const FREE_REGULAR: ReadonlySet<string> = set(\`
${lines(regular)}
\`);

/** Codepoints of logos, which only the Brands font has. */
export const LOGOS: ReadonlySet<string> = set(\`
${lines([...brands].filter(c => !solid.has(c)))}
\`);
`);
console.log(`Font Awesome Free ${version}: ${regular.size} in Regular, ${brands.size} logos, ${solid.size} in Solid`);
