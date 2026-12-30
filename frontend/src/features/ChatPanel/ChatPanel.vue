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
          <button v-else :disabled="readOnly" type="button" class="chat-session-heading"
            :title="`编辑会话名称：${activeTitle}${activeSuffix}`" @click="editHeadingTitle">
            <span>{{ scopeType === 'library' && globalChats ? '全局 · ' : '' }}{{ activeTitle }}</span>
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
        <button v-if="!activeSessionId && scopeType === 'library'"
          type="button" class="chat-header-btn" @click="$emit('toggle-global')">{{ globalChats ? '当前书库' : '全局会话' }}</button>
        <!-- 在会话详情页时显示"返回会话列表"按钮 -->
        <button
          v-if="activeSessionId"
          class="chat-header-btn"
          type="button"
          @click="backToSessions"
          :disabled="returningToSessions || loadingMessages || changingPath"
          :aria-disabled="sending || returningToSessions"
          :title="sending ? '正在生成回答，请稍后再离开' : '返回会话列表'"
        >
          返回
        </button>
        <button v-else-if="!readOnly" class="chat-header-btn primary" type="button" @click="createSessionAndEnter" @mousedown="clearErrorBeforeAction">
          新会话
        </button>
        <ConversationTree :remote="remoteChat" :read-only="readOnly" v-if="activeSessionId && treeMessages.length" :key="activeSessionId"
          :messages="treeMessages" :active-id="activeId" :current-id="currentId"
          @jump="jump" @branch="stage" @remove="remove" />
      </div>
    </div>

    <!-- 会话列表视图：当没有活跃会话时显示 -->
    <div v-if="preservedSyncDraft" class="sync-draft" role="status">
      <span>原会话已被另一台设备删除，草稿已保留。</span>
      <button type="button" :disabled="sending" @click="recoverSyncDraft">恢复到新会话</button>
    </div>
    <p v-if="remoteChat && chatMode === 'none'" class="chat-subtitle">当前设备未获会话授权或书库已离线</p>
    <SessionList
      v-else-if="!activeSessionId"
      :remote="remoteChat" :read-only="readOnly"
      :sessions="sessions"
      :describe-tree="describeTree"
      :active-session-id="activeSessionId"
      :loading-sessions="loadingSessions"
      :error-message="errorMessage"
      @load-session="loadSessionAndScroll"
      @delete-session="deleteSession"
      @update-session-title="updateSessionTitle"
    />

    <!-- 会话详情视图：当有活跃会话时显示 -->
    <div v-else class="chat-body" @keydown.esc="!$event.isComposing && cancelBranch()">
      <ChatInlineAsk v-if="!readOnly" :key="'inline-' + activeSessionId" :container="viewport"
        :messages="messages" :tree-messages="treeMessages" :open-id="openId" :inline-jump="inlineJump"
        :model-profiles="apiSettings.profiles" :model-selection="apiSettings.selections.sidebar"
        :saving-selection="switchingModel || savingApiSettings"
        @select-model="selectModel" @change-reasoning="changeReasoning"
        :busy="panelBusy" :sending="!!inlineAnswer" :stopping="stopping || savingAnswer"
        :reader-ref="scopeType === 'book' ? readerRef : null" :open-shelf-source="followShelfSource"
        :shelf-reading="scopeType === 'library' && shelfAllowed && (globalChats || !!shelfId)"
        :can-replace="!remoteChat" :staging="!!staging" :error="inlineError" :stream-answer="inlineAnswer" :stream-text="inlineAnswer?.content || ''"
        @ask="askInline" @stop="stopMessage(true)" @delete-round="removeInlineRound" @close="closeInline" @open="openInline" @locate="setReadingPosition" @jump="jump" @promote="promoteInline" @delete="remove" />
      <!-- 消息滚动容器：包含所有对话消息 -->
      <MessageDisplay
        ref="messageDisplayRef"
        :following="!userScrolledAway"
        :tree-messages="treeMessages"
        :messages="messages"
        :loading-messages="loadingMessages"
        :interrupted="interrupted?.session === activeSessionId ? interrupted.content : ''"
        :streaming-message-index="streamSessionId === activeSessionId ? streamAssistantIndex : -1"
        :reader-ref="readerRef" :open-shelf-source="followShelfSource"
        :session-id="activeSessionId"
        :is-last-round="isLastRound"
        :handle-delete-round="handleDeleteRound"
        :handle-edit-message="handleMessageEdit"
        :remote="remoteChat" :continuation-disabled="readOnly || panelBusy || !!staging"
        :siblings="siblings"
        @branch="stage"
        @jump="jump"
        @scroll="onMessagesScroll"
        @locate="setReadingPosition"
        @wheel="handleWheel"
        @continue-answer="continueAnswer"
      />
    
      <!-- 消息输入区域：包含附件预览、输入框和操作按钮 -->
      <ChatContextStatus
        v-if="currentContext"
        :settings="currentContext"
        :estimated="contextEstimate"
        :may-compact="mayCompactContext"
        :input-too-large="inputTooLarge"
        :usage="lastAnswer?.modelUsage || []"
        :timing="lastTiming?.nodeId === lastAnswer?.nodeId ? lastTiming : null"
        :preview="contextPreview"
        :busy="sending || changingContextBudget || switchingModel"
        @change-budget="updateContextBudget"
      >
        <PdfReadingMode v-if="scopeType === 'book' && readerRef" />
        <ShelfReadingMode v-else-if="scopeType === 'library' && (shelfId || globalChats) && !readOnly" :global-chats="globalChats" :allowed="shelfAllowed" @change="shelfAllowed = $event" />
      </ChatContextStatus>
      <p v-if="readOnly" class="chat-subtitle">只读会话 · 续聊需书库所属设备授权</p>
      <InputArea v-else
        ref="inputAreaRef"
        :draft="draft" :has-selection="!!pdfDraftAnchors.length"
        @update:draft="draft = $event"
        :attachments="attachments"
        :sending="sending && !inlineAnswer"
        :stopping="stopping || savingAnswer"
        :retryable-answer="retryableAnswer && Boolean(errorMessage)"
        :send-disabled="panelBusy"
        :model-profiles="apiSettings.profiles"
        :model-selection="apiSettings.selections.sidebar"
        :saving-selection="switchingModel || savingApiSettings"
        @select-model="selectModel"
        @change-reasoning="changeReasoning"
        :error-message="errorMessage"
        :clear-error-on-input="clearErrorOnInput"
        :handle-paste="handlePaste"
        :remove-attachment="removeAttachment"
        :handle-file-input="handleFileInput"
        :update-attachment-quality="updateAttachmentQuality"
        @send-message="sendMessage"
        @stop-message="stopMessage()"
      >
        <template #options>
          <div v-if="staging" class="branch-draft" role="status">
            <span>{{ staging.replaceId ? '重新编辑本轮问题' : '从第 ' + staging.round + ' 轮创建分支' }}</span>
            <button type="button" :disabled="panelBusy" aria-label="取消并返回原路径" title="取消并返回原路径 (Esc)"
              @mousedown.prevent @click.stop="cancelBranch">取消</button>
          </div>
          <PdfSelectionList :anchors="pdfDraftAnchors" compact removable @remove="removePdfSelection" />
          <div v-if="!currentContext && scopeType === 'book' && readerRef" class="pdf-chat-options">
            <PdfReadingMode />
          </div>
          <div v-if="!currentContext && scopeType === 'library' && (shelfId || globalChats) && !readOnly" class="pdf-chat-options">
            <ShelfReadingMode :global-chats="globalChats" :allowed="shelfAllowed" @change="shelfAllowed = $event" />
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
 * - library: 书架级会话，每个书库拥有独立会话空间
 * - book: 书籍级会话，每本书有独立的会话空间
 * - 使用 bookKey（文件哈希）而非 bookPath 标识书籍，避免路径变化导致会话丢失
 */

