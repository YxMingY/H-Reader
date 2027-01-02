<template>
  <!--
    MessageDisplay - 消息展示组件
    
    职责：
    - 渲染用户和 AI 的对话消息
    - 支持 Markdown 格式渲染（AI 消息）
    - 提供滚动容器，支持自动滚动到底部
    - 处理加载状态和空状态
  -->
  <div ref="messageViewportRef" class="chat-messages" :class="{ following }"
    @scroll="handleScroll" @wheel.passive="emit('wheel', $event)">
    <div ref="messageContentRef" class="chat-message-list">
    <!-- 加载状态 -->
    <div v-if="loadingMessages" class="chat-empty">正在加载对话...</div>
    <!-- 空状态 -->
    <div v-else-if="messages.length === 0 && !interrupted" class="chat-empty">
      当前会话还没有消息，输入内容开始对话
    </div>
    <!-- 消息列表 -->
    <template v-else>
      <template v-for="(message, index) in messages" :key="`${sessionId}-${index}-${message.role}`">
      <BranchSwitcher
        v-if="message.role === 'user' && message.nodeId && !message.parentId && siblings.get('')?.length > 1"
        :turns="siblings.get(message.parentId || '')" :node-id="message.nodeId"
        :disabled="continuationDisabled" @jump="emit('jump', $event)" />
      <div
        :data-node-id="message.nodeId || undefined"
        :data-role="message.role"
        class="chat-message"
        :class="message.role"
      >
        <!-- AI 助手消息：使用 Markdown 渲染 -->
        <template v-if="message.role === 'assistant'">
          <ReasoningBlock v-if="message.reasoning" :text="message.reasoning" :elapsed="message.reasoningMs"
              :active="message.status === '模型正在推理'" />
              <div v-if="displayedStatus?.index === index && !(message.reasoning && displayedStatus.text.startsWith('模型正在推理'))" class="chat-answer-status" role="status">
            {{ displayedStatus.text }}
          </div>
          <details v-if="message.toolNarration?.length" class="chat-tool-narration">
            <summary>查阅过程</summary>
            <p v-for="(text, step) in message.toolNarration" :key="step">{{ text }}</p>
          </details>
          <MarkdownAnswer
            v-if="message.content"
            class="chat-message-content markdown-body"
            :style="{ fontSize: sidebarAnswerSize + 'px' }"
            @click="copyCodeBlock"
            :content="message.content" :streaming="index === streamingMessageIndex"
            :links="threads.get(message.nodeId)"
          />
          <div v-if="message.answerStatus" class="chat-answer-status chat-answer-completion">
            <span>{{ message.answerStatus === 'length' ? '回答达到输出上限' : '回答传输中断' }}</span>
            <button
              v-if="index === messages.length - 1"
              class="chat-continue-button"
              type="button"
              :disabled="continuationDisabled"
              @click="emit('continue-answer')"
            >继续回答</button>
          </div>
          <div v-else-if="!message.content && message.pdfSources?.length" class="chat-answer-status">
            此轮没有保存回答正文
          </div>
        </template>
        <!-- 用户消息：显示文本和图片附件 -->
        <div v-else class="chat-message-user">
          <small v-if="message.readingPage" class="turn-meta">提问时 · PDF 第 {{ message.readingPage }} 页</small>
          <blockquote v-if="message.quote" class="turn-quote">{{ message.quote }}</blockquote>
          <!-- 图片附件列表 -->
          <div v-if="message.attachments && message.attachments.length > 0" class="user-attachments">
            <img
              v-for="(img, imgIndex) in message.attachments"
              :key="imgIndex"
              :src="getImageSrc(img)"
              :alt="'附件图片 ' + (imgIndex + 1)"
              class="attachment-image"
              @click="openImage(img)"
            />
          </div>
          <PdfSelectionList :anchors="message.pdfAnchors || (message.pdfAnchor ? [message.pdfAnchor] : [])" />
          <!-- 文本内容 -->
          <div v-if="message.content" class="chat-message-content">{{ message.content }}</div>
        </div>
        <PdfSourceList v-if="message.pdfSources?.length" :sources="message.pdfSources"
          :document-id="readerRef?.getPdfDocumentId?.()" @locate="$event.shelfId ? openShelfSource?.($event) : readerRef?.showPdfSource($event)" />

        <div class="message-actions">
          <button
            v-if="message.content"
            type="button"
            class="chat-copy-btn"
            title="复制 Markdown 原文"
            aria-label="复制 Markdown 原文"
            @click="copyText(message.content)"
          >
            <svg viewBox="0 0 24 24" aria-hidden="true">
              <rect x="8" y="8" width="13" height="13" rx="2" />
              <path d="M5 16c-1.1 0-2-.9-2-2V5c0-1.1.9-2 2-2h9c1.1 0 2 .9 2 2" />
            </svg>
          </button>
          <button v-if="message.role === 'assistant' && message.nodeId" class="action-btn"
            type="button" title="从此处分支" aria-label="从此处分支" :disabled="continuationDisabled"
            @click="emit('branch', message.nodeId)">
            <svg viewBox="0 0 24 24" aria-hidden="true">
              <circle cx="6" cy="5" r="2.5"/><circle cx="6" cy="19" r="2.5"/>
              <circle cx="18" cy="5" r="2.5"/><path d="M6 8v8m12-8c0 7-12 2-12 8"/>
            </svg>
          </button>
          <button
            v-if="readerRef && message.nodeId"
            type="button"
            class="action-btn"
            @click="startPinMode(index)"
            title="在 PDF 中标记此对话的位置"
            aria-label="在 PDF 中标记此对话的位置"
          >
            <svg viewBox="0 0 24 24" aria-hidden="true">
              <path d="M16 9V4h1a1 1 0 0 0 0-2H7a1 1 0 0 0 0 2h1v5a4 4 0 0 1-4 4v2h16v-2a4 4 0 0 1-4-4M12 15v7" />
            </svg>
          </button>
          <button
            v-if="message.role === 'user' && isLastRound(index) && !remote"
            type="button"
            class="action-btn"
            :disabled="continuationDisabled"
            @click="onEditMessage(index, $event)"
            title="重新编辑这条消息"
            aria-label="重新编辑这条消息"
          >
            <svg viewBox="0 0 24 24" aria-hidden="true">
              <path d="m14 6 4 4M4 16 16.5 3.5a2.8 2.8 0 0 1 4 4L8 20l-5 1z" />
            </svg>
          </button>
          <button
            v-if="(message.role === 'user' || message.role === 'assistant') && isLastRound(index) && !remote"
            type="button"
            class="action-btn"
            :disabled="continuationDisabled"
            @click="onDeleteRound(index, $event)"
            title="删除本轮对话"
            aria-label="删除本轮对话"
          >
            <svg viewBox="0 0 24 24" aria-hidden="true">
              <path d="M3 6h18M19 6l-1 14a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2L5 6m4 0V4a2 2 0 0 1 2-2h2a2 2 0 0 1 2 2v2m-5 4v8m4-8v8" />
            </svg>
          </button>
        </div>
      </div>
      <BranchSwitcher v-if="message.role === 'assistant' && message.nodeId && message.kind !== 'inline' && siblings.get(message.nodeId)?.length > 1"
        :turns="siblings.get(message.nodeId)" :node-id="messages[index + 1]?.nodeId || message.nodeId"
        :disabled="continuationDisabled" @jump="emit('jump', $event)" />
      </template>
    </template>
    <div v-if="interrupted" class="chat-message assistant">
      <div class="chat-answer-status">回答中断，以下内容未保存</div>
      <MarkdownAnswer class="chat-message-content markdown-body" :content="interrupted" @click="copyCodeBlock" />
    </div>
    </div>
  </div>
