<template>
  <div v-if="tree.nodes.size" ref="container" class="conversation-index"
    @mouseenter="open" @mouseleave="scheduleClose" @keydown.esc.stop="close(true)">
    <button ref="trigger" class="index-trigger" type="button"
      :aria-expanded="visible" :aria-pressed="pinned" title="会话索引" aria-label="会话索引"
      @click="togglePinned">
      <span class="tree-icon" aria-hidden="true"></span>
    </button>

    <div v-if="visible" class="index-panel" @focusin="cancelClose" @focusout="onFocusOut">
      <header>
        <strong>会话索引</strong>
        <span><template v-if="tree.mainCount < tree.nodes.size">主线 {{ tree.mainCount }} · 共 </template>{{ tree.nodes.size }} 轮</span>
        <button type="button" title="收起索引" aria-label="收起索引" @click="close(true)">×</button>
      </header>
      <div ref="list" class="index-list" :style="markerStyle" aria-label="会话轮次">
        <div v-for="row in rows" :key="row.key" class="entry"
          :class="{ rail: row.rail, first: row.number === 1, last: row.number && !row.node.next }"
          :style="{ '--level': Math.min(row.depth, 3) }">
          <button v-if="row.group" type="button" class="fold"
            :class="{ aside: row.node.inline, selected: path.has(row.node.id) }"
            :aria-expanded="row.expanded" :title="row.preview"
            :aria-label="(row.expanded ? '折叠' : '展开') + row.kind + '：' + row.preview + '，' + row.node.count + ' 轮'"
            @click="toggleFold(row)">
            <span class="chevron" aria-hidden="true"></span>
            <span v-if="!row.node.inline" class="tree-icon" aria-hidden="true"></span>
            <span class="group-type">{{ row.kind }}</span>
            <span class="label">{{ row.heading }}</span>
            <span class="count">{{ row.node.count }} 轮</span>
          </button>
          <div v-else class="index-row"
            :class="{ main: row.number, active: path.has(row.branchId || row.node.id), current: isCurrent(row),
              inline: row.node.inline && !row.branchId, terminal: row.node.id === activeId }">
            <button type="button" class="question" :title="row.node.question"
              :aria-current="isCurrent(row) ? 'location' : undefined"
              :aria-label="(row.number ? '主线第 ' + row.number + ' 轮' : row.kind) + '：' + row.node.question"
              @click="select('jump', row.branchId ? { nodeId: row.branchId, start: row.node.id } : row.node.id)">
              <span class="marker" aria-hidden="true">
                <span v-if="row.number" class="marker-number">{{ row.number }}</span>
              </span>
              <span class="label">{{ row.node.question }}</span>
            </button>
            <button v-if="!readOnly && !row.branchId" type="button" class="action" title="从此处分支" aria-label="从此处分支"
              @click="select('branch', row.node.id)">
              <span class="tree-icon" aria-hidden="true"></span>
            </button>
            <button v-if="!row.branchId && !remote && (row.node.parentId || tree.roots.length > 1)" type="button" class="action remove"
              :title="row.node.inline ? '删除原地问' : '删除分支'" :aria-label="row.node.inline ? '删除原地问' : '删除分支'" @click="remove(row.node, $event)">×</button>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup>
import { computed, nextTick, onBeforeUnmount, ref, shallowRef, watch } from 'vue';
import { confirmDelete } from '../../../composables/useToast.js';

const props = defineProps({
  remote: Boolean, readOnly: Boolean,
  messages: { type: Array, required: true },
  activeId: { type: String, default: '' },
  currentId: { type: String, default: '' },
});
const emit = defineEmits(['jump', 'branch', 'remove']);

const container = shallowRef(null);
const trigger = shallowRef(null);
const list = shallowRef(null);
const visible = ref(false);
const pinned = ref(false);
const folds = ref(new Map());
let closeTimer;