import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue';
import { Events } from '@wailsio/runtime';
import { ChatService } from '../../../bindings/hreader/services/chat';
import { useChatInput, useChatStream, useSession, useScrollBottom, useMessageActions } from './composables';
import { SessionList, MessageDisplay, InputArea } from './components';
import ChatInlineAsk from './components/ChatInlineAsk.vue';
import ConversationTree from './components/ConversationTree.vue';
import ChatContextStatus from './components/ChatContextStatus.vue';
import PdfSelectionList from './components/PdfSelectionList.vue';
import { usePdfSelections } from './composables/usePdfSelections.js';
import ShelfReadingMode from '../../components/ShelfReadingMode.vue';
import { preferences } from '../../preferences.js';
import PdfReadingMode from '../../components/PdfReadingMode.vue';
import { pdfToolsEnabled, pdfVisionEnabled } from '../../composables/usePdfReadingMode.js';
import { useContextPreview } from './composables/useContextPreview.js';
import { savedPrompt } from '../../prompts.js';
import { branchSuffix, useSessionTitleEditing } from './composables/useSessionTitleEditing.js';

// ========================================
// Props 定义
// ========================================

const shelfAllowed = computed({
  get: () => props.globalChats
    ? preferences.getItem('shelfAI/global') === 'true'
    : !!props.shelfId && preferences.getItem('shelfAI/' + props.shelfId) !== 'false',
  set: value => preferences.setItem(props.globalChats ? 'shelfAI/global' : 'shelfAI/' + props.shelfId, String(value)),
});
const props = defineProps({
  shelfId: String,
  shelfName: String,
  globalChats: Boolean,
  chatMode: String,
  shelfFolder: String,
  openShelfSource: Function,
  apiSettings: { type: Object, required: true },
  savingApiSettings: Boolean,
  currentPage: { type: Number, default: 0 },
  saveSidebarModel: { type: Function, required: true },
  saveReasoningLevel: { type: Function, required: true },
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
    : props.shelfName || '书架'
);

/** 作用域书籍路径：仅在书籍级作用域时有值 */
const scopeBookPath = computed(() => 
  props.scopeType === 'book' ? props.bookPath : props.shelfId || ''
);

/** 
 * 作用域唯一键：用于 watch 检测作用域切换
 * 格式："library:library" 或 "book:<bookKey>"
 */
const remoteChat = computed(() => props.scopeType === 'library' && props.shelfId?.includes('/'));
const readOnly = computed(() => remoteChat.value && props.chatMode !== 'write');
defineEmits(['toggle-global']);
const scopeKey = computed(() => 
  `${props.scopeType}:${props.bookKey || scopeBookPath.value || 'library'}`
);

// ========================================
// 工具函数
// ========================================

/** 智能滚动管理 */
const {
  userScrolledAway,
  handleScroll,
  handleWheel,
  captureScrollPosition,
  restoreScrollPosition,
  setReadingPosition,
  observeSize,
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
  const remembered = selectedPaths.get(sessionId);
  const selection = remembered && !options.tipId ? { resolveTip: () => remembered } : {};
  if (!await loadSession(sessionId, { ...selection, ...options })) return false;
  await nextTick();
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

  if (!await loadSession(sessionId, { ...options, preserveScroll: true })) {
    if (options.afterSend && !options.treeOnly) sent();
    return false;
  }
  if (options.treeOnly) {
    if (!inlineDismissed) openId.value = options.tipId;
    return true;
  }
  if (options.afterSend) sent();
  if (options.resolveTip) reconcileSync();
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
  treeMessages,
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
const stopShelfUpdates = Events.On('library:chat-updated', ({ data }) => {
  if (props.scopeType === 'library' && data === props.shelfId) {
    void refreshSynchronizedChats(null).catch(console.error);
  }
});
onBeforeUnmount(stopShelfUpdates);
let checkingRemote = false;
const checkRemote = setInterval(async () => {
  if (!remoteChat.value || props.chatMode === 'none' || checkingRemote || panelBusy.value ||
      loadingSessions.value || loadingMessages.value || draft.value || attachments.value.length || staging.value) return;
  checkingRemote = true;
  try {
    const before = activeSession.value;
    await refreshSynchronizedChats([]);
    if (before && activeSession.value?.session_id === before.session_id &&
        activeSession.value?.message_count !== before.message_count && !panelBusy.value) {
      await loadSessionKeepingScroll(before.session_id, { background: true, resolveTip: syncedTip });
    }
  } catch (err) { console.warn('远程会话刷新失败', err); }
  finally { checkingRemote = false; }
}, 15000);
onBeforeUnmount(() => clearInterval(checkRemote));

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

/** 流式响应管理：处理后端推送的实时消息更新 */
const { anchors: pdfDraftAnchors, add: addPdfSelection, remove: removePdfSelection, clear: clearPdfSelections } = usePdfSelections();
watch([scopeKey, activeSessionId], clearPdfSelections, { flush: 'sync' });

const { 
  inlineAnswer,
  interrupted,
  inlineError,
  streamSessionId,
  streamAssistantIndex,
  streamInputEstimate,
  lastTiming,
  retryableAnswer,
  resetStreamingState,
  sendMessage: sendStreamMessage,
  stopMessage,
  savingAnswer,
  stopping,
  onStreamChunk,
  onStreamDone,
  onStreamError,
} = useChatStream(activeSessionId, sending, messages, errorMessage, loadSessionKeepingScroll, refreshSessions, scrollToBottom, createSession, props, draft, attachments, pdfDraftAnchors, pdfToolsEnabled, pdfVisionEnabled, shelfAllowed);


const changingContextBudget = ref(false);
const switchingModel = ref(false);

const viewport = computed(() => messageDisplayRef.value?.messageViewportRef || null);
watch([viewport, () => messageDisplayRef.value?.messageContentRef], ([container, content], _, onCleanup) => {
  const disconnect = observeSize(container, content);
  if (disconnect) onCleanup(disconnect);
}, { flush: 'post' });
const contextBusy = computed(() => sending.value || changingContextBudget.value || returningToSessions.value || loadingMessages.value);
const busy = computed(() => contextBusy.value || switchingModel.value || props.savingApiSettings);
const {
  activeId, currentId, parentId, openId, inlineJump, staging, changingPath, siblings, trackReading,
  jump, scrollToNode, stage, cancelBranch, sent, remove, removeInlineRound, syncedTip, reconcileSync, isLastRound, handleDeleteRound,
  handleEditMessage: handleMessageEdit,
} = useMessageActions({
  activeSessionId, messages, treeMessages, draft, attachments, anchors: pdfDraftAnchors,
  busy, loadSession, errorMessage, viewport, scrollToBottom,
  focus: () => inputAreaRef.value?.focusAtEnd(),
  restorePosition: async top => {
    await nextTick();
    if (viewport.value) setReadingPosition(viewport.value, top);
  },
  scrollToMessage: index => messageDisplayRef.value?.scrollToMessage(index),
  deleteInlineRound: (session, nodeId) => ChatService.DeleteInlineRound(props.scopeType, scopeBookPath.value, session, nodeId),
  async deleteBranch(session, nodeId) {
    const reader = props.readerRef;
    await ChatService.DeleteTreeBranch(props.scopeType, scopeBookPath.value, session, nodeId);
    if (props.readerRef === reader) {
      reader?.cancelSelectionMode?.();
      void reader?.loadAnnotations?.();
    }
  },
});
const panelBusy = computed(() => busy.value || changingPath.value);

// Navigation is local to this reader. A staged prefix or another device's
// cached model state must not become the selected path when reopening a chat.
const selectedPaths = new Map();
watch(scopeKey, () => selectedPaths.clear(), { flush: 'sync' });
watch([activeSessionId, activeId, staging, panelBusy], ([session, tip, staged, locked]) => {
  if (session && !staged && !locked) {
    if (tip) selectedPaths.set(session, tip);
    else selectedPaths.delete(session);
  }
}, { flush: 'post' });

// Inspect only the selected conversation, not every history in the list.
async function describeTree(sessionId) {
  const scope = scopeKey.value;
  const { treeMessages } = await ChatService.LoadSession(props.scopeType, scopeBookPath.value, sessionId);
  if (scope !== scopeKey.value || activeSessionId.value) return null;
  const parents = new Set();
  let branches = 0, inline = 0;
  for (const row of treeMessages || []) {
    if (row.role !== 'user' || row.deleted) continue;
    if (row.kind === 'inline') inline++;
    else if (parents.has(row.parentId || '')) branches++;
    else parents.add(row.parentId || '');
  }
  return branches || inline ? `（含 ${branches} 条分支、${inline} 轮原地问）` : '';
}

function onMessagesScroll(event) {
  handleScroll(event);
  trackReading();
}

function sendMessage(options) {
  if (panelBusy.value) return;
  return sendStreamMessage({ ...options, parentId: parentId.value, replaceId: staging.value?.replaceId });
}

let inlineDismissed = false;
function closeInline() {
  inlineDismissed = true;
  openId.value = '';
  inlineError.value = '';
}
function openInline(id) {
  inlineError.value = '';
  inlineJump.value = null;
  openId.value = id;
}
function askInline({ text, ...options }) {
  if (panelBusy.value) return;
  inlineDismissed = false;
  return sendStreamMessage({ ...options, kind: 'inline', content: text, includeAttachments: false });
}
function promoteInline(id) {
  if (staging.value || panelBusy.value) return;
  closeInline();
  // The source remains immutable. The first message from this composer creates
  // an ordinary child of the inline turn with the complete ancestor context.
  return stage(id);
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

async function changeReasoning(level) {
  if (panelBusy.value) return;
  errorMessage.value = '';
  if (!await props.saveReasoningLevel('sidebar', level)) {
    errorMessage.value = '保存思考强度失败，请重试。';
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
    const { context } = await ChatService.LoadSessionPath(props.scopeType, scopeBookPath.value, sessionId, activeId.value);
    if (scope === scopeKey.value && sessionId === activeSessionId.value) {
      sessionContext.value = { sessionId, ...context };
    }
  } catch {
    errorMessage.value = '读取模型的上下文设置失败。';
  } finally {
    switchingModel.value = false;
  }
}

watch(() => props.apiSettings.selections.sidebar, async (selection, previous) => {
  if (selection.profileId === previous?.profileId && selection.model === previous?.model &&
      selection.inputLimit === previous?.inputLimit && selection.outputLimit === previous?.outputLimit) return;
  const id = activeSessionId.value;
  const scope = scopeKey.value;
  if (!id || switchingModel.value) return;
  try {
    const { context } = await ChatService.LoadSessionPath(props.scopeType, scopeBookPath.value, id, activeId.value);
    if (selection === props.apiSettings.selections.sidebar && scope === scopeKey.value && id === activeSessionId.value) {
      sessionContext.value = { sessionId: id, ...context };
    }
  } catch {
    if (scope === scopeKey.value && id === activeSessionId.value) errorMessage.value = '读取模型的上下文设置失败。';
  }
});

const currentContext = computed(() => (
  sessionContext.value?.sessionId === activeSessionId.value ? sessionContext.value : null
));
const lastAnswer = computed(() => {
  const pending = streamSessionId.value === activeSessionId.value ? streamAssistantIndex.value : -1;
  return messages.value.findLast((message, index) => (
    index !== pending && message.role === 'assistant'
  ));
});

const previewAttachments = computed(() => [...attachments.value]);
const contextPreview = useContextPreview(() => ({
  scopeType: props.scopeType, bookPath: scopeBookPath.value,
  sessionId: activeSessionId.value, text: draft.value,
  parentId: parentId.value, replaceId: staging.value?.replaceId,
  readingPage: props.scopeType === 'book' ? props.currentPage : 0,
  imageCount: previewAttachments.value.length, attachments: previewAttachments.value, anchors: pdfDraftAnchors.value,
  reader: props.readerRef, documentId: props.readerRef?.getPdfDocumentId?.(),
  tools: pdfToolsEnabled.value && (props.scopeType === 'book' ? !!props.readerRef : shelfAllowed.value),
  vision: pdfVisionEnabled.value, sending: sending.value,
  context: currentContext.value, messageCount: messages.value.length,
  modelSelection: props.apiSettings.selections.sidebar,
  systemPrompt: savedPrompt('sidebar'),
}), (...args) => ChatService.PreviewSessionQuestion(...args));

const contextEstimate = computed(() => {
  if (streamSessionId.value === activeSessionId.value && streamInputEstimate.value != null) {
    return streamInputEstimate.value;
  }
  return contextPreview.value?.inputTokens ?? null;
});
const mayCompactContext = computed(() => !sending.value && !!(draft.value.trim() || attachments.value.length) && !!contextPreview.value?.willCompact);
const inputTooLarge = computed(() => !sending.value && !!contextPreview.value?.inputTooLarge);

async function updateContextBudget({ input, output }) {
  const sessionId = activeSessionId.value;
  const scope = scopeKey.value;
  if (!sessionId || sending.value || changingContextBudget.value || switchingModel.value) return;
  changingContextBudget.value = true;
  try {
    const context = await ChatService.SetSessionLimits(props.scopeType, scopeBookPath.value, sessionId, input, output);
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
const remoteDrafts = new Map();
const previousSessions = new Map();
let returnToShelf;
async function followShelfSource(source) {
  if (!canLeaveSession()) return;
  const saved = { session: activeSessionId.value, tip: activeId.value, shelf: props.shelfId };
  returnToShelf = saved;
  if (!await props.openShelfSource(source) && returnToShelf === saved) returnToShelf = null;
}

watch(
  () => scopeKey.value,
  async (next, previous) => {
    if (previous?.startsWith('library:') && activeSessionId.value && next.startsWith('library:')) {
      previousSessions.set(previous, { session: activeSessionId.value, tip: activeId.value });
    }
    if (previous?.startsWith('library:') && previous.includes('/') && activeSessionId.value) {
      const key = previous.slice(8, previous.lastIndexOf(':'));
      if (draft.value || attachments.value.length) remoteDrafts.set(key, {
        session: activeSessionId.value, text: draft.value, files: [...attachments.value], tip: activeId.value,
      });
    }
    sessions.value = [];
    // 清理旧作用域的状态
    activeSessionId.value = '';
    messages.value = [];
    treeMessages.value = [];
    clearInput();
    
    if (remoteChat.value && props.chatMode === 'none') return;
    const last = previousSessions.get(next);
    previousSessions.delete(next);
    const saved = props.scopeType === 'library' ? returnToShelf || (last && { ...last, shelf: props.shelfId }) : null;
    if (saved) returnToShelf = null;
    await refreshSessions();
    if (scopeKey.value !== next) return;
    const pending = remoteChat.value && !readOnly.value && remoteDrafts.get(props.shelfId);
    if (pending && !activeSessionId.value && await loadSession(pending.session, { tipId: pending.tip })) {
      draft.value = pending.text;
      attachments.value = pending.files;
      remoteDrafts.delete(props.shelfId);
    }
    if (saved && props.scopeType === 'library' && saved.shelf === props.shelfId && !activeSessionId.value) {
      if (sessions.value.some(item => item.session_id === saved.session)) await loadSession(saved.session, { resolveTip: () => saved.tip });
    }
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
    if (panelBusy.value || staging.value?.replaceId) {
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
  const path = parentId.value;
  await addAttachmentFromDataUrl(dataUrl, {
    onSaved,
    screenshotRegion,
    isCurrent: () => scope === scopeKey.value && sessionId === activeSessionId.value && path === parentId.value,
  });
};

const preservedSyncDraft = ref(null);
let delayedSyncRefresh;

async function refreshSynchronizedChats(ids) {
  if (sending.value || changingPath.value) {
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
    if (sending.value || changingPath.value) await refreshSynchronizedChats(ids);
    else throw new Error('读取同步后的会话列表失败');
    return;
  }
  if (!session || (ids && !ids.includes(session))) return;
  if (sending.value || changingPath.value) return refreshSynchronizedChats(ids);
  if (activeSessionId.value === session) {
    if (!await loadSessionKeepingScroll(session, { background: true, resolveTip: syncedTip }) &&
        scope === scopeKey.value && activeSessionId.value === session) {
      if (sending.value || changingPath.value) await refreshSynchronizedChats(ids);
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
  if (sending.value || changingPath.value || delayedSyncRefresh === undefined) return;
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

watch(() => sending.value || changingPath.value, active => {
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
    if (activeSessionId.value) await loadSessionKeepingScroll(activeSessionId.value, { resolveTip: syncedTip });
  },
  applyPdfSelection,
  addScreenshotToDraft,
  /** 大头针导航：同一会话不重置正在阅读的分支。 */
  async loadSession(id) {
    if (panelBusy.value) return false;
    if (activeSessionId.value !== id) return loadSession(id);
    if (staging.value) await cancelBranch();
    return !staging.value;
  },
  scrollToNode,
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
.branch-draft {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  background: var(--reader-tint);
  color: var(--text-secondary);
  font-size: 12px;
  padding: 4px 12px;
  border-radius: 10px;
}
.branch-draft button {
  min-width: 48px;
  min-height: 30px;
  padding: 0 8px;
  border: 1px solid var(--reader-line);
  border-radius: 7px;
  color: var(--reader-accent);
  background: var(--reader-surface);
  cursor: pointer;
  font: inherit;
}
.branch-draft button:disabled { opacity: .55; cursor: default; }
.branch-draft button:hover:enabled { border-color: currentColor; }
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
  position: relative;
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
  --chat-gap: 10px;
  gap: var(--chat-gap);
}
</style>
