// Run with `npm test` in web/.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { OneAtATime, Generation } from '../src/utils/inflight.ts';

/** A request the test answers when it chooses. */
function held<T>() {
  let answer!: (v: T) => void;
  const p = new Promise<T>(res => { answer = res; });
  return { p, answer };
}

test('a second call while the first is in flight is dropped', async () => {
  const guard = new OneAtATime();
  let calls = 0;
  const reply = held<string>();
  const first = guard.run(() => { calls++; return reply.p; });
  const second = guard.run(async () => { calls++; return 'second'; });
  assert.equal(await second, undefined);
  assert.equal(guard.running, true);
  reply.answer('first');
  assert.equal(await first, 'first');
  assert.equal(calls, 1);
  assert.equal(guard.running, false);
});

test('after a call ends, even by failing, the next one runs', async () => {
  const guard = new OneAtATime();
  await assert.rejects(guard.run(async () => { throw new Error('refused'); }));
  assert.equal(guard.running, false);
  assert.equal(await guard.run(async () => 'again'), 'again');
});

test('a reply for a view since reopened is not current', () => {
  const panel = new Generation();
  panel.open();                // tracker A's panel
  const asked = panel.ticket(); // Test sent from it
  assert.equal(panel.current(asked), true);
  panel.open();                // closed, tracker B opened
  assert.equal(panel.current(asked), false);
  assert.equal(panel.current(panel.ticket()), true);
});

test('a reply for a view since closed is not current', () => {
  const panel = new Generation();
  panel.open();
  const asked = panel.ticket(); // Test sent, then the panel closed
  panel.close();
  assert.equal(panel.current(asked), false);
});
