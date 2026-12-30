import test from 'node:test';
import assert from 'node:assert/strict';
import { ref } from 'vue';
import { indexTurns, useMessageActions } from './useMessageActions.js';

function turn(nodeId, parentId = '', kind) {
  return ['user', 'assistant'].map(role => ({ role, nodeId, parentId, kind, content: role + nodeId }));
}

function setup() {
  const all = [...turn('a'), ...turn('b', 'a'), ...turn('c', 'b'), ...turn('e', 'd'),
    ...turn('d', 'a'), ...turn('f', 'b', 'inline'), ...turn('g', 'f', 'inline')];
  const calls = [];
  const state = {
    activeSessionId: ref('one'), messages: ref(all.slice(0, 6)), treeMessages: ref(all),
    draft: ref('unsent'), attachments: ref([{ id: 1 }]), anchors: ref([{ quote: 'source' }]),
    busy: ref(false), viewport: ref(null), errorMessage: ref(''),
    scrollToMessage: index => calls.push(['scroll', index]),
    focus: () => calls.push(['focus']),
    scrollToBottom: () => calls.push(['bottom']),
    restorePosition: top => calls.push(['restore', top]),
    loadSession: async (session, { tipId }) => {
      calls.push(['load', session, tipId]);
      if (state.failLoad) return false;
      const path = [];
      const { nodes } = indexTurns(state.treeMessages.value);
      while (tipId && tipId !== '$root') {
        path.unshift(...all.filter(m => m.nodeId === tipId));
        tipId = nodes.get(tipId).parentId;
      }
      state.messages.value = path;
      return true;
    },
    deleteInlineRound: async (session, id) => {
      calls.push(['round', session, id]);
      state.treeMessages.value = state.treeMessages.value.filter(m => m.nodeId !== id);
    },
    deleteBranch: async (session, id) => {
      calls.push(['delete', session, id]);
      await state.waitForDelete?.();
      const removed = new Set([id]);
      const { children } = indexTurns(state.treeMessages.value);
      for (const parent of removed) for (const child of children.get(parent) || []) removed.add(child.nodeId);
      state.treeMessages.value = all.filter(m => !removed.has(m.nodeId));
    },
  };
  return { ...useMessageActions(state), ...state, state, calls };
}

test('same-path jump only scrolls; a different path follows ordinary descendants and restores its own draft', async () => {
  const view = setup();
  await view.jump('a');
  assert.deepEqual(view.calls, [['scroll', 0]]);
  assert.equal(view.parentId.value, 'c');
  await view.jump('d');
  assert.equal(view.parentId.value, 'e');
  assert.equal(view.draft.value, '');
  assert.deepEqual(view.attachments.value, []);
  assert.deepEqual(view.anchors.value, []);
  view.draft.value = 'other path';
  await view.jump('b');
  assert.equal(view.parentId.value, 'c');
  assert.equal(view.draft.value, 'unsent');
  assert.deepEqual(view.attachments.value, [{ id: 1 }]);
  assert.deepEqual(view.anchors.value, [{ quote: 'source' }]);
  await view.jump('e');
  assert.equal(view.draft.value, 'other path');
});

test('a fork previews exactly the parent and cancellation restores path, drafts and scroll', async () => {
  const view = setup();
  view.viewport.value = { scrollTop: 105, getBoundingClientRect: () => ({ top: 0 }), querySelectorAll: () => [] };
  await view.stage('b');
  assert.equal(view.staging.value.round, 2);
  assert.equal(view.parentId.value, 'b');
  assert.equal(view.messages.value.length, 4);
  assert.equal(view.draft.value, '');
  assert.equal(view.isLastRound(3), false);
  view.draft.value = 'cancelled';
  await view.cancelBranch();
  assert.equal(view.activeId.value, 'c');
  assert.equal(view.staging.value, null);
  assert.equal(view.draft.value, 'unsent');
  assert.equal(view.calls.some(([op, top]) => op === 'restore' && top === 105), true);
  assert.equal(view.calls.some(([op]) => op === 'delete'), false);
});

test('failed load, older round edits and busy actions preserve current input and path', async () => {
  const view = setup();
  await view.handleEditMessage(2);
  await view.handleDeleteRound(0);
  view.busy.value = true;
  await view.jump('e');
  await view.remove('b');
  assert.deepEqual(view.calls, []);
  view.busy.value = false;
  view.state.failLoad = true;
  await view.stage('b');
  assert.equal(view.staging.value, null);
  assert.equal(view.draft.value, 'unsent');
  assert.equal(view.parentId.value, 'c');
});

