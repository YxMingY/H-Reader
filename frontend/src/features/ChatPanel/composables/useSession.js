/**
 * useSession - 会话管理 Composable
 * 
 * 职责：
 * - 管理会话列表（获取、刷新）
 * - 管理会话详情（加载消息、创建、删除）
 * - 维护活跃会话状态
 * - 处理会话切换和清理
 * 
 * @param {Object} props - 组件 props（scopeType, bookPath, bookKey）
 * @param {ComputedRef<string>} scopeBookPath - 作用域书籍路径
 * @param {Ref<string>} errorMessage - 错误消息引用
 * @param {Function} scrollToBottom - 滚动到底部函数
 * @param {Function} resetScrollState - 重置滚动状态函数
 * @param {Function} clearInput - 清空输入函数
 * @returns {Object} 会话管理相关的状态和方法
 */

import { ref } from 'vue';
import { showNotice } from '../../../composables/useNotice.js';
import { ChatService } from '../../../../bindings/hreader/services/chat';

export function useSession(props, scopeBookPath, errorMessage, scrollToBottom, resetScrollState, clearInput, sending) {
  // ========================================
  // 响应式状态
  // ========================================

  /** 会话列表：存储当前作用域下的所有会话摘要 */
  const sessions = ref([]);
  
  /** 当前活跃的会话 ID：空字符串表示在会话列表页 */
  const activeSessionId = ref('');
  const newSessionIds = new Set();
  const returningToSessions = ref(false);

  const canLeaveSession = () => {
    if (returningToSessions.value) return false;
    if (!sending?.value) return true;
    showNotice('正在生成回答，请稍后再离开');
    return false;
  };
  const sessionContext = ref(null);
  
  /** 当前会话的消息列表：按时间顺序排列 */
  const messages = ref([]);
  const treeMessages = ref([]);
  
  /** 加载会话列表的状态标志 */
  const loadingSessions = ref(false);
  
  /** 加载会话详情的状态标志 */
  const loadingMessages = ref(false);

/**
 * 规范化会话列表结果
 * 确保返回值始终是数组，避免 null/undefined 导致的错误
 * @param {*} result - 后端返回的会话列表
 * @returns {Array} 会话数组
 */
const normalizeSessions = (result) => (Array.isArray(result) ? result : []);
/**
 * ========================================
 * 6. 会话管理模块
 * ========================================
 * 
 * 这一组函数负责会话的 CRUD 操作，包括：
 * - refreshSessions: 拉取会话列表
 * - loadSession: 加载会话详情
 * - createSession: 创建新会话
 * - deleteSession: 删除会话
 * - upsertSessionSummary: 更新会话列表中的单个会话
 */

/**
 * 刷新会话列表
 * 
 * 流程：
 * 1. 调用后端 API 获取当前作用域的所有会话
 * 2. 如果有活跃会话，检查它是否仍在列表中
 * 3. 如果存在，重新加载该会话的消息
 * 4. 如果不存在，清空活跃会话状态
 * 
 * 用途：
 * - 组件初始化时
 * - 发送消息后同步最新状态
 */
let listVersion = 0;
const refreshSessions = async ({ background = false, onActiveDeleted } = {}) => {
  const request = ++listVersion;
  const scope = props.bookKey;
  const scopeType = props.scopeType;
  const path = scopeBookPath.value;
  const isCurrent = () => request === listVersion && scope === props.bookKey && scopeType === props.scopeType && path === scopeBookPath.value;
  loadingSessions.value = !background;
  errorMessage.value = '';
  try {
    const next = await ChatService.ListSessions(scopeType, path);
    if (!isCurrent()) return true;
    if (background && sending?.value) return false;
    sessions.value = normalizeSessions(next);
    for (const item of sessions.value) {
      if (item.message_count > 0) newSessionIds.delete(item.session_id);
    }
    if (activeSessionId.value && !sessions.value.some((item) => item.session_id === activeSessionId.value)) {
      onActiveDeleted?.();
      activeSessionId.value = '';
      treeMessages.value = [];
      messages.value = [];
    }
    return true;
  } catch (err) {
    if (!isCurrent()) return true;
    errorMessage.value = `加载会话失败：${err?.message || err}`;
    return false;
  } finally {
    if (request === listVersion) loadingSessions.value = false;
  }
};

/**
 * 插入或更新会话摘要到列表顶部
 * 
 * 策略：
 * - 先移除旧的相同 ID 的会话（避免重复）
 * - 将新的会话添加到列表开头（最新优先）
 * 
 * @param {Object} summary - 会话摘要对象
 */
const upsertSessionSummary = (summary) => {
  const next = sessions.value.filter((item) => item.session_id !== summary.session_id);
  const previous = sessions.value.find(item => item.session_id === summary.session_id);
  next.unshift(previous?.branchNumber ? { ...summary, branchNumber: previous.branchNumber } : summary);
  sessions.value = next;
};

/**
 * 加载指定会话的详细信息
 * 
 * 流程：
 * 1. 调用后端 API 获取会话详情（包括消息历史和 LLM 状态）
 * 2. 设置活跃会话 ID
 * 3. 填充消息列表
 * 4. 更新会话列表中的摘要（除非是保持选中状态）
 * 
 * @param {string} sessionId - 会话 ID
 * @param {Object} options - 可选参数
 * @param {boolean} options.keepSelection - 是否保持当前选中状态（不更新列表）
 * @param {boolean} options.preserveScroll - 是否保留当前会话的滚动状态
 */
let detailVersion = 0;
const loadSession = async (sessionId, options = {}) => {
  if (!sessionId || (!options.afterSend && !canLeaveSession())) return false;
  const request = ++detailVersion;
  const scope = props.bookKey;
  const scopeType = props.scopeType;
  const path = scopeBookPath.value;
  const isCurrent = () => request === detailVersion && scope === props.bookKey && scopeType === props.scopeType && path === scopeBookPath.value &&
    (!(options.background || options.afterSend) || activeSessionId.value === sessionId);
  const preserveScroll = options.preserveScroll && sessionId === activeSessionId.value;
  loadingMessages.value = !preserveScroll;
  errorMessage.value = '';
  try {
    const tipId = options.tipId || '';
    let detail = tipId
      ? await ChatService.LoadSessionPath(scopeType, path, sessionId, tipId)
      : await ChatService.LoadSession(scopeType, path, sessionId);
    if (!isCurrent() || (!options.afterSend && !canLeaveSession())) return false;
    if (options.resolveTip) {
      const all = detail.treeMessages || detail.messages || [];
      const selected = options.resolveTip(all);
      if (selected && selected !== detail.messages?.at(-1)?.nodeId &&
          (selected === '$root' || all.some(m => m.nodeId === selected && !m.deleted))) {
        detail = await ChatService.LoadSessionPath(scopeType, path, sessionId, selected);
        if (!isCurrent() || !canLeaveSession()) return false;
      }
    }
    activeSessionId.value = detail.summary.session_id;
    treeMessages.value = detail.treeMessages || detail.messages || [];
    // An inline answer changes the index, never the underlying reading path.
    if (!options.treeOnly) {
      messages.value = detail.messages || [];
      sessionContext.value = { sessionId: detail.summary.session_id, ...detail.context };
    }
    if (treeMessages.value.length) newSessionIds.delete(sessionId);
    if (!options.keepSelection) {
      upsertSessionSummary(detail.summary);
    }
    if (!preserveScroll) resetScrollState();
    return true;
  } catch (err) {
    if (isCurrent()) errorMessage.value = `加载对话失败：${err?.message || err}`;
    return false;
  } finally {
    if (request === detailVersion) loadingMessages.value = false;
  }
};

/**
 * 创建新会话
 * 
 * @returns {Object|null} 创建的会话摘要，失败返回 null
 */
const createSession = async () => {
  errorMessage.value = '';
  try {
    const scope = props.bookKey;
    const summary = await ChatService.CreateSession(props.scopeType, scopeBookPath.value, '');
    if (scope !== props.bookKey) return null;
    newSessionIds.add(summary.session_id);
    upsertSessionSummary(summary);
    return summary;
  } catch (err) {
    errorMessage.value = `创建会话失败：${err?.message || err}`;
    return null;
  }
};

/**
 * 创建新会话并立即进入
 * 
 * 流程：
 * 1. 调用 createSession 创建会话
 * 2. 切换到会话详情页
 * 3. 清空输入状态
 * 4. 滚动到底部
 */
const createSessionAndEnter = async () => {
  if (!canLeaveSession()) return;
  const summary = await createSession();
  if (!summary || !canLeaveSession()) return;
  if (!await loadSession(summary.session_id)) return;
  clearInput();
  await scrollToBottom();
};

/**
 * 返回会话列表页
 * 
 * 清理状态：
 * - 清除活跃会话 ID
 * - 清空消息列表
 * - 清空输入草稿和附件
 * - 清除错误消息
 */
const backToSessions = async () => {
  if (!canLeaveSession() || loadingMessages.value) return;
  const sessionId = activeSessionId.value;
  if (!props.shelfId?.includes('/') && newSessionIds.has(sessionId) && !messages.value.length) {
    returningToSessions.value = true;
    try {
      const removed = await ChatService.DeleteEmptySession(props.scopeType, scopeBookPath.value, sessionId);
      if (removed) sessions.value = sessions.value.filter(item => item.session_id !== sessionId);
    } catch (err) {
      errorMessage.value = `清理空会话失败：${err?.message || err}`;
      return;
    } finally {
      returningToSessions.value = false;
    }
  }
  newSessionIds.delete(sessionId);
  if (activeSessionId.value !== sessionId) return;
  activeSessionId.value = '';
  treeMessages.value = [];
  messages.value = [];
  clearInput();
  errorMessage.value = '';
};

/**
 * 删除指定会话
 * 
 * 流程：
 * 1. 用户确认删除
 * 2. 调用后端 API 删除会话文件
 * 3. 从本地列表中移除
 * 4. 如果删除的是当前会话，切换到第一个会话或返回列表页
 * 
 * @param {string} sessionId - 要删除的会话 ID
 */
const deleteSession = async (sessionId) => {
  if (!canLeaveSession()) return;
  errorMessage.value = '';
  try {
    await ChatService.DeleteSession(props.scopeType, scopeBookPath.value, sessionId);
    newSessionIds.delete(sessionId);
    sessions.value = sessions.value.filter((item) => item.session_id !== sessionId);
    if (activeSessionId.value === sessionId) {
      activeSessionId.value = '';
      treeMessages.value = [];
      messages.value = [];
      if (sessions.value.length > 0) {
        await loadSession(sessions.value[0].session_id, { keepSelection: true });
        await scrollToBottom();
      }
    }
  } catch (err) {
    errorMessage.value = `删除会话失败：${err?.message || err}`;
  }
};

/**
 * 更新会话标题
 * 
 * 流程：
 * 1. 调用后端 API 更新标题
 * 2. 更新本地列表中的会话摘要
 * 3. 如果当前正在查看该会话，也更新其摘要
 * 
 * @param {string} sessionId - 会话 ID
 * @param {string} newTitle - 新的会话标题
 */
const updateSessionTitle = async (sessionId, newTitle) => {
  errorMessage.value = '';
  try {
    await ChatService.UpdateSessionTitle(props.scopeType, scopeBookPath.value, sessionId, newTitle);
    
    // 更新本地列表
    const index = sessions.value.findIndex(item => item.session_id === sessionId);
    if (index !== -1) {
      sessions.value[index].title = newTitle;
    }
  } catch (err) {
    errorMessage.value = `更新标题失败：${err?.message || err}`;
  }
};

return {
  canLeaveSession,
  sessions,
  activeSessionId,
  sessionContext,
  messages,
  treeMessages,
  loadingSessions,
  loadingMessages,
  refreshSessions,
  loadSession,
  createSession,
  createSessionAndEnter,
  backToSessions,
  returningToSessions,
  deleteSession,
  updateSessionTitle,
}



}