// Run with `npm test` in web/.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { SaveQueue, SettingsSaves, queuePatch } from '../src/utils/saveQueue.ts';
import { addHosts, removeHost } from '../src/utils/hostList.ts';

type Patch = { allowed_hosts: string[] };

/** A settings page in miniature: the list it holds, the patches it sent, and
 *  a server that answers each send when told to (or refuses it). */
function page(hosts: string[]) {
  const state = { allowed_hosts: hosts };
  const sent: Patch[] = [];
  const replies: ((ok: boolean) => void)[] = [];
  const queue = new SaveQueue();
  const send = (c: Patch) => {
    sent.push(c);
    return new Promise<{ ok: boolean }>(res => replies.push(ok => res({ ok })));
  };
  const apply = (c: Patch) => { state.allowed_hosts = c.allowed_hosts; };
  /** Queue an edit of the list the way the hostname field does. */
  const edit = (fn: (list: string[]) => string[] | null) =>
    queuePatch(queue, () => {
      const next = fn(state.allowed_hosts);
      return next ? { allowed_hosts: next } : null;
    }, send, apply);
  return { state, sent, replies, edit };
}
const tick = () => new Promise(r => setTimeout(r, 0));

test('two quick removals each build on the one before and end with an empty list', async () => {
  const p = page(['a.example.com', 'b.example.com']);
  const first = p.edit(l => removeHost(l, 'a.example.com'));
  const second = p.edit(l => removeHost(l, 'b.example.com'));
  await tick();
  assert.equal(p.sent.length, 1, 'the second save waits for the first');
  p.replies[0](true);
  await first;
  await tick();
  p.replies[1](true);
  await second;
  assert.deepEqual(p.sent, [{ allowed_hosts: ['b.example.com'] }, { allowed_hosts: [] }]);
  assert.deepEqual(p.state.allowed_hosts, []);
});

test('a name queued for removal can be added back straight away', async () => {
  const p = page(['a.example.com']);
  const removal = p.edit(l => removeHost(l, 'a.example.com'));
  // Decided when the page showed the name, this add would be "already on the list".
  const add = p.edit(l => addHosts(l, ['a.example.com']));
  await tick();
  p.replies[0](true);
  await removal;
  await tick();
  assert.equal(p.sent.length, 2, 'the add was sent');
  p.replies[1](true);
  assert.notEqual(await add, null);
  assert.deepEqual(p.state.allowed_hosts, ['a.example.com']);
});

test('an add queued behind the same add sends nothing and resolves null', async () => {
  const p = page([]);
  const first = p.edit(l => addHosts(l, ['a.example.com']));
  const again = p.edit(l => addHosts(l, ['a.example.com']));
  await tick();
  p.replies[0](true);
  await first;
  await tick();
  assert.equal(p.sent.length, 1, 'the second add found the name on the list');
  assert.equal(await again, null);
});

test('a refused save changes nothing, and the next edit builds on the list as it was', async () => {
  const p = page(['a.example.com', 'b.example.com']);
  const refused = p.edit(l => removeHost(l, 'a.example.com'));
  const next = p.edit(l => removeHost(l, 'b.example.com'));
  await tick();
  p.replies[0](false);
  assert.deepEqual(await refused, { ok: false });
  await tick();
  p.replies[1](true);
  await next;
  assert.deepEqual(p.sent[1], { allowed_hosts: ['a.example.com'] });
  assert.deepEqual(p.state.allowed_hosts, ['a.example.com']);
});

test('a save that throws does not stop the ones queued after it', async () => {
  const queue = new SaveQueue();
  const failed = queue.run(async () => { throw new Error('network'); });
  const after = queue.run(async () => 'ran');
  await assert.rejects(failed);
  assert.equal(await after, 'ran');
});

// ── The form's baseline ──────────────────────────────────────────────────────

type Settings = { theme: string; private_mode: boolean; refresh_minutes: number };

/** A settings form in miniature: what it shows, and the requests it sent. */
function form(shown: Settings) {
  const saves = new SettingsSaves<Settings>();
  saves.opened(shown);
  const sent: Partial<Settings>[] = [];
  const server = (ok: boolean) => async (c: Partial<Settings>) => { sent.push(c); return { ok }; };
  /** Press Save: at its turn, send what differs from the baseline. */
  const save = () => saves.run(async () => {
    const changes = saves.changes(shown);
    if (!Object.keys(changes).length) return;
    if ((await server(true)(changes)).ok) saves.landed(changes);
  });
  return { saves, shown, sent, server, save };
}
const shownAtOpen = (): Settings => ({ theme: 'dark', private_mode: false, refresh_minutes: 30 });

test('the form sends only what differs from when it opened', async () => {
  const f = form(shownAtOpen());
  f.shown.theme = 'light';
  await f.save();
  assert.deepEqual(f.sent, [{ theme: 'light' }]);
});

test('a toggle that lands joins the baseline, so the form doesn’t send it again', async () => {
  const f = form(shownAtOpen());
  // The toggle saves at once; the form shows the new value too.
  await f.saves.patch({ private_mode: true }, f.server(true), () => {});
  f.shown.private_mode = true;
  // Another tab turns it off again; this tab then saves something else.
  f.shown.refresh_minutes = 60;
  await f.save();
  assert.deepEqual(f.sent.at(-1), { refresh_minutes: 60 }, 'private_mode would overwrite the other tab');
});

test('a refused toggle leaves the baseline as it was', async () => {
  const f = form(shownAtOpen());
  await f.saves.patch({ private_mode: true }, f.server(false), () => {});
  f.shown.private_mode = true;
  assert.deepEqual(f.saves.changes(f.shown), { private_mode: true });
});

test('a form save queued behind a toggle works from the baseline at its turn', async () => {
  const f = form(shownAtOpen());
  let answer!: (ok: boolean) => void;
  const toggle = f.saves.patch({ private_mode: true },
    c => { f.sent.push(c); return new Promise<{ ok: boolean }>(res => { answer = ok => res({ ok }); }); },
    () => {});
  f.shown.private_mode = true;
  f.shown.theme = 'light';
  const saved = f.save();
  await tick();
  assert.equal(f.sent.length, 1, 'the form save waits for the toggle');
  answer(true);
  await toggle;
  await saved;
  assert.deepEqual(f.sent[1], { theme: 'light' });
});

test('a form save that lands is the new baseline', async () => {
  const f = form(shownAtOpen());
  f.shown.theme = 'light';
  await f.save();
  await f.save();
  assert.equal(f.sent.length, 1, 'nothing left to send the second time');
  f.saves.set('theme', 'dark');
  assert.deepEqual(f.saves.changes(f.shown), { theme: 'light' });
});
