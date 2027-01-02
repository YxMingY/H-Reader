<template>
  <Teleport to="body">
    <div v-if="deleteMenu" ref="toolbar" class="inline-tools" role="toolbar" aria-label="原地问操作">
      <button type="button" aria-label="删除原地问" title="删除原地问" @click="requestDelete">
        <SelectionActionIcon name="trash" />
      </button>
      <select v-if="deleteMenu.choosing" aria-label="选择要删除的原地问" @change="confirmRemoval($event.target.value)">
        <option disabled selected value="">选择原地问</option>
        <option v-for="root in deleteMenu.roots" :key="root" :value="root">{{ tree.nodes.get(root)?.content }}</option>
      </select>
    </div>
    <div v-else-if="selection" ref="toolbar" class="inline-tools" role="toolbar" aria-label="选中文字"
      @pointerdown.prevent>
      <button type="button" aria-label="复制" title="复制" @click="copySelection">
        <SelectionActionIcon name="copy" />
      </button>
      <button type="button" :disabled="blocked" aria-label="原地问" title="原地问" @click="startAsk">
        <SelectionActionIcon name="ask-in-place" />
      </button>
    </div>
    <section v-if="context" ref="popup" class="inline-popup" :style="panel.position.value" v-on="panel.panelEvents" role="dialog" aria-label="原地问">
      <PanelHandles @resize="panel.start" />
      <header class="panel-grip" title="拖动移动，双击恢复默认大小和位置" @pointerdown="panel.start($event)" @dblclick="panel.reset">
        <strong>原地问</strong>
        <button v-if="existingBranch" type="button" :disabled="blocked || staging"
          @click="emit('jump', { nodeId: existingBranch.nodeId, start: context.root })">进入已有分支</button>
        <button v-if="context.tip" type="button" :disabled="blocked || staging"
          :title="staging ? '请先发送或取消当前分支草稿' : undefined"
          @click="emit('promote', context.tip)">转为分支</button>
        <button type="button" aria-label="关闭原地问" :disabled="stopping || processingPaste" @click="close">×</button>
      </header>
      <select v-if="related.length > 1" aria-label="选择原地问" :value="context.tip"
        :disabled="blocked" @change="openThread($event.target.value)">
        <option v-for="item in related" :key="item.id" :value="item.id">{{ item.question }}</option>
      </select>
      <blockquote :title="context.quote">{{ context.quote }}</blockquote>
      <div ref="history" class="inline-history" @scroll="handleScroll" @wheel.passive="handleWheel" @click="copyCodeBlock">
        <div ref="messageContent">
          <template v-for="turn in displayedTurns" :key="turn.id">
            <div class="inline-question" :data-question-id="turn.id">
              <div class="inline-question-text">{{ turn.question }}</div>
              <div v-if="turn.images?.length" class="images">
                <button v-for="(src, i) in turn.images" :key="i" type="button" :aria-label="`预览已发送图片 ${i + 1}`"
                  @click="previewImage(src, '已发送图片')"><img :src="src" alt="" /></button>
              </div>
              <div v-if="turn.id !== 'pending'" class="actions">
                <button type="button" class="chat-copy-btn" title="复制 Markdown 原文" aria-label="复制 Markdown 原文"
                  @click="copyText(turn.question)">
                  <svg viewBox="0 0 24 24" aria-hidden="true">
                    <rect x="8" y="8" width="13" height="13" rx="2" />
                    <path d="M5 16c-1.1 0-2-.9-2-2V5c0-1.1.9-2 2-2h9c1.1 0 2 .9 2 2" />
                  </svg>
                </button>
                <template v-if="turn.id === editableTurnId">
                  <button type="button" class="chat-copy-btn" title="重新编辑这条消息" aria-label="重新编辑这条消息"
                    :disabled="blocked" @click="confirmRound(true, $event)">
                    <svg viewBox="0 0 24 24" aria-hidden="true">
                      <path d="m14 6 4 4M4 16 16.5 3.5a2.8 2.8 0 0 1 4 4L8 20l-5 1z" />
                    </svg>
                  </button>
                  <button type="button" class="chat-copy-btn" title="删除本轮对话" aria-label="删除本轮对话"
                    :disabled="blocked" @click="confirmRound(false, $event)">
                    <svg viewBox="0 0 24 24" aria-hidden="true">
                      <path d="M3 6h18M19 6l-1 14a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2L5 6m4 0V4a2 2 0 0 1 2-2h2a2 2 0 0 1 2 2v2m-5 4v8m4-8v8" />
                    </svg>
                  </button>
                </template>
              </div>
            </div>
            <ReasoningBlock v-if="turn.record?.reasoning" :text="turn.record.reasoning" :elapsed="turn.record.reasoningMs"
              :active="turn.record.status === '模型正在推理'" />
            <MarkdownAnswer v-if="turn.answer" class="markdown-body" :style="answerStyle" :content="turn.answer" :streaming="turn.id === 'pending' && sending" />
            <PdfSourceList v-if="turn.record?.pdfSources?.length" :sources="turn.record.pdfSources"
              :document-id="readerRef?.getPdfDocumentId?.()" @locate="locateSource" />
            <div v-if="turn.answer && turn.id !== 'pending'" class="actions answer-actions">
              <button type="button" class="chat-copy-btn" title="复制 Markdown 原文" aria-label="复制 Markdown 原文"
                @click="copyText(turn.answer)">
                <svg viewBox="0 0 24 24" aria-hidden="true">
                  <rect x="8" y="8" width="13" height="13" rx="2" />
                  <path d="M5 16c-1.1 0-2-.9-2-2V5c0-1.1.9-2 2-2h9c1.1 0 2 .9 2 2" />
                </svg>
              </button>
              <button v-if="turn.id === editableTurnId" type="button" class="chat-copy-btn"
                title="删除本轮对话" aria-label="删除本轮对话" :disabled="blocked" @click="confirmRound(false, $event)">
                <svg viewBox="0 0 24 24" aria-hidden="true">
                  <path d="M3 6h18M19 6l-1 14a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2L5 6m4 0V4a2 2 0 0 1 2-2h2a2 2 0 0 1 2 2v2m-5 4v8m4-8v8" />
                </svg>
              </button>
            </div>
            <div v-if="turn.record?.answerStatus" class="completion">
              {{ turn.record.answerStatus === 'length' ? '回答达到输出上限' : '回答传输中断' }}
              <button v-if="turn.id === leaf?.nodeId && !pending && !editing" type="button"
                :disabled="blocked" @click="continueAnswer">继续回答</button>
            </div>
          </template>
          <div v-if="sending && !streamText && !streamAnswer?.reasoning" role="status">{{ streamAnswer?.status || '正在回答…' }}</div>
          <MarkdownAnswer v-if="failed && partial" class="markdown-body" :style="answerStyle" :content="partial" />
          <div v-if="error && failed" class="inline-error" role="alert">
            <span>{{ error }}</span> <button type="button" :disabled="blocked" @click="retry">重试</button>
          </div>
        </div>
      </div>
      <div v-if="editing" class="actions">
        <span>重新编辑本轮问题</span>
        <button type="button" :disabled="blocked" @click="cancelEdit">取消编辑</button>
      </div>
      <div v-if="attachments.length && !sending" class="images">
        <div v-for="(image, i) in attachments" :key="image.id">
          <button type="button" :aria-label="`预览待发送图片 ${i + 1}`"
            @click="previewImage(image.compressedDataUrl, '待发送图片')"><img :src="image.compressedDataUrl" alt="" /></button>
          <button type="button" :aria-label="`移除图片 ${i + 1}`" :disabled="blocked"
            @click="removeAttachment(image.id)">×</button>
        </div>
      </div>
      <div v-if="pasteFeedback" role="status">{{ pasteFeedback }}</div>
      <div class="options">
        <PdfReadingMode v-if="readerRef?.getPdfDocumentId?.() || shelfReading" :disabled="blocked" />
        <ModelReasoningPicker :model-profiles="modelProfiles" :model-selection="modelSelection"
          :disabled="blocked" :saving-selection="savingSelection"
          @select-model="emit('select-model', $event)" @change-reasoning="emit('change-reasoning', $event)" />
      </div>
      <form @submit.prevent="sending ? emit('stop') : submit()">
        <textarea ref="input" v-model="draft" rows="2" aria-label="原地问问题"
          :placeholder="context.tip ? '继续追问…' : '想了解什么？'"
          :readonly="sending" @paste="paste" @keydown="handleInputKey" />
        <button type="submit" :disabled="sending ? stopping : blocked || (!draft.trim() && !attachments.length)">
          {{ sending ? '停止' : '发送' }}
        </button>
      </form>
    </section>
  </Teleport>
