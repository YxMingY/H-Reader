<template>
  <div class="app-container">
    <ExportStatus />
    <PairDialog @auto-synced="syncFeedback = true" />
    <!-- 顶部栏：现代简洁风格 -->
    <header class="header" :class="{ 'mac-header': isMac, 'mac-fullscreen': isMacFullscreen, 'reader-header': view === 'reader' }">
      <div class="header-left">
        <button v-if="view === 'reader'" class="btn-icon" @click="goBack" title="返回书架">
          ←
        </button>
        <h2 class="app-title" :class="{ 'reader-book-title': view === 'reader' }">{{ view === 'library' ? 'H-Reader' : currentBookTitle }}</h2>
      </div>

      <div class="header-right">
        <!-- 全局设置按钮：在所有页面都显示 -->
        <div class="toolbar global-toolbar">
          <div class="settings-anchor">
            <SettingsButton
              :has-update="!!updates.state.result"
              :sync-feedback="syncFeedback"
              @feedback-end="syncFeedback = false"
              @click="toggleSettings"
            />
            <SettingsMenu :updates="updates" ref="settingsMenuRef" :current-pdf="currentBookPath"
              v-model:open="settingsOpen"
              :settings="apiSettings"
              :loading="settingsLoading"
              :saving="settingsSaving"
              :error="settingsError"
              :save-profile="saveApiProfile"
              :delete-profile="deleteApiProfile"
              :before-import="beforeImport"
              :before-update="beforeUpdate"
              :after-import="afterImport"
              @save-selections="saveApiSelections"
            />
          </div>
        </div>

        <!-- 书架页面的工具栏（保留原有功能） -->
        <div v-if="view === 'library'" class="toolbar library-toolbar">
          <!-- 这里可以添加书架特有的工具按钮 -->
        </div>

        <div v-if="view === 'reader'" class="toolbar reader-toolbar">
          <div class="reader-controls">
            <button @click="startAreaSelection" title="框选区域截图(Ctrl+Q)" class="nav-btn screenshot-btn" aria-label="框选区域截图">
              <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                <path d="M3 7V5a2 2 0 0 1 2-2h2"></path>
                <path d="M17 3h2a2 2 0 0 1 2 2v2"></path>
                <path d="M21 17v2a2 2 0 0 1-2 2h-2"></path>
                <path d="M7 21H5a2 2 0 0 1-2-2v-2"></path>
                <line x1="7" y1="12" x2="17" y2="12"></line>
              </svg>
            </button>

            <button @click="readerRef?.markerIndex?.toggle()" type="button" class="nav-btn screenshot-btn"
              title="标记索引（⌘ / Ctrl + K）" aria-label="标记索引" :aria-pressed="readerRef?.markerIndex?.opened">
              <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor"
                stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <path d="M5 3h14v18l-7-5-7 5z M9 7h6m-6 4h4"/>
              </svg>
            </button>

            <button @click="readerRef?.openPdfFind()" type="button" class="nav-btn screenshot-btn"
              title="搜索 PDF（⌘ / Ctrl + F）" aria-label="搜索 PDF">
              <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor"
                stroke-width="2" stroke-linecap="round" aria-hidden="true">
                <circle cx="10.5" cy="10.5" r="6.5" />
                <path d="m16 16 4 4" />
              </svg>
            </button>

            <button type="button" class="nav-btn btn-icon" :title="paperAction" :aria-label="paperAction" @click="togglePaper">
              <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" aria-hidden="true">
                <circle cx="12" cy="12" r="9" />
                <path d="M12 3a9 9 0 0 0 0 18Z" fill="currentColor" />
              </svg>
            </button>
            <div class="page-navigation">
              <button @click="goToPrevPage" title="上一页" class="nav-btn">←</button>
              <div class="page-display">
                <input
                  ref="pageInputRef"
                  class="page-input"
                  v-model.number="currentPage"
                  @keyup.enter="goToPageInput($event)"
                  @blur="goToPageInput"
                  :min="1"
                  :max="totalPages"
                  aria-label="页码"
                />
                <span class="page-delimiter">/</span>
                <span class="page-total">{{ totalPages }}</span>
              </div>
              <button @click="goToNextPage" title="下一页" class="nav-btn">→</button>
            </div>

            <div class="zoom-controls">
              <button @click="zoomOut" title="缩小" class="nav-btn btn-icon">
                <svg xmlns="http://www.w3.org/2000/svg" width="16" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                  <circle cx="11" cy="11" r="8"></circle>
                  <line x1="21" y1="21" x2="16.65" y2="16.65"></line>
                  <line x1="8" y1="11" x2="14" y2="11"></line>
                </svg>
              </button>
              <button @click="zoomIn" title="放大" class="nav-btn btn-icon">
                <svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                  <circle cx="11" cy="11" r="8"></circle>
                  <line x1="21" y1="21" x2="16.65" y2="16.65"></line>
                  <line x1="11" y1="8" x2="11" y2="14"></line>
                  <line x1="8" y1="11" x2="14" y2="11"></line>
                </svg>
              </button>
              <button @click="fitWidth" title="适应宽度" aria-label="适应宽度" class="nav-btn btn-icon">
                <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                  <path d="M2 4v16M22 4v16M5 12h14M9 8l-4 4 4 4M15 8l4 4-4 4"/>
                </svg>
              </button>
            </div>
          </div>
        </div>

        <button
          class="btn-icon btn-square ai-btn"
          :class="{ active: chatOpen }"
          @click="toggleChatPanel"
          title="AI 对话"
          aria-label="AI 对话"
        >
          AI
        </button>
      </div>
    </header>

    <div class="workspace-shell" :style="workspaceStyle" :class="{ 'chat-open': chatOpen }">
      <main class="main-content content-pane">
        <Bookshelf
          ref="bookshelfRef"
          :active="view === 'library'"
          v-show="view === 'library'" 
          :has-api-key="hasAnyApiKey"
          @select="openBook" 
          @settings-opened="toggleSettings"
        />

        <Reader
          v-if="view === 'reader'"
          ref="readerRef"
          :key="currentBookPath"
          :pdf-source="pdfSource"
          :index-width="chatOpen ? Math.min(440, Math.max(260, chatPanelWidth - 24)) : 380"
          :insert-selection-into-chat="insertSelectionIntoChat"
          :model-profiles="apiSettings.profiles"
          :save-inline-model="saveInlineModel"
          :inline-selection="apiSettings.selections.inline"
          :saving-api-settings="settingsSaving"
          :save-reasoning-level="saveReasoningLevel"
          :book-path="currentBookPath"
          @loaded="onPDFLoaded"
          @pagechange="currentPage = $event"
          @navigate-to-message="handleNavigateToMessage"
        ></Reader>
      </main>

      <div
        v-show="chatOpen"
        class="chat-resizer"
        @pointerdown="startChatResize"
        aria-hidden="true"
      ></div>

      <aside v-show="chatOpen" class="chat-pane">
        <ChatPanel
          ref="chatPanelRef"
          :scope-type="chatScopeType"
          :shelf-id="globalChats ? '' : bookshelfRef?.chatLibrary"
          :shelf-name="globalChats ? '全局会话' : bookshelfRef?.chatName"
          :chat-mode="globalChats ? 'local' : bookshelfRef?.chatMode"
          :global-chats="globalChats"
          @toggle-global="globalChats = !globalChats"
          :shelf-folder="bookshelfRef?.chatFolder"
          :open-shelf-source="openShelfSource"
          :book-path="currentBookPath"
          :book-title="currentBookTitle"
          :book-key="chatScopeKey"
          :reader-ref="readerRef"
          :current-page="chatCurrentPage"
          :api-settings="apiSettings"
          :saving-api-settings="settingsSaving"
          :save-sidebar-model="saveSidebarModel"
          :save-reasoning-level="saveReasoningLevel"
        />
      </aside>
    </div>

    <!-- 全局 Toast 确认框 -->
    <ToastConfirm ref="toastRef" />
    <ToastNotice />
    
    <!-- 全局图片预览 -->
    <ImagePreview ref="imagePreviewRef" />
  </div>