</template>

<script setup>
import { sidebarAnswerSize } from '../../../composables/useAppSettings.js';
import BranchSwitcher from './BranchSwitcher.vue';
import PdfSelectionList from './PdfSelectionList.vue';
/**
 * MessageDisplay - 消息展示组件
 * 
 * 功能说明：
 * - 以气泡形式展示对话消息
 * - 用户消息右对齐，AI 消息左对齐
 * - AI 消息支持 Markdown 渲染（代码块、列表、引用等）
 * - 暴露 messageViewportRef 供父组件控制滚动
 * - 缓存独立消息的公式渲染结果
 */

import { ref, computed } from 'vue';
import ReasoningBlock from './ReasoningBlock.vue';
import MarkdownAnswer from './MarkdownAnswer.vue';
import { inlineThreads } from '../composables/inlineQuotes.js';
import { indexTurns } from '../composables/useMessageActions.js';
import PdfSourceList from './PdfSourceList.vue';
import { useStreamStatus } from '../composables/useStreamStatus.js';
import { confirmDelete, confirmEdit } from '../../../composables/useToast';
import { previewImage } from '../../../composables/useImagePreview';
import { copyCodeBlock, copyText } from '../composables/chatCopy';

// ========================================
// Props 定义
// ========================================

const props = defineProps({
  following: Boolean,
  remote: Boolean,
  openShelfSource: Function,
  continuationDisabled: Boolean,
  treeMessages: { type: Array, default: () => [] },
  siblings: { type: Map, default: () => new Map() },
  /** 消息列表数据 */
  messages: {
    type: Array,
    required: true
  },
  /** 是否正在加载消息 */
  loadingMessages: {
    type: Boolean,
    default: false
  },
  interrupted: String,
  streamingMessageIndex: {
    type: Number,
    default: -1
  },
  /** Reader 组件引用（用于调用 startSelectionMode） */
  readerRef: {
    type: Object,
    default: null
  },
  /** 当前会话 ID */
  sessionId: {
    type: String,
    default: ''
  },
  /** 判断是否是最新一轮对话的函数 */
  isLastRound: {
    type: Function,
    default: null
  },
  /** 删除本轮对话的处理函数 */
  handleDeleteRound: {
    type: Function,
    default: null
  },
  /** 重新编辑消息的处理函数 */
  handleEditMessage: {
    type: Function,
    default: null
  }
});

