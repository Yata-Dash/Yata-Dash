// Shared by the markup tests: the template and the TypeScript sources, and a
// scanner for their start tags. Text, not a page: see page.ts for that.
import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

const web = fileURLToPath(new URL('..', import.meta.url));

export const sources: { file: string; text: string }[] = [
  { file: 'templates/index.html', text: readFileSync(join(web, '..', 'templates', 'index.html'), 'utf8') },
  ...readdirSync(join(web, 'src'), { recursive: true })
    .map(String)
    .filter(f => f.endsWith('.ts'))
    .map(f => ({ file: `web/src/${f.replace(/\\/g, '/')}`, text: readFileSync(join(web, 'src', f), 'utf8') })),
];

/** Every start tag, attributes included, across lines; quoted values and
 *  ${…} substitutions may hold a '>'. A substitution may hold one nested
 *  template or {…} (`${tip ? ` title="${esc(tip)}"` : ''}`). Each character
 *  can start only one of the alternatives, so a tag that doesn't match fails
 *  at once rather than retrying every split of its ${…}s. */
export function* tags(text: string): Generator<{ name: string; attrs: string; line: number }> {
  const re = /<([a-zA-Z][a-zA-Z0-9]*)\b((?:[^<>"'`$]|"[^"]*"|'[^']*'|`[^`]*`|\$\{(?:[^{}`]|`[^`]*`|\{[^{}]*\})*\}|\$(?!\{))*?)>/g;
  for (const m of text.matchAll(re)) {
    yield { name: m[1].toLowerCase(), attrs: m[2], line: text.slice(0, m.index).split('\n').length };
  }
}

/** The class attribute's tokens; a ${…} ends a token. */
export function classes(attrs: string): string[] {
  return (/class="([^"]*)"/.exec(attrs)?.[1] ?? '').split(/\s+|\$\{/).filter(Boolean);
}
