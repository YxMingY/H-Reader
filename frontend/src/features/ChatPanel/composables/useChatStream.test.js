import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { createRenderer, ref, watch, onBeforeUnmount } from 'vue';
import { pdfScreenshotRegions } from './pdfScreenshotRegions.js';
import { applyStreamChunks, createStreamEventBuffer } from './streamChunks.js';

// Substitute only the desktop bridge; run the production composable in a Vue scope.
const source = readFileSync(new URL('./useChatStream.js', import.meta.url), 'utf8')
  .replace(/^import .*;\n/gm, '').replace('export function useChatStream', 'function useChatStream');
const load = new Function('ref', 'watch', 'onBeforeUnmount', 'Events', 'ChatService',
  'listenForPdfTools', 'createStreamEventBuffer', 'newStreamRequestID', 'pdfScreenshotRegions', 'applyStreamChunks', `const pdfToolLimit = { value: 100 }, preferences = { whenSaved: async () => {} }, listenForShelfTools = () => () => {};\n${source}\nreturn useChatStream;`);

for (const mode of ['insert', 'ask', 'explain']) {
  for (const tools of [true, false]) {
    test(`${mode} sends selection without pre-reading, PDF tools ${tools ? 'on' : 'off'}`, async () => {
      const sent = [];
      let reads = 0;
      const useChatStream = load(ref, watch, onBeforeUnmount, { On: () => () => {} }, {
        StreamPdfSessionQuestion: async request => sent.push(request),
        CancelChatQuestion: async () => true,
      }, () => () => {}, createStreamEventBuffer, () => 'request', pdfScreenshotRegions, applyStreamChunks);
      const anchor = { documentId: 'document', quote: 'unique selected words', regions: [{ page: 5,
        rects: [[40, 600, 160, 612]], part: 'left', layout: 'left-right' }] };
      const messages = ref([]);
      const draft = ref('My question');
      const draftAnchor = ref(mode === 'insert' ? [anchor] : []);
      const attachments = ref([]);
      const error = ref('');
      let chat;
      const renderer = createRenderer({ createComment: () => ({}), insert() {}, remove() {},
        parentNode: () => null, nextSibling: () => null });
      const app = renderer.createApp({ setup() {
        chat = useChatStream(ref('session'), ref(false), messages, error, async () => {}, async () => {},
          async () => {}, async () => {}, { scopeType: 'book', bookPath: '/test.pdf', readerRef: {
            getPdfDocumentId: () => 'document', totalPages: 10, executePdfTool() {},
            readInitialPdfPage() { reads++; throw new Error('must not read'); },
          } }, draft, attachments, draftAnchor, ref(tools), ref(true));
        return () => null;
      } });
      app.mount({});
      try {
        await chat.sendMessage(mode === 'insert' ? {} : {
          content: mode === 'explain' ? '解释以下内容' : 'My question',
          pdfAnchor: anchor, includeAttachments: false,
        });
        assert.equal(error.value, '');
        assert.equal(sent.length, 1);
        assert.equal(Object.hasOwn(sent[0], 'initial'), false);
        assert.deepEqual(sent[0].anchors, [anchor]);
        assert.equal(sent[0].maxCalls, 100);
        assert.equal(sent[0].tools, tools);
        assert.equal(sent[0].vision, tools);
        assert.equal(reads, 0);
        assert.equal(messages.value[0].pdfAnchors[0].quote, anchor.quote);
        assert.doesNotMatch(sent[0].message, /unique selected words/);
        if (mode === 'insert') {
          assert.equal(draft.value, '');
          assert.deepEqual(draftAnchor.value, []);
        }
      } finally { app.unmount(); }
    });
  }
}

