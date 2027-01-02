<script setup>
import { inlineAnswerSize } from '../../../composables/useAppSettings.js';
import PanelHandles from './PanelHandles.vue';
import { useFloatingPanel } from '../composables/useFloatingPanel.js';
import { confirmDelete, confirmEdit } from '../../../composables/useToast.js';
import { inlineSelectionRegions } from '../composables/pdfSelectionUnderlines.js';
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import PdfReadingMode from '../../../components/PdfReadingMode.vue';
import ModelReasoningPicker from '../../../components/ModelReasoningPicker.vue';
import { defaultInlineQuestion } from '../composables/useInlineAsk';
import PdfSourceList from '../../ChatPanel/components/PdfSourceList.vue';
import { useScrollBottom } from '../../ChatPanel/composables/useScrollBottom.js';
import { useStreamStatus } from '../../ChatPanel/composables/useStreamStatus.js';
import ReasoningBlock from '../../ChatPanel/components/ReasoningBlock.vue';
import MarkdownAnswer from '../../ChatPanel/components/MarkdownAnswer.vue';
import { copyCodeBlock, copyText } from '../../ChatPanel/composables/chatCopy';

const props = defineProps({
  conversation: { type: Object, required: true },
  modelSelection: { type: Object, required: true },
  modelProfiles: Array,
  saveInlineModel: Function,
  savingApiSettings: Boolean,
  saveReasoningLevel: { type: Function, required: true },
  documentId: String,
  pageCanvas: { type: Object, default: null },
});
const emit = defineEmits(['locate', 'rollback', 'close', 'send', 'continue-answer', 'stop', 'update:question', 'retry', 'save-note', 'toggle-underline']);
const underlineLabel = computed(() => props.conversation.anchor.underlineHidden ? '显示下划线' : '隐藏下划线');

const lastQuestion = computed(() => {
  const { messages, pending } = props.conversation;
  const index = messages.length - 2;
  return !pending && messages[index]?.role === 'user' && messages[index + 1]?.role === 'assistant'
    ? index : -1;
});

async function confirmRound(edit, event) {
  const view = props.conversation;
  const answer = view.messages.at(-1);
  const anchor = {
    trigger: event.currentTarget,
    pointer: event.detail > 0 ? { x: event.clientX, y: event.clientY } : null,
  };
  const confirmed = edit
    ? await confirmEdit('', anchor)
    : await confirmDelete('本轮对话', true, anchor);
  if (!confirmed || !dialog.value || view !== props.conversation ||
      lastQuestion.value < 0 || answer !== view.messages.at(-1)) return;
  emit('rollback', edit);
}

const dialog = ref(null);
const input = ref(null);
const viewport = ref(null);
const { handleScroll, handleWheel, observeSize, scrollToBottom, resetScrollState } = useScrollBottom();
const { position, placePopup, start, reset, panelEvents } = useFloatingPanel(dialog, 'inline', () => {
  if (!props.pageCanvas) return null;
  const rect = props.pageCanvas.getBoundingClientRect();
  const { x, y } = props.conversation.anchor;
  const point = rect.left + x * rect.width;
  return { left: point - 8, right: point + 8, top: rect.top + y * rect.height };
});

const imagePreview = ref(null);
const imagePanel = ref(null);
const closeImageButton = ref(null);
const imagePosition = ref({});
let previewTrigger;

function placeImagePreview() {
  if (!imagePreview.value || !dialog.value || !imagePanel.value) return;
  const anchor = dialog.value.getBoundingClientRect();
  const gap = 8;
  const roomRight = window.innerWidth - anchor.right - 2 * gap;
  const roomLeft = anchor.left - 2 * gap;
  const openRight = roomRight >= 360 || roomRight >= roomLeft;
  const sideRoom = openRight ? roomRight : roomLeft;
  const width = Math.min(360, window.innerWidth - 2 * gap, Math.max(180, sideRoom));
  const left = openRight ? anchor.right + gap : anchor.left - width - gap;
  const height = imagePanel.value.offsetHeight;
  imagePosition.value = {
    width: `${width}px`,
    left: `${Math.max(gap, Math.min(left, window.innerWidth - width - gap))}px`,
    top: `${Math.max(gap, Math.min(anchor.top, window.innerHeight - height - gap))}px`,
  };
}

async function openImagePreview(src, alt, event) {
  previewTrigger = event.currentTarget;
  imagePreview.value = { src, alt };
  await nextTick();
  placeImagePreview();
  closeImageButton.value?.focus();
}

