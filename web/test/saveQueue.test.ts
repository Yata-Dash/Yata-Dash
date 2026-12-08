// Run with `npm test` in web/.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { SaveQueue, queuePatch } from '../src/utils/saveQueue.ts';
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
