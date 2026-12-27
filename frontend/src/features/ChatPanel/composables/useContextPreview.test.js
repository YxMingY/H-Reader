import test from 'node:test';
import assert from 'node:assert/strict';
import { effectScope, nextTick, shallowRef } from 'vue';
import { useContextPreview } from './useContextPreview.js';

const flush = async () => { await Promise.resolve(); await Promise.resolve(); await nextTick(); };

test('preview sends only the selection metadata and rejects stale responses', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const requests = [];
  const resolvers = [];
  let reads = 0;
  const anchor = { documentId: 'document', quote: 'selected words', regions: [{ page: 3, part: 'right', rects: [[330, 700, 450, 712]] }] };
  const input = shallowRef({ sessionId: 'first', scopeType: 'book', bookPath: '/test.pdf', text: 'old draft',
    imageCount: 1, documentId: 'document', tools: true, vision: false, proactive: true, anchors: [anchor],
    reader: { totalPages: 10, readInitialPdfPage: async () => { reads++; throw new Error('must not pre-read'); } } });
  const scope = effectScope();
  const preview = scope.run(() => useContextPreview(() => input.value, (...args) => {
    requests.push(args);
    return new Promise(resolve => resolvers.push(resolve));
  }));
  t.mock.timers.tick(200);
  await flush();
  assert.equal(Object.hasOwn(requests[0][5], 'initial'), false);
  assert.deepEqual(requests[0][5].anchors, [anchor]);
  assert.equal(reads, 0);
  assert.equal(requests[0][5].pageCount, 10);
  assert.equal(requests[0][5].proactive, true);
  input.value = { ...input.value, sessionId: 'second', text: 'new draft' };
  await nextTick();
  resolvers[0]({ inputTokens: 50000, willCompact: true });
  await flush();
  assert.equal(preview.value, null);
  t.mock.timers.tick(200);
  await flush();
  resolvers[1]({ inputTokens: 100, willCompact: false });
  await flush();
  assert.equal(preview.value.inputTokens, 100);
  input.value = { ...input.value, sending: true };
  await nextTick();
  assert.equal(preview.value, null);
  scope.stop();
});

test('preview of ordinary chat sends no PDF and stops on disposal', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  let calls = 0;
  const scope = effectScope();
  const input = shallowRef({ sessionId: 'one', scopeType: 'library', bookPath: '', text: 'question', imageCount: 0 });
  scope.run(() => useContextPreview(() => input.value, async (...args) => {
    calls++;
    assert.equal(args[5], null);
    return { inputTokens: 100, willCompact: false };
  }));
  t.mock.timers.tick(200);
  await flush();
  assert.equal(calls, 1);
  input.value = { ...input.value, text: 'changed' };
  await nextTick();
  scope.stop();
  t.mock.timers.tick(200);
  await flush();
  assert.equal(calls, 1);
});

test('typing retains the complete estimate during debounce and pending requests', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const input = shallowRef({ sessionId: 'one', scopeType: 'book', bookPath: '/test.pdf',
    text: 'hello', imageCount: 0, documentId: 'pdf', tools: true, vision: false,
    reader: { totalPages: 2, readInitialPdfPage: async () => ({ sources: [] }) } });
  const resolvers = [];
  const scope = effectScope();
  const preview = scope.run(() => useContextPreview(() => input.value, () =>
    new Promise(resolve => resolvers.push(resolve))));
  t.mock.timers.tick(200);
  await flush();
  resolvers[0]({ inputTokens: 1500, willCompact: false });
  await flush();
  input.value = { ...input.value, text: 'hello中文' };
  await nextTick();
  assert.equal(preview.value.inputTokens, 1502);
  t.mock.timers.tick(200);
  await flush();
  assert.equal(preview.value.inputTokens, 1502);
  input.value = { ...input.value, text: 'hello中文ab' };
  await nextTick();
  assert.equal(preview.value.inputTokens, 1502);
  resolvers[1]({ inputTokens: 99999, willCompact: true });
  await flush();
  assert.equal(preview.value.inputTokens, 1502);
  t.mock.timers.tick(200);
  await flush();
  resolvers[2]({ inputTokens: 1502, willCompact: false });
  await flush();
  input.value = { ...input.value, text: 'hello' };
  await nextTick();
  assert.equal(preview.value.inputTokens, 1500);
  scope.stop();
});

test('complete estimates are invalidated when PDF context or session changes', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const input = shallowRef({ sessionId: 'one', scopeType: 'book', bookPath: '/test.pdf',
    text: 'hello', imageCount: 0, documentId: 'pdf', tools: true, vision: false,
    reader: { totalPages: 2, readInitialPdfPage: async () => ({ sources: [] }) } });
  const scope = effectScope();
  const preview = scope.run(() => useContextPreview(() => input.value,
    async () => ({ inputTokens: 1500, willCompact: true })));
  for (const update of [{ tools: false }, { tools: true }, { vision: true }, { proactive: true },
    { documentId: 'other' }, { sessionId: 'two' }, { imageCount: 1 }, { anchors: [{}] }]) {
    t.mock.timers.tick(200);
    await flush();
    assert.equal(preview.value.inputTokens, 1500);
    input.value = { ...input.value, ...update };
    await nextTick();
    assert.equal(preview.value, null);
  }
  scope.stop();
});