function closeImagePreview(restoreFocus = true) {
  imagePreview.value = null;
  if (restoreFocus) previewTrigger?.focus();
  previewTrigger = null;
}

function dismissImageOnOutsideClick(event) {
  if (imagePreview.value && !imagePanel.value?.contains(event.target)) {
    closeImagePreview(false);
  }
}

function handlePreviewEscape(event) {
  if (event.key !== 'Escape' || !imagePreview.value) return;
  event.preventDefault();
  event.stopPropagation();
  closeImagePreview();
}

watch(position, placeImagePreview, { flush: 'post' });

const messages = computed(() => {
  const { messages, pending } = props.conversation;
  if (pending) return [...messages, pending.question, pending.answer];
  return props.conversation.interrupted ? [...messages, props.conversation.interrupted] : messages;
});

const displayedStatus = useStreamStatus(() => ({
  sessionId: props.conversation.key,
  index: props.conversation.pending ? props.conversation.messages.length + 1 : -1,
  text: props.conversation.pending?.answer.status || '',
}));

let observer;
onMounted(() => {
  observer = new ResizeObserver(placePopup);

  if (props.pageCanvas) observer.observe(props.pageCanvas);
  document.addEventListener('pointerdown', dismissImageOnOutsideClick, true);
  document.addEventListener('keydown', handlePreviewEscape, true);
  placePopup();
});
onBeforeUnmount(() => {
  observer?.disconnect();
  document.removeEventListener('pointerdown', dismissImageOnOutsideClick, true);
  document.removeEventListener('keydown', handlePreviewEscape, true);
});

watch(() => [props.conversation.loaded, props.conversation.sending], async ([loaded, sending]) => {
  if (!loaded || sending) return;
  await nextTick();
  input.value?.focus({ preventScroll: true });
}, { immediate: true });

watch([
  () => messages.value.length,
  () => props.conversation.pending?.question,
  () => props.conversation.pending?.answer.content,
  () => displayedStatus.value?.text,
], async ([, question], [, previousQuestion] = []) => {
  if (question && question !== previousQuestion) resetScrollState();
  await nextTick();
  await scrollToBottom(viewport.value);
}, { immediate: true });

const messageContent = ref(null);
watch([viewport, messageContent], ([container, content], _, onCleanup) => {
  const disconnect = observeSize(container, content);
  if (disconnect) onCleanup(disconnect);
}, { flush: 'post' });

const reasoningError = ref('');
async function selectModel(selection) {
  reasoningError.value = '';
  if (!await props.saveInlineModel(selection)) reasoningError.value = '切换模型失败，请重试。';
}

async function changeReasoning(level) {
  reasoningError.value = '';
  if (!await props.saveReasoningLevel('inline', level)) {
    reasoningError.value = '保存思考强度失败，请重试。';
  }
}

function handleKeydown(event) {
  if (event.isComposing || event.keyCode === 229) return;
  if (event.key === 'Escape') {
    event.stopPropagation();
    emit('close');
  } else if (event.key === 'Enter' && !event.shiftKey && event.target === input.value) {
    event.preventDefault();
    if (!props.savingApiSettings) emit('send');
  }
}
</script>