// 先收集整轮，再连边。同步到达的顺序可能是子节点、回答、问题、父节点。
const tree = computed(() => {
  const nodes = new Map();
  const deleted = new Set();
  for (const message of props.messages) {
    const id = message.nodeId;
    if (!id) continue;
    if (message.deleted) deleted.add(id);
    if (message.role !== 'user') continue;
    const question = message.content?.trim() || message.quote?.trim()
      || message.pdfAnchors?.[0]?.quote || message.pdfAnchor?.quote
      || (message.attachments?.length ? '图片附件' : '未命名问题');
    nodes.set(id, {
      id, question, quote: message.quote?.trim(), count: 1, parentId: message.parentId || '',
      inline: message.kind === 'inline', children: [],
    });
  }
  const roots = [];
  for (const node of nodes.values()) {
    if (deleted.has(node.id)) continue;
    if (!node.parentId) roots.push(node);
    else nodes.get(node.parentId)?.children.push(node);
  }

  // 仅展示从根可达的节点，避免墓碑或尚未同步的父节点留下孤立的分支。
  const reachable = new Map();
  const pending = [...roots];
  while (pending.length) {
    const node = pending.pop();
    reachable.set(node.id, node);
    node.next = node.children.find(child => child.inline === node.inline);
    for (const child of node.children) pending.push(child);
  }
  // 分支在来源回答下与原地问并列。共享的前缀只作为跳转入口，不能从这里删除原地问。
  for (const node of reachable.values()) {
    const parent = reachable.get(node.parentId);
    if (node.inline || !parent?.inline) continue;
    node.prefix = [];
    let source = parent;
    while (source?.inline) {
      node.prefix.unshift(source);
      source = reachable.get(source.parentId);
    }
    if (!source) continue;
    parent.children = parent.children.filter(child => child !== node);
    node.parentId = source.id;
    source.children.push(node);
    node.count += node.prefix.length;
  }
  // 逆序累计整组轮数，包括收起的嵌套分支。
  for (const node of [...reachable.values()].reverse()) {
    if (node.parentId) reachable.get(node.parentId).count += node.count;
  }
  const main = roots.find(node => !node.inline);
  let mainCount = 0;
  for (let node = main; node; node = node.next) node.number = ++mainCount;
  return { nodes: reachable, roots, main, mainCount };
});

// 整条主线共用一个编号列，跨位数时标题和轴线一起移动。
const markerStyle = computed(() => {
  const digits = String(tree.value.mainCount).length;
  return {
    '--marker-width': digits === 1 ? '20px' : `${12 + digits * 6}px`,
    '--marker-height': digits === 1 ? '20px' : '24px',
  };
});

function ancestors(id) {
  const ids = new Set();
  let node = tree.value.nodes.get(id);
  while (node) {
    ids.add(node.id);
    node = tree.value.nodes.get(node.parentId);
  }
  return ids;
}

const path = computed(() => ancestors(props.activeId));
const rows = computed(() => {
  const result = [];
  const pending = [];
  // 主线由存储顺序决定，不随用户切换路径重新排序。其余根是从首轮分叉的对话。
  const { main } = tree.value;
  for (const node of tree.value.roots.slice().reverse()) {
    if (node !== main) pending.push({ node, depth: 1, group: true, rail: false });
  }
  if (main) pending.push({ node: main, depth: 0, rail: true });

  while (pending.length) {
    const { node, depth, group, rail } = pending.pop();
    const kind = node.inline ? '原地问' : '分支';
    if (group) {
      const expanded = folds.value.get(node.id) ?? path.value.has(node.id);
      const preview = node.inline && node.quote ? node.quote : node.prefix?.[0]?.question || node.question;
      let heading = preview;
      if (expanded && !node.inline) {
        const parent = tree.value.nodes.get(node.parentId);
        if (!parent) heading = '另一条起始路径';
        else heading = parent.number ? '从主线第 ' + parent.number + ' 轮' : '从「' + parent.question + '」';
      }
      result.push({ key: 'group:' + node.id, node, depth, kind, rail, group, expanded, preview, heading });
      if (!expanded) continue;
      for (const shared of node.prefix || []) {
        result.push({ key: 'shared:' + node.id + ':' + shared.id, depth, rail, kind,
          node: shared, branchId: node.id });
      }
    }
    result.push({ key: 'turn:' + node.id, node, depth, kind, rail, number: node.number });
    // 连续原地问共享一个标题；转为普通对话、同级分叉则各开一组。
    if (node.next) pending.push({ node: node.next, depth, rail });
    for (let i = node.children.length - 1; i >= 0; i--) {
      const child = node.children[i];
      if (child !== node.next) {
        pending.push({ node: child, depth: depth + 1, group: true, rail: depth ? rail : !!node.next });
      }
    }
  }
  return result;
});

function isCurrent(row) {
  if (row.node.id !== props.currentId) return false;
  if (row.branchId) return path.value.has(row.branchId);
  return !row.node.inline || path.value.has(row.node.id);
}

function toggleFold(row) {
  folds.value.set(row.node.id, !row.expanded);
}