const displayedStatus = useStreamStatus(() => ({
  sessionId: props.sessionId,
  index: props.streamingMessageIndex,
  text: props.messages[props.streamingMessageIndex]?.status || '',
}));

// ========================================
// Emits 定义
// ========================================

const emit = defineEmits([
  /** 滚动事件，向父组件传递 */
  'scroll', 'wheel', 'locate',
  'jump', 'branch',
  'continue-answer'
]);

// ========================================
// 响应式引用
// ========================================

/** 
 * 消息视口 DOM 引用
 * 用于父组件控制滚动位置（scrollToBottom）
 */
const messageViewportRef = ref(null);
const messageContentRef = ref(null);

const threads = computed(() => inlineThreads(indexTurns(props.treeMessages)));
/**
 * 获取图片的 src
 * 
 * @param {string} imgPath - 图片路径或 base64
 * @returns {string} 图片的 src
 */
const getImageSrc = (imgPath) => {
  // 如果是 base64 或完整 URL，直接返回
  if (imgPath.startsWith('data:') || imgPath.startsWith('http://') || imgPath.startsWith('https://')) {
    return imgPath;
  }
  // 否则假设是本地文件路径，需要根据实际情况处理
  // TODO: 如果后端返回的是文件路径，可能需要转换为可访问的 URL
  return imgPath;
};

/**
 * 点击图片时打开大图
 * 
 * @param {string} imgPath - 图片路径
 */
const openImage = (imgPath) => {
  previewImage(imgPath, '消息附件图片');
};

/**
 * 处理滚动事件
 * 向父组件传递 scroll 事件
 */
const handleScroll = (event) => {
  emit('scroll', event);
};

/**
 * 开始大头针选择模式
 * @param {number} messageIndex - 消息索引
 */
const startPinMode = (messageIndex) => {
  if (!props.readerRef || !props.sessionId) {
    console.warn('无法启动大头针模式：缺少 readerRef 或 sessionId');
    return;
  }
  
  // 获取消息内容预览（前 20 个字）
  const message = props.messages[messageIndex];
  let messagePreview = '';
  if (message && message.content) {
    // 提取前 20 个字符，如果超过则添加省略号
    const content = message.content.trim();
    messagePreview = content.length > 20 ? content.substring(0, 20) + '...' : content;
  }
  
  console.log('启动大头针选择模式，消息索引:', messageIndex, '预览:', messagePreview);
  props.readerRef.startSelectionMode(props.sessionId, messageIndex, messagePreview, message.nodeId);
};

function confirmationAnchor(event) {
  return {
    trigger: event.currentTarget,
    pointer: event.detail > 0 ? { x: event.clientX, y: event.clientY } : null,
  };
}