</template>

<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue';
import { captureQuote, inlineThreads } from '../composables/inlineQuotes.js';
import { indexTurns } from '../composables/useMessageActions.js';
import ModelReasoningPicker from '../../../components/ModelReasoningPicker.vue';
import { useScrollBottom } from '../composables/useScrollBottom.js';
import ReasoningBlock from './ReasoningBlock.vue';
import MarkdownAnswer from './MarkdownAnswer.vue';
import { copyCodeBlock, copyText } from '../composables/chatCopy.js';
import SelectionActionIcon from '../../Reader/components/SelectionActionIcon.vue';
import PanelHandles from '../../Reader/components/PanelHandles.vue';
import { useFloatingPanel } from '../../Reader/composables/useFloatingPanel.js';
import { useChatInput } from '../composables/useChatInput.js';
import { inlineAnswerSize } from '../../../composables/useAppSettings.js';
import { previewImage } from '../../../composables/useImagePreview.js';
import PdfReadingMode from '../../../components/PdfReadingMode.vue';
import PdfSourceList from './PdfSourceList.vue';
import { confirmDelete, confirmEdit } from '../../../composables/useToast.js';

const props = defineProps({
  container: Object,
  messages: { type: Array, default: () => [] },
  treeMessages: { type: Array, default: () => [] },
  openId: String,
  inlineJump: Object,
  modelProfiles: Array,
  modelSelection: Object,
  savingSelection: Boolean,
  sending: Boolean,
  busy: Boolean,
  stopping: Boolean,
  readerRef: Object,
  shelfReading: Boolean,
  openShelfSource: Function,
  canReplace: { type: Boolean, default: true },
  staging: Boolean,
  error: String,
  streamText: String,
  streamAnswer: Object,
});
const emit = defineEmits(['locate', 'jump', 'select-model', 'change-reasoning', 'ask', 'close', 'promote', 'open', 'delete', 'stop', 'delete-round']);
const partial = ref('');
const toolbar = ref(null);
const popup = ref(null);
const input = ref(null);
const history = ref(null);
const messageContent = ref(null);
const { handleScroll, handleWheel, observeSize, scrollToBottom, forceScrollToBottom, setReadingPosition } = useScrollBottom();
watch([history, messageContent], ([container, content], _, onCleanup) => {
  const disconnect = observeSize(container, content);
  if (disconnect) onCleanup(disconnect);
}, { flush: 'post' });
const selection = shallowRef(null);
const deleteMenu = ref(null);
const localAsk = shallowRef(null);
const pending = ref(null);
const dismissed = ref(false);
const pasteFeedback = ref('');
const processingPaste = ref(false);
const { draft, attachments, handlePaste, removeAttachment, clearInput } = useChatInput(computed(() => props.sending), pasteFeedback);
const blocked = computed(() => props.busy || props.sending || props.savingSelection || processingPaste.value);
const editing = shallowRef(null);
const answerStyle = computed(() => ({ fontSize: inlineAnswerSize.value + 'px' }));
const failed = ref(false);
const targets = shallowRef(new Map());
const assistantSelector = '[data-role="assistant"][data-node-id]';

