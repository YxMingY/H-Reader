import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import { computed, reactive } from 'vue';
import { confirmDelete, confirmEdit, setToastInstance } from '../../../composables/useToast.js';

const source = readFileSync(new URL('./InlineAskPopup.vue', import.meta.url), 'utf8');
const actions = new Function('props', 'computed', 'confirmDelete', 'confirmEdit', 'emit', 'dialog',
  source.slice(source.indexOf('const lastQuestion ='), source.indexOf('const dialog =')) +
  'return { lastQuestion, confirmRound };');

test('inline actions confirm only the latest completed round and ignore stale confirmations', async t => {
  const pair = () => [{ role: 'user' }, { role: 'assistant' }];
  const conversation = reactive({ messages: [...pair(), ...pair()] });
  const events = [];
  const { lastQuestion, confirmRound } = actions({ conversation }, computed, confirmDelete, confirmEdit,
    (...args) => events.push(args), { value: {} });
  assert.equal(lastQuestion.value, 2);
  conversation.pending = {};
  assert.equal(lastQuestion.value, -1);
  conversation.pending = null;
  let options, resolve;
  setToastInstance({ show(o) { options = o; return new Promise(done => { resolve = done; }); } });
  t.after(() => setToastInstance(null));
  const event = { currentTarget: {}, detail: 1, clientX: 10, clientY: 20 };
  for (const edit of [true, false]) {
    const cancelled = confirmRound(edit, event);
    assert.equal(options.confirmText, edit ? '继续编辑' : '删除');
    assert.deepEqual(options.anchor.pointer, { x: 10, y: 20 });
    resolve(false);
    await cancelled;
    assert.deepEqual(events, []);
    const accepted = confirmRound(edit, { detail: 0, currentTarget: event.currentTarget });
    assert.equal(options.anchor.pointer, null);
    resolve(true);
    await accepted;
    assert.deepEqual(events.pop(), ['rollback', edit]);
  }
  const stale = confirmRound(false, event);
  conversation.messages.push(...pair());
  resolve(true);
  await stale;
  assert.deepEqual(events, []);
});
