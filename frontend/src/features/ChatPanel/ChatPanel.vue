<template>
  <!--
    ChatPanel - AI 对话面板主组件
    
    职责：
    - 协调会话列表、消息展示和输入区域三个子组件
    - 管理作用域切换（书架级/书籍级）
    - 处理消息发送和流式响应
    - 提供统一的聊天界面入口
  -->
  <div class="chat-panel">
    <!-- 头部区域：显示当前作用域信息和操作按钮 -->
    <div class="chat-header">
      <div class="chat-header-copy">
        <template v-if="activeSessionId">
          <input v-if="editingSessionId === activeSessionId" :ref="el => setTitleInput(activeSessionId, el)" v-model="titleDraft"
            class="chat-session-heading-input" aria-label="会话名称"
            @blur="finishEditing(activeSessionId)" @keydown="handleTitleKey($event, activeSessionId)" />
          <button v-else type="button" class="chat-session-heading"
            :title="`编辑会话名称：${activeTitle}${activeSuffix}`" @click="editHeadingTitle">
            <span>{{ activeTitle }}</span>
            <span v-if="activeSuffix" class="branch-label">{{ activeSuffix }}</span>
            <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor"
              stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <path d="m16 4 4 4M4 20l4-.8L20 7l-3-3L5 16z" />
            </svg>
          </button>
        </template>
        <p v-else class="chat-subtitle">{{ scopeSubtitle }}</p>
      </div>

      <!-- 操作按钮组：根据当前状态显示不同按钮 -->
      <div class="chat-header-actions">
        <!-- 在会话详情页时显示"返回会话列表"按钮 -->
        <button
          v-if="activeSessionId"
          class="chat-header-btn"
          type="button"
          @click="backToSessions"
          :disabled="returningToSessions || loadingMessages"
          :aria-disabled="sending || returningToSessions"
          :title="sending ? '正在生成回答，请稍后再离开' : '返回会话列表'"
        >
          返回
        </button>
        <button v-else class="chat-header-btn primary" type="button" @click="createSessionAndEnter" @mousedown="clearErrorBeforeAction">
          新会话
        </button>
      </div>
    </div>

    <!-- 会话列表视图：当没有活跃会话时显示 -->
    <div v-if="preservedSyncDraft" class="sync-draft" role="status">
      <span>原会话已被另一台设备删除，草稿已保留。</span>
      <button type="button" :disabled="sending" @click="recoverSyncDraft">恢复到新会话</button>
    </div>
    <SessionList
      v-if="!activeSessionId"
      :sessions="sessions"
      :active-session-id="activeSessionId"
      :loading-sessions="loadingSessions"
      :error-message="errorMessage"
      @load-session="loadSessionAndScroll"
      @delete-session="deleteSession"
      @update-session-title="updateSessionTitle"
    />

    <!-- 会话详情视图：当有活跃会话时显示 -->
    <div v-else class="chat-body">
      <!-- 消息滚动容器：包含所有对话消息 -->
      <MessageDisplay
        ref="messageDisplayRef"
        :messages="messages"
        :loading-messages="loadingMessages"
        :render-markdown="renderMarkdown"
        :streaming-message-index="streamSessionId === activeSessionId ? streamAssistantIndex : -1"
        :reader-ref="readerRef"
        :session-id="activeSessionId"
        :is-last-round="isLastRound"
        :handle-delete-round="handleDeleteRound"
        :handle-edit-message="handleMessageEdit"
        :continuation-disabled="sending || changingContextBudget || returningToSessions || switchingModel || savingApiSettings"
        @scroll="handleScroll"
        @wheel.passive="handleWheel"
        @edit-message="handleEditMessage"
        @continue-answer="continueAnswer"
      />
    
      <!-- 消息输入区域：包含附件预览、输入框和操作按钮 -->
      <ChatContextStatus
        v-if="currentContext"
        :settings="currentContext"
        :estimated="contextEstimate"
        :may-compact="mayCompactContext"
        :input-too-large="inputTooLarge"
        :usage="lastModelUsage"
        :preview="contextPreview"
        :busy="sending || changingContextBudget || switchingModel"
        @change-budget="updateContextBudget"
      />
      <InputArea
        ref="inputAreaRef"
        :draft="draft"
        @update:draft="draft = $event"
        :attachments="attachments"
        :sending="sending"
        :stopping="stopping"
        :retryable-answer="retryableAnswer && Boolean(errorMessage)"
        :send-disabled="changingContextBudget || returningToSessions || switchingModel || savingApiSettings"
        :model-profiles="apiSettings.profiles"
        :model-selection="apiSettings.selections.sidebar"
        :switching-model="switchingModel"
        @select-model="selectModel"
        :error-message="errorMessage"
        :clear-error-on-input="clearErrorOnInput"
        :handle-paste="handlePaste"
        :remove-attachment="removeAttachment"
        :handle-file-input="handleFileInput"
        :update-attachment-quality="updateAttachmentQuality"
        @send-message="sendMessage"
        @stop-message="stopMessage"
      >
        <template #options>
          <PdfSelectionList :anchors="pdfDraftAnchors" compact removable @remove="removePdfSelection" />
          <div v-if="scopeType === 'book' && readerRef" class="pdf-chat-options">
            <PdfReadingMode />
            <label v-if="pdfToolsEnabled" class="pdf-vision-option"><input v-model="pdfVisionEnabled" type="checkbox"> 允许 AI 自行截图</label>
          </div>
        </template>
      </InputArea>
    </div>
  </div>
