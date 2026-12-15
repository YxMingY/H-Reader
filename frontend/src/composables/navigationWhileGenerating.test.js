import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { ref } from 'vue';

const appSource = readFileSync(new URL('../App.vue', import.meta.url), 'utf8');
const openBookSource = appSource.match(/^const openBook = async \(book\) => \{[\s\S]*?^};/m)[0];
const goBackSource = appSource.match(/^const goBack = async \(\) => \{[\s\S]*?^};/m)[0];

function setup() {
  const sending = ref(true);
  const calls = [];
  const state = {
    chatPanelRef: ref({ canLeaveSession: () => !sending.value }),
    currentBookTitle: ref('Original'), currentBookPath: ref('/original.pdf'),
    view: ref('reader'), currentPage: ref(3), totalPages: ref(10), pdfSource: ref('original-url'),
    readerRef: ref({ finishReading: async () => calls.push('finish reading'), flushNote: async () => { calls.push('save note'); return true; } }),
    BookService: { LoadPDF: async path => { calls.push(path); return 'cGRm'; } },
    atob, Blob, URL: { createObjectURL: () => 'new-url' },
    alert: message => { throw new Error(message); },
  };
  const methods = new Function(...Object.keys(state), `let bookRequest = 0;\n${openBookSource}\n${goBackSource}\nreturn { openBook, goBack };`)(...Object.values(state));
  return { ...state, ...methods, sending, calls };
}

for (const action of ['openBook', 'goBack']) {
  test(`${action} preserves the current PDF during generation, then works after completion`, async () => {
    const view = setup();
    const book = { title: 'New', path: '/new.pdf' };
    await view[action](book);
    assert.equal(view.view.value, 'reader');
    assert.equal(view.currentBookPath.value, '/original.pdf');
    assert.equal(view.pdfSource.value, 'original-url');
    assert.deepEqual(view.calls, []);
    view.sending.value = false;
    await view[action](book);
    assert.equal(view.currentBookPath.value, action === 'openBook' ? '/new.pdf' : '');
    assert.equal(view.view.value, action === 'openBook' ? 'reader' : 'library');
  });
}

test('return to bookshelf rechecks generation after an asynchronous note save', async () => {
  const view = setup();
  view.sending.value = false;
  let finish;
  view.readerRef.value.flushNote = () => new Promise(resolve => { finish = resolve; });
  const leaving = view.goBack();
  view.sending.value = true;
  finish(true);
  await leaving;
  assert.equal(view.view.value, 'reader');
  assert.equal(view.currentBookPath.value, '/original.pdf');
});

const annotationSource = readFileSync(new URL('./useAnnotationNavigation.js', import.meta.url), 'utf8')
  .replace(/^import .*;\n/gm, '').replace('export function useAnnotationNavigation', 'function useAnnotationNavigation');
const loadAnnotationNavigation = new Function('nextTick', 'setTimeout', `${annotationSource}\nreturn useAnnotationNavigation;`);

for (const scenario of ['generating', 'load-blocked', 'idle']) {
  test(`pin navigation respects the session guard: ${scenario}`, async () => {
    const calls = [];
    const chatOpen = ref(false);
    const navigation = loadAnnotationNavigation(async () => {}, callback => callback())({
      chatOpen,
      chatPanelRef: ref({
        canLeaveSession: () => scenario !== 'generating',
        loadSession: async id => { calls.push(['load', id]); return scenario !== 'load-blocked'; },
        scrollToMessage: index => calls.push(['scroll', index]),
      }),
      toggleChatPanel: () => { chatOpen.value = !chatOpen.value; },
    });
    await navigation.handleNavigateToMessage({ sessionId: 'other', messageIndex: 2 });
    assert.deepEqual(calls, scenario === 'generating' ? [] : scenario === 'load-blocked'
      ? [['load', 'other']] : [['load', 'other'], ['scroll', 2]]);
  });
}

test('the sidebar can still be hidden and shown while an answer is generating', async () => {
  const source = readFileSync(new URL('./useChatPanel.js', import.meta.url), 'utf8')
    .replace(/^import .*;\n/gm, '').replace('export function useChatPanel', 'function useChatPanel');
  const load = new Function('ref', 'nextTick', 'window', 'document', `${source}\nreturn useChatPanel;`);
  const chatOpen = ref(true);
  const panel = load(ref, callback => callback(), { innerWidth: 1200 }, { documentElement: { style: { setProperty() {} } } })({
    chatOpen, chatPanelWidth: ref(400), hasCustomChatWidth: ref(true),
    view: ref('reader'), readerRef: ref(null),
  });
  panel.toggleChatPanel();
  assert.equal(chatOpen.value, false);
  panel.toggleChatPanel();
  assert.equal(chatOpen.value, true);
  assert.match(appSource, /<aside v-show="chatOpen"/);
  const chatSource = readFileSync(new URL('../features/ChatPanel/ChatPanel.vue', import.meta.url), 'utf8');
  assert.match(chatSource, /clearInput, sending\)/);
  assert.match(chatSource, /defineExpose\(\{\s*canLeaveSession,/);
});

test('return waits for the exit page, and a failed write keeps the book open', async () => {
  const view = setup();
  view.sending.value = false;
  let resolveExit;
  view.readerRef.value.finishReading = () => new Promise(resolve => { resolveExit = resolve; });
  const leaving = view.goBack();
  await Promise.resolve();
  assert.equal(view.view.value, 'reader');
  resolveExit();
  await leaving;
  assert.equal(view.view.value, 'library');

  const failed = setup();
  failed.sending.value = false;
  failed.readerRef.value.finishReading = async () => { throw new Error('disk'); };
  await assert.rejects(failed.goBack(), /保存阅读进度失败/);
  assert.equal(failed.view.value, 'reader');
  assert.equal(failed.currentBookPath.value, '/original.pdf');
});

test('a PDF read completing after a book switch cannot replace the new PDF', async () => {
  const view = setup();
  view.sending.value = false;
  let resolveOld;
  view.BookService.LoadPDF = path => path === '/previous.pdf'
    ? new Promise(resolve => { resolveOld = resolve; }) : Promise.resolve('bmV3');
  view.URL.createObjectURL = blob => String(blob.size);
  const old = view.openBook({ title: 'Previous', path: '/previous.pdf' });
  await view.goBack();
  await view.openBook({ title: 'New', path: '/new.pdf' });
  assert.equal(view.pdfSource.value, '3');
  resolveOld('b2xkZHI=');
  await old;
  assert.equal(view.currentBookPath.value, '/new.pdf');
  assert.equal(view.pdfSource.value, '3');
});