</template>

<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch, watchEffect } from 'vue';
import { Events, System, Window as WailsWindow } from '@wailsio/runtime';
import { isMacPlatform } from './composables/keyboardPlatform.js';

import Bookshelf from './features/Bookshelf/Bookshelf.vue';
import Reader from './features/Reader/Reader.vue';
import ChatPanel from './features/ChatPanel/ChatPanel.vue';
import { reloadPrompts } from './prompts.js';
import { initializePreferences, preferences } from './preferences.js';
import * as preferenceService from '../bindings/hreader/services/config/preferenceservice.js';
import { SyncDisplayVersion } from '../bindings/hreader/internal/app/networkservice.js';
import { createSyncRefresh } from './composables/syncRefresh.js';
import { pdfReadingMode, savedPdfReadingMode, pdfToolLimit, savedPdfToolLimit } from './composables/usePdfReadingMode.js';
import { sidebarSendShortcut } from './composables/useChatShortcut.js';
import SettingsButton from './features/DeviceConnection/SettingsButton.vue';
import PairDialog from './features/DeviceConnection/PairDialog.vue';
import ExportStatus from './features/DataManagement/ExportStatus.vue';
import { readingTheme } from './composables/useReadingTheme.js';
import './styles/index.css';
import { displayedPaper, paperAction, resetPaper, togglePaper } from './composables/usePdfAppearance.js';
import * as updateService from '../bindings/hreader/services/update/service.js';
import { createUpdates } from './composables/useAppUpdate.js';
import SettingsMenu from './features/SettingsMenu.vue';
import ToastConfirm from './components/ToastConfirm.vue';
import ToastNotice from './components/ToastNotice.vue';
import ImagePreview from './components/ImagePreview.vue';