<template>
  <Teleport to="body">
    <section
      ref="dialog"
      class="inline-ask-popup"
      role="dialog"
      aria-label="原地问"
      :style="position"
      v-on="panelEvents"
      :class="{ 'panel-sized': position.height }"
      @keydown="handleKeydown"
    >
      <PanelHandles @resize="start" />
      <header class="panel-grip" title="拖动移动，双击恢复默认大小和位置" @pointerdown="start" @dblclick="reset">
        <strong>原地问</strong>
        <div class="header-actions">
          <button v-if="conversation.id && inlineSelectionRegions(conversation.anchor.selection).length"
            class="underline-toggle"
            type="button"
            :title="underlineLabel"
            aria-label="显示下划线"
            :aria-pressed="!conversation.anchor.underlineHidden"
            :disabled="conversation.savingUnderline"
            @click="emit('toggle-underline')"
          >
            <svg width="15" height="15" viewBox="0 0 16 16" fill="none" stroke="currentColor"
              stroke-width="1.5" stroke-linecap="round" aria-hidden="true">
              <path d="M4.5 2.5v5a3.5 3.5 0 0 0 7 0v-5M3 13.5h10" />
            </svg>
          </button>
          <button class="inline-close" type="button" aria-label="收起原地问" @click="emit('close')">×</button>
        </div>
      </header>
      <div class="inline-body">
      <details v-if="conversation.anchor.quote" class="inline-quote">
        <summary>论文摘录</summary>
        <blockquote>{{ conversation.anchor.quote }}</blockquote>
      </details>
      <div v-if="conversation.loading && !conversation.loaded" role="status">正在读取问答…</div>
      <div v-else-if="!conversation.loaded" class="inline-error" role="alert">
        {{ conversation.error }}
        <button type="button" @click="emit('retry')">重试</button>
      </div>
      <template v-else>
        <div
          v-if="messages.length"
          ref="viewport"
          class="inline-messages"
          @scroll="handleScroll"
          @wheel.passive="handleWheel"
        >
          <div ref="messageContent" class="inline-message-content">
            <article
              v-for="(message, index) in messages"
              :key="index"
              :class="message.role === 'assistant' ? 'inline-answer' : 'inline-question'"
            >
              <template v-if="message.role === 'assistant'">
                <ReasoningBlock v-if="message.reasoning" :text="message.reasoning" :elapsed="message.reasoningMs"
                :active="message.status === '模型正在推理'" />
                <div v-if="displayedStatus?.index === index && !(message.reasoning && displayedStatus.text.startsWith('模型正在推理'))" class="inline-answer-status" role="status">
                  {{ displayedStatus.text }}
                </div>
                <MarkdownAnswer v-if="message.content" class="inline-markdown"
                  :style="{ fontSize: inlineAnswerSize + 'px' }" @click="copyCodeBlock" :content="message.content" :streaming="message.streaming" />
                <PdfSourceList v-if="message.pdfSources?.length" :sources="message.pdfSources"
                  :document-id="documentId" @locate="emit('locate', $event)" />
                <div v-if="message.answerStatus" class="inline-answer-status inline-answer-completion">
                  <span>{{ message.answerStatus === 'length' ? '回答达到输出上限' : '回答传输中断' }}</span>
                  <button
                    v-if="index === conversation.messages.length - 1 && !conversation.pending"
                    type="button"
                    :disabled="conversation.sending || conversation.loading || conversation.processingPaste || savingApiSettings"
                    @click="emit('continue-answer')"
                  >继续回答</button>
                </div>
              </template>
              <template v-else>
                <div v-if="message.attachments?.length" class="inline-attachments">
                  <button
                    v-for="(src, index) in message.attachments"
                    :key="index"
                    type="button"
                    class="inline-image-preview"
                    :aria-label="`预览已发送图片 ${index + 1}`"
                    @click="openImagePreview(src, `已发送图片 ${index + 1}`, $event)"
                  >
                    <img :src="src" :alt="`已发送图片 ${index + 1}`" />
                  </button>
                </div>
                <div v-if="message.content" class="inline-question-text">{{ message.content }}</div>
              </template>
              <div v-if="message.content" class="inline-message-actions">
                <button
                  v-if="message.role === 'assistant' && !message.streaming"
                  class="inline-save-note"
                  type="button"
                  @click="emit('save-note', message.content)"
                >记为笔记</button>
                <button
                  class="chat-copy-btn"
                  type="button"
                  title="复制 Markdown 原文"
                  aria-label="复制 Markdown 原文"
                  @click="copyText(message.content)"
                >
                  <svg viewBox="0 0 24 24" aria-hidden="true">
                    <rect x="8" y="8" width="13" height="13" rx="2" />
                    <path d="M5 16c-1.1 0-2-.9-2-2V5c0-1.1.9-2 2-2h9c1.1 0 2 .9 2 2" />
                  </svg>
                </button>
                <template v-if="lastQuestion >= 0 && index >= lastQuestion">
                  <button
                    v-if="index === lastQuestion"
                    type="button" class="chat-copy-btn"
                    title="重新编辑这条消息" aria-label="重新编辑这条消息"
                    :disabled="conversation.sending || conversation.loading || conversation.processingPaste"
                    @click="confirmRound(true, $event)"
                  >
                    <svg viewBox="0 0 24 24" aria-hidden="true">
                      <path d="m14 6 4 4M4 16 16.5 3.5a2.8 2.8 0 0 1 4 4L8 20l-5 1z" />
                    </svg>
                  </button>
                  <button
                    type="button" class="chat-copy-btn"
                    title="删除本轮对话" aria-label="删除本轮对话"
                    :disabled="conversation.sending || conversation.loading || conversation.processingPaste"
                    @click="confirmRound(false, $event)"
                  >
                    <svg viewBox="0 0 24 24" aria-hidden="true">
                      <path d="M3 6h18M19 6l-1 14a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2L5 6m4 0V4a2 2 0 0 1 2-2h2a2 2 0 0 1 2 2v2m-5 4v8m4-8v8" />
                    </svg>
                  </button>
                </template>
              </div>
            </article>
          </div>
        </div>
        <div v-if="conversation.error" class="inline-error" role="alert">{{ conversation.error }}</div>
        <div v-if="!conversation.sending && conversation.attachments.length" class="inline-attachments">
          <div v-for="(image, index) in conversation.attachments" :key="image.id" class="inline-draft-image">
            <button
              type="button"
              class="inline-image-preview"
              :aria-label="`预览待发送图片 ${index + 1}`"
              @click="openImagePreview(image.compressedDataUrl, `待发送图片 ${index + 1}`, $event)"
            >
              <img :src="image.compressedDataUrl" :alt="`待发送图片 ${index + 1}`" />
            </button>
            <button type="button" class="inline-image-remove" :aria-label="`移除图片 ${index + 1}`" @click="conversation.removeAttachment(image.id)">×</button>
          </div>
        </div>
        <div v-if="conversation.pasteFeedback" role="status">{{ conversation.pasteFeedback }}</div>
        <div class="inline-pdf-options">
          <PdfReadingMode :disabled="conversation.sending" />
          <ModelReasoningPicker :model-selection="modelSelection" :model-profiles="modelProfiles"
            :disabled="conversation.sending" :saving-selection="savingApiSettings"
            @select-model="selectModel" @change-reasoning="changeReasoning" />
        </div>
        <div v-if="reasoningError" class="inline-error" role="alert">{{ reasoningError }}</div>
        <form @submit.prevent="conversation.sending ? emit('stop') : !savingApiSettings && emit('send')">
          <textarea
            ref="input"
            :value="conversation.question"
            :readonly="conversation.sending"
            :placeholder="defaultInlineQuestion"
            aria-label="原地问问题"
            rows="2"
            @input="emit('update:question', $event.target.value)"
            @paste="conversation.pasteImage"
          />
          <button class="inline-send" type="submit" :disabled="conversation.sending ? conversation.stopping : conversation.processingPaste || conversation.loading || savingApiSettings">
            {{ conversation.sending ? '停止' : '发送' }}
          </button>
        </form>
      </template>
      </div>
    </section>
    <section
      v-if="imagePreview"
      ref="imagePanel"
      class="inline-image-panel"
      role="dialog"
      aria-label="原地问图片预览"
      :style="imagePosition"
    >
      <header>
        <span>{{ imagePreview.alt }}</span>
        <button ref="closeImageButton" type="button" class="inline-close" aria-label="关闭图片预览" @click="closeImagePreview()">×</button>
      </header>
      <img :src="imagePreview.src" :alt="imagePreview.alt" />
    </section>
  </Teleport>