async function revealCurrent() {
  for (const id of ancestors(props.currentId || props.activeId)) {
    if (path.value.has(id)) folds.value.delete(id);
    else folds.value.set(id, true);
  }
  await nextTick();
  const target = list.value?.querySelector('.current') || list.value?.querySelector('.terminal');
  target?.scrollIntoView({ block: 'nearest' });
}

watch([() => props.currentId, () => props.activeId], ([, active], [, previous]) => {
  if (active !== previous) folds.value.clear();
  if (visible.value) revealCurrent();
});

function cancelClose() {
  clearTimeout(closeTimer);
}

function open() {
  cancelClose();
  if (visible.value) return;
  visible.value = true;
  revealCurrent();
}

function close(restoreFocus = false) {
  cancelClose();
  visible.value = false;
  pinned.value = false;
  if (restoreFocus) trigger.value?.focus();
}

function scheduleClose() {
  cancelClose();
  if (!pinned.value) closeTimer = setTimeout(() => close(), 220);
}

function onFocusOut(event) {
  if (!container.value?.contains(event.relatedTarget)) scheduleClose();
}

function togglePinned() {
  if (pinned.value) close();
  else {
    pinned.value = true;
    open();
  }
}

function select(action, id) {
  close();
  emit(action, id);
}

async function remove(row, event) {
  const anchor = {
    trigger: event.currentTarget,
    pointer: event.detail ? { x: event.clientX, y: event.clientY } : null,
  };
  const description = row.inline ? `原地问「${row.question}」及其所有追问和关联分支`
    : `分支「${row.question}」及其后续对话`;
  const confirmed = await confirmDelete(description, true, anchor);
  if (confirmed && container.value && tree.value.nodes.has(row.id)) select('remove', row.id);
}

watch(() => tree.value.nodes.size, size => {
  if (!size) close();
});

onBeforeUnmount(cancelClose);
</script>

<style scoped>
.conversation-index {
  display: grid;
  place-items: center;
  color: var(--reader-ink);
  font-size: 13px;
}

button {
  display: grid;
  place-items: center;
  padding: 0;
  border: none;
  border-radius: 6px;
  color: inherit;
  background: transparent;
  cursor: pointer;
  font: inherit;
}

button:hover {
  color: var(--reader-active);
  background: var(--reader-tint);
}

button:focus-visible {
  outline: 2px solid var(--reader-accent);
  outline-offset: -2px;
}

.index-trigger {
  width: 30px;
  height: 30px;
  border: 1px solid var(--reader-line);
  border-radius: 50%;
  background: var(--reader-surface);
  box-shadow: 0 2px 5px rgb(29 38 50 / 8%);
  opacity: .75;
}

.index-trigger:is(:hover, :focus-visible, [aria-expanded="true"]) {
  opacity: 1;
  color: var(--reader-accent);
}

.tree-icon {
  position: relative;
  width: 14px;
  height: 14px;
  background: linear-gradient(currentColor, currentColor) 2px 3px / 1.5px 8px no-repeat,
    linear-gradient(currentColor, currentColor) 3px 7px / 8px 1.5px no-repeat,
    linear-gradient(currentColor, currentColor) 10px 3px / 1.5px 5px no-repeat;
}

.tree-icon::before, .tree-icon::after {
  content: '';
  position: absolute;
  width: 5px;
  height: 5px;
  border-radius: 50%;
  background: currentColor;
  left: 0;
  top: 0;
  box-shadow: 8px 0 currentColor;
}

.tree-icon::after {
  top: 9px;
  box-shadow: none;
}

.index-panel {
  position: absolute;
  top: calc(100% - 8px);
  right: 18px;
  width: min(340px, calc(100% - 36px));
  z-index: 4;
  box-sizing: border-box;
  container-type: inline-size;
  display: flex;
  flex-direction: column;
  max-height: min(52vh, 440px);
  border: 1px solid var(--reader-line);
  border-radius: 12px;
  background: var(--reader-surface);
  box-shadow: var(--reader-popover-shadow);
}

header {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 8px 6px 14px;
  border-bottom: 1px solid var(--reader-line);
  white-space: nowrap;
}

header span {
  color: var(--text-secondary);
  font-size: 12px;
}

header button {
  margin-left: auto;
  width: 26px;
  height: 26px;
  font-size: 18px;
}

.index-list {
  min-height: 0;
  overflow-y: auto;
  overscroll-behavior: contain;
  padding: 7px;
  --inset: 6px;
  --axis: calc(var(--inset) + var(--marker-width) / 2);
  --step: 16px;
}

.entry {
  position: relative;
  padding-left: calc(var(--level) * var(--step));
}

