import test from 'node:test';
import assert from 'node:assert/strict';
import { effectScope, nextTick, shallowReactive } from 'vue';
import { setImmediate } from 'node:timers/promises';
import { useShelfProgress } from './useShelfProgress.js';

function shelf(t, read) {
  let notify;
  const original = globalThis.IntersectionObserver;
  globalThis.IntersectionObserver = class {
    constructor(callback) { notify = callback; }
    observe() {}
    unobserve() {}
    disconnect() {}
  };
  const props = shallowReactive({ active: true, coverCache: new Map() });
  const scope = effectScope();
  const { pages, vProgress, refreshProgress } = scope.run(() => useShelfProgress(props, read));
  t.after(() => {
    scope.stop();
    if (original) globalThis.IntersectionObserver = original;
    else delete globalThis.IntersectionObserver;
  });
  return {
    props, pages, refreshProgress,
    add(path) {
      const target = {};
      vProgress.mounted(target, { value: path });
      return {
        show: () => notify([{ target, isIntersecting: true }]),
        remove: () => vProgress.unmounted(target),
      };
    },
  };
}

test('only visible paths load, distinguishing unread, page one and failed reads', async t => {
  const calls = [];
  const view = shelf(t, async path => {
    calls.push(path);
    if (path === 'missing') throw new Error('unavailable');
    return { Revision: path === 'a/test.pdf' ? 'saved' : '', Page: 1 };
  });
  view.add('offscreen');
  const first = view.add('a/test.pdf');
  first.show();
  view.add('b/test.pdf').show();
  view.add('missing').show();
  const removed = view.add('removed');
  removed.show();
  removed.remove();
  await setImmediate();
  first.show();
  assert.deepEqual(calls, ['a/test.pdf', 'b/test.pdf', 'missing']);
  assert.deepEqual([...view.pages], [['a/test.pdf', 1], ['b/test.pdf', 0], ['missing', null]]);
});

test('stale lookup cannot replace new progress after returning or reloading the library', async t => {
  const pending = [];
  const view = shelf(t, () => new Promise(resolve => pending.push(resolve)));
  view.add('paper').show();
  view.props.active = false;
  await nextTick();
  view.props.active = true;
  await nextTick();
  assert.equal(pending.length, 1);
  pending.shift()({ Page: 2 });
  await setImmediate();
  assert.equal(view.pages.has('paper'), false);
  pending.shift()({ Page: 7 });
  await setImmediate();
  assert.equal(view.pages.get('paper'), 7);
  view.props.coverCache = new Map();
  await nextTick();
  pending.shift()({ Page: 9 });
  await setImmediate();
  assert.equal(view.pages.get('paper'), 9);
});

test('sync replaces only matching progress without clearing displayed pages', async t => {
  const calls = [];
  const view = shelf(t, async path => {
    calls.push(path);
    return { BookHash: path + '-hash', Page: calls.length + 1 };
  });
  view.add('a').show();
  view.add('b').show();
  await setImmediate();
  view.refreshProgress(new Set(['a-hash']));
  assert.equal(view.pages.get('a'), 2);
  await setImmediate();
  assert.deepEqual(calls, ['a', 'b', 'a']);
  assert.equal(view.pages.get('a'), 4);
  view.refreshProgress(null);
  await setImmediate();
  assert.deepEqual(calls, ['a', 'b', 'a', 'a', 'b']);
});