/**
 * 处理重新编辑消息（包装函数）
 * @param {number} messageIndex - 消息索引
 * @param {MouseEvent} event - 触发确认的点击事件
 */
const onEditMessage = async (messageIndex, event) => {
  if (!props.handleEditMessage) {
    console.warn('handleEditMessage 未提供');
    return;
  }
  
  const original = props.messages[messageIndex];
  const confirmed = await confirmEdit('发送成功后才会替换本轮对话。', confirmationAnchor(event));
  if (confirmed && !props.continuationDisabled && original === props.messages[messageIndex]) {
    await props.handleEditMessage(messageIndex);
  }
};

/**
 * 处理删除本轮对话（包装函数）
 * @param {number} messageIndex - 消息索引
 * @param {MouseEvent} event - 触发确认的点击事件
 */
const onDeleteRound = async (messageIndex, event) => {
  if (!props.handleDeleteRound) {
    console.warn('handleDeleteRound 未提供');
    return;
  }
  
  const original = props.messages[messageIndex];
  const confirmed = await confirmDelete('本轮对话', true, confirmationAnchor(event));
  if (!confirmed || props.continuationDisabled || original !== props.messages[messageIndex]) {
    return;
  }
  
  props.handleDeleteRound(messageIndex);
};

/**
 * 滚动到指定消息（通过索引）
 * @param {number} messageIndex - 消息索引
 */
const scrollToMessage = (messageIndex) => {
  if (!messageViewportRef.value) {
    console.warn('无法滚动到消息：视口引用不存在');
    return;
  }
  
  const viewport = messageViewportRef.value;
  const original = props.messages[messageIndex];
  
  // 等待 DOM 更新完成
  setTimeout(() => {
    if (viewport !== messageViewportRef.value || props.messages[messageIndex] !== original) return;
    // 找到目标消息元素
    const messageElements = viewport.querySelectorAll('.chat-message');
    if (messageIndex >= messageElements.length) {
      console.warn('消息元素不存在', { messageIndex, elementCount: messageElements.length });
      return;
    }
    
    const targetElement = messageElements[messageIndex];
    if (!targetElement) {
      console.warn('目标消息元素不存在');
      return;
    }
    
    // 计算滚动位置，将消息滚动到视口中间
    const target = targetElement.getBoundingClientRect();
    const viewportTop = viewport.getBoundingClientRect().top + viewport.clientTop;
    const inset = Math.max(0, (viewport.clientHeight - target.height) / 2);
    const scrollTop = viewport.scrollTop + target.top - viewportTop - inset;
    
    emit('locate', viewport, scrollTop);
    
    console.log('已滚动到消息索引:', messageIndex, '滚动位置:', scrollTop);
    
    // 添加高亮效果（可选）
    targetElement.classList.add('highlighted-message');
    setTimeout(() => {
      targetElement.classList.remove('highlighted-message');
    }, 2000);
  }, 50); // 短暂延迟确保 DOM 完全渲染
};

// ========================================
// 公开 API
// ========================================

defineExpose({
  /** 消息滚动容器 DOM 引用 */
  messageViewportRef,
  messageContentRef,
  /** 滚动到指定消息（通过索引） */
  scrollToMessage
});

</script>

<style scoped>


.chat-answer-status {
  margin-bottom: 4px;
  color: var(--text-secondary, var(--reader-ink));
  font-size: 13px;
}

.chat-messages {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  overflow-x: hidden;
  padding-right: 4px;
  user-select: text;
  -webkit-user-select: text;
}

/* While following, keep browser scroll anchoring from moving the viewport
   independently of the bottom position when Markdown is replaced. */
.chat-messages.following {
  overflow-anchor: none;
}

.chat-message-list {
  display: flex;
  flex-direction: column;
  gap: 12px;
  min-width: 0;
}

.chat-message {
  box-sizing: border-box;
  max-width: 100%;
  min-width: 0;
  width: auto;
  align-self: flex-start;
  padding: 12px 13px;
  border-radius: 16px;
  border: 1px solid rgba(0, 0, 0, 0.06);
  background: var(--surface);
}

.chat-message.user {
  align-self: flex-end;
  background: var(--reader-bubble);
  border-color: var(--reader-line);
}