// 同轮的两条消息共享节点，追问链只沿父节点回溯。
const tree = computed(() => indexTurns(props.treeMessages));
const existingBranch = computed(() => {
  for (const turn of [...(context.value?.turns || [])].reverse()) {
    const branch = tree.value.ordinary.get(turn.id)?.[0];
    if (branch) return branch;
  }
});
const answers = computed(() => new Map(
  props.treeMessages.filter(m => m.role === 'assistant').map(m => [m.nodeId, m])
));

function thread(id) {
  const source = tree.value.source(id);
  if (!source || source === id) return null;
  const turns = [];
  let node = tree.value.nodes.get(id);
  while (node.kind === 'inline') {
    turns.push({ id: node.nodeId, question: node.content, images: node.attachments, record: answers.value.get(node.nodeId), answer: answers.value.get(node.nodeId)?.content });
    node = tree.value.nodes.get(node.parentId);
  }
  turns.reverse();
  const root = tree.value.nodes.get(turns[0].id);
  return { tip: id, source, root: root.nodeId, quote: root.quote, turns };
}

const context = computed(() => {
  if (dismissed.value) return null;
  return localAsk.value || thread(props.openId);
});

const leaf = computed(() => {
  const id = context.value?.tip;
  if (!id || props.staging || tree.value.children.has(id) || !answers.value.has(id)) return null;
  return tree.value.nodes.get(id);
});