function mountSender(anchors, sendRequest = async () => {}, initialAttachments = [], options = {}) {
  const sent = [];
  const cancelled = [];
  const events = new Map();
  let requestNumber = 0;
  const useChatStream = load(ref, watch, onBeforeUnmount, { On(name, handler) {
    events.set(name, handler);
    return () => events.delete(name);
  } }, {
    StreamPdfSessionQuestion: async request => { sent.push(request); await sendRequest(request); },
    StreamTreeQuestion: async (scope, path, request) => sent.push({ scope, path, ...request }),
    StreamShelfSessionQuestion: async (library, folder, request) => sent.push({ library, folder, ...request }),
    LoadSessionPath: options.loadPath,
    CancelChatQuestion: async id => { cancelled.push(id); return true; },
  }, () => () => {}, createStreamEventBuffer, () => `request-${++requestNumber}`, pdfScreenshotRegions, applyStreamChunks);
  const messages = ref([]);
  const sending = ref(false);
  const draft = ref('Compare these selections');
  const attachments = ref(initialAttachments);
  const selections = ref(anchors);
  const error = ref('');
  let chat;
  const renderer = createRenderer({ createComment: () => ({}), insert() {}, remove() {},
    parentNode: () => null, nextSibling: () => null });
  const app = renderer.createApp({ setup() {
    chat = useChatStream(ref('session'), sending, messages, error, options.reload || (async () => {}), async () => {},
      options.scroll || (async () => {}), async () => {}, options.props || { scopeType: 'book', bookPath: '/test.pdf', readerRef: {
        getPdfDocumentId: () => 'document', totalPages: 10, executePdfTool() {},
      } }, draft, attachments, selections, ref(options.tools ?? true), ref(false), ref(options.shelfAllowed));
    return () => null;
  } });
  app.mount({});
  return { app, chat, sent, cancelled, events, messages, draft, attachments, selections, error, sending };
}

const multipleAnchors = [1, 3].map(page => ({ documentId: 'document', quote: `quote ${page}`,
  regions: [{ page, coordinateSpace: 'percent', rects: [[10,20,45,30]], part: 'left' }] }));

test('screenshot indices follow the outgoing image order with ordinary images between them', () => {
  const first = { documentId: 'document', page: 1, rectPercent: [10, 20, 40, 45] };
  const second = { documentId: 'document', page: 2, rectPercent: [30, 40, 60, 80] };
  const attachments = [{ screenshotRegion: first }, {}, { screenshotRegion: second }];
  assert.deepEqual(pdfScreenshotRegions(attachments, 'document'), [
    { imageIndex: 1, page: 1, rectPercent: first.rectPercent },
    { imageIndex: 3, page: 2, rectPercent: second.rectPercent },
  ]);
  assert.deepEqual(pdfScreenshotRegions(attachments.slice(1), 'document'), [
    { imageIndex: 2, page: 2, rectPercent: second.rectPercent },
  ]);
  assert.throws(() => pdfScreenshotRegions(attachments, 'another-document'), /截图已失效/);
});

test('sending preserves every selection in both the request and visible message', async () => {
  const view = mountSender(multipleAnchors);
  try {
    await view.chat.sendMessage();
    assert.equal(view.error.value, '');
    assert.deepEqual(view.sent[0].anchors, multipleAnchors);
    assert.deepEqual(view.messages.value[0].pdfAnchors, multipleAnchors);
    assert.deepEqual(view.selections.value, []);
  } finally { view.app.unmount(); }
});

test('an immediate question uses its own selection and keeps the accumulated draft', async () => {
  const view = mountSender(multipleAnchors);
  const immediate = { ...multipleAnchors[0], quote: 'immediate quote' };
  try {
    await view.chat.sendMessage({ content: 'Explain this', pdfAnchor: immediate, includeAttachments: false });
    assert.deepEqual(view.sent[0].anchors, [immediate]);
    assert.deepEqual(view.selections.value, multipleAnchors);
    assert.equal(view.draft.value, 'Compare these selections');
  } finally { view.app.unmount(); }
});

