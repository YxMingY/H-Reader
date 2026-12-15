import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { computed, createRenderer, nextTick, onBeforeUnmount, reactive, ref, watch } from 'vue';
import { createSyncRefresh } from './syncRefresh.js';

// Run the production composables with a controllable Wails bridge.
function mount(t, name, services, ...args) {
  const feature = name === 'useSession' ? 'ChatPanel' : 'Reader';
  const file = new URL(`../features/${feature}/composables/${name}.js`, import.meta.url);
  const source = readFileSync(file, 'utf8').replace(/^import .*;\n|^export /gm, '');
  const deps = { computed, onBeforeUnmount, reactive, ref, watch, ...services };
  const use = new Function(...Object.keys(deps), source + '\nreturn ' + name)(...Object.values(deps));
  const renderer = createRenderer({ createComment: () => ({}), insert() {}, remove() {},
    parentNode: () => null, nextSibling: () => null });
  let result;
  const app = renderer.createApp({ setup() { result = use(...args); return () => null; } });
  app.mount({});
  t.after(() => app.unmount());
  return result;
}

function queue(refresh) {
  return createSyncRefresh({ readVersion: async () => 1, refresh, onError: error => { throw error; } });
}
const notice = { DisplayVersion: 1, Records: [] };
const marker = { id: 'a', pageNum: 2, x: 0.3, y: 0.4 };
function inline(t, ChatService) {
  return mount(t, 'useInlineAsk', { ChatService, useChatInput: () => ({ attachments: ref([]) }) }, ref('book'));
}

for (const ids of [null, ['a', 'b']]) {
  test('remote deletion retains each collapsed inline draft: ' + (ids ? 'notice' : 'resume'), async t => {
    const other = { ...marker, id: 'b' };
    let stored = [marker, other];
    const ask = inline(t, { ListInlineConversations: async () => stored,
      LoadInlineConversation: async () => ({ anchor: marker, messages: ['old'] }) });
    await nextTick();
    for (const item of stored) {
      ask.openSaved(item);
      await nextTick();
      ask.active.value.question = item.id;
      ask.active.value.attachments.push({ id: item.id });
      ask.close();
    }
    stored = [];
    await ask.refreshSynchronized(ids);
    assert.equal(ask.markers.value.length, 0);
    assert.equal(ask.active.value, null);
    assert.equal(ask.hasPendingInlineWork(), true);
    assert.equal(ask.recoveredDrafts.value.length, 2);
    for (const draft of [...ask.recoveredDrafts.value]) {
      const remaining = ask.recoveredDrafts.value.length;
      ask.restoreDraft(draft);
      const view = ask.active.value;
      assert.equal(view.id, '');
      assert.equal(view.messages.length, 0);
      assert.equal(view.attachments[0].id, view.question);
      ask.close();
      assert.equal(ask.recoveredDrafts.value.length, remaining);
      ask.restoreDraft(draft);
      view.question = '';
      view.attachments = [];
      ask.close();
    }
    assert.equal(ask.hasPendingInlineWork(), false);
    assert.equal(ask.recoveredDrafts.value.length, 0);
  });
}

test('a stale highlight load cannot undo a sync in the same book', async t => {
  const old = Promise.withResolvers();
  let calls = 0;
  const data = id => [{ id, rects: [{ pageNum: 1 }] }];
  const view = mount(t, 'useHighlights', { HighlightService: {
    GetHighlights: async () => ++calls === 1 ? old.promise : data('new'),
  } }, ref('book'), ref(null));
  const q = queue(view.refreshHighlights);
  await q.committed(notice);
  old.resolve(data('old'));
  await old.promise;
  await q.resume();
  assert.equal(view.highlightsByPage.value.get(1)[0].id, 'new');
  assert.equal(calls, 2);
});

test('a late initial load cannot restore a deleted pin', async t => {
  const old = Promise.withResolvers();
  let calls = 0;
  const view = mount(t, 'useAnnotations', { AnnotationService: {
    GetAnnotations: async () => ++calls === 1 ? old.promise : [],
  } }, ref('book'));
  const initial = view.loadAnnotations();
  await view.loadAnnotations(true);
  old.resolve([{ id: 'deleted' }]);
  await initial;
  assert.deepEqual(view.annotations.value, []);
});