const editableTurnId = computed(() => props.canReplace && !pending.value && !editing.value ? leaf.value?.nodeId : null);
const threads = computed(() => inlineThreads(tree.value));
const related = shallowRef([]);
const activeMark = shallowRef(null);

function rootsFor(mark) {
  try {
    const ids = JSON.parse(mark.dataset.askRoots);
    return Array.isArray(ids) ? ids : [];
  } catch { return []; }
}

function activateQuote(event) {
  if (event.isComposing) return;
  if (event.type === 'keydown' && !['Enter', ' '].includes(event.key)) return;
  if (event.type === 'click' && window.getSelection()?.toString().trim()) return;
  const mark = event.target?.closest?.('.inline-quote[data-ask-roots]');
  if (!mark) return;
  const answer = answerFor(mark);
  if (!answer || targets.value.get(answer.dataset.nodeId) !== answer) return;
  const roots = rootsFor(mark);
  const choices = threads.value.get(answer.dataset.nodeId)?.filter(t => roots.includes(t.root));
  if (!choices?.length) return;
  event.preventDefault();
  event.stopPropagation();
  if (blocked.value) return;
  if (event.type === 'contextmenu') {
    if (props.staging) return;
    selection.value = null;
    deleteMenu.value = {
      source: answer.dataset.nodeId,
      roots: [...new Set(choices.map(t => t.root))],
      point: { left: event.clientX, top: event.clientY, bottom: event.clientY, width: 0 },
      choosing: false,
    };
    return;
  }
  deleteMenu.value = null;
  related.value = choices;
  activeMark.value = mark;
  openThread(choices.at(-1).id);
}

function requestDelete() {
  const menu = deleteMenu.value;
  if (menu.roots.length === 1) return confirmRemoval(menu.roots[0]);
  menu.choosing = true;
  nextTick(() => {
    position();
    toolbar.value?.querySelector('select')?.focus();
  });
}

async function confirmRemoval(root) {
  const question = tree.value.nodes.get(root)?.content;
  deleteMenu.value = null;
  if (!question) return;
  const confirmed = await confirmDelete(`原地问（${question}）及其所有追问和分支`, true);
  if (confirmed && !blocked.value && !props.staging && tree.value.nodes.has(root)) emit('delete', root);
}

watch([threads, targets, blocked, () => props.staging], () => {
  deleteMenu.value = null;
});

// v-html may be replaced on sync. Resolve the fresh spans by thread ID;
// active highlighting must never enter Markdown or the model prompt.
function syncHighlight() {
  const { root, source } = context.value || {};
  let first;
  for (const [id, target] of targets.value) {
    for (const mark of target.querySelectorAll('.inline-quote[data-ask-roots]')) {
      const active = id === source && !!root && rootsFor(mark).includes(root);
      mark.classList.toggle('is-open', active);
      if (active) first ??= mark;
    }
  }
  if (!activeMark.value?.isConnected || !activeMark.value?.classList.contains('is-open')) activeMark.value = first;
  if (!first) {
    related.value = [];
  } else {
    const roots = rootsFor(first);
    related.value = threads.value.get(source)?.filter(item => roots.includes(item.root)) || [];
  }
}
watch([context, targets, threads], syncHighlight, { flush: 'post' });

watch(() => props.streamText, text => {
  if (pending.value && text) partial.value = text;
});
const displayedTurns = computed(() => {
  const turns = (context.value?.turns || []).slice();
  if (pending.value) {
    turns.push({
      id: 'pending',
      question: pending.value.text,
      images: pending.value.inlineAttachments?.map(image => image.compressedDataUrl),
      record: props.streamAnswer, answer: props.streamText,
    });
  }
  return turns;
});

