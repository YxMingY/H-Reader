import test from 'node:test';
import assert from 'node:assert/strict';
import { effectScope, shallowRef } from 'vue';
import { useStreamStatus } from './useStreamStatus.js';

function setup(t, text = '思考中') {
  t.mock.timers.enable({ apis: ['setTimeout', 'Date'], now: 0 });
  const scope = effectScope();
  const state = shallowRef({ sessionId: 'one', index: 1, text });
  const displayed = scope.run(() => useStreamStatus(() => state.value));
  t.after(() => scope.stop());
  const update = changes => { state.value = { ...state.value, ...changes }; };
  return { displayed, update, scope };
}

test('short reading status remains visible for one second while text starts', t => {
  const { displayed, update } = setup(t);
  update({ text: '正在读取第 3 页左半页' });
  t.mock.timers.tick(100);
  update({ text: '' });
  assert.equal(displayed.value.text, '正在读取第 3 页左半页');
  t.mock.timers.tick(899);
  assert.equal(displayed.value.text, '正在读取第 3 页左半页');
  t.mock.timers.tick(1);
  assert.equal(displayed.value, null);
});

test('long activity clears immediately after the minimum and thinking is not delayed', t => {
  const { displayed, update } = setup(t, '正在读取第 2 页');
  t.mock.timers.tick(1500);
  update({ text: '思考中' });
  assert.equal(displayed.value.text, '思考中');
  update({ text: '' });
  assert.equal(displayed.value, null);
});

test('rapid tool statuses coalesce to the latest instead of building a queue', t => {
  const { displayed, update } = setup(t, '正在搜索 PDF');
  t.mock.timers.tick(100);
  update({ text: '正在读取第 1 页' });
  t.mock.timers.tick(100);
  update({ text: '正在截取第 2 页' });
  t.mock.timers.tick(800);
  assert.equal(displayed.value.text, '正在截取第 2 页');
  update({ text: '' });
  t.mock.timers.tick(1000);
  assert.equal(displayed.value, null);
});

test('completion lets the final brief status expire without retaining stream state', t => {
  const { displayed, update } = setup(t, '正在查找历史记录');
  t.mock.timers.tick(100);
  update({ index: -1, text: '' });
  assert.equal(displayed.value.index, 1);
  t.mock.timers.tick(900);
  assert.equal(displayed.value, null);
});

test('switching sessions and starting a new answer clear the prior activity', t => {
  const { displayed, update } = setup(t, '正在读取第 1 页');
  update({ sessionId: 'two', index: -1, text: '' });
  assert.equal(displayed.value, null);
  update({ index: 1, text: '正在读取第 2 页' });
  update({ index: 3, text: '思考中' });
  assert.deepEqual(displayed.value, { index: 3, text: '思考中' });
  t.mock.timers.tick(2000);
  assert.deepEqual(displayed.value, { index: 3, text: '思考中' });
});

test('disposal cancels the pending status replacement', t => {
  const { displayed, update, scope } = setup(t, '正在读取第 1 页');
  update({ text: '思考中' });
  scope.stop();
  t.mock.timers.tick(1000);
  assert.equal(displayed.value.text, '正在读取第 1 页');
});

test('long phases show elapsed seconds and reset at the first text or a new phase', t => {
  const { displayed, update } = setup(t, '工具已完成，等待模型响应');
  t.mock.timers.tick(3000);
  assert.equal(displayed.value.text, '工具已完成，等待模型响应 · 3 秒');
  update({ text: '模型正在推理' });
  assert.equal(displayed.value.text, '模型正在推理');
  t.mock.timers.tick(4000);
  assert.equal(displayed.value.text, '模型正在推理 · 4 秒');
  update({ text: '' });
  t.mock.timers.tick(5000);
  assert.equal(displayed.value, null);
});

test('tool wait remains visible past 90 seconds and clears on direct text without a reasoning phase', t => {
  const { displayed, update } = setup(t, '正在获取 PDF 目录');
  update({ text: '工具已完成，等待模型响应' });
  t.mock.timers.tick(1000);
  assert.equal(displayed.value.text, '工具已完成，等待模型响应');
  t.mock.timers.tick(96000);
  assert.equal(displayed.value.text, '工具已完成，等待模型响应 · 96 秒');
  update({ text: '' });
  assert.equal(displayed.value, null);
});
