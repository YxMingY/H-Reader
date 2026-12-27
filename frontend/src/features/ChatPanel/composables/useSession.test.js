import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { ref } from 'vue';

const source = readFileSync(new URL('./useSession.js', import.meta.url), 'utf8')
  .replace(/^import .*;\n/gm, '').replace('export function useSession', 'function useSession');
const load = new Function('ref', 'ChatService', 'showNotice', `${source}\nreturn useSession;`);

function setup(overrides = {}) {
  const calls = [];
  const notices = [];
  const sending = ref(false);
  const bridge = {
    LoadSession: async (...args) => {
      calls.push(['load', ...args]);
      return { summary: { session_id: args[2] }, messages: [{ role: 'user', content: 'loaded' }] };
    },
    CreateSession: async (...args) => { calls.push(['create', ...args]); return { session_id: 'new' }; },
    DeleteSession: async (...args) => calls.push(['delete', ...args]),
    ...overrides,
  };
  const bookPath = ref('/test.pdf');
  const session = load(ref, bridge, message => notices.push(message))(
    { scopeType: 'book' }, bookPath, ref(''),
    async () => calls.push(['scroll']), () => {}, () => calls.push(['clear']), sending,
  );
  session.activeSessionId.value = 'current';
  session.messages.value = [{ role: 'assistant', content: 'partial answer' }];
  return { session, sending, calls, notices, bookPath };
}

for (const action of ['return', 'switch', 'create', 'delete']) {
  test(`generation blocks ${action} without clearing the current answer`, async () => {
    const view = setup();
    view.sending.value = true;
    const actions = {
      return: () => view.session.backToSessions(),
      switch: () => view.session.loadSession('other'),
      create: () => view.session.createSessionAndEnter(),
      delete: () => view.session.deleteSession('current'),
    };
    await actions[action]();
    assert.equal(view.session.activeSessionId.value, 'current');
    assert.equal(view.session.messages.value[0].content, 'partial answer');
    assert.deepEqual(view.calls, []);
    assert.deepEqual(view.notices, ['正在生成回答，请稍后再离开']);
  });
}

test('navigation is restored when generation ends', async () => {
  const view = setup();
  view.sending.value = true;
  assert.equal(view.session.canLeaveSession(), false);
  view.sending.value = false;
  assert.equal(await view.session.loadSession('other'), true);
  assert.equal(view.session.activeSessionId.value, 'other');
  view.session.backToSessions();
  assert.equal(view.session.activeSessionId.value, '');
  assert.deepEqual(view.session.messages.value, []);
  await view.session.createSessionAndEnter();
  assert.equal(view.session.activeSessionId.value, 'new');
});

test('a previously requested session cannot replace a newly started answer', async () => {
  let finish;
  const view = setup({ LoadSession: () => new Promise(resolve => { finish = resolve; }) });
  const loading = view.session.loadSession('other');
  view.sending.value = true;
  finish({ summary: { session_id: 'other' }, messages: [] });
  assert.equal(await loading, false);
  assert.equal(view.session.activeSessionId.value, 'current');
  assert.equal(view.session.messages.value[0].content, 'partial answer');
});

test('the first send can still create a session after marking itself as sending', async () => {
  const view = setup();
  view.session.activeSessionId.value = '';
  view.sending.value = true;
  assert.equal((await view.session.createSession()).session_id, 'new');
  assert.equal(view.calls[0][0], 'create');
});

test('returning from a newly created empty session removes its summary', async () => {
  const view = setup({
    LoadSession: async (_scope, _path, id) => ({ summary: { session_id: id }, messages: [] }),
    DeleteEmptySession: async (...args) => { view.calls.push(['discard', ...args]); return true; },
  });
  await view.session.createSessionAndEnter();
  await view.session.backToSessions();
  assert.deepEqual(view.calls.find(([action]) => action === 'discard'), ['discard', 'book', '/test.pdf', 'new']);
  assert.equal(view.session.activeSessionId.value, '');
  assert.deepEqual(view.session.sessions.value, []);
});

test('returning from a new session with messages leaves it in the list', async () => {
  const view = setup({
    LoadSession: async (_scope, _path, id) => ({ summary: { session_id: id }, messages: [] }),
    DeleteEmptySession: async () => assert.fail('a nonempty session should never be discarded'),
  });
  await view.session.createSessionAndEnter();
  view.session.messages.value.push({ role: 'user', content: 'saved' });
  await view.session.backToSessions();
  assert.equal(view.session.activeSessionId.value, '');
  assert.equal(view.session.sessions.value[0].session_id, 'new');
});

test('background reads from an old book leave the new book session intact', async () => {
  let finishList;
  let finishDetail;
  const { session, bookPath } = setup({
    ListSessions: () => new Promise(resolve => { finishList = resolve; }),
    LoadSession: () => new Promise(resolve => { finishDetail = resolve; }),
  });
  const list = session.refreshSessions({ background: true });
  const detail = session.loadSession('current', { background: true, preserveScroll: true });
  bookPath.value = '/other.pdf';
  session.activeSessionId.value = 'new';
  const retained = [{ role: 'assistant', content: 'new book' }];
  session.messages.value = retained;
  finishList([{ session_id: 'current' }]);
  finishDetail({ summary: { session_id: 'current' }, messages: [] });
  await Promise.all([list, detail]);
  assert.equal(session.activeSessionId.value, 'new');
  assert.deepEqual(session.messages.value, retained);
});

test('refreshing an inline answer updates the full index without replacing the visible path', async () => {
  const all = [{ nodeId: 'main' }, { nodeId: 'inline', kind: 'inline' }];
  const view = setup({
    LoadSessionPath: async (...args) => {
      assert.deepEqual(args, ['book', '/test.pdf', 'current', 'inline']);
      return { summary: { session_id: 'current' }, treeMessages: all, messages: all };
    },
  });
  const original = view.session.messages.value;
  view.sending.value = true;
  assert.equal(await view.session.loadSession('current', {
    afterSend: true, tipId: 'inline', treeOnly: true, preserveScroll: true,
  }), true);
  assert.equal(view.session.messages.value, original);
  assert.deepEqual(view.session.treeMessages.value, all);
});

test('late sync refresh cannot replace a more recent path selection', async () => {
  let resolve;
  const view = setup({
    LoadSession: () => new Promise(done => { resolve = done; }),
    LoadSessionPath: async (_s, _p, id, tip) => ({
      summary: { session_id: id }, messages: [{ nodeId: tip }], treeMessages: [{ nodeId: tip }],
    }),
  });
  const sync = view.session.loadSession('current', { background: true, preserveScroll: true });
  await view.session.loadSession('current', { tipId: 'chosen', preserveScroll: true });
  resolve({ summary: { session_id: 'current' }, messages: [{ nodeId: 'main' }] });
  assert.equal(await sync, false);
  assert.equal(view.session.messages.value[0].nodeId, 'chosen');
  assert.equal(view.session.loadingMessages.value, false);
});