function updateTargets() {
  const visible = new Set(props.messages.filter(m => m.role === 'assistant' && !m.deleted).map(m => m.nodeId));
  const next = new Map();
  for (const target of props.container?.querySelectorAll(assistantSelector) || []) {
    if (visible.has(target.dataset.nodeId)) next.set(target.dataset.nodeId, target);
  }
  if (selection.value && !visible.has(selection.value.source)) selection.value = null;
  if (localAsk.value && !visible.has(localAsk.value.source)) {
    localAsk.value = null;
    pending.value = null;
    resetComposer();
  }
  if (next.size !== targets.value.size || [...next].some(([id, el]) => targets.value.get(id) !== el)) {
    targets.value = next;
  }
}

watch(() => props.container, (container, _, cleanup) => {
  updateTargets();
  if (!container) return;
  const observer = new MutationObserver(() => {
    updateTargets();
    if (context.value?.root) syncHighlight();
  });
  observer.observe(container, { childList: true, subtree: true, attributes: true, attributeFilter: ['data-node-id'] });
  cleanup(() => observer.disconnect());
}, { immediate: true, flush: 'post' });
watch(() => props.messages.map(m => m.nodeId), updateTargets, { flush: 'post' });

function answerFor(node) {
  return (node.nodeType === 1 ? node : node.parentElement)?.closest(assistantSelector);
}

function readSelection(event) {
  if (event.button === 2 || deleteMenu.value) return;
  if (toolbar.value?.contains(event.target)) return;
  selection.value = null;
  const selected = window.getSelection();
  if (context.value || selected?.rangeCount !== 1 || selected.isCollapsed) return;
  const range = selected.getRangeAt(0);
  const answer = answerFor(range.startContainer);
  if (!answer || answer !== answerFor(range.endContainer)) return;
  const source = answer.dataset.nodeId;
  if (targets.value.get(source) !== answer) return;
  const content = answer.querySelector('.markdown-body');
  if (content && (!content.contains(range.startContainer) || !content.contains(range.endContainer))) return;
  if ([...answer.querySelectorAll('button')].some(el => range.intersectsNode(el))) return;
  const quote = selected.toString().trim();
  if (!quote) return;
  const captured = content && captureQuote(content, range);
  selection.value = { source, ...(captured || { quote }), range: range.cloneRange(), turns: [] };
}

function copySelection() {
  copyText(selection.value.quote);
  selection.value = null;
}

function resetComposer() {
  clearInput();
  editing.value = null;
  pasteFeedback.value = '';
  failed.value = false;
}

function locateSource(source) {
  if (blocked.value) return;
  if (source.shelfId) props.openShelfSource?.(source);
  else props.readerRef?.showPdfSource?.(source);
}

async function paste(event) {
  if (blocked.value) {
    if (Array.from(event.clipboardData?.items || []).some(item => item.type.startsWith('image/'))) {
      event.preventDefault();
    }
    return;
  }
  const current = context.value;
  processingPaste.value = true;
  try {
    await handlePaste(event);
    if (current?.tip !== context.value?.tip || current?.source !== context.value?.source) resetComposer();
  } finally {
    processingPaste.value = false;
  }
}

async function confirmRound(edit, event) {
  const node = leaf.value;
  if (!node || blocked.value || editing.value || !props.canReplace) return;
  const anchor = {
    trigger: event.currentTarget,
    pointer: event.detail > 0 ? { x: event.clientX, y: event.clientY } : null,
  };
  const confirmed = edit
    ? await confirmEdit('新回答保存成功后会替换本轮问答。', anchor)
    : await confirmDelete('本轮对话', true, anchor);
  if (!confirmed || blocked.value || leaf.value !== node || editing.value) return;
  if (!edit) return emit('delete-round', node.nodeId);
  editing.value = { node, draft: draft.value, attachments: attachments.value };
  failed.value = false;
  draft.value = node.content;
  attachments.value = (node.attachments || []).map((src, i) => ({
    id: `saved-${i}`, compressedDataUrl: src, originalDataUrl: src,
  }));
  nextTick(() => input.value?.focus({ preventScroll: true }));
}

function cancelEdit() {
  if (!editing.value || blocked.value) return;
  draft.value = editing.value.draft;
  attachments.value = editing.value.attachments;
  editing.value = null;
  failed.value = false;
}

function startAsk() {
  dismissed.value = false;
  failed.value = false;
  localAsk.value = selection.value;
  selection.value = null;
  window.getSelection()?.removeAllRanges();
}

