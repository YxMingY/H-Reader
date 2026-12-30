import { computed, nextTick, ref, shallowRef, watch } from 'vue';
import { inlineTipFor } from './inlineQuotes.js';

// treeMessages is flat, and may arrive in a different order than the active path.
// Never infer a fork by comparing text, timestamps, or message offsets.
export function indexTurns(messages) {
  const nodes = new Map();
  const children = new Map();
  const removed = new Set(messages.filter(m => m.deleted).map(m => m.nodeId));
  for (const message of messages) {
    if (message.role !== 'user' || !message.nodeId || removed.has(message.nodeId)) continue;
    nodes.set(message.nodeId, message);
    const parent = message.parentId || '';
    if (!children.has(parent)) children.set(parent, []);
    children.get(parent).push(message);
  }
  const ordinary = new Map();
  for (const [parent, turns] of children) {
    ordinary.set(parent, turns.filter(turn => turn.kind !== 'inline'));
  }
  // A promoted aside remains immutable (kind=inline). Trace ordinary turns
  // back through inline ancestors so those ancestors are navigable as messages.
  const promoted = new Map();
  for (const child of nodes.values()) {
    if (child.kind === 'inline') continue;
    let cursor = child;
    let parent = nodes.get(cursor.parentId);
    while (parent?.kind === 'inline' && !promoted.has(parent.nodeId)) {
      promoted.set(parent.nodeId, cursor);
      cursor = parent;
      parent = nodes.get(cursor.parentId);
    }
  }
  function tip(id, excluding) {
    const seen = new Set();
    while (!seen.has(id)) {
      seen.add(id);
      const next = ordinary.get(id)?.find(child => child.nodeId !== excluding)
        || (!excluding && promoted.get(id));
      if (!next) break;
      id = next.nodeId;
    }
    return id;
  }
  function source(id) {
    const seen = new Set();
    while (nodes.get(id)?.kind === 'inline') {
      if (seen.has(id)) return '';
      seen.add(id);
      id = nodes.get(id).parentId;
    }
    return nodes.has(id) ? id : '';
  }
  return { nodes, children, ordinary, promoted, tip, source };
}