test('typing from an empty draft increases the estimate and clearing restores it', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const input = shallowRef({ sessionId: 'one', scopeType: 'library', text: '', imageCount: 0 });
  const scope = effectScope();
  const preview = scope.run(() => useContextPreview(() => input.value,
    async () => ({ inputTokens: 1554, willCompact: false })));
  t.mock.timers.tick(200);
  await flush();
  for (const [text, expected] of [['你', 1555], ['你好', 1556], ['你好啊', 1557], ['', 1554], ['  ', 1554]]) {
    input.value = { ...input.value, text };
    await nextTick();
    assert.equal(preview.value.inputTokens, expected);
  }
  scope.stop();
});

test('image-only drafts still account for the default image question', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const input = shallowRef({ sessionId: 'one', scopeType: 'library', text: '', imageCount: 1 });
  const scope = effectScope();
  const preview = scope.run(() => useContextPreview(() => input.value,
    async () => ({ inputTokens: 3000, willCompact: false })));
  t.mock.timers.tick(200);
  await flush();
  input.value = { ...input.value, text: '请解释图片' };
  await nextTick();
  assert.equal(preview.value.inputTokens, 3000);
  input.value = { ...input.value, text: '' };
  await nextTick();
  assert.equal(preview.value.inputTokens, 3000);
  scope.stop();
});

test('adding and removing selections updates the complete context estimate', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const first = { documentId: 'pdf', quote: 'first quote', regions: [{page:1}] };
  const second = { documentId: 'pdf', quote: 'second quote', regions: [{page:3}] };
  const input = shallowRef({ sessionId:'one', scopeType:'book', bookPath:'/test.pdf', text:'Compare',
    imageCount:0, documentId:'pdf', tools:false, reader:{totalPages:3}, anchors:[first] });
  const requests = [];
  const scope = effectScope();
  const preview = scope.run(() => useContextPreview(() => input.value, async (...args) => {
    requests.push(args[5]);
    return { inputTokens: 100 + args[5].anchors.length * 50, willCompact: false };
  }));
  try {
    t.mock.timers.tick(200); await flush();
    assert.equal(preview.value.inputTokens, 150);
    input.value = { ...input.value, anchors:[first, second] };
    await nextTick();
    assert.equal(preview.value, null);
    t.mock.timers.tick(200); await flush();
    assert.deepEqual(requests.at(-1).anchors, [first, second]);
    assert.equal(preview.value.inputTokens, 200);
    input.value = { ...input.value, anchors:[second] };
    await nextTick();
    t.mock.timers.tick(200); await flush();
    assert.deepEqual(requests.at(-1).anchors, [second]);
    assert.equal(preview.value.inputTokens, 150);
  } finally { scope.stop(); }
});

test('preview includes screenshot coordinates without PDF tool permissions', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const scope = effectScope();
  const requests = [];
  const rectPercent = [10, 20, 40, 60];
  scope.run(() => useContextPreview(() => ({
    sessionId: 'session', scopeType: 'book', bookPath: '/test.pdf', text: '', imageCount: 2,
    documentId: 'document', tools: false, vision: false, reader: { totalPages: 2 },
    attachments: [{}, { screenshotRegion: { documentId: 'document', page: 2, rectPercent } }],
  }), async (...args) => { requests.push(args); return { inputTokens: 123 }; }));
  try {
    t.mock.timers.tick(200);
    await flush();
    assert.equal(requests[0][4], 2);
    assert.equal(requests[0][5].tools, false);
    assert.deepEqual(requests[0][5].imageRegions, [{ imageIndex: 2, page: 2, rectPercent }]);
  } finally {
    scope.stop();
  }
});

test('saving a sidebar prompt invalidates the estimate and ignores stale responses', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const { initializePrompts, savedPrompt, savePrompt } = await import('../../../prompts.js');
  let disk = {};
  await initializePrompts({ Load: () => disk, Save: (id, value) => (disk = { ...disk, [id]: value }) });
  const key = 'sidebar';
  const scope = effectScope();
  t.after(() => scope.stop());
  const resolvers = [];
  const preview = scope.run(() => useContextPreview(() => ({
    sessionId: 'one', scopeType: 'library', text: 'question', imageCount: 0,
    systemPrompt: savedPrompt(key),
  }), () => new Promise(resolve => resolvers.push(resolve))));
  t.mock.timers.tick(200);
  await flush();
  resolvers[0]({ inputTokens: 500 });
  await flush();
  assert.equal(preview.value.inputTokens, 500);
  await savePrompt('inline', 'Inline only');
  await flush();
  assert.equal(preview.value.inputTokens, 500);
  await savePrompt(key, 'Sidebar prompt');
  await flush();
  assert.equal(preview.value, null);
  t.mock.timers.tick(200);
  await flush();
  await savePrompt(key, null);
  await flush();
  resolvers[1]({ inputTokens: 800 });
  await flush();
  assert.equal(preview.value, null);
  t.mock.timers.tick(200);
  await flush();
  resolvers[2]({ inputTokens: 500 });
  await flush();
  assert.equal(preview.value.inputTokens, 500);
});

test('tree previews include parent and replacement even without a PDF; changing sibling invalidates the estimate', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const calls = [];
  const scope = effectScope();
  const input = shallowRef({ sessionId: 'one', scopeType: 'library', text: 'draft', imageCount: 0,
    parentId: 'first', replaceId: 'original' });
  const preview = scope.run(() => useContextPreview(() => input.value, async (...args) => {
    calls.push(args[5]);
    return { inputTokens: 1500 };
  }));
  t.mock.timers.tick(200);
  await flush();
  assert.equal(calls[0].parentId, 'first');
  assert.equal(calls[0].replaceId, 'original');
  input.value = { ...input.value, parentId: 'second' };
  await nextTick();
  assert.equal(preview.value, null);
  scope.stop();
});