function openThread(id) {
  if (blocked.value) return;
  dismissed.value = false;
  failed.value = false;
  localAsk.value = null;
  resetComposer();
  emit('open', id);
  nextTick(() => forceScrollToBottom(history.value));
}

function close() {
  if (props.stopping || processingPaste.value) return;
  dismissed.value = true;
  localAsk.value = null;
  pending.value = null;
  resetComposer();
  emit('close');
}

const continuation = '请从上一条回答中断的位置继续，沿用已有的 PDF 资料和引用编号。';
const retryContinuation = ref(false);

function continueAnswer() {
  if (leaf.value && !editing.value) submit(true);
}

function retry() {
  if (retryContinuation.value) continueAnswer();
  else submit();
}

function submit(reuseContext = false) {
  if (blocked.value || pending.value || !context.value) return;
  const { source, tip, quote } = context.value;
  const text = reuseContext ? continuation : draft.value.trim() || (attachments.value.length ? '请解释图片' : '');
  if (!text) return;
  const request = { parentId: tip || source, quote, text };
  if (!tip && context.value.quoteAnchor) request.quoteAnchor = context.value.quoteAnchor;
  if (editing.value) {
    const node = editing.value.node;
    if (leaf.value?.nodeId !== node.nodeId || leaf.value.parentId !== node.parentId) {
      pasteFeedback.value = '本轮已有后续对话或已变更，请取消编辑。';
      return;
    }
    request.parentId = node.parentId;
    request.replaceId = node.nodeId;
    if (node.quoteAnchor) request.quoteAnchor = node.quoteAnchor;
  }
  if (reuseContext) request.reuseContext = true;
  else if (attachments.value.length) request.inlineAttachments = [...attachments.value];
  failed.value = false;
  partial.value = '';
  pending.value = request;
  emit('ask', request);
  forceScrollToBottom(history.value);
}

function handleInputKey(event) {
  if (event.key !== 'Enter' || event.shiftKey || event.isComposing || event.keyCode === 229) return;
  event.preventDefault();
  submit();
}

watch(() => props.openId, () => {
  selection.value = null;
  if (dismissed.value && props.sending) return;
  const saved = pending.value;
  const previousEdit = editing.value;
  dismissed.value = false;
  failed.value = false;
  localAsk.value = null;
  pending.value = null;
  if (saved?.reuseContext) return;
  resetComposer();
  if (saved?.replaceId && previousEdit) {
    draft.value = previousEdit.draft;
    attachments.value = previousEdit.attachments;
  }
});
watch(() => props.sending, sending => {
  if (sending) return;
  if (pending.value) {
    failed.value = Boolean(props.error);
    retryContinuation.value = !!pending.value.reuseContext;
    if (!failed.value && !retryContinuation.value) resetComposer();
  }
  pending.value = null;
  nextTick(() => input.value?.focus({ preventScroll: true }));
});

// 选区可以跨越多个 Markdown 行内元素。浮窗以选区末行定位，历史追问回退到来源回答。
function position() {
  const panel = toolbar.value;
  const current = deleteMenu.value || selection.value;
  if (!panel || !current || !props.container) return;
  const bounds = props.container.getBoundingClientRect();
  const left = Math.max(0, bounds.left) + 6;
  const right = Math.min(window.innerWidth, bounds.right) - 6;
  const top = Math.max(0, bounds.top) + 6;
  const bottom = Math.min(window.innerHeight, bounds.bottom) - 6;
  panel.style.visibility = right <= left || bottom <= top ? 'hidden' : '';
  if (right <= left || bottom <= top) return;
  panel.style.maxWidth = right - left + 'px';
  panel.style.maxHeight = bottom - top + 'px';
  const rows = current.range?.getClientRects();
  const rect = rows?.[rows.length - 1];
  const anchor = current.point || (rect?.height ? rect : bounds);
  if (toolbar.value && (anchor.bottom < top || anchor.top > bottom)) {
    selection.value = null;
    deleteMenu.value = null;
    return;
  }
  const { width, height } = panel.getBoundingClientRect();
  const x = anchor.left + (anchor.width - width) / 2;
  const above = anchor.top - height - 6;
  const below = anchor.bottom + 6;
  const fitsAbove = above >= top;
  const y = fitsAbove ? above : below;
  panel.style.left = Math.max(left, Math.min(x, right - width)) + 'px';
  panel.style.top = Math.max(top, Math.min(y, bottom - height)) + 'px';
}