</template>

<script setup>
/**
 * ChatPanel - AI 对话面板主组件
 * 
 * 架构说明：
 * 本组件采用组合式 API + 子组件拆分的架构模式
 * - 业务逻辑通过 composables 封装（useSession, useChatInput, useChatStream）
 * - UI 拆分为三个独立子组件（SessionList, MessageDisplay, InputArea）
 * - 主组件负责状态管理和组件协调
 * 
 * 作用域系统：
 * - library: 书架级会话，所有书籍共享同一个会话空间
 * - book: 书籍级会话，每本书有独立的会话空间
 * - 使用 bookKey（文件哈希）而非 bookPath 标识书籍，避免路径变化导致会话丢失
 */

import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue';
import { Events } from '@wailsio/runtime';
import { ChatService } from '../../../bindings/hreader/services/chat';
import { useChatInput, useChatStream, useSession, useTools, useScrollBottom, useMessageActions } from './composables';
import { SessionList, MessageDisplay, InputArea } from './components';
import ChatContextStatus from './components/ChatContextStatus.vue';
import PdfSelectionList from './components/PdfSelectionList.vue';
import { usePdfSelections } from './composables/usePdfSelections.js';
import PdfReadingMode from '../../components/PdfReadingMode.vue';
import { pdfToolsEnabled, proactivePdfReading } from '../../composables/usePdfReadingMode.js';
import { useContextPreview } from './composables/useContextPreview.js';
import { preferences } from '../../preferences.js';
import { branchSuffix, useSessionTitleEditing } from './composables/useSessionTitleEditing.js';

// ========================================
// Props 定义
// ========================================

const props = defineProps({
  apiSettings: { type: Object, required: true },
  savingApiSettings: Boolean,
  saveSidebarModel: { type: Function, required: true },
  /** 作用域类型：'library' | 'book' */
  scopeType: {
    type: String,
    default: 'library',
  },
  /** 书籍文件路径（仅 book 作用域有效） */
  bookPath: {
    type: String,
    default: '',
  },
  /** 书籍显示标题 */
  bookTitle: {
    type: String,
    default: '',
  },
  /** 书籍唯一标识（基于文件内容哈希） */
  bookKey: {
    type: String,
    default: '',
  },
  /** Reader 组件引用（用于大头针功能） */
  readerRef: {
    type: Object,
    default: null,
  },
});