for (const failure of ['request rejected', 'stream interrupted']) {
  test(`a failed send restores the composer for editing and retry: ${failure}`, async () => {
    const oldImage = { compressedDataUrl: 'data:image/png;base64,old' };
    const newImage = { compressedDataUrl: 'data:image/png;base64,new' };
    const newAnchor = { ...multipleAnchors[0], quote: 'new selection' };
    let requests = 0;
    const view = mountSender(multipleAnchors, async () => {
      if (++requests !== 1) return;
      view.draft.value = 'New draft';
      view.attachments.value.push(newImage);
      view.selections.value.push(newAnchor);
      if (failure === 'request rejected') throw new Error(failure);
    }, [oldImage]);
    const saved = [{ role: 'user', content: 'Compare these selections' },
      { role: 'assistant', content: 'Saved answer' }];
    view.messages.value = [...saved];
    try {
      await view.chat.sendMessage();
      if (failure === 'stream interrupted') {
        view.messages.value.at(-1).content = 'Partial answer';
        view.chat.onStreamError({ data: failure });
      }
      assert.match(view.error.value, new RegExp(failure));
      assert.equal(view.sending.value, false);
      assert.deepEqual(view.messages.value, saved);
      assert.equal(view.draft.value, 'Compare these selections\nNew draft');
      assert.deepEqual(view.attachments.value, [oldImage, newImage]);
      assert.deepEqual(view.selections.value, [...multipleAnchors, newAnchor]);

      view.draft.value = 'Edited question';
      await view.chat.sendMessage();
      assert.equal(view.error.value, '');
      assert.equal(view.sent[1].message, 'Edited question');
      assert.deepEqual(view.sent[1].images, [oldImage.compressedDataUrl, newImage.compressedDataUrl]);
      assert.deepEqual(view.sent[1].anchors, [...multipleAnchors, newAnchor]);
    } finally { view.app.unmount(); }
  });
}

test('all selections are checked against the active PDF before sending', async t => {
  t.mock.method(console, 'error', () => {});
  const anchors = [multipleAnchors[0], { ...multipleAnchors[1], documentId: 'other' }];
  const view = mountSender(anchors);
  try {
    await view.chat.sendMessage();
    assert.match(view.error.value, /选区已失效/);
    assert.equal(view.sent.length, 0);
    assert.deepEqual(view.selections.value, anchors);
  } finally { view.app.unmount(); }
});

for (const outcome of ['success', 'failure', 'switched-book']) {
  test(`saved replies refresh restored pins only in the originating book: ${outcome}`, async () => {
    let refreshes = 0;
    const useChatStream = load(ref, watch, onBeforeUnmount, { On: () => () => {} }, {
      StreamTreeQuestion: async () => {},
      CancelChatQuestion: async () => true,
    }, () => () => {}, createStreamEventBuffer, () => 'pin-request', pdfScreenshotRegions, applyStreamChunks);
    const props = { scopeType: 'book', bookPath: '/test.pdf', readerRef: {
      loadAnnotations: async () => { refreshes++; },
    } };
    let chat;
    const renderer = createRenderer({ createComment: () => ({}), insert() {}, remove() {},
      parentNode: () => null, nextSibling: () => null });
    const app = renderer.createApp({ setup() {
      chat = useChatStream(ref('session'), ref(false), ref([]), ref(''), async () => {},
        async () => {}, async () => {}, async () => {}, props, ref('edited question'),
        ref([]), ref([]), ref(false), ref(false));
      return () => null;
    } });
    app.mount({});
    try {
      await chat.sendMessage();
      if (outcome === 'failure') {
        await chat.onStreamError({ data: 'test failure' });
      } else {
        if (outcome === 'switched-book') props.bookPath = '/other.pdf';
        await chat.onStreamDone({ data: 'edited answer' });
      }
      assert.equal(refreshes, outcome === 'success' ? 1 : 0);
    } finally { app.unmount(); }
  });
}


for (const outcome of ['success', 'stream-error', 'request-error']) {
  test(`generation navigation lock is released after ${outcome}`, async t => {
    t.mock.method(console, 'error', () => {});
    const view = mountSender(multipleAnchors, async () => {
      if (outcome === 'request-error') throw new Error('request failed');
    });
    try {
      assert.equal(view.sending.value, false);
      await view.chat.sendMessage();
      if (outcome !== 'request-error') {
        assert.equal(view.sending.value, true);
        if (outcome === 'success') await view.chat.onStreamDone({ data: 'answer' });
        else await view.chat.onStreamError({ data: 'stream failed' });
      }
      assert.equal(view.sending.value, false);
    } finally { view.app.unmount(); }
  });
}