const panel = useFloatingPanel(popup, 'chat-inline', (width, height) => {
  const current = context.value;
  if (!current) return null;
  const rows = current.range?.getClientRects() || activeMark.value?.getClientRects();
  const rect = rows?.[rows.length - 1];
  const anchor = rect?.height ? rect : targets.value.get(current.source)?.getBoundingClientRect()
    || props.container?.getBoundingClientRect();
  if (!anchor) return null;
  const below = anchor.bottom + 6;
  const above = anchor.top - height - 6;
  return {
    leftOverride: anchor.left + (anchor.width - width) / 2,
    top: below + height > window.innerHeight - 8 && above >= 8 ? above : below,
  };
});
watch([context, targets, activeMark], panel.placePopup, { flush: 'post' });
watch([selection, deleteMenu, targets], position, { flush: 'post' });
watch(context, (current, previous) => {
  if (current && !previous) {
    input.value?.focus({ preventScroll: true });
    if (!props.inlineJump) forceScrollToBottom(history.value);
  }
}, { flush: 'post' });
watch(() => props.inlineJump, request => {
  const viewport = history.value;
  if (!request || !viewport) return;
  updateTargets();
  syncHighlight();
  const mark = activeMark.value;
  const target = mark || targets.value.get(context.value?.source);
  if (target && props.container) {
    const rect = target.getBoundingClientRect();
    const box = props.container.getBoundingClientRect();
    const top = props.container.scrollTop + rect.top - box.top - (mark ? (box.height - rect.height) / 2 : 0);
    emit('locate', props.container, top);
    mark?.animate?.([{ backgroundColor: '#ffcf54' }, { backgroundColor: 'transparent' }],
      { duration: 550, iterations: 2 });
    nextTick(panel.placePopup);
  }
  const question = [...messageContent.value.querySelectorAll('.inline-question')]
    .find(el => el.dataset.questionId === request.questionId);
  if (!question) return;
  const offset = question.getBoundingClientRect().top - viewport.getBoundingClientRect().top;
  setReadingPosition(viewport, viewport.scrollTop + offset, { pauseAtBottom: true });
}, { flush: 'post' });
watch(displayedTurns, () => {
  scrollToBottom(history.value);
  nextTick(panel.placePopup);
});

function onPointerDown(event) {
  if (toolbar.value?.contains(event.target)) return;
  selection.value = null;
  deleteMenu.value = null;
}
function onKeyDown(event) {
  if (document.querySelector?.('.image-preview-overlay, .picker-menu, .toast-overlay')) return;
  if (event.key !== 'Escape' || event.isComposing || !(context.value || selection.value || deleteMenu.value)) return;
  event.preventDefault();
  event.stopPropagation();
  if (deleteMenu.value) deleteMenu.value = null;
  else if (editing.value && !blocked.value) cancelEdit();
  else if (context.value) close();
  else selection.value = null;
}
function onKeyUp(event) {
  if (event.shiftKey && event.key.startsWith('Arrow')) readSelection(event);
}

onMounted(() => {
  document.addEventListener('contextmenu', activateQuote, true);
  document.addEventListener('click', activateQuote, true);
  document.addEventListener('keydown', activateQuote, true);
  document.addEventListener('pointerdown', onPointerDown, true);
  document.addEventListener('pointerup', readSelection);
  document.addEventListener('keydown', onKeyDown, true);
  document.addEventListener('keyup', onKeyUp);
  window.addEventListener('resize', position);
  window.addEventListener('scroll', position, true);
  position();
});
onBeforeUnmount(() => {
  document.removeEventListener('contextmenu', activateQuote, true);
  document.removeEventListener('click', activateQuote, true);
  document.removeEventListener('keydown', activateQuote, true);
  document.removeEventListener('pointerdown', onPointerDown, true);
  document.removeEventListener('pointerup', readSelection);
  document.removeEventListener('keydown', onKeyDown, true);
  document.removeEventListener('keyup', onKeyUp);
  window.removeEventListener('resize', position);
  window.removeEventListener('scroll', position, true);
});
</script>