// ========================================
// 响应式状态
// ========================================

/** 消息发送状态标志 */
const sending = ref(false);
/** 统一错误消息存储 */
const errorMessage = ref('');
/** 消息显示组件引用（用于获取滚动容器） */
const messageDisplayRef = ref(null);
const inputAreaRef = ref(null);

// ========================================
// 计算属性 - 作用域相关
// ========================================

/** 作用域标题：根据类型显示书籍名称或“全局书架” */
const scopeTitle = computed(() => 
  props.scopeType === 'book' 
    ? props.bookTitle || props.bookPath || '当前书籍' 
    : '全局书架'
);

/** 作用域副标题：显示在头部，帮助用户理解当前对话范围 */
const scopeSubtitle = computed(() => 
  props.scopeType === 'book' 
    ? `当前书籍：${scopeTitle.value}` 
    : '当前作用域：书架'
);

/** 作用域书籍路径：仅在书籍级作用域时有值 */
const scopeBookPath = computed(() => 
  props.scopeType === 'book' ? props.bookPath : ''
);

/** 
 * 作用域唯一键：用于 watch 检测作用域切换
 * 格式："library:library" 或 "book:<bookKey>"
 */
const scopeKey = computed(() => 
  `${props.scopeType}:${props.bookKey || scopeBookPath.value || 'library'}`
);

// ========================================
// 工具函数
// ========================================

/** Markdown 渲染工具 */
const { renderMarkdown } = useTools();

/** 智能滚动管理 */
const {
  userScrolledAway,
  handleScroll,
  handleWheel,
  captureScrollPosition,
  restoreScrollPosition,
  scrollToBottom: smartScrollToBottom,
  forceScrollToBottom: smartForceScrollToBottom,
  resetScrollState,
} = useScrollBottom();

/**
 * 将消息视口滚动到底部（包装函数）
 * 
 * 调用 useScrollBottom composable 中的智能滚动方法
 * 自动获取消息容器并传递
 */
const scrollToBottom = async (force = false) => {
  const container = messageDisplayRef.value?.messageViewportRef;
  if (force) {
    await smartForceScrollToBottom(container);
    return;
  }

  await smartScrollToBottom(container);
};

/**
 * 加载会话后显式滚动到底部
 *
 * 只在“进入会话”这类调用点使用，避免把滚动语义塞回 loadSession 内部。
 */
const loadSessionAndScroll = async (sessionId, options = {}) => {
  if (!await loadSession(sessionId, options)) return false;
  await scrollToBottom();
  return true;
};

/**
 * 重新加载会话时保持用户当前阅读位置
 *
 * 适用于 AI 回复完成后刷新会话数据的场景，避免把用户强制拉到最底部。
 */
const loadSessionKeepingScroll = async (sessionId, options = {}) => {
  const container = messageDisplayRef.value?.messageViewportRef;
  const preservedScrollTop = captureScrollPosition(container);

  if (!await loadSession(sessionId, { ...options, preserveScroll: true })) return false;
  if (userScrolledAway.value) {
    await restoreScrollPosition(container, preservedScrollTop);
  } else {
    await scrollToBottom();
  }
  return true;
};

// ========================================
// Composables 初始化
// ========================================

/** 输入管理：处理草稿、附件、文件选择等 */
const { 
  draft,
  attachments,
  fileInputRef,
  clearInput,
  handleFileInput,
  addAttachmentFromDataUrl,
  handlePaste,
  clearErrorOnInput,
  clearErrorBeforeAction,
  removeAttachment,
  updateAttachmentQuality,
} = useChatInput(sending, errorMessage);

/** 会话管理：处理会话列表、创建、加载、删除等操作 */
const { 
  canLeaveSession,
  sessions, 
  activeSessionId, 
  sessionContext,
  messages, 
  loadingSessions, 
  loadingMessages, 
  refreshSessions, 
  loadSession, 
  createSession, 
  createSessionAndEnter, 
  backToSessions,
  returningToSessions,
  deleteSession,
  updateSessionTitle
} = useSession(props, scopeBookPath, errorMessage, scrollToBottom, resetScrollState, clearInput, sending);