</template>

<style scoped>
.inline-ask-popup {
  position: fixed;
  z-index: 10002;
  display: flex;
  flex-direction: column;
  max-width: calc(100vw - 16px);
  gap: 8px;
  box-sizing: border-box;
  width: min(380px, calc(100vw - 16px));
  max-height: calc(100vh - 16px);
  overflow: hidden;
  padding: 12px;
  border: 1px solid var(--reader-line);
  border-radius: 10px;
  background: var(--surface);
  color: var(--text-primary);
  box-shadow: var(--reader-popover-shadow);
  font-size: 14px;
}

header,
.inline-pdf-options {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 12px;
  font-size: 12px;
}

.inline-pdf-options {
  align-items: center;
  container-type: inline-size;
  justify-content: space-between;
}

.inline-answer-status {
  margin-bottom: 4px;
  color: var(--text-secondary);
  font-size: 13px;
}

.inline-answer-completion {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 6px;
}

form {
  display: flex;
  align-items: center;
  gap: 8px;
}

header {
  align-items: center;
  justify-content: space-between;
}

.header-actions {
  display: flex;
  gap: 4px;
}

button:where(:not(.chat-copy-btn)) {
  padding: 5px 8px;
  border: 1px solid var(--reader-line);
  border-radius: 6px;
  background: var(--reader-tint);
  color: var(--reader-accent);
  cursor: pointer;
}

button:disabled {
  opacity: 0.55;
  cursor: default;
}

.inline-close,
.underline-toggle {
  display: inline-grid;
  place-items: center;
  width: 28px;
  height: 28px;
  padding: 0;
  border: 0;
  background: transparent;
  color: var(--text-primary);
}

.inline-close {
  font-size: 18px;
}