const isMac = isMacPlatform();
const isMacFullscreen = ref(false);
let stopWatchingFullscreen;
let stopSyncChanges;


// 导入 composables
import {
  useChatPanel,
  useAnnotationNavigation,
  useAppSettings,
  useScreenshot,
} from './composables';
import { setToastInstance } from './composables/useToast';
import { setPreviewInstance } from './composables/useImagePreview';

import { ChatService } from '../bindings/hreader/services/chat';
import { BookService } from '../bindings/hreader/services/book';

// ========================================
// 状态定义
// ========================================

const view = ref('library');
// Menus and popups teleported to body also need the active palette.
watchEffect(() => {
  document.documentElement.dataset.pdfPaper = displayedPaper.value;
  document.documentElement.dataset.readingTheme = readingTheme.value;
});

watch(readingTheme, async () => {
  if (!System.IsWindows()) return;
  const style = getComputedStyle(document.documentElement);
  try {
    await Events.Emit('reader:window-theme', {
      dark: style.colorScheme === 'dark',
      background: style.getPropertyValue('--reader-surface').trim(),
      text: style.getPropertyValue('--reader-ink').trim(),
    });
  } catch (error) {
    console.warn('无法更新 Windows 标题栏', error);
  }
}, { immediate: true, flush: 'post' });

const syncFeedback = ref(false);
const currentBookTitle = ref('');
watch(view, resetPaper);

/**
 * currentBookPath - 当前打开的书籍文件路径
 * 
 * 用途：
 * 1. 传递给 Reader 组件，用于保存和恢复阅读进度
 *    - Reader 组件使用此路径计算 SHA1 哈希
 *    - 后端根据哈希值查找和保存阅读进度
 * 
 * 2. 传递给 ChatPanel 组件，作为聊天上下文
 *    - 用于区分不同书籍的聊天记录
 *    - 实现“针对这本书”的对话功能
 * 
 * 生命周期：
 * - openBook() 时设置为书籍路径
 * - goBack() 时清空为 ''
 */
const currentBookPath = ref('');
const pdfSource = ref(null);

const chatOpen = ref(false);
const chatPanelWidth = ref(0);
const hasCustomChatWidth = ref(false);

const currentPage = ref(1); // 在连续模式下，这个值主要用于显示“当前可视区域大致页码”，实际滚动由浏览器原生处理
const totalPages = ref(0);

const bookshelfRef = ref(null);
const readerRef = ref(null);
const chatPanelRef = ref(null);
const pageInputRef = ref(null);
const updates = createUpdates();
const toastRef = ref(null);
const settingsMenuRef = ref(null);
const imagePreviewRef = ref(null);

// ========================================
// Composables 初始化
// ========================================

/**
 * 应用设置管理
 */
const {
  apiSettings,
  settingsOpen,
  settingsLoading,
  settingsSaving,
  settingsError,
  loadApiSettings,
  toggleSettings: toggleAppSettings,
  saveApiProfile,
  deleteApiProfile,
  saveApiSelections,
  saveSidebarModel,
  saveInlineModel,
  saveReasoningLevel,
} = useAppSettings({ chatService: ChatService });

function toggleSettings() {
  if (settingsOpen.value) void settingsMenuRef.value?.close();
  else toggleAppSettings();
}

/**
 * 聊天面板管理
 */
const {
  isResizingChat,
  getViewportWidth,
  syncChatWidth,
  initChatWidth,
  toggleChatPanel,
  startChatResize,
  handleChatResizeMove,
  stopChatResize,
  cleanup: cleanupChatPanel,
} = useChatPanel({
  chatOpen,
  chatPanelWidth,
  hasCustomChatWidth,
  view,
  readerRef,
});