const stopTitleUpdates = Events.On('chat_session_title_changed', ({ data }) => {
  const session = sessions.value.find(item => item.session_id === data.sessionId);
  if (session?.title === data.fallback) session.title = data.title;
});
onBeforeUnmount(stopTitleUpdates);

const findSession = id => sessions.value.find(item => item.session_id === id);
const sessionTitle = id => findSession(id)?.title || '新会话';
const activeSession = computed(() => findSession(activeSessionId.value));
const activeTitle = computed(() => activeSession.value?.title || '新会话');
const activeSuffix = computed(() => branchSuffix(activeSession.value?.branchNumber));
const {
  editingSessionId, titleDraft, setTitleInput, startEditing, cancelEditing, finishEditing, handleTitleKey,
} = useSessionTitleEditing(sessionTitle, updateSessionTitle);

watch(activeSessionId, cancelEditing, { flush: 'sync' });

function editHeadingTitle() {
  if (!returningToSessions.value) void startEditing(activeSessionId.value);
}

/** 消息操作管理：处理回滚、重新编辑、删除等操作 */
const {
  isLastRound,
  rollbackLastRound,
  handleDeleteRound,
  handleEditMessage: handleMessageEdit
} = useMessageActions({
  activeSessionId,
  messages,
  errorMessage,
  loadSession,
  props,
  scopeBookPath,
  draft
});

/**
 * 处理重新编辑消息事件（供 MessageDisplay 调用）
 * @param {string} content - 要编辑的消息内容
 */
const handleEditMessage = (content) => {
  // 将消息内容填充到输入框
  draft.value = content;
  console.log('已填充编辑内容:', content);
};

/** 流式响应管理：处理后端推送的实时消息更新 */
const { anchors: pdfDraftAnchors, add: addPdfSelection, remove: removePdfSelection, clear: clearPdfSelections } = usePdfSelections();
const pdfVisionEnabled = ref(false);
watch([scopeKey, activeSessionId], clearPdfSelections, { flush: 'sync' });

const { 
  streamSessionId,
  streamAssistantIndex,
  streamInputEstimate,
  retryableAnswer,
  resetStreamingState,
  sendMessage: sendStreamMessage,
  stopMessage,
  stopping,
  onStreamChunk,
  onStreamDone,
  onStreamError,
} = useChatStream(activeSessionId, sending, messages, errorMessage, loadSessionKeepingScroll, refreshSessions, scrollToBottom, createSession, props, draft, attachments, pdfDraftAnchors, pdfToolsEnabled, pdfVisionEnabled, proactivePdfReading);


const changingContextBudget = ref(false);
const switchingModel = ref(false);

function sendMessage(options) {
  if (switchingModel.value || props.savingApiSettings) return;
  return sendStreamMessage(options);
}

async function continueAnswer() {
  try {
    await sendMessage({
      content: '请从上一条回答中断的位置继续，沿用已有的 PDF 资料和引用编号。',
      includeAttachments: false,
      reuseContext: true,
    });
  } catch {
    // The stream handler reports the error in the composer.
  }
}

async function selectModel(selection) {
  if (sending.value || switchingModel.value || props.savingApiSettings ||
      changingContextBudget.value || returningToSessions.value) return;
  switchingModel.value = true;
  try {
    if (!await props.saveSidebarModel(selection)) {
      errorMessage.value = '切换模型失败，请重试或检查 AI 配置。';
      return;
    }
    const sessionId = activeSessionId.value;
    const scope = scopeKey.value;
    if (!sessionId) return;
    const { context } = await ChatService.LoadSession(props.scopeType, scopeBookPath.value, sessionId);
    if (scope === scopeKey.value && sessionId === activeSessionId.value) {
      sessionContext.value = { sessionId, ...context };
    }
  } catch {
    errorMessage.value = '读取模型的上下文设置失败。';
  } finally {
    switchingModel.value = false;
  }
}