test('inline follow-ups jump to the source answer, not to a path containing the aside', async () => {
  const view = setup();
  await view.jump('g');
  assert.equal(view.openId.value, 'g');
  assert.equal(view.activeId.value, 'c');
  assert.deepEqual(view.calls, []);
  assert.deepEqual(view.siblings.value.get('b').map(m => m.nodeId), ['c']);
  await view.stage('g');
  assert.equal(view.parentId.value, 'g');
  assert.deepEqual(view.messages.value.map(m => m.nodeId), ['a','a','b','b','f','f','g','g']);
});

test('inline jumps keep the selected descendant, otherwise use the latest valid leaf and issue a fresh request', async () => {
  const view = setup();
  view.treeMessages.value.push(
    ...turn('h', 'g', 'inline'), ...turn('i', 'h', 'inline'), ...turn('j', 'i', 'inline'),
    ...turn('fork', 'g', 'inline'), ...turn('other', 'b', 'inline'),
    ...turn('promoted', 'b', 'inline'), ...turn('ordinary', 'promoted'),
    ...turn('deleted', 'g', 'inline').map(row => ({ ...row, deleted: true })),
  );
  await view.jump('g');
  assert.equal(view.openId.value, 'fork');
  await view.jump('h');
  assert.equal(view.openId.value, 'j');
  await view.jump('g');
  assert.equal(view.openId.value, 'j');
  const previous = view.inlineJump.value;
  await view.jump('g');
  assert.notEqual(view.inlineJump.value, previous);
  assert.deepEqual(view.inlineJump.value, { questionId: 'g' });
  await view.removeInlineRound('g');
  assert.equal(view.calls.some(([action]) => action === 'round'), false);
  assert.equal(view.activeId.value, 'c');
  assert.equal(view.draft.value, 'unsent');
  await view.jump('other');
  assert.equal(view.openId.value, 'other');
  await view.jump('a');
  assert.equal(view.inlineJump.value, null);
  await view.jump('promoted');
  assert.equal(view.openId.value, 'promoted');
  assert.equal(view.inlineJump.value.questionId, 'promoted');
  assert.equal(view.activeId.value, 'c');
});

test('pins use a node to choose the path and an old index only to distinguish question from answer', async () => {
  const view = setup();
  await view.scrollToNode('d', 99);
  assert.deepEqual(view.calls, [['load', 'one', 'e'], ['scroll', 3]]);
  await view.scrollToNode('e', 0);
  assert.deepEqual(view.calls.at(-1), ['scroll', 4]);
  assert.equal(await view.scrollToNode('missing', 1), false);
});

test('editing a leaf stages replacement without deletion, including a first turn', async () => {
  const view = setup();
  await view.handleEditMessage(4);
  assert.equal(view.staging.value.replaceId, 'c');
  assert.equal(view.draft.value, 'userc');
  assert.equal(view.parentId.value, 'b');
  view.draft.value = '';
  view.sent();
  assert.equal(view.draft.value, 'unsent');
  view.treeMessages.value = view.messages.value = turn('a');
  await view.handleEditMessage(0);
  assert.equal(view.parentId.value, '$root');
  assert.equal(view.staging.value.replaceId, 'a');
  assert.equal(view.calls.some(([op]) => op === 'delete'), false);
});

test('deleting a subtree only once chooses a surviving path and refreshes the index', async () => {
  const view = setup();
  let finish;
  view.state.waitForDelete = () => new Promise(resolve => { finish = resolve; });
  const pending = view.remove('b');
  await view.remove('b');
  finish();
  await pending;
  assert.deepEqual(view.calls, [['delete', 'one', 'b'], ['load', 'one', 'e'], ['bottom']]);
  assert.equal(view.treeMessages.value.length, 6);
  assert.equal(view.parentId.value, 'e');
});

test('delete errors keep selection and a book switch prevents stale refreshes', async () => {
  const view = setup();
  view.state.waitForDelete = () => { throw new Error('disk'); };
  await view.handleDeleteRound(5);
  assert.match(view.errorMessage.value, /disk/);
  assert.equal(view.activeId.value, 'c');
  view.state.waitForDelete = () => { view.activeSessionId.value = 'two'; };
  await view.handleDeleteRound(4);
  assert.equal(view.calls.some(([op]) => op === 'load'), false);
});

test('sync retains a local branch and draft, ignores tombstones and clears invalid staged edits', async () => {
  const view = setup();
  await view.jump('e');
  const updated = [...view.treeMessages.value, ...turn('z', 'e'), ...turn('y', 'b')];
  assert.equal(view.syncedTip(updated), 'z');
  view.draft.value = 'editing';
  assert.equal(view.syncedTip(updated), 'e');
  await view.handleEditMessage(4);
  view.treeMessages.value = updated;
  view.reconcileSync();
  assert.equal(view.staging.value, null);
  assert.match(view.draft.value, /editing/);
  assert.match(view.errorMessage.value, /保留草稿/);
  assert.equal(indexTurns([...updated, { nodeId: 'z', deleted: true }]).tip('e'), 'e');
});