.underline-toggle[aria-pressed="true"],
.underline-toggle:hover {
  background: var(--reader-tint);
  color: var(--reader-accent);
}

.inline-quote {
  padding: 6px 8px;
  border-left: 3px solid var(--border-color);
  background: var(--reader-group);
  color: var(--text-primary);
}

summary {
  cursor: pointer;
}

blockquote {
  max-height: 100px;
  margin: 5px 0 0;
  overflow: auto;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.inline-body {
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-height: 0;
  overflow: auto;
}
.inline-body > * { flex-shrink: 0; }
.panel-sized .inline-body { flex: 1; }
.panel-sized .inline-messages {
  flex: 1 0 64px;
  max-height: none;
  align-content: start;
}
.panel-sized form { margin-top: auto; }
.inline-message-content {
  display: grid;
  gap: 6px;
}
.inline-messages {
  overflow-anchor: none;
  max-height: min(330px, 47vh);
  overflow: auto;
  overflow-wrap: anywhere;
}

.inline-question,
.inline-answer {
  min-width: 0;
  padding: 8px;
  border-radius: 6px;
}

.inline-question {
  justify-self: end;
  max-width: 90%;
  background: var(--reader-bubble);
  white-space: pre-wrap;
}

.inline-answer {
  background: var(--reader-surface);
}

.inline-question-text,
.inline-markdown,
.inline-markdown :deep(*) {
  -webkit-user-select: text;
  user-select: text;
}

.inline-markdown :deep(:is(h1, h2, h3)) {
  margin: 1em 0 0.5em;
  line-height: 1.4;
}

.inline-markdown :deep(h1) {
  font-size: 1.35em;
}

.inline-markdown :deep(h2) {
  font-size: 1.2em;
}

.inline-markdown :deep(h3) {
  font-size: 1.1em;
}

.inline-markdown :deep(h4) {
  font-size: 1.05em;
}

.inline-markdown :deep(:is(h5, h6)) {
  font-size: 1em;
}

.inline-markdown :deep(p) {
  margin: 0 0 6px;
}

.inline-markdown :deep(.copyable-code-block) {
  margin: 6px 0;
  border: 1px solid var(--reader-line);
  border-radius: 6px;
  background: var(--surface);
}

.inline-markdown :deep(.copyable-code-block > pre) {
  padding: 8px;
  background: transparent;
}

.inline-message-actions {
  margin-top: 6px;
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 4px;
}

.inline-markdown :deep(pre),
.inline-markdown :deep(.katex-display),
.inline-markdown :deep(table) {
  max-width: 100%;
  overflow: auto;
}

.inline-markdown :deep(img) {
  max-width: 100%;
}

.inline-attachments {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-bottom: 4px;
}

.inline-attachments img {
  display: block;
  max-width: 100%;
  max-height: 100px;
  border-radius: 4px;
}

.inline-draft-image {
  position: relative;
}

.inline-image-preview {
  max-width: 100%;
  padding: 0;
  border: 0;
  background: transparent;
  cursor: zoom-in;
}

.inline-image-panel {
  position: fixed;
  z-index: 10003;
  display: grid;
  grid-template-rows: auto minmax(0, 1fr);
  gap: 8px;
  box-sizing: border-box;
  width: min(360px, calc(100vw - 16px));
  height: min(340px, calc(100vh - 16px));
  padding: 10px;
  border: 1px solid var(--reader-line);
  border-radius: 10px;
  background: var(--surface);
  color: var(--text-primary);
  box-shadow: var(--reader-popover-shadow);
  font-size: 14px;
}

.inline-image-panel img {
  width: 100%;
  height: 100%;
  object-fit: contain;
}

.inline-image-remove {
  position: absolute;
  top: 2px;
  right: 2px;
}

.inline-save-note {
  margin-inline-end: auto;
}

form {
  align-items: flex-end;
}

textarea {
  background: var(--reader-field);
  color: var(--reader-ink);
  flex: 1;
  min-width: 0;
  padding: 7px;
  resize: vertical;
  border: 1px solid var(--reader-line);
  border-radius: 6px;
  font: inherit;
}

textarea:focus-visible {
  border-color: var(--reader-accent);
  outline: 3px solid var(--focus-halo);
}

.inline-send {
  flex: none;
  background: var(--reader-accent);
  color: var(--on-accent);
  border-color: transparent;
}

.inline-send:enabled:hover { background: var(--reader-active); }

.inline-error {
  color: var(--danger);
  overflow-wrap: anywhere;
}
</style>
