// Run with `npm test` in web/ (node's built-in runner; Node 23.6+ strips the types).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { WriteGate, writeOutcome } from '../src/utils/writeGate.ts';

/** A promise settled from outside, for putting requests in a chosen order. */
function deferred<T>() {
  let resolve!: (v: T) => void;
  let reject!: (e: unknown) => void;
  const promise = new Promise<T>((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}
const tick = () => new Promise(r => setTimeout(r, 0));

/** A server whose state a write changes when it lands; reads see the state
 *  at the moment they are served, and answer when told to. */
function server() {
  let state = 'old';
  const reads: { served: string; reply: ReturnType<typeof deferred<string>> }[] = [];
  return {
    get reads() { return reads; },
    set(v: string) { state = v; },
    fetch: () => {
      const reply = deferred<string>();
      reads.push({ served: state, reply });
      return reply.promise;
    },
  };
}

test('no overlap: one read, current snapshot', async () => {
  const g = new WriteGate();
  const s = server();
  const got = g.read(s.fetch);
  await tick();
  s.reads[0].reply.resolve(s.reads[0].served);
  assert.equal(await got, 'old');
  assert.equal(s.reads.length, 1);
});

/** Answers each read with what it was served, in order, until `got` settles. */
async function answerReads<T>(s: ReturnType<typeof server>, got: Promise<T>): Promise<T> {
  let settled = false;
  void got.then(() => { settled = true; }, () => { settled = true; });
  for (let i = 0; !settled && i < 10; i++) {
    await tick();
    const r = s.reads[i];
    if (r) r.reply.resolve(r.served);
  }
  return got;
}

// The reported race: a read requested while a write runs. Served before the
// write lands, its snapshot is old though it answers after the write.
test('read requested during a write installs only the post-write snapshot', async () => {
  const g = new WriteGate();
  const s = server();
  const w = deferred<string>();
  const write = g.write(() => w.promise);
  const got = g.read(s.fetch);
  await tick();
  s.set('new');
  w.resolve('ok');
  await write;
  assert.equal(await answerReads(s, got), 'new');
  assert.equal(s.reads.length, 1);
});

// A write that starts while a read is out: the read may be served before it.
test('write starting during a read: the old snapshot is read again', async () => {
  const g = new WriteGate();
  const s = server();
  const got = g.read(s.fetch);
  await tick();
  const w = deferred<string>();
  const write = g.write(() => w.promise);
  s.set('new');
  w.resolve('ok');
  await write;
  s.reads[0].reply.resolve(s.reads[0].served); // 'old', arriving after the write
  await tick();
  assert.equal(s.reads.length, 2, 'the overlapped snapshot was accepted');
  s.reads[1].reply.resolve(s.reads[1].served);
  assert.equal(await got, 'new');
});

test('write starting during a read and finishing after it: read again after the write', async () => {
  const g = new WriteGate();
  const s = server();
  const got = g.read(s.fetch);
  await tick();
  const w = deferred<string>();
  const write = g.write(() => w.promise);
  s.reads[0].reply.resolve(s.reads[0].served);
  await tick();
  assert.equal(s.reads.length, 1, 'read again before the write landed');
  s.set('new');
  w.resolve('ok');
  await write;
  await tick();
  s.reads[1].reply.resolve(s.reads[1].served);
  assert.equal(await got, 'new');
});

test('a failed write still releases the gate', async () => {
  const g = new WriteGate();
  const s = server();
  const w = deferred<string>();
  const write = g.write(() => w.promise);
  const got = g.read(s.fetch);
  w.reject(new Error('network'));
  await assert.rejects(write);
  assert.equal(g.busy, false);
  await tick();
  s.reads[0].reply.resolve(s.reads[0].served);
  assert.equal(await got, 'old');
});

test('writeOutcome: only a 4xx proves nothing changed', () => {
  assert.equal(writeOutcome({ ok: true, status: 200 }), 'applied');
  assert.equal(writeOutcome({ ok: false, status: 400 }), 'refused');
  assert.equal(writeOutcome({ ok: false, status: 401 }), 'refused');
  assert.equal(writeOutcome({ ok: false, status: 0 }), 'unknown');   // reply lost
  assert.equal(writeOutcome({ ok: false, status: 500 }), 'unknown'); // may follow a commit
  assert.equal(writeOutcome({ ok: false, status: 502 }), 'unknown'); // a proxy's
});