const currentContext = computed(() => (
  sessionContext.value?.sessionId === activeSessionId.value ? sessionContext.value : null
));
const lastModelUsage = computed(() => {
  const pending = streamSessionId.value === activeSessionId.value ? streamAssistantIndex.value : -1;
  return messages.value.findLast((message, index) => (
    index !== pending && message.role === 'assistant'
  ))?.modelUsage || [];
});

const previewAttachments = computed(() => [...attachments.value]);
const contextPreview = useContextPreview(() => ({
  scopeType: props.scopeType, bookPath: scopeBookPath.value,
  sessionId: activeSessionId.value, text: draft.value,
  imageCount: previewAttachments.value.length, attachments: previewAttachments.value, anchors: pdfDraftAnchors.value,
  reader: props.readerRef, documentId: props.readerRef?.getPdfDocumentId?.(),
  tools: props.scopeType === 'book' && !!props.readerRef && pdfToolsEnabled.value,
  vision: pdfVisionEnabled.value, proactive: proactivePdfReading.value, sending: sending.value,
  context: currentContext.value, messageCount: messages.value.length,
  modelSelection: props.apiSettings.selections.sidebar,
  systemPrompt: preferences.getItem('hreader.sidebarSystemPrompt'),
}), (...args) => ChatService.PreviewSessionQuestion(...args));

const contextEstimate = computed(() => {
  if (streamSessionId.value === activeSessionId.value && streamInputEstimate.value != null) {
    return streamInputEstimate.value;
  }
  return contextPreview.value?.inputTokens ?? null;
});
const mayCompactContext = computed(() => !sending.value && !!(draft.value.trim() || attachments.value.length) && !!contextPreview.value?.willCompact);
const inputTooLarge = computed(() => !sending.value && !!contextPreview.value?.inputTooLarge);

async function updateContextBudget(budget) {
  const sessionId = activeSessionId.value;
  const scope = scopeKey.value;
  if (!sessionId || sending.value || changingContextBudget.value || switchingModel.value) return;
  changingContextBudget.value = true;
  try {
    const context = await ChatService.SetSessionContextBudget(props.scopeType, scopeBookPath.value, sessionId, budget);
    if (scope === scopeKey.value && sessionId === activeSessionId.value) {
      sessionContext.value = { sessionId, ...context };
    }
  } catch (error) {
    if (scope === scopeKey.value && sessionId === activeSessionId.value) {
      errorMessage.value = error?.message || String(error);
    }
  } finally {
    changingContextBudget.value = false;
  }
}



// ========================================
// 生命周期和监听器
// ========================================

/**
 * 作用域切换监听器
 * 
 * 触发场景：
 * - 用户从书架切换到书籍阅读界面
 * - 用户从书籍阅读返回书架
 * - 用户在不同的书籍之间切换
 * 
 * 清理策略：
 * 1. 清除活跃会话 ID（避免跨作用域污染）
 * 2. 清空消息列表（防止显示错误的数据）
 * 3. 清空输入状态（草稿、附件等）
 * 4. 重新加载新作用域的会话列表
 * 
 * 技术细节：
 * - 使用 immediate: true 确保组件挂载时立即执行初始化
 * - 监听 scopeKey 而非单个 prop，避免多次触发
 */
watch(
  () => scopeKey.value,
  async () => {
    // 清理旧作用域的状态
    activeSessionId.value = '';
    messages.value = [];
    clearInput();
    
    // 加载新作用域的会话列表
    await refreshSessions();
  },
  { immediate: true }
);

/**
 * 错误消息监听器（调试用）
 * 用于追踪错误状态变化，方便开发调试
 */
watch(
  () => errorMessage.value,
  (newVal, oldVal) => {
    console.log('errorMessage changed:', { old: oldVal, new: newVal });
  }
);

// ========================================
// 公开 API
// ========================================