test('background session list wins over older foreground read without leaving loading set', async t => {
  const old = Promise.withResolvers();
  let calls = 0;
  const view = mount(t, 'useSession', { ChatService: {
    ListSessions: async () => ++calls === 1 ? old.promise : [{ session_id: 'new' }],
  } }, { scopeType: 'book', bookKey: 'book' }, ref('book'), ref(''));
  const initial = view.refreshSessions();
  await view.refreshSessions({ background: true });
  old.resolve([]);
  await initial;
  assert.equal(view.sessions.value[0]?.session_id, 'new');
  assert.equal(view.loadingSessions.value, false);
});

test('inline list refresh during opening keeps unrelated markers and omits deleted ones', async t => {
  const old = Promise.withResolvers();
  let calls = 0;
  const ask = inline(t, { ListInlineConversations: async () =>
    ++calls === 1 ? old.promise : [{ ...marker, id: 'b' }] });
  await ask.refreshSynchronized(null);
  old.resolve([marker]);
  await old.promise;
  await nextTick();
  assert.deepEqual(ask.markers.value.map(m => m.id), ['b']);
});

test('inline details refresh supersedes an unfinished open', async t => {
  const old = Promise.withResolvers();
  let calls = 0;
  const ask = inline(t, { ListInlineConversations: async () => [marker],
    LoadInlineConversation: async () => ++calls === 1 ? old.promise : { anchor: marker, messages: ['new'] } });
  await nextTick();
  ask.openSaved(marker);
  const q = queue(() => ask.refreshSynchronized(['a']));
  await q.committed(notice);
  old.resolve({ anchor: marker, messages: ['old'] });
  await old.promise;
  await q.resume();
  assert.deepEqual(ask.active.value.messages, ['new']);
  assert.equal(ask.active.value.loading, false);
});

test('sync keeps an open inline editor mounted and preserves edits during the read', async t => {
  const fresh = Promise.withResolvers();
  const started = Promise.withResolvers();
  let calls = 0;
  const ask = inline(t, {
    ListInlineConversations: async () => [marker],
    LoadInlineConversation: async () => {
      if (++calls === 1) return { anchor: marker, messages: ['old'] };
      started.resolve();
      return fresh.promise;
    },
  });
  await nextTick();
  ask.openSaved(marker);
  await nextTick();
  const view = ask.active.value;
  view.question = 'draft';
  const refresh = ask.refreshSynchronized(['a']);
  await started.promise;
  assert.equal(view.loaded, true);
  assert.equal(view.loading, true);
  view.question += ' edit';
  fresh.resolve({ anchor: marker, messages: ['new'] });
  await refresh;
  assert.equal(ask.active.value, view);
  assert.equal(view.question, 'draft edit');
  assert.deepEqual(view.messages, ['new']);
  assert.equal(view.loading, false);
});

test('return during BeginReading propagates a failed close and retries with the same token and zero page', async t => {
  const opening = Promise.withResolvers();
  const calls = [];
  const view = mount(t, 'useReadingProgress', { BookService: {
    BeginReading: () => opening.promise,
    EndReading: async (...args) => { calls.push(args); if (calls.length === 1) throw Error('disk'); },
  } }, ref('book'), ref(3), ref(null));
  view.markPdfLoaded();
  const start = view.restoreProgress();
  const close = view.finishReading();
  opening.resolve({ Token: 'token', State: { Page: 7 } });
  await assert.rejects(close, /disk/);
  assert.equal(await start, 1);
  await view.finishReading();
  assert.deepEqual(calls, [['token', 0], ['token', 0]]);
});

test('normal exit saves the last visible page once', async t => {
  const calls = [];
  const page = ref(7);
  const view = mount(t, 'useReadingProgress', { BookService: {
    BeginReading: async () => ({ Token: 'ok', State: { Page: 7 } }),
    TrackReadingPage: async () => {},
    EndReading: async (...args) => calls.push(args),
  } }, ref('book'), page, ref(null));
  await view.restoreProgress();
  view.markPdfLoaded();
  view.setupAutoSave();
  page.value = 3;
  await Promise.all([view.finishReading(), view.finishReading()]);
  assert.deepEqual(calls, [['ok', 3]]);
});
