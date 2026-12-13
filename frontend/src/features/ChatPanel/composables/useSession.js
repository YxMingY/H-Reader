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

import { ref, watch } from 'vue';
import { showNotice } from '../../../composables/useNotice.js';
import { ChatService } from '../../../../bindings/hreader/services/chat';
import { BUILTIN_AGENT, defaultAgentChoice } from './acpAgents.js';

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
  const selectedAgent = ref(defaultAgentChoice(props.acpSettings));
  const activeAgent = ref(null);
  watch(() => props.acpSettings, (settings) => {
    if (!activeSessionId.value) selectedAgent.value = defaultAgentChoice(settings);
  });
  
  /** 当前会话的消息列表：按时间顺序排列 */
  const messages = ref([]);
  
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
const refreshSessions = async () => {
  loadingSessions.value = true;
  errorMessage.value = '';
  try {
    sessions.value = normalizeSessions(await ChatService.ListSessions(props.scopeType, scopeBookPath.value));
    for (const item of sessions.value) {
      if (item.message_count > 0) newSessionIds.delete(item.session_id);
    }
    if (activeSessionId.value && !sessions.value.some((item) => item.session_id === activeSessionId.value)) {
      activeSessionId.value = '';
      messages.value = [];
    }
  } catch (err) {
    errorMessage.value = `加载会话失败：${err?.message || err}`;
  } finally {
    loadingSessions.value = false;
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
  next.unshift(summary);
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
const loadSession = async (sessionId, options = {}) => {
  if (!sessionId || !canLeaveSession()) return false;
  const preserveScroll = options.preserveScroll && sessionId === activeSessionId.value;
  if (!preserveScroll) loadingMessages.value = true;
  errorMessage.value = '';
  try {
    const detail = await ChatService.LoadSession(props.scopeType, scopeBookPath.value, sessionId);
    if (!canLeaveSession()) return false;
    activeSessionId.value = detail.summary.session_id;
    messages.value = detail.messages || [];
    activeAgent.value = detail.summary.agent || { ...BUILTIN_AGENT, pinned: messages.value.length > 0, restoreFailed: false };
    if (messages.value.length) newSessionIds.delete(sessionId);
    sessionContext.value = { sessionId: detail.summary.session_id, ...detail.context };
    if (!options.keepSelection) {
      upsertSessionSummary(detail.summary);
    }
    if (!preserveScroll) resetScrollState();
    return true;
  } catch (err) {
    errorMessage.value = `加载对话失败：${err?.message || err}`;
    return false;
  } finally {
    loadingMessages.value = false;
  }
};

/**
 * 创建新会话
 * 
 * @returns {Object|null} 创建的会话摘要，失败返回 null
 */
const createSession = async (agent = selectedAgent.value) => {
  errorMessage.value = '';
  try {
    const summary = await ChatService.CreateSessionWithAgent(props.scopeType, scopeBookPath.value, '', agent || BUILTIN_AGENT);
    newSessionIds.add(summary.session_id);
    activeAgent.value = summary.agent;
    upsertSessionSummary(summary);
    return summary;
  } catch (err) {
    errorMessage.value = `创建会话失败：${err?.message || err}`;
    return null;
  }
};

const canSelectAgent = () => {
  if (!activeSessionId.value) return true;
  return !loadingMessages.value && !activeAgent.value?.pinned &&
    messages.value.length === 0 && !sending?.value;
};

const selectSessionAgent = async (choice) => {
  if (!activeSessionId.value) {
    selectedAgent.value = choice;
    return true;
  }
  if (!canSelectAgent()) {
    errorMessage.value = '会话已经开始，无法更换 Agent。';
    return false;
  }
  errorMessage.value = '';
  try {
    const summary = await ChatService.SetSessionAgent(
      props.scopeType, scopeBookPath.value, activeSessionId.value, choice,
    );
    activeAgent.value = summary.agent;
    selectedAgent.value = choice;
    upsertSessionSummary(summary);
    return true;
  } catch (err) {
    errorMessage.value = `切换 Agent 失败：${err?.message || err}`;
    return false;
  }
};

const createSessionWithAgentAndEnter = async (agent) => {
  if (!canLeaveSession()) return false;
  selectedAgent.value = agent;
  const summary = await createSession(agent);
  if (!summary || !canLeaveSession()) return false;
  if (!await loadSession(summary.session_id)) return false;
  clearInput();
  await scrollToBottom();
  return true;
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
  if (newSessionIds.has(sessionId) && !messages.value.length) {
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
  messages.value = [];
  activeAgent.value = null;
  sessionContext.value = null;
  selectedAgent.value = defaultAgentChoice(props.acpSettings);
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
      messages.value = [];
      activeAgent.value = null;
      sessionContext.value = null;
      selectedAgent.value = defaultAgentChoice(props.acpSettings);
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
  activeAgent,
  selectedAgent,
  canSelectAgent,
  selectSessionAgent,
  createSessionWithAgentAndEnter,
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
  updateSessionTitle,
}



}