import { pdfToolLimit } from '../../../composables/usePdfReadingMode.js';
/**
 * useChatStream - 流式响应管理 Composable
 * 
 * 职责：
 * - 监听后端推送的流式消息事件（chat_chunk, chat_done, chat_error）
 * - 实时更新 assistant 消息内容
 * - 处理流式响应的生命周期（开始、进行中、完成、错误）
 * - 管理事件订阅和清理
 * - 发送消息并管理流式响应
 * 
 * 工作流程：
 * 1. 用户发送消息 → 创建占位消息 → 调用后端 API
 * 2. 后端通过事件推送分片数据（chat_chunk）
 * 3. 前端逐块更新 assistant 消息内容
 * 4. 后端完成后发送 chat_done 事件
 * 5. 前端刷新会话数据，确保与后端同步
 * 
 * @param {Ref<string>} activeSessionId - 活跃会话 ID
 * @param {Ref<boolean>} sending - 发送状态
 * @param {Ref<Array>} messages - 消息列表
 * @param {Ref<string>} errorMessage - 错误消息
 * @param {Function} loadSession - 加载会话函数
 * @param {Function} refreshSessions - 刷新会话列表函数
 * @param {Function} scrollToBottom - 滚动到底部函数
 * @param {Function} createSession - 创建会话函数
 * @param {Object} props - 组件 props（scopeType, bookPath 等）
 * @param {Ref<string>} draft - 草稿文本
 * @param {Ref<Array>} attachments - 附件列表
 * @returns {Object} 流式响应相关的状态和方法
 */

import { pdfScreenshotRegions } from './pdfScreenshotRegions.js';
import { ref, watch, onBeforeUnmount } from 'vue';
import { Events } from '@wailsio/runtime';
import { applyStreamChunks, createStreamEventBuffer, newStreamRequestID } from './streamChunks.js';
import { ChatService } from '../../../../bindings/hreader/services/chat';
import { preferences } from '../../../preferences.js';
import { listenForShelfTools } from '../../../composables/useShelfTools.js';
import { listenForPdfTools } from '../../Reader/composables/pdfToolEvents.js';