test('shared stream processing replaces retry text and clears status when ordered text arrives', () => {
  const accept = createStreamEventBuffer();
  const answer = { content: '', status: '思考中' };
  applyStreamChunks(answer, accept({ sequence: 0, text: 'partial' }));
  applyStreamChunks(answer, accept({ sequence: 2, text: 'final' }));
  assert.deepEqual(answer, { content: 'partial', status: '' });
  applyStreamChunks(answer, accept({ sequence: 1, text: '', status: '正在重试', reset: true }));
  assert.deepEqual(answer, { content: 'final', status: '' });
});


test('tool narration survives a reset and the saved message restores a missed chunk', async () => {
  const view = mountSender(multipleAnchors);
  try {
    await view.chat.sendMessage();
    await view.chat.onStreamChunk({ data: { sequence: 0, text: 'Checking PDF' } });
    await view.chat.onStreamChunk({ data: { sequence: 1, text: '', reset: true, narration: 'Checking PDF' } });
    const answer = view.messages.value.at(-1);
    assert.equal(answer.content, '');
    assert.deepEqual(answer.toolNarration, ['Checking PDF']);
    await view.chat.onStreamDone({ data: {
      role: 'assistant', content: 'Partial answer', answerStatus: 'length',
      toolNarration: ['Checking PDF', 'Read next page'],
    } });
    assert.equal(answer.content, 'Partial answer');
    assert.equal(answer.answerStatus, 'length');
    assert.deepEqual(answer.toolNarration, ['Checking PDF', 'Read next page']);
  } finally { view.app.unmount(); }
});

test('empty answer restores the composer and exposes retry', async () => {
  const view = mountSender(multipleAnchors);
  try {
    const text = view.draft.value;
    await view.chat.sendMessage();
    view.chat.onStreamError({ data: { message: '模型没有返回正文，请重试', retryable: true } });
    assert.equal(view.chat.retryableAnswer.value, true);
    assert.equal(view.draft.value, text);
    assert.equal(view.messages.value.length, 0);
  } finally { view.app.unmount(); }
});

test('stopping restores text, attachments and selections and ignores callbacks from the previous attempt', async () => {
  const image = { compressedDataUrl: 'data:image/png;base64,picture' };
  const view = mountSender(multipleAnchors, undefined, [image]);
  try {
    await view.chat.sendMessage();
    const lateChunk = view.events.get('chat_chunk:request-1');
    const lateDone = view.events.get('chat_done:request-1');
    const lateError = view.events.get('chat_stream_error:request-1');
    await lateChunk({ data: { sequence: 0, text: 'partial' } });
    assert.equal(view.messages.value.at(-1).content, 'partial');

    await view.chat.stopMessage();
    assert.deepEqual(view.cancelled, ['request-1']);
    assert.deepEqual(view.messages.value, []);
    assert.equal(view.draft.value, 'Compare these selections');
    assert.deepEqual(view.attachments.value, [image]);
    assert.deepEqual(view.selections.value, multipleAnchors);
    assert.equal(view.sending.value, false);

    await view.chat.sendMessage();
    await lateChunk({ data: { sequence: 0, text: 'stopped reply' } });
    await lateDone({ data: 'stopped reply' });
    await lateError({ data: 'stopped error' });
    assert.equal(view.messages.value.at(-1).content, '');
    assert.equal(view.sending.value, true);
    assert.equal(view.error.value, '');
    assert.deepEqual(view.sent[1], { ...view.sent[0], requestId: 'request-2' });
    await view.chat.stopMessage();
  } finally { view.app.unmount(); }
});

