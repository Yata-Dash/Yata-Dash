// Run with `npm test` in web/.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { SaveQueue, SettingsSaves } from '../src/utils/saveQueue.ts';

const tick = () => new Promise(r => setTimeout(r, 0));

test('saves run one at a time, in the order they were made', async () => {
  const queue = new SaveQueue();
  const log: string[] = [];
  const replies: (() => void)[] = [];
  const save = (name: string) => queue.run(async () => {
    log.push(`sent ${name}`);
    await new Promise<void>(res => replies.push(res));
    log.push(`${name} landed`);
  });
  const saves = [save('removal'), save('add')];
  await tick();
  assert.deepEqual(log, ['sent removal'], 'the second save waits for the first');
  replies[0]();
  await saves[0];
  await tick();
  replies[1]();
  await saves[1];
  assert.deepEqual(log, ['sent removal', 'removal landed', 'sent add', 'add landed']);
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