export function useMessageActions({
  activeSessionId, messages, treeMessages, draft, attachments, anchors, busy,
  loadSession, deleteBranch, deleteInlineRound, errorMessage, viewport, focus, scrollToBottom,
  restorePosition, scrollToMessage,
}) {
  const tree = computed(() => indexTurns(treeMessages.value));
  const activeId = computed(() => messages.value.findLast(m => m.nodeId)?.nodeId || '');
  const openId = ref('');
  const inlineJump = shallowRef(null);
  watch(openId, () => { inlineJump.value = null; }, { flush: 'sync' });
  const currentId = ref('');
  const staging = ref(null);
  const changingPath = ref(false);
  const drafts = new Map();
  let previousMessages;
  const blocked = () => busy.value || changingPath.value || !activeSessionId.value;
  const parentId = computed(() => staging.value?.parent || activeId.value || '$root');
  // Project promoted paths onto the source answer without changing stored parents.
  const siblings = computed(() => {
    const { nodes, ordinary, source } = tree.value;
    const choices = new Map(ordinary);
    const visible = new Set(messages.value.map(m => m.nodeId));
    for (const child of nodes.values()) {
      if (child.kind === 'inline' || nodes.get(child.parentId)?.kind !== 'inline') continue;
      const id = source(child.parentId);
      if (!id) continue;
      if (choices.get(id) === ordinary.get(id)) {
        const original = ordinary.get(id) || [];
        choices.set(id, original.length ? original.map((turn, i) => ({
          ...turn, label: i ? '分支 ' + i : '原对话', selected: visible.has(turn.nodeId),
        })) : [{ nodeId: id, label: '原对话' }]);
      }
      let root = nodes.get(child.parentId);
      while (root.parentId !== id) root = nodes.get(root.parentId);
      choices.get(id).push({ nodeId: child.nodeId, label: '原地问分支',
        content: root.content || root.quote || '图片附件', selected: visible.has(child.nodeId), start: root.nodeId });
    }
    return choices;
  });
  const isLastRound = index => {
    const id = messages.value[index]?.nodeId;
    return !!id && !staging.value && id === activeId.value && !tree.value.children.has(id);
  };

  function snapshot() {
    return { text: draft.value, images: attachments.value, anchors: anchors.value };
  }
  function restore(saved) {
    draft.value = saved?.text || '';
    attachments.value = saved?.images || [];
    anchors.value = saved?.anchors || [];
  }
  function stash(id, saved) {
    if (saved.text || saved.images.length || saved.anchors.length) drafts.set(id, saved);
    else drafts.delete(id);
  }
  function reset() {
    drafts.clear();
    previousMessages = undefined;
    openId.value = '';
    currentId.value = '';
    staging.value = null;
    restore();
  }
  watch(activeSessionId, reset, { flush: 'sync' });

  function trackReading() {
    const el = viewport.value;
    if (!el) return;
    const top = el.getBoundingClientRect().top;
    const rows = el.querySelectorAll('.chat-message[data-node-id]');
    // Rows are in path order. Avoid measuring every message on each scroll.
    let left = 0, right = rows.length;
    const line = top + Math.min(90, el.clientHeight * 0.3);
    while (left < right) {
      const mid = (left + right) >> 1;
      if (rows[mid].getBoundingClientRect().bottom < line) left = mid + 1;
      else right = mid;
    }
    currentId.value = el.scrollHeight - el.clientHeight - el.scrollTop <= 2
      ? activeId.value : rows[left]?.dataset.nodeId || activeId.value;
  }
  watch([messages, viewport], trackReading, { flush: 'post' });

  // Switch only after a successful load. Leave drafts and scroll intact on failure.
  async function selectPath(tipId) {
    const old = activeId.value;
    if (old === tipId) return true;
    if (!await loadSession(activeSessionId.value, { tipId, preserveScroll: true })) return false;
    stash(old, snapshot());
    restore(drafts.get(activeId.value));
    drafts.delete(activeId.value);
    openId.value = '';
    return true;
  }

  async function locate(id, role = 'user', questionId = '', target = '') {
    if (!id || blocked() || !tree.value.nodes.has(id)) return false;
    changingPath.value = true;
    try {
      if (target ? activeId.value !== target : !messages.value.some(m => m.nodeId === id)) {
        if (staging.value) return false;
        if (!await selectPath(target || tree.value.tip(id))) return false;
      }
      await nextTick();
      const index = messages.value.findIndex(m => m.nodeId === id && m.role === role);
      if (index < 0) return false;
      const tip = questionId && inlineTipFor(tree.value, questionId, openId.value);
      if (questionId && !tip) return false;
      openId.value = tip;
      inlineJump.value = questionId ? { questionId } : null;
      currentId.value = id;
      if (!questionId) scrollToMessage(index);
      return true;
    } finally {
      changingPath.value = false;
    }
  }
  function jump(request) {
    const id = request.nodeId || request;
    const source = tree.value.source(id);
    if (request.start) return locate(request.start, 'user', '', tree.value.tip(id));
    if (source && source !== id) return locate(source, 'assistant', id, tree.value.tip(source));
    return locate(id, 'user', '', tree.value.tip(id));
  }
  function scrollToNode(id, index) {
    return locate(id, index % 2 === 1 ? 'assistant' : 'user');
  }

  // Staging is entirely local. A new sibling (or an edited leaf replacement)
  // is persisted only when the stream succeeds.
  async function stage(parent, edit) {
    if (blocked() || staging.value || (parent !== '$root' && !tree.value.nodes.has(parent))) return;
    const previous = activeId.value;
    const originalPath = messages.value;
    const offset = viewport.value?.scrollTop || 0;
    changingPath.value = true;
    try {
      if (previous !== parent &&
        !await loadSession(activeSessionId.value, { tipId: parent, preserveScroll: true })) return;
      // A fork at the current tip shares its prefix. Keep optimistic rows
      // (and cancelled or rejected sends) out of the undo snapshot.
      previousMessages = previous === parent ? originalPath.slice() : originalPath;
      stash(previous, snapshot());
      restore({ text: edit?.content });
      openId.value = '';
      staging.value = { previous, offset, parent, replaceId: edit?.nodeId,
        round: messages.value.filter(m => m.role === 'user').length };
    } finally {
      changingPath.value = false;
    }
    await nextTick();
    if (!staging.value) return;
    await scrollToBottom(true);
    if (staging.value) focus();
  }
  function handleEditMessage(index) {
    const message = messages.value[index];
    if (message?.role === 'user' && isLastRound(index)) return stage(message.parentId || '$root', message);
  }
  async function cancelBranch() {
    const staged = staging.value;
    if (!staged || blocked()) return;
    // Cancel is a synchronous local undo, not another path load. This also
    // restores a non-default sibling when the bridge is busy or unavailable.
    messages.value = previousMessages;
    previousMessages = undefined;
    staging.value = null;
    openId.value = '';
    errorMessage.value = '';
    restore(drafts.get(staged.previous));
    drafts.delete(staged.previous);
    await nextTick();
    await restorePosition(staged.offset);
    focus();
  }
  function combine(saved) {
    draft.value = [saved.text, draft.value].filter(Boolean).join('\n');
    attachments.value = [...saved.images, ...attachments.value];
    anchors.value = [...saved.anchors, ...anchors.value];
  }
  function sent() {
    previousMessages = undefined;
    if (staging.value && (staging.value.replaceId || staging.value.previous === staging.value.parent)) {
      const old = drafts.get(staging.value.previous);
      if (old) combine(old);
      drafts.delete(staging.value.previous);
    }
    staging.value = null;
  }

  // A sync may add siblings, delete our selected leaf, or invalidate a staged
  // edit. Never treat the remote model cache tip as a navigation preference.
  function syncedTip(all) {
    const updated = indexTurns(all);
    if (staging.value) return staging.value.parent;
    const survivor = messages.value.findLast(m => updated.nodes.has(m.nodeId))?.nodeId;
    if (!survivor) return '';
    return draft.value || attachments.value.length || anchors.value.length ? survivor : updated.tip(survivor);
  }
  function reconcileSync() {
    const staged = staging.value;
    if (staged && (!tree.value.nodes.has(staged.previous) ||
        (staged.parent !== '$root' && !tree.value.nodes.has(staged.parent)) ||
        (staged.replaceId && tree.value.children.has(staged.replaceId)))) {
      staging.value = null;
      previousMessages = undefined;
      const old = drafts.get(staged.previous);
      if (old) combine(old);
      drafts.delete(staged.previous);
      errorMessage.value = '原路径已在其他设备上变更。已保留草稿，请核对路径后再发送。';
    }
    if (staging.value) {
      // A concurrent deletion can shorten the ancestry of an otherwise live tip.
      const ancestors = new Set();
      let node = tree.value.nodes.get(staged.previous);
      while (node && !ancestors.has(node.nodeId)) {
        ancestors.add(node.nodeId);
        node = tree.value.nodes.get(node.parentId);
      }
      // Filter the original path rather than the unordered sync payload.
      previousMessages = previousMessages.filter(m => ancestors.has(m.nodeId));
    }
    if (openId.value && !tree.value.nodes.has(openId.value)) openId.value = '';
    for (const key of drafts.keys()) if (!tree.value.nodes.has(key)) drafts.delete(key);
  }

  async function removeInlineRound(id) {
    const turn = tree.value.nodes.get(id);
    if (blocked() || staging.value || openId.value !== id || turn?.kind !== 'inline' ||
        tree.value.children.has(id) || !tree.value.source(id)) return;
    const session = activeSessionId.value;
    changingPath.value = true;
    try {
      await deleteInlineRound(session, id);
      if (session !== activeSessionId.value) return;
      if (!await loadSession(session, { tipId: activeId.value, treeOnly: true, preserveScroll: true })) return;
      if (openId.value === id) {
        const parent = tree.value.nodes.get(turn.parentId);
        openId.value = parent?.kind === 'inline' ? parent.nodeId : '';
      }
      reconcileSync();
    } catch (error) {
      if (session === activeSessionId.value) errorMessage.value = '删除原地问末轮失败：' + (error?.message || error);
    } finally {
      changingPath.value = false;
    }
  }

  async function remove(id) {
    const turn = tree.value.nodes.get(id);
    if (!turn || blocked() || staging.value) return;
    const session = activeSessionId.value;
    const affectsPath = messages.value.some(m => m.nodeId === id);
    const parent = tree.value.nodes.get(turn.parentId);
    const origin = parent?.kind === 'inline' && turn.kind !== 'inline'
      ? tree.value.source(parent.nodeId) : turn.parentId;
    const next = affectsPath ? tree.value.tip(origin || '', id) : activeId.value;
    changingPath.value = true;
    try {
      await deleteBranch(session, id);
      if (session !== activeSessionId.value) return;
      if (!await loadSession(session, { tipId: next, preserveScroll: true })) return;
      if (affectsPath) {
        const saved = drafts.get(next);
        if (saved) combine(saved);
        drafts.delete(next);
        await scrollToBottom(true);
      }
      reconcileSync();
    } catch (error) {
      if (session === activeSessionId.value) errorMessage.value = '删除分支失败：' + (error?.message || error);
    } finally {
      changingPath.value = false;
    }
  }

  return {
    activeId, currentId, parentId, openId, inlineJump, staging, changingPath, siblings, trackReading,
    jump, scrollToNode, stage, cancelBranch, sent, remove, removeInlineRound, syncedTip, reconcileSync, isLastRound, handleEditMessage,
    handleDeleteRound(index) {
      if (isLastRound(index)) return remove(messages.value[index].nodeId);
    },
  };
}
