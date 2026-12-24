import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import { computed, createRenderer, onBeforeUnmount, reactive, ref, watch } from 'vue';
import { applyStreamChunks, createStreamEventBuffer } from '../../ChatPanel/composables/streamChunks.js';
import { pdfScreenshotRegions } from '../../ChatPanel/composables/pdfScreenshotRegions.js';

const source = readFileSync(new URL('./useInlineAsk.js', import.meta.url), 'utf8')
  .replace(/^import .*;\n|^export /gm, '');
const load = new Function('computed', 'onBeforeUnmount', 'reactive', 'ref', 'watch', 'Events', 'ChatService',
  'applyStreamChunks', 'createStreamEventBuffer', 'newStreamRequestID', 'pdfScreenshotRegions', 'useChatInput',
  'listenForPdfTools', 'noticePdfMarkerShortcut', 'pdfReadingMode', `const pdfToolLimit = { value: 100 };\n${source}\nreturn useInlineAsk;`);

test('stopping inline answers preserves the composer and ignores callbacks after retry', async () => {
  const handlers = new Map();
  const sent = [];
  const cancelled = [];
  const controllers = [];
  let id = 0;
  let notices = 0;
  const readingMode = ref('encouraged');
  const useInlineAsk = load(computed, onBeforeUnmount, reactive, ref, watch, {
    On(name, callback) {
      handlers.set(name, callback);
      return () => handlers.delete(name);
    },
  }, {
    ListInlineConversations: async () => [],
    CreateInlineConversation: async (path, anchor) => ({ id: 'thread', anchor }),
    StartInlineQuestion: async (...args) => sent.push(args),
    CancelChatQuestion: async requestID => { cancelled.push(requestID); return true; },
  }, applyStreamChunks, createStreamEventBuffer, () => `request-${++id}`, pdfScreenshotRegions,
  () => ({ attachments: ref([]) }), ({ signal }) => { controllers.push(signal); return () => {}; }, () => { notices++; }, readingMode);
  let inline;
  const renderer = createRenderer({ createComment: () => ({}), insert() {}, remove() {},
    parentNode: () => null, nextSibling: () => null });
  const app = renderer.createApp({ setup() {
    inline = useInlineAsk(ref('/test.pdf'), () => ({
      documentId: () => 'pdf',
      inlinePdfContext: anchor => ({ documentId: 'pdf', anchors: [anchor.selection] }),
    }));
    return () => null;
  } });
  app.mount({});
  try {
    const selection = { quote: 'Selected passage' };
    const image = { compressedDataUrl: 'data:image/jpeg;base64,image' };
    inline.openNew({ pageNum: 1, x: 0.5, y: 0.5 }, selection.quote, selection);
    const view = inline.active.value;
    view.question = '  Original question  ';
    view.attachments = [image];
    await inline.send(view);
    assert.equal(sent[0][5].proactive, true);
    const lateChunk = handlers.get('inline_chat_chunk:request-1');
    const lateDone = handlers.get('inline_chat_done:request-1');
    const lateError = handlers.get('inline_chat_error:request-1');
    lateChunk({ data: { sequence: 0, text: 'partial' } });
    assert.equal(view.pending.answer.content, 'partial');
    await inline.stop(view);

    assert.deepEqual(cancelled, ['request-1']);
    assert.equal(controllers[0].aborted, true);
    assert.equal(view.pending, null);
    assert.equal(view.sending, false);
    assert.equal(view.question, '  Original question  ');
    assert.deepEqual(view.attachments, [image]);
    assert.deepEqual(view.anchor.selection, selection);
    assert.deepEqual(view.messages, []);

    readingMode.value = 'allowed';
    await inline.send(view);
    lateChunk({ data: { sequence: 0, text: 'stopped answer' } });
    lateDone({ data: { messages: [{ content: 'stopped answer' }] } });
    lateError({ data: 'stopped error' });
    assert.equal(view.pending.answer.content, '');
    assert.equal(view.error, '');
    assert.deepEqual(sent[1], ['/test.pdf', 'thread', 'Original question', [image.compressedDataUrl],
      'request-2', { documentId: 'pdf', anchors: [selection], imageRegions: [], maxCalls: 100, tools: true, vision: false, proactive: false }]);
    const partial = { role: 'assistant', content: 'new reply', answerStatus: 'length' };
    handlers.get('inline_chat_done:request-2')({ data: { messages: [partial] } });
    assert.equal(view.messages[0].content, 'new reply');
    assert.equal(notices, 1);
    assert.equal(view.question, '');

    view.question = 'Unsent draft';
    view.attachments = [image];
    await inline.send(view, true);
    assert.deepEqual(sent[2], ['/test.pdf', 'thread', '请从上一条回答中断的位置继续，沿用已有的 PDF 资料和引用编号。', [],
      'request-3', null]);
    assert.equal(controllers.length, 2);
    handlers.get('inline_chat_done:request-3')({ data: { messages: [partial, { role: 'assistant', content: 'continued' }] } });
    assert.equal(view.messages.at(-1).content, 'continued');
    assert.equal(view.question, 'Unsent draft');
    assert.deepEqual(view.attachments, [image]);
    await inline.send(view, true);
    assert.equal(sent.length, 3);
  } finally { app.unmount(); }
});
