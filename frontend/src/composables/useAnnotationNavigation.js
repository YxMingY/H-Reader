import { nextTick } from 'vue';

/**
 * useAnnotationNavigation - 大头针导航 Composable
 * 
 * 功能：
 * - 处理双击大头针时的导航逻辑
 * - 自动打开聊天面板并调整布局
 * - 切换到对应会话并滚动到目标消息
 * 
 * @param {Object} options - 配置选项
 * @param {Ref<boolean>} options.chatOpen - 聊天面板开关状态
 * @param {Ref} options.chatPanelRef - ChatPanel 组件引用
 * @param {Function} options.toggleChatPanel - 切换聊天面板的方法
 * @returns {Object} 导航方法
 */
export function useAnnotationNavigation({
  chatOpen,
  chatPanelRef,
  toggleChatPanel,
}) {
  const handleNavigateToMessage = async ({ sessionId, nodeId, messageIndex }) => {
    if (chatPanelRef.value?.canLeaveSession?.() === false) return;
    if (!chatOpen.value) {
      toggleChatPanel();
      await nextTick();
    }

    const panel = chatPanelRef.value;
    if (!panel?.loadSession || await panel.loadSession(sessionId) === false) return;
    await nextTick();
    if (panel !== chatPanelRef.value || panel.canLeaveSession?.() === false) return;

    // 分支切换后消息索引可能改变，只有旧批注按索引直接定位。
    if (nodeId) {
      await panel.scrollToNode(nodeId, messageIndex);
    } else {
      panel.scrollToMessage(messageIndex);
    }
  };

  return {
    handleNavigateToMessage,
  };
}