test('inline requests stream independently, use the selected parent and reload only the index', async () => {
  const reloads = [];
  const image = { compressedDataUrl: 'unrelated' };
  const props = { scopeType: 'book', bookPath: '/test.pdf', currentPage: 5, readerRef: {
    getPdfDocumentId: () => 'document', totalPages: 10, executePdfTool() {},
  } };
  const view = mountSender(multipleAnchors, undefined, [image], {
    props, reload: async (...args) => reloads.push(args),
    scroll: () => assert.fail('inline traffic must not scroll the main path'),
  });
  try {
    const history = [{ nodeId: 'tip', role: 'assistant', content: 'untouched' }];
    view.messages.value = history;
    const ask = { parentId: 'earlier', quote: 'word', quoteAnchor: { start: 8, end: 12, prefix: 'another ', suffix: '' }, kind: 'inline', content: 'what?' };
    await view.chat.sendMessage(ask);
    const request = view.sent[0];
    assert.equal(request.parentId, 'earlier');
    assert.equal(request.kind, 'inline');
    assert.equal(request.quote, 'word');
    assert.deepEqual(request.quoteAnchor, ask.quoteAnchor);
    assert.equal(request.tools, true);
    assert.equal(request.readingPage, 5);
    assert.deepEqual(request.images, []);
    assert.deepEqual(request.anchors, []);
    await view.chat.onStreamChunk({ data: { sequence: 0, text: 'partial' } });
    assert.equal(view.chat.inlineAnswer.value.content, 'partial');
    await view.chat.onStreamDone({ data: { content: 'answer', nodeId: 'aside' } });
    assert.deepEqual(reloads, [['session', { afterSend: true, keepSelection: true, tipId: 'aside', treeOnly: true }]]);
    props.currentPage = 7;
    await view.chat.sendMessage({ ...ask, parentId: 'aside' });
    assert.equal(view.sent[1].readingPage, 7);
    assert.equal(view.sent[1].parentId, 'aside');
    view.chat.onStreamError({ data: { message: 'failed', retryable: true } });
    assert.equal(view.chat.inlineError.value, 'failed');
    assert.equal(view.error.value, '');
    assert.equal(view.draft.value, 'Compare these selections');
    assert.deepEqual(view.selections.value, multipleAnchors);
    assert.deepEqual(view.attachments.value, [image]);
    assert.deepEqual(view.messages.value, history);
  } finally { view.app.unmount(); }
});

test('library replacement keeps the original path until the new node is saved', async () => {
  const view = mountSender([], undefined, [], { props: { scopeType: 'library', currentPage: 30 } });
  try {
    await view.chat.sendMessage({ parentId: '$root', replaceId: 'old' });
    assert.equal(view.sent[0].scope, 'library');
    assert.equal(view.sent[0].path, '');
    assert.equal(view.sent[0].readingPage, undefined);
    assert.equal(view.sent[0].parentId, '$root');
    assert.equal(view.sent[0].replaceId, 'old');
    view.chat.onStreamError({ data: 'not saved' });
    assert.equal(view.draft.value, 'Compare these selections');
  } finally { view.app.unmount(); }
});

test('tools-off pin callbacks locate the saved user on the exact returned path', async () => {
  const saved = [];
  const loads = [];
  const view = mountSender([], undefined, [], {
    tools: false, props: { scopeType: 'book', bookPath: '/test.pdf', currentPage: 9, readerRef: {
      getPdfDocumentId: () => 'document', totalPages: 10, executePdfTool() {},
    } },
    loadPath: async (...args) => {
      loads.push(args);
      return { messages: [{}, {}, { role: 'user', nodeId: 'answer', content: 'saved' }, { role: 'assistant' }] };
    },
  });
  try {
    await view.chat.sendMessage({ parentId: 'branch', onSaved: pin => saved.push(pin) });
    assert.equal(view.sent[0].readingPage, 9);
    assert.equal(view.sent[0].tools, false);
    assert.equal(view.sent[0].parentId, 'branch');
    await view.chat.onStreamDone({ data: { content: 'ok', nodeId: 'answer' } });
    assert.deepEqual(loads, [['book', '/test.pdf', 'session', 'answer']]);
    assert.deepEqual(saved, [{ sessionId: 'session', nodeId: 'answer', messageIndex: 2, content: 'saved' }]);
  } finally { view.app.unmount(); }
});

test('stopped drawing remains readable outside persisted conversation', async () => {
  const view = mountSender(multipleAnchors);
  try {
    const draft = view.draft.value;
    await view.chat.sendMessage();
    const text = '图示\n```svg\n<svg>';
    await view.chat.onStreamChunk({ data: { sequence: 0, text } });
    await view.chat.stopMessage();
    assert.equal(view.chat.interrupted.value.content, text);
    assert.equal(view.messages.value.length, 0);
    assert.equal(view.draft.value, draft);
  } finally { view.app.unmount(); }
});