/* 主轴穿过组间空白，分组本身向右让出完整的一列。 */
.rail::before {
  content: '';
  position: absolute;
  top: 0;
  bottom: 0;
  left: calc(var(--axis) - 1px);
  width: 2px;
  background: color-mix(in srgb, var(--reader-accent) 56%, var(--reader-line));
  pointer-events: none;
}

.first::before { top: 50%; }
.last::before { bottom: 50%; }

.fold, .index-row {
  position: relative;
  display: flex;
  align-items: center;
  border-radius: 7px;
}

.fold {
  margin-left: var(--axis);
  width: calc(100% - var(--axis));
  gap: 7px;
  min-height: 32px;
  padding: 0 8px;
  font-size: 12px;
  text-align: left;
  background: var(--reader-group);
  border-block: 2px solid var(--reader-surface);
}

.fold::before {
  content: '';
  position: absolute;
  right: 100%;
  width: var(--step);
  top: 50%;
  border-top: 1px solid var(--reader-line);
}

.fold.aside {
  background: transparent;
  box-shadow: inset 0 0 0 1px var(--reader-line);
}

.fold.selected {
  color: var(--reader-active);
  box-shadow: inset 3px 0 var(--reader-accent);
}

.fold.selected::before { border-color: var(--reader-accent); }

.chevron {
  flex: 0 0 5px;
  height: 5px;
  border: solid currentColor;
  border-width: 0 1.5px 1.5px 0;
  transform: rotate(-45deg);
}

.fold[aria-expanded="true"] .chevron { transform: translateY(-1px) rotate(45deg); }

.fold .tree-icon {
  flex: 0 0 14px;
  margin-right: -5px;
  transform: scale(.85);
  color: var(--reader-accent);
}

.group-type, .count {
  flex: none;
  font-size: 11px;
  white-space: nowrap;
}

.group-type {
  font-weight: 600;
  color: var(--reader-active);
}

.aside .group-type, .count { color: var(--text-secondary); }
.count { margin-left: auto; }

.index-row:not(.main) {
  margin-left: var(--axis);
  font-size: 12px;
}

.index-row:not(.main)::before {
  content: '';
  position: absolute;
  inset: 0 auto 0 10px;
  width: 1px;
  background: var(--reader-line);
}

.index-row.active::before { background: var(--reader-accent); }

.question {
  display: flex;
  flex: 1;
  min-width: 0;
  gap: 7px;
  min-height: 29px;
  padding: 0 5px 0 7px;
  text-align: left;
}

.main .question {
  min-height: 36px;
  font-weight: 500;
  padding-left: var(--inset);
}

.marker {
  position: relative;
  flex: 0 0 7px;
  height: 7px;
  background: var(--reader-line);
  border-radius: 50%;
}

.main .marker {
  display: grid;
  place-items: center;
  flex-basis: var(--marker-width);
  height: var(--marker-height);
  border-radius: 999px;
  font: 600 10px/1 Arial, sans-serif;
  letter-spacing: normal;
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
  background: var(--reader-surface);
  color: var(--reader-active);
  box-shadow: inset 0 0 0 1px var(--reader-accent);
}

/* 按大写字母高度和基线居中数字，旧 WebView 沿用上面的单倍行高。 */
@supports (text-box-trim: trim-both) and (text-box-edge: cap alphabetic) {
  .marker-number {
    text-box-trim: trim-both;
    text-box-edge: cap alphabetic;
  }
}

.active .marker {
  background: var(--reader-accent);
  color: var(--on-accent);
}

.label {
  min-width: 0;
  text-overflow: ellipsis;
  overflow: hidden;
  white-space: nowrap;
}

.fold:hover, .index-row:is(.current, :hover, :focus-within) {
  background: var(--reader-tint);
  color: var(--reader-active);
}

/* 不让隐藏的操作按钮占用窄侧栏中的预览宽度。 */
.action {
  flex: 0 0 24px;
  height: 28px;
  font-size: 17px;
}

@media (hover: hover) {
  .index-row:not(:hover, :focus-within) .action {
    position: absolute;
    right: 0;
    opacity: 0;
    pointer-events: none;
  }
}

.remove:hover { color: var(--danger); }

@container (max-width: 270px) {
  .index-list {
    --inset: 3px;
    --step: 12px;
    padding: 5px;
  }

  header { gap: 5px; padding-left: 9px; }
  header span { font-size: 11px; }
  .fold .tree-icon { display: none; }
  .fold { gap: 5px; padding-inline: 6px; }
  .question { gap: 5px; }
}
</style>