test('QA: cancel a first-turn fork after switching siblings even when the backend stops responding', async () => {
  const view = setup();
  await view.jump('d');
  const previous = view.messages.value;
  view.draft.value = 'second branch';
  await view.stage('a');
  assert.equal(view.staging.value.round, 1);
  assert.equal(view.changingPath.value, false);
  view.state.failLoad = true;
  const undo = view.cancelBranch();
  assert.equal(view.staging.value, null);
  assert.equal(view.messages.value, previous);
  assert.equal(view.draft.value, 'second branch');
  assert.equal(view.parentId.value, 'e');
  await undo;
  assert.deepEqual(view.calls.filter(([op]) => op === 'load'), [['load', 'one', 'e'], ['load', 'one', 'a']]);
});

test('an inline chain with an ordinary child is navigable, including each inline ancestor', async () => {
  const view = setup();
  view.state.treeMessages.value.push(...turn('promoted', 'g'));
  const all = view.state.treeMessages.value;
  const graph = indexTurns(all);
  assert.equal(graph.tip('f'), 'promoted');
  assert.equal(graph.source('f'), 'b');
  assert.equal(graph.source('g'), 'b');
  assert.equal(graph.tip('a'), 'c');
  const branch = view.siblings.value.get('b')[1];
  assert.equal(branch.start, 'f');
  await view.jump(branch);
  assert.deepEqual(view.calls, [['load', 'one', 'promoted'], ['scroll', 4]]);
  await view.jump({ nodeId: 'promoted', start: 'g' });
  assert.deepEqual(view.calls.at(-1), ['scroll', 6]);
  assert.equal(view.openId.value, '');
  await view.jump('b');
  assert.deepEqual(view.calls.at(-1), ['scroll', 2]);
  assert.equal(view.parentId.value, 'c');
});

test('cancelling after a stopped fork at the active tip never resurrects optimistic rows', async () => {
  const view = setup();
  await view.stage('c');
  view.messages.value.push({ role: 'user', content: 'rejected' }, { role: 'assistant', content: '' });
  view.messages.value = view.messages.value.slice(0, -2);
  await view.cancelBranch();
  assert.equal(view.parentId.value, 'c');
  assert.equal(view.messages.value.length, 6);
  assert.equal(view.draft.value, 'unsent');
});

test('inline deletion returns to the parent or closes without changing the main path or sibling', async () => {
  const view = setup();
  view.treeMessages.value.push(...turn('other', 'b', 'inline'));
  view.openId.value = 'f';
  await view.removeInlineRound('f');
  assert.deepEqual(view.calls, []);
  view.openId.value = 'g';
  await view.removeInlineRound('g');
  assert.equal(view.openId.value, 'f');
  await view.removeInlineRound('f');
  assert.equal(view.openId.value, '');
  assert.equal(view.activeId.value, 'c');
  assert.equal(view.draft.value, 'unsent');
  assert.ok(view.treeMessages.value.some(m => m.nodeId === 'other'));
  assert.deepEqual(view.calls, [['round', 'one', 'g'], ['load', 'one', 'c'], ['round', 'one', 'f'], ['load', 'one', 'c']]);
});

test('a promoted thread retains an empty original path, even after nested navigation and branch deletion', async () => {
  const view = setup();
  view.treeMessages.value.push(...turn('x', 'c', 'inline'), ...turn('y', 'x'),
    ...turn('z', 'y', 'inline'), ...turn('w', 'z'));
  const [original, branch] = view.siblings.value.get('c');
  assert.equal(original.nodeId, 'c');
  await view.jump(branch);
  assert.equal(view.parentId.value, 'y');
  await view.jump(view.siblings.value.get('y')[1]);
  assert.equal(view.parentId.value, 'w');
  await view.jump('z');
  assert.equal(view.parentId.value, 'y');
  assert.equal(view.openId.value, 'z');
  await view.jump(original.nodeId);
  assert.equal(view.parentId.value, 'c');
  assert.equal(view.draft.value, 'unsent');
  await view.jump(branch);
  await view.jump('x');
  assert.equal(view.openId.value, 'x');
  assert.equal(view.parentId.value, 'c');
  await view.jump(branch);
  await view.remove('y');
  assert.equal(view.parentId.value, 'c');
  assert.ok(view.treeMessages.value.some(m => m.nodeId === 'x'));
  assert.ok(!view.treeMessages.value.some(m => m.nodeId === 'y'));
});