const insertSelectionIntoChat = async (content, options) => {
  if (!chatOpen.value) toggleChatPanel();
  await nextTick();
  if (!chatPanelRef.value) throw new Error('聊天面板尚未就绪，请重试。');
  return chatPanelRef.value.applyPdfSelection(content, options);
};

const addScreenshotToChat = async (imageDataUrl, onSaved, screenshotRegion) => {
  if (!chatPanelRef.value) throw new Error('聊天面板尚未就绪，请重试。');
  await chatPanelRef.value.addScreenshotToDraft(imageDataUrl, onSaved, screenshotRegion);
};

/**
 * 截图功能
 */
const {
  startAreaSelection,
} = useScreenshot({
  chatOpen,
  readerRef,
  addImageToChat: addScreenshotToChat,
  openChatWithImage: async (imageDataUrl, onSaved, screenshotRegion) => {
    if (!chatOpen.value) toggleChatPanel();
    await nextTick();
    await addScreenshotToChat(imageDataUrl, onSaved, screenshotRegion);
  },
  copyImage: async (imageDataUrl) => {
    if (System.IsMac()) {
      await BookService.CopyScreenshotPNG(imageDataUrl);
      return;
    }
    const png = await (await fetch(imageDataUrl)).blob();
    await navigator.clipboard.write([new ClipboardItem({ 'image/png': png })]);
  },
});

/**
 * 大头针导航
 */
const {
  handleNavigateToMessage,
} = useAnnotationNavigation({
  chatOpen,
  chatPanelRef,
  toggleChatPanel,
});

const workspaceStyle = computed(() => ({
  '--chat-panel-width': `${chatPanelWidth.value}px`,
}));

async function beforeUpdate() {
  if (chatPanelRef.value?.canLeaveSession?.() === false) throw new Error('请等待聊天完成后再更新。');
  if (readerRef.value) await readerRef.value.prepareImport();
}

async function beforeImport() {
  if (chatPanelRef.value?.canLeaveSession?.() === false) throw new Error('请等待聊天完成后再导入。');
  if (readerRef.value) await readerRef.value.prepareImport();
}

async function afterImport() {
  await initializePreferences(preferenceService);
  await reloadPrompts();
  pdfReadingMode.value = savedPdfReadingMode();
  pdfToolLimit.value = savedPdfToolLimit();
  sidebarSendShortcut.value = preferences.getItem('hreader.sidebarSendShortcut') || 'enter';
  await Promise.all([loadApiSettings(), readerRef.value?.refreshImported(), chatPanelRef.value?.refreshImported()]);
}


async function refreshSynchronizedData(records) {
  const openReader = readerRef.value;
  const scopeHash = view.value === 'reader' ? openReader?.readingBookHash() : '';
  const chatPrefix = scopeHash || view.value === 'library' ? 'chat:' + scopeHash + ':' : '';
  const chatKeys = records === null || (openReader && !scopeHash) ? null : chatPrefix
    ? records.filter(r => r.Entity === 'chat_sessions' && r.ID.startsWith(chatPrefix)).map(r => r.ID.slice(chatPrefix.length)) : [];
  const work = [openReader?.refreshSynchronized(records)];
  if (chatKeys === null || chatKeys.length) work.push(chatPanelRef.value?.refreshSynchronizedChats(chatKeys));
  if (!records || records.some(k => k.Entity === 'settings')) {
    work.push((async () => {
      await initializePreferences(preferenceService);
      await reloadPrompts();
      pdfReadingMode.value = savedPdfReadingMode();
      if (!await loadApiSettings()) throw new Error('读取 API 配置失败');
    })());
  }
  if (view.value === 'library' && (!records || records.some(k => k.Entity === 'books' || k.Entity === 'reading_progress'))) {
    const hashes = records && new Set(records
      .filter(k => k.Entity === 'books' || k.Entity === 'reading_progress')
      .map(k => k.ID));
    bookshelfRef.value?.refreshProgress(hashes);
  }
  const results = await Promise.allSettled(work);
  const failure = results.find(result => result.status === 'rejected');
  if (failure) throw failure.reason;
}

const hasAnyApiKey = computed(() => apiSettings.value.profiles.some(profile => profile.hasKey));

