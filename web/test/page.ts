// The dashboard's own page (templates/index.html) for a test, in happy-dom: a
// DOM without layout or styles. The page's scripts don't run, nothing is
// downloaded, and the test answers its requests.
//
// Call openPage() once per test file, before importing the sources: some of
// them listen on the document as they load. Each test file is its own process.
import { readFileSync } from 'node:fs';
import { Window } from 'happy-dom';

export type Sent = { method: string; path: string; body: any };
export type Reply = { status?: number; body?: unknown };

// The browser's names the sources use that Node lacks, or has its own of.
const NAMES = [
  'document', 'location', 'history', 'navigator', 'localStorage', 'sessionStorage', 'CSS', 'ResizeObserver',
  'Node', 'Element', 'HTMLElement', 'HTMLInputElement', 'HTMLSelectElement', 'HTMLButtonElement',
  'Event', 'CustomEvent', 'KeyboardEvent', 'MouseEvent', 'getComputedStyle', 'requestAnimationFrame',
];

/** answer gives a request's reply; undefined is a 404. sent collects them. */
export function openPage(answer: (r: Sent) => Reply | undefined | Promise<Reply | undefined> = () => undefined) {
  const html = readFileSync(new URL('../../templates/index.html', import.meta.url), 'utf8');
  const body = /<body[^>]*>([\s\S]*)<\/body>/.exec(html);
  if (!body) throw new Error('templates/index.html has no <body>');

  const window = new Window({ url: 'http://127.0.0.1/' }) as any;
  window.document.body.innerHTML = body[1].replace(/<script\b[\s\S]*?<\/script>/g, '');
  for (const name of ['window', ...NAMES]) {
    const value = name === 'window' ? window : window[name];
    if (value === undefined) throw new Error(`happy-dom has no ${name}`);
    Object.defineProperty(globalThis, name, { value, configurable: true, writable: true });
  }

  const sent: Sent[] = [];
  globalThis.fetch = (async (path: string, init: RequestInit = {}) => {
    const r = { method: init.method ?? 'GET', path, body: init.body ? JSON.parse(String(init.body)) : undefined };
    sent.push(r);
    const { status = 200, body = {} } = await answer(r) ?? { status: 404 };
    return new Response(JSON.stringify(body), { status });
  }) as typeof fetch;

  return { document: window.document as Document, sent };
}

/** Resolves once ok() holds; fails the test if it doesn't within two seconds. */
export async function until(ok: () => boolean, what: string): Promise<void> {
  for (let i = 0; i < 200; i++) {
    if (ok()) return;
    await new Promise(r => setTimeout(r, 10));
  }
  throw new Error(`waited two seconds for: ${what}`);
}