let selectionSession;
const applyPdfSelection = async (content, { sendImmediately = false, trailingNewline = true, onSaved, pdfAnchor } = {}) => {
  if (sendImmediately) {
    if (sending.value || switchingModel.value || props.savingApiSettings) {
      throw new Error('正在生成回复或更新模型，请稍后重试。');
    }
    return sendMessage({ content, includeAttachments: false, onSaved, pdfAnchor });
  }

  const scope = scopeKey.value;
  if (!activeSessionId.value) {
    selectionSession ??= createSessionAndEnter().finally(() => { selectionSession = null; });
    await selectionSession;
    if (scope !== scopeKey.value || !activeSessionId.value) {
      throw new Error(errorMessage.value || '创建会话失败，请重试。');
    }
  }
  if (pdfAnchor) addPdfSelection(pdfAnchor);
  const separator = draft.value && !draft.value.endsWith('\n') ? '\n' : '';
  if (!pdfAnchor) draft.value += separator + content + (trailingNewline ? '\n' : '');
  await nextTick();
  inputAreaRef.value?.focusAtEnd();
};

let screenshotSession;
const addScreenshotToDraft = async (dataUrl, onSaved, screenshotRegion) => {
  const scope = scopeKey.value;
  if (!activeSessionId.value) {
    screenshotSession ??= createSessionAndEnter().finally(() => { screenshotSession = null; });
    await screenshotSession;
    if (scope !== scopeKey.value || !activeSessionId.value) {
      throw new Error(errorMessage.value || '聊天会话尚未就绪，请重试。');
    }
  }
  const sessionId = activeSessionId.value;
  await addAttachmentFromDataUrl(dataUrl, {
    onSaved,
    screenshotRegion,
    isCurrent: () => scope === scopeKey.value && sessionId === activeSessionId.value,
  });
};

const preservedSyncDraft = ref(null);
let delayedSyncRefresh;

async function refreshSynchronizedChats(ids) {
  if (sending.value) {
    delayedSyncRefresh = delayedSyncRefresh === null || ids === null
      ? null : [...new Set([...(delayedSyncRefresh || []), ...ids])];
    return;
  }
  const session = activeSessionId.value;
  const scope = scopeKey.value;
  const loaded = await refreshSessions({
    background: true,
    onActiveDeleted() {
      if (draft.value.trim() || attachments.value.length || pdfDraftAnchors.value.length) {
        preservedSyncDraft.value = { scope, text: draft.value, attachments: [...attachments.value], anchors: [...pdfDraftAnchors.value] };
      }
    },
  });
  if (scope !== scopeKey.value) return;
  if (!loaded) {
    if (sending.value) await refreshSynchronizedChats(ids);
    else throw new Error('读取同步后的会话列表失败');
    return;
  }
  if (!session || (ids && !ids.includes(session))) return;
  if (activeSessionId.value === session) {
    if (!await loadSessionKeepingScroll(session, { background: true }) &&
        scope === scopeKey.value && activeSessionId.value === session) {
      if (sending.value) await refreshSynchronizedChats(ids);
      else throw new Error('读取同步后的会话失败');
    }
  }
}

async function recoverSyncDraft() {
  const saved = preservedSyncDraft.value;
  if (!saved || saved.scope !== scopeKey.value) return;
  const created = await createSession();
  if (!created || saved.scope !== scopeKey.value) return;
  await loadSessionKeepingScroll(created.session_id);
  if (scopeKey.value !== saved.scope || activeSessionId.value !== created.session_id) return;
  draft.value = saved.text;
  attachments.value = saved.attachments;
  pdfDraftAnchors.value = saved.anchors;
  preservedSyncDraft.value = null;
}

async function retryDeferredSync() {
  if (sending.value || delayedSyncRefresh === undefined) return;
  const ids = delayedSyncRefresh;
  const scope = scopeKey.value;
  delayedSyncRefresh = undefined;
  try {
    await refreshSynchronizedChats(ids);
  } catch (error) {
    if (scope === scopeKey.value) delayedSyncRefresh = ids;
    throw error;
  }
}