test('completion associates transient timing with the saved sidebar answer only', async () => {
  const view = mountSender(multipleAnchors);
  try {
    await view.chat.sendMessage();
    const timing = { textSpanMs: 730, firstTextMs: 1234, totalMs: 2200 };
    await view.events.get('chat_done:request-1')({ data: { nodeId: 'answer', content: 'ok', timing } });
    assert.deepEqual(view.chat.lastTiming.value, { nodeId: 'answer', ...timing });
    assert.ok(view.messages.value.every(message => !message.timing));
  } finally { view.app.unmount(); }
});

test('first text is applied before completion after out-of-order tool status', async () => {
  const view = mountSender(multipleAnchors);
  try {
    await view.chat.sendMessage();
    const chunk = view.events.get('chat_chunk:request-1');
    await chunk({ data: { sequence: 1, text: '首' } });
    assert.equal(view.messages.value.at(-1).content, '');
    await chunk({ data: { sequence: 0, text: '', status: '等待' } });
    assert.equal(view.messages.value.at(-1).content, '首');
    assert.equal(view.sending.value, true);
    assert.equal(view.messages.value.at(-1).status, '');
  } finally { view.app.unmount(); }
});

test('visible reasoning stays separate from Markdown across reordered and duplicate events', () => {
  const accept = createStreamEventBuffer();
  const answer = { content: '' };
  const push = (sequence, fields) => applyStreamChunks(answer, accept({ sequence, text: '', ...fields }));
  push(0, { reasoning: 'first', status: '正在思考' });
  push(2, { text: '**answer**' });
  assert.equal(answer.reasoning, 'first');
  assert.equal(answer.content, '');
  assert.equal(answer.status, '正在思考');
  push(1, { reasoning: ' second' });
  push(1, { reasoning: ' second' });
  assert.equal(answer.reasoning, 'first second');
  assert.equal(answer.content, '**answer**');
  assert.equal(answer.status, '');
});

test('inline images and replacement use only the inline request, with owner-specific cancellation', async () => {
  const main = { compressedDataUrl: 'main' };
  const view = mountSender(multipleAnchors, undefined, [main]);
  try {
    await view.chat.sendMessage({ kind: 'inline', parentId: 'a', replaceId: 'b', content: 'edit',
      inlineAttachments: [{ compressedDataUrl: 'inline' }] });
    assert.deepEqual(view.sent[0].images, ['inline']);
    assert.equal(view.sent[0].replaceId, 'b');
    assert.equal(view.sent[0].parentId, 'a');
    await view.chat.stopMessage();
    assert.deepEqual(view.cancelled, []);
    await view.chat.stopMessage(true);
    assert.deepEqual(view.cancelled, ['request-1']);
    assert.deepEqual(view.attachments.value, [main]);
    assert.deepEqual(view.selections.value, multipleAnchors);
    assert.equal(view.draft.value, 'Compare these selections');
    await view.chat.sendMessage({ kind: 'inline', parentId: 'b', content: 'continue', reuseContext: true });
    assert.equal(view.sent[1].parentId, 'b');
    assert.equal(view.sent[1].scope, 'book');
    assert.deepEqual(view.sent[1].images, []);
    view.chat.onStreamError({ data: 'failure' });
    await view.chat.sendMessage();
    await view.chat.stopMessage(true);
    assert.deepEqual(view.cancelled, ['request-1']);
    assert.equal(view.sending.value, true);
  } finally { view.app.unmount(); }
});

test('inline shelf and global requests respect the existing grant and folder', async () => {
  for (const globalChats of [false, true]) {
    for (const shelfAllowed of [false, true]) {
      const props = { scopeType: 'library', globalChats, shelfId: globalChats ? '' : 'library', shelfFolder: 'papers' };
      const view = mountSender([], undefined, [], { props, shelfAllowed });
      try {
        await view.chat.sendMessage({ kind: 'inline', content: 'question', parentId: 'a' });
        const request = view.sent[0];
        assert.equal(request.tools, shelfAllowed ? true : undefined);
        assert.equal(request.folder, shelfAllowed ? (globalChats ? '' : 'papers') : undefined);
        assert.equal(request.library, shelfAllowed ? props.shelfId : undefined);
        assert.equal(request.readingPage, undefined);
      } finally { view.app.unmount(); }
    }
  }
});