const chatScopeType = computed(() => (view.value === 'reader' ? 'book' : 'library'));
const globalChats = ref(false);
const chatScopeKey = computed(() => view.value === 'reader' ? currentBookPath.value :
  globalChats.value ? 'global' : [bookshelfRef.value?.chatLibrary, bookshelfRef.value?.chatMode].join(':'));

// 页码输入框可能还在编辑中，聊天只使用当前文档在 Reader 中的实际页码。
const chatCurrentPage = computed(() => {
  const reader = readerRef.value;
  if (chatScopeType.value !== 'book' || !currentBookPath.value ||
      reader?.$props.bookPath !== currentBookPath.value) return undefined;

  const page = reader.currentPage;
  return Number.isInteger(page) && page >= 1 && page <= totalPages.value ? page : undefined;
});

const syncRefresh = createSyncRefresh({
  readVersion: SyncDisplayVersion,
  async retryDeferred() {
    const results = await Promise.allSettled([
      readerRef.value?.retryDeferredSync(), chatPanelRef.value?.retryDeferredSync(),
    ]);
    const failure = results.find(result => result.status === 'rejected');
    if (failure) throw failure.reason;
  },
  refresh: refreshSynchronizedData,
  onError: error => console.warn('读取同步结果失败', error),
});
function resumeSyncRefresh() {
  if (document.visibilityState === 'visible') void syncRefresh.resume();
}

onMounted(() => {
  stopSyncChanges = Events.On('sync:committed', ({ data }) => {
    void syncRefresh.committed(data);
  });
  window.addEventListener('focus', resumeSyncRefresh);
  document.addEventListener('visibilitychange', resumeSyncRefresh);
  resumeSyncRefresh();
  void updates.start(updateService);
  void loadApiSettings();
  if (toastRef.value) setToastInstance(toastRef.value);
  if (imagePreviewRef.value) setPreviewInstance(imagePreviewRef.value);
  window.addEventListener('resize', syncChatWidth);
  if (isMac) {
    let stateChanged = false;
    const enter = Events.On('mac:WindowDidEnterFullScreen', () => {
      stateChanged = true;
      isMacFullscreen.value = true;
    });
    const exit = Events.On('mac:WindowDidExitFullScreen', () => {
      stateChanged = true;
      isMacFullscreen.value = false;
    });
    stopWatchingFullscreen = () => {
      stateChanged = true;
      enter();
      exit();
    };
    void WailsWindow.IsFullscreen().then(fullscreen => {
      if (!stateChanged) isMacFullscreen.value = fullscreen;
    }).catch(error => console.warn('读取全屏状态失败', error));
  }
});

// 键盘事件处理函数（需要在 onBeforeUnmount 中引用）
const handleKeyDown = (event) => {
  if (view.value === 'reader' && !settingsOpen.value &&
      (event.ctrlKey || event.metaKey) && !event.altKey && !event.shiftKey &&
      ['f', 'k'].includes(event.key.toLowerCase()) && !event.isComposing) {
    event.preventDefault();
    if (event.key.toLowerCase() === 'k') readerRef.value?.markerIndex?.toggle();
    else void readerRef.value?.openPdfFind();
    return;
  }
  if (event.key === 'Escape' && !event.isComposing && !settingsOpen.value && !event.defaultPrevented) {
    readerRef.value?.markerIndex?.close();
  }
  // macOS 上将 Command+Q 留给应用退出。
  if (event.ctrlKey && !event.metaKey && !event.altKey && !event.shiftKey && event.key.toLowerCase() === 'q') {
    // 只有在阅读器视图时才生效
    if (view.value === 'reader') {
      event.preventDefault();
      console.log('触发框选截图快捷键');
      startAreaSelection();
    }
  }
};

// 在组件挂载后添加键盘事件监听
nextTick(() => {
  document.addEventListener('keydown', handleKeyDown);
});

onBeforeUnmount(() => {
  stopWatchingFullscreen?.();
  stopSyncChanges?.();
  window.removeEventListener('focus', resumeSyncRefresh);
  document.removeEventListener('visibilitychange', resumeSyncRefresh);
  window.removeEventListener('resize', syncChatWidth);
  document.removeEventListener('keydown', handleKeyDown);
  cleanupChatPanel();
});

// ========================================
// 阅读器逻辑
// ========================================