export function useChatStream(activeSessionId, sending, messages, errorMessage, loadSession, refreshSessions, scrollToBottom, createSession, props, draft, attachments, pdfDraftAnchors, pdfToolsEnabled, pdfVisionEnabled, shelfAllowed) {
  // ========================================
  // 响应式状态
  // ========================================

  /** 当前流式响应的会话 ID：用于验证事件来源 */
  const retryableAnswer = ref(false);
  const streamSessionId = ref('');
  
  /** 当前流式响应的 assistant 消息索引：用于追加内容 */
  const streamAssistantIndex = ref(-1);
  const streamInputEstimate = ref(null);
  const lastTiming = ref(null);
  let savedMessageActions;
  const interrupted = ref(null);
  watch(activeSessionId, () => {
    interrupted.value = null;
    lastTiming.value = null;
  });
  const inlineAnswer = ref(null);
  const inlineError = ref('');
  let pendingAnswer;
  let pendingSend;
  let pdfToolController;
  const stopping = ref(false);
  const savingAnswer = ref(false);
  let annotationContext;

  /** 事件取消订阅函数列表：用于组件卸载时清理 */
  const eventUnsubscribers = [];
  let acceptChunk;

/**
 * ========================================
 * 8. 流式通信模块
 * ========================================
 * 
 * 这是 ChatPanel 的核心模块，负责与后端的实时通信。
 * 
 * 工作流程：
 * 1. 用户发送消息 → sendMessage()
 * 2. 前端创建 user 和 assistant 占位消息
 * 3. 调用后端 StreamSessionQuestion API
 * 4. 后端在后台 goroutine 中处理，通过事件推送分片
 * 5. 前端监听 chat_chunk 事件，逐块更新 assistant 消息
 * 6. 后端完成后发送 chat_done 事件
 * 7. 前端刷新会话数据，确保与后端同步
 * 
 * 事件类型：
 * - chat_chunk: 带序号的流式分片
 * - chat_done: 保存后的完整消息
 * - chat_stream_error: 错误消息（字符串）
 */

/**
 * 重置流式发送的前端追踪状态
 * 
 * 在以下情况调用：
 * - 发送完成（成功或失败）
 * - 发生错误
 * - 组件卸载
 */
const resetStreamingState = () => {
  stopStreamEvents();
  inlineAnswer.value = null;
  pendingAnswer = undefined;
  pendingSend = undefined;
  streamSessionId.value = '';
  streamInputEstimate.value = null;
  streamAssistantIndex.value = -1;
  savedMessageActions = undefined;
  annotationContext = undefined;
  stopping.value = false;
  savingAnswer.value = false;
  sending.value = false;
};

// Restore only the failed round. Draft edits made while streaming stay in the composer.
function restoreFailedSend() {
  if (!pendingSend?.user) return;
  const { user, text, images, anchors, scopeType, bookPath, reader } = pendingSend;
  if (activeSessionId.value !== streamSessionId.value || props.scopeType !== scopeType ||
      (scopeType === 'book' && (props.bookPath !== bookPath || props.readerRef !== reader))) return;

  if (/(?:`{3,}|~{3,})\s*(svg|mermaid)\b/i.test(pendingAnswer?.content)) {
    interrupted.value = { session: streamSessionId.value, content: pendingAnswer.content };
  }
  messages.value = messages.value.filter(message => message !== user && message !== pendingAnswer);
  if (text && !pendingSend.reuseContext) draft.value = draft.value ? `${text}\n${draft.value}` : text;
  attachments.value = [...new Set([...images, ...attachments.value])];
  pdfDraftAnchors.value = [...new Set([...anchors, ...pdfDraftAnchors.value])];
}

const sendMessage = async ({
  content, includeAttachments = true, onSaved, pdfAnchor, reuseContext = false,
  parentId = messages.value.at(-1)?.nodeId || '', kind, quote, quoteAnchor, replaceId, inlineAttachments = [],
} = {}) => {
  if (sending.value) return;

  // 步骤 1: 验证输入
  const inline = kind === 'inline';
  const originalText = content ?? (inline ? '' : draft.value);
  let text = originalText.trim();
  const scopeType = props.scopeType;
  const library = scopeType === 'library' ? props.shelfId || '' : '';
  if (library.includes('/') && props.chatMode !== 'write') return;
  const readingPage = scopeType === 'book' && Number.isInteger(props.currentPage) && props.currentPage > 0
    ? props.currentPage : undefined;
  const tree = { parentId, kind, quote, quoteAnchor, readingPage, replaceId };
  const bookPath = scopeType === 'book' ? props.bookPath : '';
  const anchors = inline ? [] : pdfAnchor ? [pdfAnchor] : (content === undefined ? [...pdfDraftAnchors.value] : []);
  const reader = props.readerRef;
  const documentId = bookPath ? reader?.getPdfDocumentId?.() : null;
  const useTools = !reuseContext && Boolean(documentId && pdfToolsEnabled.value);
  const shelf = scopeType === 'library' && shelfAllowed?.value && pdfToolsEnabled.value && (props.globalChats || !!props.shelfId);
  const folder = props.globalChats ? '' : props.shelfFolder || '';
  const vision = Boolean((useTools || shelf) && pdfVisionEnabled.value);
  const outgoingAttachments = inline ? [...inlineAttachments] : includeAttachments ? [...attachments.value] : [];

  
  // 如果只有图片没有文字，自动添加默认提示
  if (!text && outgoingAttachments.length > 0) {
    text = '请解释图片';
  }
  
  if (!text && outgoingAttachments.length === 0) return;

  // 步骤 2: 初始化状态
  if (inline) {
    inlineError.value = '';
  } else {
    interrupted.value = null;
    errorMessage.value = '';
    retryableAnswer.value = false;
  }
  sending.value = true;
  const attempt = { shelf, library, vision, inline, text: originalText, reuseContext, images: outgoingAttachments, anchors, scopeType, bookPath, reader };
  pendingSend = attempt;

  try {
    // 步骤 3: 确保有活跃会话
    let sessionId = activeSessionId.value;
    if (!sessionId) {
      const summary = await createSession();
      if (pendingSend !== attempt) return;
      if (!summary) {
        throw new Error('创建会话失败');
      }
      sessionId = summary.session_id;
      activeSessionId.value = sessionId;
    }

    if (scopeType !== props.scopeType || (scopeType === 'book' && bookPath !== props.bookPath)) {
      throw new Error('发送前书籍已切换，请重试。');
    }

    if (anchors.some(anchor => anchor.documentId !== documentId)) throw new Error('PDF 选区已失效，请重新选择。');
    const imageRegions = pdfScreenshotRegions(outgoingAttachments, documentId);
    if (bookPath && (props.bookPath !== bookPath || props.readerRef !== reader)) {
      throw new Error('发送前书籍已切换，请重试。');
    }

    // 步骤 4: 乐观更新 - 创建占位消息
    const localNow = new Date().toISOString();
    
    // 准备附件数据（用于立即显示）- 使用压缩后的图片
    const pendingImages = outgoingAttachments.map((item) => item.compressedDataUrl);
    
    const answer = { role: 'assistant', content: '', status: '正在等待模型响应', created_at: localNow };
    streamSessionId.value = sessionId;
    annotationContext = { bookPath, reader };
    if (inline) {
      // Never insert the question, partial answer or failed draft into the main path.
      inlineAnswer.value = answer;
      pendingAnswer = inlineAnswer.value;
    } else {
      messages.value.push({
        role: 'user', content: text, readingPage,
        attachments: pendingImages.length ? pendingImages : undefined,
        pdfAnchors: anchors.length ? anchors : undefined,
        created_at: localNow,
      }, answer);
      streamAssistantIndex.value = messages.value.length - 1;
      pendingAnswer = messages.value[streamAssistantIndex.value];
      attempt.user = messages.value[streamAssistantIndex.value - 1];
    }
    const firstCrop = !inline && outgoingAttachments.find(item => item.onSaved);
    const actions = [onSaved, firstCrop?.onSaved].filter(Boolean);
    if (actions.length) savedMessageActions = { scopeType, bookPath, actions };

    // 步骤 6: 清理输入
    if (!inline && content === undefined) {
      if (draft.value === originalText) draft.value = '';
      pdfDraftAnchors.value = pdfDraftAnchors.value.filter(anchor => !anchors.includes(anchor));
    }
    if (!inline && includeAttachments) {
      attachments.value = attachments.value.filter(item => !outgoingAttachments.includes(item));
    }
    
    // 步骤 7: 滚动到底部
    if (!inline) await scrollToBottom(true);
    if (pendingSend !== attempt) return;

    // 步骤 8: 调用后端流式 API - 发送压缩后的图片
    // 接口仅启动后台任务，发送状态由流式完成或错误事件清除。
    if (bookPath && (props.bookPath !== bookPath || props.readerRef !== reader)) {
      throw new Error('发送前书籍已切换，请重试。');
    }
    const requestID = newStreamRequestID();
    attempt.requestID = requestID;
    startStreamEvents(attempt);
    const request = {
      ...tree, bookPath, sessionId, requestId: requestID, message: text, images: pendingImages,
    };
    if (shelf) {
      await preferences.whenSaved();
      if (pendingSend !== attempt) return;
      pdfToolController = new AbortController();
      eventUnsubscribers.push(listenForShelfTools(requestID, pdfToolController.signal));
      attempt.started = ChatService.StreamShelfSessionQuestion(library, folder, {
        ...request, maxCalls: pdfToolLimit.value, tools: true, vision,
      });
    } else if (anchors.length || imageRegions.length || useTools || (documentId && readingPage && !reuseContext)) {
      pdfToolController = new AbortController();
      eventUnsubscribers.push(listenForPdfTools({
        requestID, documentId, bookPath, execute: reader.executePdfTool, signal: pdfToolController.signal,
      }));
      attempt.started = ChatService.StreamPdfSessionQuestion({
        ...request, documentId, imageRegions, anchors,
        pageCount: Number(reader.totalPages) || 0,
        maxCalls: pdfToolLimit.value, tools: useTools, vision,
      });
    } else {
      attempt.started = ChatService.StreamTreeQuestion(scopeType, library || bookPath, request);
    }
    await attempt.started;
  } catch (err) {
    // A terminal event may already have handled this request.
    if (pendingSend !== attempt) return;
    restoreFailedSend();
    resetStreamingState();
    const errorMsg = err?.message || String(err) || '发送失败';
    if (inline) { inlineError.value = errorMsg; return; }
    errorMessage.value = `发送失败：${errorMsg}`;
    if (content !== undefined) throw err;
  }
};

async function stopMessage(inline = false) {
  const attempt = pendingSend;
  if (!attempt || attempt.inline !== inline || attempt.completed || stopping.value) return;
  stopping.value = true;
  try {
    if (attempt.started) {
      await attempt.started;
      if (pendingSend !== attempt || !await ChatService.CancelChatQuestion(attempt.requestID)) return;
    }
    if (pendingSend !== attempt) return;
    if (attempt.inline) inlineError.value = '已停止回答';
    restoreFailedSend();
    resetStreamingState();
  } catch (error) {
    if (pendingSend === attempt) {
      const target = attempt.inline ? inlineError : errorMessage;
      target.value = `停止失败：${error?.message || error}`;
    }
  } finally {
    if (pendingSend === attempt) stopping.value = false;
  }
}

/**
 * 处理流式分片事件
 * 
 * @param {Object} event - Wails 事件对象，data 字段包含分片序号和文本
 */
const onStreamChunk = async (event) => {
  if (!pendingAnswer || !acceptChunk) return;
  const events = acceptChunk(event?.data);
  if (!events.length) return;
  applyStreamChunks(pendingAnswer, events);
  if (!pendingSend?.inline && activeSessionId.value === streamSessionId.value) await scrollToBottom();
};

/**
 * 处理流式完成事件
 * 
 * 流程：
 * 1. 更新 assistant 消息的最终内容（以防分片拼接不完整）
 * 2. 记录完成的会话 ID
 * 3. 重置流式状态
 * 4. 如果完成的是当前活跃会话，重新加载以确保数据一致
 * 5. 刷新会话列表（更新消息计数和时间戳）
 * 
 * @param {Object} event - Wails 事件对象，data 字段包含完整回复
 */
const onStreamDone = async (event) => {
  if (!streamSessionId.value || !pendingSend || pendingSend.completed) return;
  const attempt = pendingSend;
  attempt.completed = true;
  savingAnswer.value = true;
  stopStreamEvents();

  const result = event?.data;
  if (pendingAnswer && typeof result?.content === 'string') {
    const { timing, ...answer } = result;
    if (!attempt.inline && answer.nodeId) {
      lastTiming.value = timing ? { ...timing, nodeId: answer.nodeId } : null;
    }
    Object.assign(pendingAnswer, answer, { status: '' });
  } else if (pendingAnswer && typeof result === 'string') {
    pendingAnswer.content = result;
    pendingAnswer.status = '';
  }

  const doneSessionId = streamSessionId.value;
  const nodeId = result?.nodeId;
  if (attempt.user && nodeId) attempt.user.nodeId = nodeId;
  const saved = savedMessageActions;
  const pinContext = annotationContext;
  let annotationError;
  if (saved) {
    try {
      // Resolve the index from saved history, which does not include optimistic rows.
      const detail = await ChatService.LoadSessionPath(saved.scopeType, saved.bookPath, doneSessionId, nodeId);
      const messageIndex = detail.messages.length - 2;
      const message = detail.messages[messageIndex];
      if (message?.role !== 'user' || message.nodeId !== nodeId) throw new Error('无法定位已保存的用户消息');
      const location = { sessionId: doneSessionId, nodeId: message.nodeId, messageIndex, content: message.content };
      const outcomes = await Promise.allSettled(saved.actions.map(async action => action(location)));
      const failure = outcomes.find(outcome => outcome.status === 'rejected');
      if (failure) throw failure.reason;
    } catch (error) {
      annotationError = `添加选区大头针失败：${error?.message || error}`;
    }
  }
  if (pendingSend !== attempt) return;
  // Keep navigation and deferred sync locked until the persisted path has replaced
  // the optimistic pair. Otherwise a sync reload can land on a different sibling.
  try {
    if (activeSessionId.value === doneSessionId) {
      const loaded = await loadSession(doneSessionId, {
        afterSend: true, keepSelection: true, tipId: nodeId, treeOnly: attempt.inline,
      });
      if (loaded === false) {
        if (attempt.inline) inlineError.value = errorMessage.value || '刷新原地问失败';
        return;
      }
    }
    if (pendingSend === attempt) await refreshSessions();
  } finally {
    if (pendingSend === attempt) resetStreamingState();
  }
  if (pinContext?.bookPath && props.bookPath === pinContext.bookPath && props.readerRef === pinContext.reader) {
    try {
      await pinContext.reader?.loadAnnotations?.();
    } catch (error) {
      annotationError = `刷新大头针失败：${error?.message || error}`;
    }
  }
  if (annotationError) errorMessage.value = annotationError;
};

const onStreamError = (event) => {
  if (!pendingSend) return;
  if (pendingSend.inline) {
    inlineError.value = String(event?.data?.message || event?.data || '流式回复失败');
    resetStreamingState();
    return;
  }
  const canRetryInComposer = !pendingSend.reuseContext;
  restoreFailedSend();
  resetStreamingState();
  const result = event?.data;
  retryableAnswer.value = canRetryInComposer && result?.retryable === true && Boolean(draft.value || attachments.value.length);
  errorMessage.value = String(result?.message || result || '流式回复失败');
};

function startStreamEvents(attempt) {
  const { requestID } = attempt;
  const onCurrent = (handler) => (event) => {
    if (pendingSend === attempt && !attempt.completed) return handler(event);
  };
  acceptChunk = createStreamEventBuffer();
  eventUnsubscribers.push(
    Events.On(`chat_chunk:${requestID}`, onCurrent(onStreamChunk)),
    Events.On(`chat_context:${requestID}`, onCurrent(({ data }) => {
      if (Number.isFinite(data)) streamInputEstimate.value = data;
    })),
    Events.On(`chat_done:${requestID}`, onCurrent(onStreamDone)),
    Events.On(`chat_stream_error:${requestID}`, onCurrent(onStreamError)),
  );
}

function stopStreamEvents() {
  pdfToolController?.abort();
  pdfToolController = undefined;
  acceptChunk = undefined;
  for (const unsubscribe of eventUnsubscribers.splice(0)) unsubscribe();
}

function abandonStream() {
  const attempt = pendingSend;
  resetStreamingState();
  if (attempt?.started && !attempt.completed) {
    void attempt.started.then(() => ChatService.CancelChatQuestion(attempt.requestID)).catch(console.error);
  }
}

watch(() => [props.bookPath, props.scopeType, props.readerRef, props.bookKey], () => {
  if (pendingSend) {
    if (pendingSend.scopeType === 'library') restoreFailedSend();
    abandonStream();
  }
}, { flush: 'sync' });

watch(() => [props.shelfId, shelfAllowed?.value, pdfToolsEnabled.value, pdfVisionEnabled.value, activeSessionId.value], () => {
  if (pendingSend?.shelf && (pendingSend.library !== props.shelfId || !shelfAllowed.value ||
    !pdfToolsEnabled.value || (pendingSend.vision && !pdfVisionEnabled.value) ||
    (streamSessionId.value && streamSessionId.value !== activeSessionId.value))) {
    if (pendingSend.inline) inlineError.value = '书库查阅权限或会话已变更，请核对后重试。';
    abandonStream();
  }
}, { flush: 'sync' });

onBeforeUnmount(abandonStream);


return {
  interrupted,
  inlineAnswer,
  inlineError,
  streamSessionId,
  streamAssistantIndex,
  retryableAnswer,
  streamInputEstimate,
  lastTiming,
  resetStreamingState,
  sendMessage,
  stopMessage,
  stopping,
  savingAnswer,
  onStreamChunk,
  onStreamDone,
  onStreamError,
};  


}