<style scoped>
.inline-tools, .inline-popup {
  color: var(--reader-ink);
  font-size: 13px;
  line-height: 1.55;
}
.inline-tools button, .inline-popup button:where(:not(.chat-copy-btn)) {
  padding: 4px 8px;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: var(--reader-accent);
  font: inherit;
  cursor: pointer;
  white-space: nowrap;
}
.inline-tools button:hover, .inline-popup button:where(:not(.chat-copy-btn)):hover {
  background: var(--reader-group);
}
button:disabled {
  opacity: .5;
  cursor: default;
}
.inline-tools, .inline-popup {
  position: fixed;
  z-index: 1000;
  display: flex;
  box-sizing: border-box;
  background: var(--reader-surface);
  border: 1px solid var(--reader-line);
  border-radius: 10px;
  box-shadow: var(--reader-popover-shadow);
  padding: 4px;
}
.inline-tools {
  align-items: center;
  z-index: 1001;
}
.inline-tools button[aria-label] {
  display: grid;
  place-items: center;
  width: 32px;
  height: 32px;
  padding: 0;
}
.inline-tools select {
  width: 200px;
  min-width: 0;
}
.inline-popup {
  width: 360px;
  max-width: calc(100vw - 16px);
  max-height: calc(100vh - 16px);
  flex-direction: column;
  padding: 10px 12px;
  gap: 8px;
  overflow: auto;
  overscroll-behavior: contain;
}
header, form {
  display: flex;
  align-items: center;
  gap: 6px;
}
header strong {
  margin-right: auto;
}
header button:last-child {
  font-size: 18px;
  line-height: 1;
}
select {
  min-width: 0;
  max-width: 100%;
  color: var(--reader-ink);
  background: var(--reader-surface);
  border: 1px solid var(--reader-line);
  border-radius: 6px;
  padding: 4px;
}
blockquote {
  margin: 0;
  padding-left: 8px;
  border-left: 2px solid var(--reader-accent);
  color: var(--reader-accent);
  overflow-wrap: anywhere;
  display: -webkit-box;
  -webkit-line-clamp: 3;
  -webkit-box-orient: vertical;
  overflow: hidden;
  flex-shrink: 0;
}
.inline-history {
  flex: 1 1 auto;
  overflow-anchor: none;
  overflow: auto;
  overscroll-behavior: contain;
  overflow-wrap: anywhere;
  min-height: 0;
}
.inline-history, .inline-history :deep(*), blockquote, textarea {
  user-select: text;
  -webkit-user-select: text;
}
.actions, .options, .images, .completion {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px;
}
.actions { justify-content: flex-end; font-size: 12px; }
.inline-history .actions { margin-top: 6px; }
.answer-actions { padding-right: 8px; }
.options { justify-content: space-between; }
.images { overflow: auto; max-height: 86px; }
.images > div { display: flex; align-items: flex-start; }
.images img { display: block; width: 52px; height: 52px; object-fit: contain; }
.inline-popup > :not(.inline-history, .images) { flex-shrink: 0; }
.inline-question {
  width: fit-content;
  max-width: 90%;
  box-sizing: border-box;
  margin: 6px 0 6px auto;
  padding: 8px;
  background: var(--reader-bubble);
  border-radius: 6px;
}
.inline-question-text {
  white-space: pre-wrap;
}
.inline-error {
  color: var(--danger);
}
.markdown-body :deep(h1) {
  font-size: 1.35em;
}

.markdown-body :deep(h2) {
  font-size: 1.2em;
}

.markdown-body :deep(h3) {
  font-size: 1.1em;
}

.markdown-body :deep(h4) {
  font-size: 1.05em;
}

.markdown-body :deep(:is(h5, h6)) {
  font-size: 1em;
}

.markdown-body :deep(p) {
  margin: 6px 0;
}
.markdown-body :deep(pre), .markdown-body :deep(.katex-display) {
  overflow-x: auto;
}
.markdown-body :deep(img) {
  max-width: 100%;
}
.markdown-body :deep(a) {
  color: var(--reader-accent);
}
textarea {
  flex: 1;
  min-width: 0;
  padding: 6px 8px;
  resize: none;
  border: 1px solid var(--reader-line);
  border-radius: 8px;
  background: var(--reader-field);
  color: inherit;
  font: inherit;
}
textarea:focus {
  border-color: var(--reader-accent);
  outline: 3px solid var(--focus-halo);
}
form button[type="submit"]:enabled:hover { background: var(--reader-active); }
form button[type="submit"] {
  background: var(--reader-accent);
  color: var(--on-accent);
}
</style>