/**
 * openBook - 打开书籍并进入阅读器页面
 * 
 * 执行流程：
 * 1. 设置当前书籍信息（标题、路径）
 * 2. 切换到阅读器视图（view = 'reader'）
 * 3. 重置页码为 1（Reader 组件会自动恢复保存的进度）
 * 4. 加载 PDF 文件数据
 * 5. 转换为 Blob URL 并传递给 Reader 组件
 * 6. Reader 组件接收后：
 *    - 加载 PDF 文档
 *    - 恢复阅读进度（如果有保存的进度）
 *    - 设置自动保存监听器
 * 
 * @param {Object} book - 书籍对象，包含 title 和 path 属性
 */
let bookRequest = 0;
let pendingSource;
async function openShelfSource(source) {
  const scope = chatScopeKey.value;
  const active = () => view.value === 'library' && scope === chatScopeKey.value &&
    (globalChats.value || bookshelfRef.value?.chatLibrary === source.shelfId);
  if (!active()) return alert('请切回引用所属的书库。');
  try {
    const book = await ChatService.ResolveShelfSource(source.shelfId, source.bookId);
    if (!active() || chatPanelRef.value?.canLeaveSession?.() === false) return;
    pendingSource = source;
    await openBook(book);
    return view.value === 'reader';
  } catch { alert('引用文件已移动、更新或不可用。'); }
}
const openBook = async (book) => {
  if (chatPanelRef.value?.canLeaveSession?.() === false) return;
  const request = ++bookRequest;
  // 步骤 1-2: 设置书籍信息和切换视图
  currentBookTitle.value = book.title;
  currentBookPath.value = book.path;
  view.value = 'reader';
  
  // 步骤 3: 重置页码（Reader 会自动恢复进度）
  currentPage.value = 1; // Reader 组件会自动恢复进度
  totalPages.value = 0;
  pdfSource.value = null;

  try {
    // 步骤 4: 加载 PDF 文件数据
    const data = await BookService.LoadPDF(book.path);
    if (request !== bookRequest) return;

    // Wails v3 byte[] -> Base64 转换
    const byteCharacters = atob(data);
    const byteNumbers = new Array(byteCharacters.length);
    for (let i = 0; i < byteCharacters.length; i++) {
      byteNumbers[i] = byteCharacters.charCodeAt(i);
    }
    const byteArray = new Uint8Array(byteNumbers);
    const blob = new Blob([byteArray], { type: 'application/pdf' });

    if (blob.size === 0) throw new Error('Empty PDF');

    pdfSource.value = URL.createObjectURL(blob);
  } catch (err) {
    if (request !== bookRequest) return;
    pendingSource = null;
    alert('无法打开文件：' + err.message);
    goBack();
  }
};

const goBack = async () => {
  if (chatPanelRef.value?.canLeaveSession?.() === false) return;
  if (readerRef.value && !await readerRef.value.flushNote()) return;
  if (chatPanelRef.value?.canLeaveSession?.() === false) return;
  try {
    await readerRef.value?.finishReading();
  } catch {
    alert('保存阅读进度失败，请重试。');
    return;
  }
  ++bookRequest;
  view.value = 'library';
  currentBookPath.value = '';  // 清空路径，触发 Reader 卸载
  pdfSource.value = null;
};

const onPDFLoaded = (pdf) => {
  const source = pendingSource;
  pendingSource = null;
  if (source) {
    if (source.documentId === pdf.fingerprints[0]) readerRef.value?.showPdfSource(source);
    else alert('文档已变更，无法定位原引用。');
  }
  totalPages.value = pdf.numPages;
};

const goToNextPage = () => {
  readerRef.value?.GoToNextPage();
};

const goToPrevPage = () => {
  readerRef.value?.GoToPrevPage();
};

const zoomIn = () => {
  readerRef.value?.ZoomIn();
};

const zoomOut = () => {
  readerRef.value?.ZoomOut();
};

const fitWidth = () => {
  readerRef.value?.FitWidth();
};

const goToPageInput = (event) => {
  let n = Number(currentPage.value);
  if (!Number.isFinite(n) || n <= 0) {
    currentPage.value = Math.min(Math.max(currentPage.value || 1, 1), totalPages.value || 1);
    return;
  }
  n = Math.min(Math.max(Math.floor(n), 1), totalPages.value || 1);
  currentPage.value = n;
  readerRef.value?.GoToPage(n);

  // 如果由回车触发，则取消焦点（隐藏输入框）
  if (event && event.type === 'keyup') {
    pageInputRef.value?.blur();
  }
};


</script>

<style>
/* --- 全局变量与重置 --- */
:root {
  --shadow-sm: 0 2px 8px rgba(0,0,0,0.05);
  --shadow-md: 0 4px 12px rgba(0,0,0,0.1);
}

