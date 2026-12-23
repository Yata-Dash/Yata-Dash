// utils/releaseNotes.ts — a CHANGELOG.md section as HTML. It knows only what
// the changelog uses: ### headings, lists one level deep, paragraphs, **bold**,
// *italic*, `code` and links. The text comes from GitHub, so everything in it
// is escaped, and a link goes nowhere but http(s).
import { esc, safeUrl } from './format';

export const REPO_FILE = 'https://github.com/Yata-Dash/Yata-Dash/blob/main/';

function inline(text: string): string {
  // Code and links are set aside first: what is inside them isn't markup.
  const kept: string[] = [];
  const keep = (html: string) => `\u0000${kept.push(html) - 1}\u0000`;
  const marked = text
    .replace(/\u0000/g, '')
    .replace(/`([^`]+)`/g, (_, code: string) => keep(`<code>${esc(code)}</code>`))
    .replace(/\[([^\]]+)\]\(([^)\s]+)\)/g, (_, label: string, to: string) => {
      // A path is a file in the repo.
      const href = safeUrl(/^[a-z][a-z\d+.-]*:/i.test(to) ? to : new URL(to, REPO_FILE).href);
      const shown = esc(label);
      return keep(href ? `<a class="link-accent" href="${esc(href)}" target="_blank" rel="noopener noreferrer">${shown}</a>` : shown);
    });
  let html = esc(marked)
    .replace(/\*\*(.+?)\*\*/g, '<strong>$1</strong>')
    .replace(/\*([^*\s](?:[^*]*[^*\s])?)\*/g, '<em>$1</em>');
  // Twice: a link's label can hold code.
  for (let i = 0; i < 2; i++) html = html.replace(/\u0000(\d+)\u0000/g, (_, n: string) => kept[Number(n)] ?? '');
  return html;
}

type Block = { kind: 'h4' | 'p' | 'li'; depth: number; text: string };

export function renderNotes(markdown: string): string {
  const blocks: Block[] = [];
  let ended = true; // a blank line: the next plain line starts a paragraph
  for (const line of markdown.replace(/<!--[\s\S]*?-->/g, '').split(/\r?\n/)) {
    const text = line.trim();
    if (!text) { ended = true; continue; }
    const heading = /^#{1,6} +(.*)$/.exec(text);
    const item = /^( *)- +(.*)$/.exec(line);
    const last = blocks[blocks.length - 1];
    if (heading) {
      blocks.push({ kind: 'h4', depth: 0, text: heading[1] });
    } else if (item) {
      blocks.push({ kind: 'li', depth: item[1].length >= 2 ? 1 : 0, text: item[2] });
    } else if (last && last.kind !== 'h4' && !ended) {
      last.text += ' ' + text; // a wrapped line
    } else {
      blocks.push({ kind: 'p', depth: 0, text });
    }
    ended = false;
  }

  let html = '';
  let depth = -1; // of the open list; -1: none
  const closeTo = (to: number) => { for (; depth > to; depth--) html += '</li></ul>'; };
  for (const b of blocks) {
    if (b.kind !== 'li') {
      closeTo(-1);
      html += `<${b.kind}>${inline(b.text)}</${b.kind}>`;
      continue;
    }
    const at = Math.min(b.depth, depth + 1);
    closeTo(at);
    if (depth === at) html += '</li>';
    else { html += '<ul>'; depth = at; }
    html += `<li>${inline(b.text)}`;
  }
  closeTo(-1);
  return html;
}