watch(sending, active => {
  if (!active) void retryDeferredSync().catch(error => console.warn('读取同步后的会话失败', error));
});

watch(scopeKey, () => {
  delayedSyncRefresh = undefined;
  if (preservedSyncDraft.value?.scope !== scopeKey.value) preservedSyncDraft.value = null;
});

defineExpose({
  canLeaveSession,
  refreshSynchronizedChats,
  retryDeferredSync,
  async refreshImported() {
    await refreshSessions();
    if (activeSessionId.value) await loadSessionKeepingScroll(activeSessionId.value);
  },
  applyPdfSelection,
  addScreenshotToDraft,
  /** 切换到指定会话（不自动滚动） */
  loadSession,
  /** 切换到指定会话并自动滚动到底部 */
  switchSession: loadSessionAndScroll,
  /** 滚动到指定消息（通过索引）- 委托给 MessageDisplay */
  scrollToMessage: (messageIndex) => {
    if (!messageDisplayRef.value || !messageDisplayRef.value.scrollToMessage) {
      console.warn('无法滚动到消息：MessageDisplay 未就绪');
      return;
    }
    messageDisplayRef.value.scrollToMessage(messageIndex);
  },
});

</script>

<style scoped>
.sync-draft { padding: 8px 12px; display: flex; gap: 8px; align-items: center; font-size: 13px; }
.pdf-chat-options {
  display: flex;
  flex-wrap: wrap;
  gap: 6px 12px;
  padding: 10px 12px 0;
  color: var(--text-secondary);
  align-items: center;
  font-size: 12px;
}

.pdf-vision-option { display: inline-flex; align-items: center; gap: 4px; cursor: pointer; white-space: nowrap; }
.pdf-chat-options input { margin: 0; accent-color: var(--accent-color); }

.chat-panel {
  height: 100%;
  min-height: 0;
  display: flex;
  flex-direction: column;
  overflow: hidden;
  background: var(--reader-surface);
  border-left: 1px solid var(--reader-line);
  box-shadow: inset 1px 0 0 rgba(255, 255, 255, 0.7);
}

.chat-header {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 16px;
  padding: 18px 18px 14px;
  border-bottom: 1px solid rgba(0, 0, 0, 0.06);
}

.chat-header-copy {
  min-width: 0;
}

.chat-session-heading,
.chat-session-heading-input {
  box-sizing: border-box;
  width: 100%;
  min-width: 0;
  height: 30px;
  padding: 0 5px;
  border-radius: 6px;
  color: var(--text-primary);
  font: inherit;
  font-size: 15px;
  font-weight: 600;
}

.chat-session-heading {
  display: flex;
  align-items: center;
  gap: 6px;
  border: 1px solid transparent;
  background: transparent;
  cursor: pointer;
  text-align: left;
}

.chat-session-heading:hover {
  background: var(--reader-tint);
}

.chat-session-heading span {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.chat-session-heading .branch-label,
.chat-session-heading svg {
  flex-shrink: 0;
  color: var(--text-secondary);
}

.chat-session-heading-input {
  border: 1px solid var(--accent-color);
  background: #fff;
}

.chat-subtitle {
  margin: 6px 0 0;
  font-size: 12px;
  color: var(--text-secondary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.chat-header-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

.chat-header-btn {
  border: 1px solid rgba(0, 0, 0, 0.08);
  background: rgba(255, 255, 255, 0.9);
  color: var(--text-primary);
  border-radius: 10px;
  height: 30px;
  padding: 0 10px;
  font-size: 12px;
  cursor: pointer;
}

.chat-header-btn.primary {
  background: var(--accent-color);
  color: #fff;
  border-color: transparent;
}

.chat-body {
  flex: 1;
  min-height: 0;
  overflow: hidden;
  display: flex;
  flex-direction: column;
  padding: 16px 18px 18px;
  gap: 10px;
}
</style>