body {
  margin: 0;
  font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, Helvetica, Arial, sans-serif;
  background: var(--bg-color);
  color: var(--text-primary);
  overflow: hidden; /* 防止整个页面滚动 */
}

/* ⭐ 关键：隐藏 PDF.js 创建的 hidden canvas 元素，防止影响布局 */
.hiddenCanvasElement {
  position: absolute !important;
  width: 0 !important;
  height: 0 !important;
  padding: 0 !important;
  margin: 0 !important;
  border: none !important;
  visibility: hidden !important;
  pointer-events: none !important;
  z-index: -9999 !important;
}

.app-container {
  display: flex;
  flex-direction: column;
  height: 100vh;
  width: 100%;
  position: relative; /* 确保定位上下文 */
  overflow: hidden; /* 防止内容溢出 */
}

/* --- 头部样式 --- */
.header {
  height: 60px;
  width: 100%;
  box-sizing: border-box;
  background: var(--reader-surface);
  border-bottom: 1px solid var(--border-color);
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 0 20px;
  box-shadow: 0 1px 4px rgb(30 45 60 / 4%);
  z-index: 10;
}

.header-left {
  display: flex;
  flex: 1;
  min-width: 0;
  align-items: center;
  gap: 15px;
  overflow: hidden; /* 关键：防止标题溢出 */
}

.mac-header {
  /* The native traffic lights sit over the webview's upper-left corner. */
  --mac-titlebar-inset: 88px;
  --mac-titlebar-height: 52px;
  --mac-toolbar-button-size: 28px;
  flex-shrink: 0;
  height: var(--mac-titlebar-height);
  padding-top: 3px;
  padding-left: var(--mac-titlebar-inset);
}

.mac-header :is(.btn-icon, .nav-btn, .screenshot-btn) {
  box-sizing: border-box;
  width: var(--mac-toolbar-button-size);
  height: var(--mac-toolbar-button-size);
}

.mac-header.mac-fullscreen {
  --mac-titlebar-inset: 20px;
  padding-top: 0;
}

@media (max-width: 720px) {
  .mac-header.reader-header {
    height: auto;
    flex-direction: column;
    align-items: stretch;
    padding: 0 12px 4px;
  }

  .mac-header.reader-header .header-left {
    box-sizing: border-box;
    flex: none;
    min-height: var(--mac-titlebar-height);
    padding-top: 2px;
    padding-left: calc(var(--mac-titlebar-inset) - 12px);
  }

  .mac-header.reader-header .header-right {
    width: 100%;
    flex-wrap: wrap;
    justify-content: flex-end;
    gap: 8px;
  }

  .mac-header.reader-header .global-toolbar {
    margin-left: 0;
  }

  .mac-header.reader-header .reader-toolbar {
    flex-shrink: 1;
    min-width: 0;
  }

  .mac-header.reader-header .reader-controls {
    flex-wrap: wrap;
  }
}

.btn-icon {
  background: transparent;
  border: 1px solid var(--border-color);
  color: var(--text-primary);
  width: 32px;
  height: 32px;
  border-radius: 6px;
  cursor: pointer;
  font-size: 18px;
  display: flex;
  align-items: center;
  justify-content: center;
  transition: all 0.2s;
  flex-shrink: 0; /* 防止按钮被压缩 */
}

.btn-icon:hover {
  background: var(--reader-group);
  border-color: var(--border-color);
}

.header .btn-icon:not(.ai-btn) {
  border-color: transparent;
  border-radius: 8px;
}

.header .btn-icon:not(.ai-btn):hover {
  background: var(--reader-tint);
  color: var(--reader-accent);
}

.btn-square {
  padding: 0;
}

.app-title.reader-book-title {
  font-size: 18px;
  -webkit-user-select: text;
  user-select: text;
}

.app-title {
  font-family: var(--title-font);
  font-size: 20px;
  font-weight: 600;
  margin: 0;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis; /* 关键：长文件名显示省略号 */
  color: var(--text-primary);
}

/* --- 工具栏样式 --- */
.toolbar {
  display: flex;
  align-items: center;
  gap: 20px;
  margin-left: 16px;
  flex-shrink: 0;
}

.header-right {
  display: flex;
  align-items: center;
  gap: 12px;
  margin-left: auto;
  min-width: 0;
}

.library-toolbar {
  margin-left: auto;
}

/* 全局工具栏：在所有页面显示 */
.global-toolbar {
  margin-left: auto;
}