/* 用户消息容器：支持文本和图片混合显示 */
.chat-message-user {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

/* 用户消息的图片附件列表 */
.user-attachments {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

/* 附件图片样式 */
.attachment-image {
  max-width: 200px;
  max-height: 200px;
  width: auto;
  height: auto;
  object-fit: contain;
  border-radius: 8px;
  cursor: pointer;
  transition: transform 0.2s ease;
  box-shadow: 0 2px 8px rgba(0, 0, 0, 0.1);
}

.attachment-image:hover {
  transform: scale(1.05);
  box-shadow: 0 4px 12px rgba(0, 0, 0, 0.15);
}

.chat-tool-narration {
  margin-bottom: 8px;
  padding: 4px 8px;
  border-inline-start: 2px solid var(--reader-line);
  background: var(--reader-group);
  color: var(--reader-ink);
  border-radius: 4px;
  font-size: 13px;
  line-height: 1.55;
}

.chat-tool-narration summary {
  cursor: pointer;
}

.chat-tool-narration p {
  margin: 0.35rem 0 0.35rem 1rem;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.chat-answer-completion {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 10px;
  margin-top: 8px;
}

.chat-continue-button {
  padding: 2px 0;
  border: 0;
  border-radius: 2px;
  background: transparent;
  color: var(--reader-accent);
  font: inherit;
  cursor: pointer;
}

.chat-continue-button:hover:not(:disabled),
.chat-continue-button:focus-visible {
  text-decoration: underline;
  text-underline-offset: 3px;
}

.chat-continue-button:focus-visible,
.chat-tool-narration summary:focus-visible {
  outline: 2px solid var(--reader-accent);
  outline-offset: 2px;
}

.chat-continue-button:disabled {
  opacity: 0.55;
  cursor: default;
}

.chat-message.assistant {
  background: var(--surface);
}

.chat-message-content {
  min-width: 0;
  max-width: 100%;
  white-space: pre-wrap;
  word-break: break-word;
  overflow-wrap: anywhere;
  font-size: 13px;
  line-height: 1.65;
  color: var(--text-primary);
  user-select: text;
  -webkit-user-select: text;
}

.chat-message-content.markdown-body {
  min-width: 0;
  max-width: 100%;
  white-space: normal;
}

.chat-message-content.markdown-body :deep(*) {
  max-width: 100%;
}

.chat-message-content.markdown-body :deep(.inline-quote) {
  color: inherit;
  cursor: pointer;
  background: color-mix(in srgb, var(--reader-accent) 12%, transparent);
  text-decoration: underline dashed var(--reader-accent);
  text-decoration-thickness: 1.5px;
  text-underline-offset: .22em;
  text-decoration-skip-ink: none;
  border-radius: 2px;
}
.chat-message-content.markdown-body :deep(.inline-quote:is(:hover, :focus-visible, .is-open)) {
  background: color-mix(in srgb, var(--reader-accent) 24%, transparent);
  text-decoration-style: solid;
  text-decoration-color: var(--reader-accent);
}

.chat-message-content.markdown-body :deep(p) {
  margin: 0 0 0.75em;
}

.chat-message-content.markdown-body :deep(p:last-child) {
  margin-bottom: 0;
}

/* 标题样式 */
.chat-message-content.markdown-body :deep(h1),
.chat-message-content.markdown-body :deep(h2),
.chat-message-content.markdown-body :deep(h3),
.chat-message-content.markdown-body :deep(h4),
.chat-message-content.markdown-body :deep(h5),
.chat-message-content.markdown-body :deep(h6) {
  margin: 1em 0 0.5em;
  font-weight: 600;
  line-height: 1.4;
  color: var(--text-primary);
}

.chat-message-content.markdown-body :deep(h1) {
  font-size: 1.35em;
}

.chat-message-content.markdown-body :deep(h2) {
  font-size: 1.2em;
}

.chat-message-content.markdown-body :deep(h3) {
  font-size: 1.1em;
}

.chat-message-content.markdown-body :deep(h4) {
  font-size: 1.05em;
}

.chat-message-content.markdown-body :deep(h5),
.chat-message-content.markdown-body :deep(h6) {
  font-size: 1em;
}

.chat-message-content.markdown-body :deep(ul),
.chat-message-content.markdown-body :deep(ol) {
  margin: 0.5em 0 0.75em;
  padding-left: 1.4em;
}

.chat-message-content.markdown-body :deep(li + li) {
  margin-top: 0.25em;
}

.chat-message-content.markdown-body :deep(blockquote) {
  margin: 0.5em 0;
  padding: 0.2em 0 0.2em 0.9em;
  border-left: 3px solid color-mix(in srgb, var(--accent-color) 30%, transparent);
  color: var(--text-secondary);
}

.chat-message-content.markdown-body :deep(.copyable-code-block) {
  margin: 0.75em 0;
  width: auto;
  max-width: 100%;
  box-sizing: border-box;
  border-radius: 12px;
  border: 1px solid var(--border-color);
  background: var(--reader-group);
  color: var(--text-primary);
  white-space: pre;
}

.chat-message-content.markdown-body :deep(.copyable-code-block > pre) {
  padding: 12px 14px;
  background: transparent;
}

.chat-message-content.markdown-body :deep(pre code) {
  display: block;
  min-width: max-content;
  padding: 0;
  background: transparent;
  color: inherit;
  font-size: 0.92em;
  line-height: 1.6;
  white-space: pre;
  overflow-wrap: normal;
  word-break: normal;
}

.chat-message-content.markdown-body :deep(code) {
  padding: 0.12em 0.35em;
  border-radius: 6px;
  background: rgba(175, 184, 193, 0.2);
  color: var(--text-primary);
  font-size: 0.95em;
  overflow-wrap: anywhere;
  word-break: break-word;
}

.chat-message-content.markdown-body :deep(.hljs) {
  color: var(--text-primary);
  background: transparent;
}

.chat-message-content.markdown-body :deep(a) {
  color: var(--accent-color);
  text-decoration: none;
  word-break: break-word;
  overflow-wrap: anywhere;
}

.chat-message-content.markdown-body :deep(a:hover) {
  text-decoration: underline;
}

.chat-message-content.markdown-body :deep(hr) {
  border: none;
  border-top: 1px solid rgba(0, 0, 0, 0.1);
  margin: 0.9em 0;
}

/* ========================================
   数学公式样式（KaTeX）
   ======================================== */

.chat-message-content.markdown-body :deep(.katex) {
  font-size: 1.1em;
  line-height: 1.2;
}

.chat-message-content.markdown-body :deep(.katex-display) {
  margin: 1em 0;
  overflow-x: auto;
  overflow-y: hidden;
  text-align: center;
}

/* 确保所有内容都可以被选中和复制 */
.chat-message-content.markdown-body :deep(*) {
  user-select: text !important;
  -webkit-user-select: text !important;
}

.chat-empty {
  align-self: stretch;
  min-height: 180px;
  display: flex;
  align-items: center;
  justify-content: center;
  text-align: center;
  color: var(--text-secondary);
  padding: 20px;
  font-size: 13px;
  line-height: 1.6;
}

.message-actions {
  margin-top: 6px;
  display: flex;
  gap: 4px;
  justify-content: flex-end;
}

.action-btn {
  padding: 0;
  color: var(--text-secondary);
  background: transparent;
  border: none;
  border-radius: 4px;
  cursor: pointer;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 28px;
  height: 28px;
}

.action-btn svg {
  width: 14px;
  height: 14px;
  fill: none;
  stroke: currentColor;
  stroke-width: 1.75;
  stroke-linecap: round;
  stroke-linejoin: round;
}

.turn-meta { color: var(--text-secondary); font-size: 11px; }
.turn-quote { margin: 0; padding-left: 8px; border-left: 2px solid var(--accent-color); color: var(--text-secondary); }
.action-btn:disabled { opacity: .4; cursor: default; }
.action-btn:hover:enabled {
  background: rgba(0, 0, 0, 0.08);
  color: var(--text-primary);
}

/* 📌 大头针导航高亮效果 */
.highlighted-message {
  animation: highlight-pulse 2s ease-in-out;
  border: 2px solid var(--accent-color);
  border-radius: 8px;
  box-shadow: 0 0 12px color-mix(in srgb, var(--accent-color) 30%, transparent);
}

@keyframes highlight-pulse {
  0% {
    background-color: color-mix(in srgb, var(--accent-color) 20%, transparent);
  }
  50% {
    background-color: color-mix(in srgb, var(--accent-color) 10%, transparent);
  }
  100% {
    background-color: transparent;
  }
}
</style>