.reader-toolbar {
  margin-left: 0;
}

.settings-anchor {
  position: relative;
}

.ai-btn {
  background: var(--reader-accent);
  border-color: rgba(0, 0, 0, 0.08);
  color: var(--on-accent);
  font-size: 13px;
  font-weight: 700;
  letter-spacing: 0.04em;
}

.ai-btn:hover,
.ai-btn.active {
  background: var(--reader-active);
  border-color: rgba(0, 0, 0, 0.08);
}

.page-navigation {
  display: flex;
  align-items: center;
  background: var(--reader-group);
  border-radius: 8px;
  padding: 2px 8px; /* 紧凑一点 */
  gap: 8px;
}

.reader-controls {
  display: flex;
  align-items: center;
  gap: 8px;
}

.nav-btn.screenshot-btn {
  display: grid;
  place-items: center;
  width: 32px;
  height: 32px;
  padding: 0;
  border-radius: 8px;
}

.screenshot-btn svg {
  display: block;
  width: 16px;
  height: 16px;
}

.zoom-controls {
  display: flex;
  align-items: center;
  background: var(--reader-group);
  border-radius: 8px;
  padding: 2px 6px;
  gap: 6px;
}

.nav-btn {
  border: none;
  background: transparent;
  width: 28px;
  height: 28px;
  border-radius: 4px;
  cursor: pointer;
  font-weight: bold;
  color: var(--text-primary);
  font-size: 14px;
}

.nav-btn:hover {
  background: var(--reader-tint);
  color: var(--reader-accent);
}

.toolbar { --toolbar-font-size: 13px; }

.page-display {
  display: flex;
  align-items: center;
  gap: 0; /* 不要额外间距，由分隔符内部 margin 控制 */
}

.page-total {
  width: 28px; /* 与 page-input 宽度相同 */
  height: 28px;
  margin: 0 4px; /* 分隔符左右间距 */
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: var(--toolbar-font-size);
  color: var(--text-primary);
  font-variant-numeric: tabular-nums;
  border-radius: 4px;
  background: transparent;
  border: 1px solid transparent;
}

.page-input {
  width: 28px; /* 固定宽度 */
  height: 28px;
  margin: 0 4px; /* 与 page-total 间距 */
  text-align: center;
  border-radius: 4px;
  border: 1px solid transparent;
  background: transparent;
  padding: 0 6px;
  transition: background-color 0.12s ease, box-shadow 0.12s ease, border-color 0.12s ease;
  font-size: var(--toolbar-font-size);
  color: var(--text-primary);
}

.page-input:focus {
  border-color: var(--border-color);
  background: var(--surface);
  box-shadow: 0 0 0 3px var(--reader-tint);
  outline: none;
}

/* 悬停时也显示输入框的边框和背景，但不改变宽度 */
.page-navigation:hover .page-input {
  border-color: var(--border-color);
  background: var(--surface);
  box-shadow: 0 0 0 3px var(--reader-tint);
}

/* 分隔符：确保左右间距完全对称 */
.page-delimiter {
  display: inline-block;
  margin: 0; /* 紧凑但对称 */
  color: var(--text-secondary);
  font-size: var(--toolbar-font-size);
  line-height: 1;
  width: auto;
}

.page-info {
  font-size: 14px;
  color: var(--text-secondary);
  font-variant-numeric: tabular-nums; /* 数字等宽，防止跳动 */
}

/* --- 主内容区 --- */
.main-content {
  flex: 1;
  min-height: 0;
  position: relative;
}

.workspace-shell {
  flex: 1;
  min-height: 0;
  display: flex;
  align-items: stretch;
  overflow: hidden;
  --chat-panel-width: 420px;
}

.content-pane {
  flex: 1 1 auto;
  min-width: 0;
}

.chat-pane {
  flex: 0 0 var(--chat-panel-width);
  width: var(--chat-panel-width);
  min-width: 280px;
  max-width: 800px;
  min-height: 0;
}

.chat-resizer {
  width: 8px;
  flex: 0 0 8px;
  cursor: col-resize;
  position: relative;
  z-index: 5;
  background: var(--reader-group);
}

.chat-resizer::before {
  content: '';
  position: absolute;
  top: 50%;
  left: 50%;
  width: 2px;
  height: 42px;
  transform: translate(-50%, -50%);
  border-radius: 999px;
  background: rgba(0, 0, 0, 0.12);
}

.chat-resizer:hover::before {
  background: var(--reader-accent);
}

</style>
