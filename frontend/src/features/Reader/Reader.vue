<script setup>
/**
 * Reader.vue - PDF 阅读器主组件
 * 
 * 该组件负责管理整个 PDF 阅读体验，包括：
 * - PDF 文档加载和解析
 * - 页面渲染和管理
 * - 缩放控制
 * - 滚动和页面导航
 * - 截图功能
 */
import MarkerIndex from './components/MarkerIndex.vue';
import { fittedWidth, restoredWidth } from './composables/readingViewport.js';
import { computed, ref, nextTick, onMounted, onBeforeUnmount, watch, markRaw } from 'vue';
import { showNotice } from '../../composables/useNotice';
import { DictionaryService } from '../../../bindings/hreader/services/dictionary';

// 导入各个功能模块的 composables
import { 
  usePdfDocument,
  usePdfPages,
  useScaleAdjust,
  useScrollPage,
  useScreenshot,
  useReadingProgress,
  useAnnotations,
  useFormulaNavigation,
  findPageByPoint
} from './composables';

// 导入页面渲染组件
import { groupSelectionUnderlines, inlineSelectionRegions, readSelectionRegions } from './composables/pdfSelectionUnderlines.js';
import { usePdfEvidence } from './composables/usePdfEvidence';
import PdfPageShell from './components/PdfPageShell.vue';
import AnnotationPin from './components/AnnotationPin.vue';
import SelectionActionMenu from './components/SelectionActionMenu.vue';
import InlineAskPopup from './components/InlineAskPopup.vue';
import { useInlineAsk } from './composables/useInlineAsk';
import { usePdfFind } from './composables/usePdfFind';
import { usePdfLinks } from './composables/usePdfLinks';
import { usePdfMarkerAvoidance } from './composables/usePdfMarkerAvoidance.js';
import { useHighlights } from './composables/useHighlights';
import { useNotes } from './composables/useNotes';

// 定义组件属性
const props = defineProps({
  indexWidth: Number,
  insertSelectionIntoChat: { type: Function, required: true },
  inlineSelection: { type: Object, required: true },
  modelProfiles: Array,
  saveInlineModel: Function,
  savingApiSettings: Boolean,
  saveReasoningLevel: { type: Function, required: true },
  pdfSource: String,   // PDF 文件路径或 URL
  bookPath: String,    // 书籍文件路径（用于保存阅读进度）
});

// 定义组件事件
const emit = defineEmits(['loaded', 'pagechange', 'navigate-to-message']);

// DOM 元素引用
const readerContainer = ref(null); // 阅读器容器元素
const { markersAvoidPointer, onTextPointerDown } = usePdfMarkerAvoidance();
const pdfCanvas = ref(null); // PDF 画布容器元素(所有画布)

// PDF 文档管理 - 负责加载和解析 PDF 文件
const { pdfDoc, totalPages, LoadPdfDocument } = usePdfDocument();

// 页面管理与渲染 - 负责页面的创建、渲染和生命周期管理
const { 
  RegisterPageRefs,    // 注册页面 DOM 引用(所有页面)
  ClearPages,          // 清除所有页面
  InitPageGeometry,
  pageAspectRatios,
  paintedPages,
  SetupIntersectionObserver, // 设置交叉观察器用于懒加载
  RerenderVisiblePages,// 重新渲染可见页面
  pageCanvasRefs,      // 页面 Canvas 引用集合
  textDivsByPage,
  pageContainerRefs,   // 页面容器引用集合
  renderingPages,      // 正在渲染的页面集合
  currentPages,        // 当前可见页面集合
  pageWidth,           // 页面宽度（用于缩放）
  SetPageWidth,
 } = usePdfPages(pdfDoc, totalPages, readerContainer, pdfCanvas);

 // 缩放管理 - 处理页面缩放相关功能
 const { 
  autoFit, setManualWidth,
  FitWidth,    // 适应宽度
  HandleWheel, // 处理滚轮事件
  ZoomIn,      // 放大
  ZoomOut,     // 缩小
  HandleResize,// 处理窗口大小变化
} = useScaleAdjust(RerenderVisiblePages, readerContainer, pageWidth, SetPageWidth);

// 滚动管理 - 处理页面滚动和导航
const {
  currentPage,       // 当前页码
  GoToPage,          // 跳转到指定页
  GoToNextPage,      // 下一页
  GoToPrevPage,      // 上一页
  resetPageTracking,// 重置滚动位置记录
  getReadingPosition,
  restoreReadingPosition,
} = useScrollPage({ readerContainer, totalPages, pdfCanvas, pageContainerRefs, currentPages, emit });

const {
  open: pdfFindOpen, input: pdfFindInput, query: pdfFindQuery,
  searching: pdfFindSearching, failed: pdfFindFailed, count: pdfFindCount, highlight: pdfFindHighlight,
  show: openPdfFind, close: closePdfFind, step: stepPdfFind,
} = usePdfFind({ pdfDoc, currentPage, pageContainerRefs, textDivsByPage, GoToPage });

function handlePdfFindKey(event) {
  if (event.isComposing || event.keyCode === 229) return;
  if (event.key === 'Enter' && event.target === pdfFindInput.value) {
    event.preventDefault();
    stepPdfFind(event.shiftKey);
  } else if (event.key === 'Escape') {
    event.stopPropagation();
    closePdfFind();
  }
}

// 截图管理 - 提供页面截图功能
const { captureCurrentPage, startAreaSelection } = useScreenshot(currentPage, pageCanvasRefs);

// ========================================
// 书籍路径管理
// ========================================

/**
 * bookPathRef - 书籍路径的响应式引用
 * 
 * 用途：
 * - 跟踪当前打开的书籍文件路径
 * - 用于计算 SHA1 哈希并关联阅读进度和大头针
 * 
 * 注意：
 * - 从 props.bookPath 初始化
 * - 通过 watch 监听 props 变化并同步更新
 */
const bookPathRef = ref(props.bookPath || '');
const importRevision = ref(0);
const { notes, notesByPage, editing, saving, saveError, loadError, addNote, editNote, removeNote, flushNote, saveNoteCopy, detachInlineNoteLinks, refreshNotes } = useNotes(bookPathRef, importRevision);
const noteMenu = ref(null);
const deletingInlineIds = new Set();
const {
  hasPendingInlineWork,
  active: inlineAsk,
  recoveredDrafts, restoreDraft,
  markers: inlineMarkers,
  markersByPage: inlineMarkersByPage,
  toggleUnderline: toggleInlineUnderline,
  loadError: inlineLoadError,
  openNew: openInlineAsk,
  openScreenshot: openInlineScreenshot,
  openSaved: openSavedInlineAsk,
  close: closeInlineAsk,
  rollbackInline,
  send: sendInlineQuestion,
  stop: stopInlineQuestion,
  load: loadInlineConversation,
  refreshSynchronized: refreshSynchronizedInline,
  retryDeferredSync,
  remove: removeInlineConversation,
} = useInlineAsk(bookPathRef, () => pdfEvidence, importRevision);

async function saveInlineAnswerAsNote(text) {
  const conversation = inlineAsk.value;
  if (!conversation?.id || deletingInlineIds.has(conversation.id)) return;
  const { pageNum, x, y, quote, selection } = conversation.anchor;
  const selectionRegions = inlineSelectionRegions(selection);
  const opened = await addNote({ pageNum, x, y, selectionRegions }, quote, { text, inlineConversationId: conversation.id });
  if (opened && inlineAsk.value === conversation) closeInlineAsk();
}

function toggleInlineAsk(marker) {
  if (inlineAsk.value?.id === marker.id) {
    closeInlineAsk();
  } else {
    openSavedInlineAsk(marker);
  }
}

async function openNoteConversation(note) {
  if (!await flushNote()) return;
  const { inlineConversationId: id, pageNum, x, y } = note;
  openSavedInlineAsk({ id, pageNum, x, y });
}

function noteAnchor(point) {
  if (!bookPathRef.value || !point) return null;
  const page = findPageByPoint(point.x, point.y, pageCanvasRefs, totalPages.value);
  if (!page?.rect.width || !page.rect.height) return null;
  const { pageNum, rect } = page;
  return { pageNum, x: (point.x - rect.left) / rect.width, y: (point.y - rect.top) / rect.height };
}

function openNoteMenu(event, actions) {
  if (!hasJumped.value) dismissSelectionMenu();
  noteMenu.value = {
    position: { x: event.clientX, top: event.clientY, bottom: event.clientY },
    actions,
  };
}

function pinSavedMessage(anchor, bookPath, selectionRegions) {
  return ({ sessionId, nodeId, messageIndex, content }) => addAnnotation({
    pageNum: anchor.pageNum, x: anchor.x, y: anchor.y,
    sessionId, nodeId, messageIndex, messagePreview: content, bookPath, selectionRegions,
  });
}

function showScreenshotDestinations(screenshot, addToSidebar) {
  const onSaved = pinSavedMessage(screenshot.pinAnchor, bookPathRef.value);
  const screenshotRegion = { ...screenshot.region, documentId: pdfEvidence.documentId() };
  if (!hasJumped.value) dismissSelectionMenu();
  const closeAfter = (action) => async () => {
    await action();
    if (noteMenu.value === menu) noteMenu.value = null;
  };
  noteMenu.value = {
    position: screenshot.position,
    screenshotOutline: {
      left: `${screenshot.bounds.left}px`,
      top: `${screenshot.bounds.top}px`,
      width: `${screenshot.bounds.width}px`,
      height: `${screenshot.bounds.height}px`,
    },
    actions: [
      {
        id: 'screenshot-inline',
        label: '原地问',
        run: closeAfter(() => openInlineScreenshot(screenshot.pinAnchor, screenshot.dataUrl, screenshotRegion)),
      },
      {
        id: 'screenshot-sidebar',
        label: '右侧栏提问',
        run: closeAfter(() => addToSidebar(screenshot.dataUrl, onSaved, screenshotRegion)),
      },
    ],
  };
  const menu = noteMenu.value;
}

function pageActions(anchor, text, close, captureSelection, selectionRegions) {
  return [
    {
      id: 'add-note',
      icon: 'add-note',
      label: '笔记',
      run: async () => {
        await addNote({ ...anchor, selectionRegions }, text);
        close();
      },
    },
    {
      id: 'ask-in-place',
      icon: 'ask-in-place',
      label: '原地问',
      run: async () => {
        const path = bookPathRef.value;
        selectionActionPending.value = true;
        try {
          const selection = await captureSelection?.();
          if (bookPathRef.value !== path) return;
          openInlineAsk(anchor, text, selection || undefined);
          close();
        } finally {
          selectionActionPending.value = false;
        }
      },
    },
  ];
}

function handlePinContextMenu(event, annotation) {
  openNoteMenu(event, [{
    id: 'delete-pin',
    icon: 'trash',
    label: '删除大头针',
    run: async () => {
      const menu = noteMenu.value;
      await removeAnnotation(annotation.id);
      if (noteMenu.value === menu) noteMenu.value = null;
    },
  }]);
}

function handleNoteContextMenu(event, note) {
  openNoteMenu(event, [{
    id: 'delete-note',
    icon: 'trash',
    label: '删除笔记',
    run: async () => {
      await removeNote(note);
      noteMenu.value = null;
    },
  }]);
}

function handleInlineAskContextMenu(event, marker) {
  openNoteMenu(event, [{
    id: 'delete-inline-ask',
    icon: 'trash',
    label: '删除原地问',
    run: async () => {
      const { id } = marker;
      const menu = noteMenu.value;
      const path = bookPathRef.value;
      if (deletingInlineIds.has(id)) return;
      deletingInlineIds.add(id);
      try {
        if (!await flushNote()) throw new Error(saveError.value || '请先保存正在编辑的笔记');
        if (path !== bookPathRef.value) return;
        if (await removeInlineConversation(marker)) await detachInlineNoteLinks(id);
        if (noteMenu.value === menu) noteMenu.value = null;
      } finally {
        deletingInlineIds.delete(id);
      }
    },
  }]);
}

function closeNoteMenu(event) {
  if (!event.target.closest?.('.selection-action-menu')) noteMenu.value = null;
}

function updateNoteDraft(text) {
  if (editing.value) editing.value.text = text;
}

// ========================================
// 公式导航管理
// ========================================

const {
  selectedFormula,
  selectedText,
  selectionPoint,
  selectionTopLeft,
  selectedIsFormulaNumber,
  selectionActionPending,
  selectionInputActive,
  showFormulaPopup,
  popupPosition,
  hasJumped,
  setFormulaLinks,
  jumpToTarget,
  jumpTarget,
  setupSelectionListener,
  jumpToFormula,
  returnToPreviousPosition,
  dismissSelectionMenu,
  cleanup: cleanupFormulaNav,
} = useFormulaNavigation({ readerContainer, pageContainerRefs, textDivsByPage });
const pdfEvidence = usePdfEvidence({
  pdfDoc, bookPath: bookPathRef, pageCanvasRefs, GoToPage, getReadingPosition, restoreReadingPosition,
});
const { highlight: pdfSourceHighlight, origin: pdfSourceOrigin } = pdfEvidence;

const { linkRectsByPage, preview: pdfLinkPreview, hideLinkPreview,
  onLinkPointerMove, onLinkPointerDown, followPdfLink, onLinkFocus, activateLink } = usePdfLinks({
  pdfDoc, textDivsByPage, pageContainerRefs, jumpTarget, jumpToTarget, setFormulaLinks,
});
const dictionaryEntry = ref(null);
watch([selectedText, showFormulaPopup, selectedIsFormulaNumber], async ([text, open, isNumber], _, onCleanup) => {
  dictionaryEntry.value = null;
  if (!open || isNumber || !text) return;

  let stale = false;
  onCleanup(() => { stale = true; });
  try {
    const entry = await DictionaryService.Lookup(text);
    if (!stale) dictionaryEntry.value = entry;
  } catch (error) {
    if (!stale) console.warn('离线查词失败', error);
  }
});

const { highlights, highlightsByPage, highlightLoadError, addHighlight, removeHighlight, refreshHighlights } =
  useHighlights(bookPathRef, readerContainer, importRevision);

const selectionActions = computed(() => {
  const text = selectedText.value;
  const selectionRegions = text ? readSelectionRegions(window.getSelection(), pageCanvasRefs) : [];
  const anchor = noteAnchor(selectionPoint.value) ?? noteAnchor({
    x: popupPosition.value.x,
    y: (popupPosition.value.top + popupPosition.value.bottom) / 2,
  });
  const captureSelection = async () => await pdfEvidence.captureLocation(text) ||
    await pdfEvidence.captureLocation(text, selectionTopLeft.value);
  const availablePageActions = anchor ? pageActions(anchor, text, dismissSelectionMenu, captureSelection, selectionRegions) : [];
  if (bookPathRef.value && text) {
    availablePageActions.unshift({
      id: 'highlight',
      icon: 'highlight',
      label: '高亮',
      run: async () => {
        selectionActionPending.value = true;
        try {
          if (await addHighlight()) {
            dismissSelectionMenu();
            showNotice('右键点击高亮即可删除', { once: 'highlight-delete' });
          }
        } finally {
          selectionActionPending.value = false;
        }
      },
    });
  }
  if (selectedFormula.value) {
    return [{ id: 'jump', label: '跳转公式', run: jumpToFormula }, ...availablePageActions];
  }
  if (selectedIsFormulaNumber.value) return availablePageActions;

  const useSelection = async (content, options) => {
    selectionActionPending.value = true;
    try {
      const pdfAnchor = await captureSelection();
      await props.insertSelectionIntoChat(pdfAnchor || !options?.sendImmediately ? content : `${content}：\n${text}`, { ...options, pdfAnchor });
      showFormulaPopup.value = false;
    } finally {
      selectionActionPending.value = false;
    }
  };
  const pinAnchor = noteAnchor(selectionTopLeft.value);
  const bookPath = bookPathRef.value;
  const sendSelection = (content) => useSelection(content, {
    sendImmediately: true,
    onSaved: pinAnchor ? pinSavedMessage(pinAnchor, bookPath, selectionRegions) : undefined,
  });
  return [
    ...availablePageActions,
    { id: 'chat', secondary: true, label: '插入聊天', run: () => useSelection(text) },
    {
      id: 'ask',
      secondary: true,
      label: '提问',
      inputPlaceholder: '输入你的问题',
      run: (question) => sendSelection(question),
    },
    {
      id: 'explain',
      secondary: true,
      label: '解释',
      run: async () => {
        const word = text.replace(/^[\s\p{P}]+|[\s\p{P}]+$/gu, '');
        const isWord = /^[a-z]+(?:['’‘‐‑-][a-z]+)*$/i.test(word) ||
          Boolean(dictionaryEntry.value) ||
          (/[\r\n\u2028]/.test(word) && Boolean(await DictionaryService.Lookup(text).catch(() => null)));
        const prompt = isWord ? '解释这个词' : '解释以下内容';
        await sendSelection(prompt);
      },
    },
  ];
});

// ========================================
// 大头针标注管理
// ========================================
// 
// 实现思路：
// 1. 使用 PDF 内容哈希（SHA1）作为唯一标识，与阅读进度一致
// 2. 坐标归一化存储（0-1 范围），适配不同缩放比例
// 3. 支持双击导航到对应的 AI 对话
// 4. 选择模式：用户点击“标记位置”后，再点击 PDF 创建大头针

/**
 * 解构大头针管理的方法
 * 
 * loadAnnotations: 加载当前 PDF 的所有大头针
 * addAnnotation: 添加大头针
 * removeAnnotation: 删除大头针
 * startSelectionMode: 开始选择模式（等待用户点击 PDF）
 * cancelSelectionMode: 取消选择模式
 * handlePageClick: 处理 PDF 页面点击（在选择模式下创建大头针）
 * handlePinDoubleClick: 处理大头针双击事件
 */
const {
  annotations,
  isSelectingMode,
  loadAnnotations,
  addAnnotation,
  removeAnnotation,
  startSelectionMode,
  cancelSelectionMode,
  handlePageClick,
  handlePinClick,
  handlePinDoubleClick,
} = useAnnotations(bookPathRef, (data) => {
  // 当用户双击大头针时，通知父组件进行导航
  emit('navigate-to-message', data);
});

// ========================================
// 阅读进度管理
// ========================================

/**
 * 解构阅读进度管理的方法
 * 
 * restoreProgress: 恢复上次阅读位置（在 PDF 加载前调用）
 * markPdfLoaded: 标记 PDF 已加载完成（在 PDF 加载后调用）
 * setupAutoSave: 设置自动保存监听器（在 PDF 加载后调用）
 * 
 * 参数说明：
 * - bookPathRef: 书籍路径的响应式引用
 * - currentPage: 当前页码的响应式引用
 * - { value: null }: readerRef 占位符（本组件不需要直接调用 GoToPage）
 */
const {
  restoreProgress,
  markPdfLoaded,
  setupAutoSave,
  readingBookHash,
  finishReading,
  refreshSynchronizedProgress,
  scheduleViewport, getSavedViewport,
} = useReadingProgress(bookPathRef, currentPage, { value: null }, captureViewport);

function captureViewport(page) {
  const reader = readerContainer.value;
  const rect = pageContainerRefs[page]?.getBoundingClientRect();
  if (!reader || !rect?.width || !rect.height) return;
  const box = reader.getBoundingClientRect();
  return {
    fit: autoFit.value, width: pageWidth.value,
    ratio: autoFit.value ? 1 : pageWidth.value / fittedWidth(reader.clientWidth),
    x: (box.left + reader.clientLeft - rect.left) / rect.width,
    y: (box.top + reader.clientTop - rect.top) / rect.height,
  };
}
watch([pageWidth, autoFit, currentPage], scheduleViewport, { flush: 'post' });

/**
 * loadPdf - 加载 PDF 文档并恢复阅读进度
 * 
 * 执行流程：
 * 1. 清除之前的页面数据（ClearPages）
 * 2. 加载新的 PDF 文档（LoadPdfDocument）
 * 3. 等待 Vue 更新 DOM（nextTick）
 * 4. 重置滚动位置记录（resetPageTracking）
 * 5. 自适应宽度（FitWidth）
 * 6. 初始化所有页面容器高度（InitPageGeometry）
 *    - 按各页的实际宽高比确定占位，绘制时保持布局稳定
 * 7. 设置交叉观察器（SetupIntersectionObserver）
 *    - 用于懒加载，只渲染可见区域的页面
 * 8. 标记 PDF 已加载完成（markPdfLoaded）
 *    - 允许后续的翻页操作
 * 9. 恢复阅读进度（restoreProgress + GoToPage）
 *    - 如果有保存的进度且页码 > 1，跳转到该页
 *    - 等待 nextTick 确保 DOM 完全渲染后再翻页
 * 10. 设置自动保存（setupAutoSave）
 *     - 监听页码变化，自动保存阅读进度
 * 11. 触发加载完成事件（emit 'loaded'）
 * 
 * @param {string} source - PDF 文件路径或 URL
 */
const loadPdf = async (source) => {
  try {
    // 步骤 1-2: 清除旧数据并加载新 PDF
    cleanupFormulaNav();
    await ClearPages();
    await LoadPdfDocument(source);
    await nextTick();
    
    // 步骤 3-7: 初始化和布局
    resetPageTracking();
    FitWidth();
    if (!await InitPageGeometry()) return;
    SetupIntersectionObserver();
    
    // 步骤 8: 标记 PDF 已加载完成
    markPdfLoaded();
    
    // 步骤 8.5: 加载大头针数据
    if (bookPathRef.value) {
      await loadAnnotations();
    }
    
    // 步骤 8.6: 设置选择监听
    setupSelectionListener();
    
    // 步骤 9: 恢复阅读进度（如果有保存的进度）
    if (bookPathRef.value) {
      const savedPage = await restoreProgress();
      const view = getSavedViewport();
      if (view && [view.width, view.x, view.y].every(Number.isFinite) && pageContainerRefs[savedPage]) {
        if (!view.fit) setManualWidth(restoredWidth(view, readerContainer.value.clientWidth));
        await nextTick();
        const reader = readerContainer.value;
        const now = captureViewport(savedPage);
        const rect = pageContainerRefs[savedPage].getBoundingClientRect();
        if (now) restoreReadingPosition({
          page: savedPage,
          top: reader.scrollTop + (view.y - now.y) * rect.height,
          left: view.fit ? reader.scrollLeft : reader.scrollLeft + (view.x - now.x) * rect.width,
        });
      } else if (savedPage > 1) {
        // 等待下一帧再翻页，确保 DOM 完全渲染
        await nextTick();
        GoToPage(savedPage);
      }
    }
    
    // 步骤 10: 设置自动保存
    setupAutoSave();
    
    // 步骤 11: 触发加载完成事件
    emit('loaded', pdfDoc.value);
  } catch (err) {
    console.error('PDF 加载失败:', err);
  }
};

// 监听 pdfSource 属性变化，自动重新加载 PDF
watch(() => props.pdfSource, async (newSource) => {
  if (newSource) {
    await loadPdf(newSource);
  }
});

// ========================================
// 监听 bookPath 变化
// ========================================
// 
// 用途：
// - 当父组件（App.vue）切换书籍时，更新 bookPathRef
// - 确保阅读进度管理与当前书籍保持同步
// 
// 场景：
// - 用户在书架点击另一本书
// - App.vue 更新 currentBookPath
// - Reader 组件接收到新的 bookPath prop
// - 触发此 watch，更新 bookPathRef
watch(() => props.bookPath, (newBookPath) => {
  noteMenu.value = null;
  bookPathRef.value = newBookPath || '';
});

// 组件挂载时加载 PDF
function handleReaderEscape(event) {
  if (event.key !== 'Escape' || event.isComposing) return;
  pdfEvidence.clearSourceHighlight();
  if (hasJumped.value && !noteMenu.value) {
    dismissSelectionMenu();
  }
}

onMounted(() => {
  document.addEventListener('pointerdown', closeNoteMenu, true);
  document.addEventListener('keydown', handleReaderEscape);
  if (props.pdfSource) {
    void DictionaryService.Prepare().catch(error => console.warn('离线词库加载失败', error));
    loadPdf(props.pdfSource);
  }
});

// ⭐ 关键：组件卸载时清理 PDF.js 创建的 hidden canvas
onBeforeUnmount(() => {
  // 清理公式导航监听
  document.removeEventListener('pointerdown', closeNoteMenu, true);
  document.removeEventListener('keydown', handleReaderEscape);
  cleanupFormulaNav();
  
  // 清理 PDF.js 创建的隐藏 canvas 元素
  const hiddenCanvases = document.querySelectorAll('.hiddenCanvasElement');
  hiddenCanvases.forEach(canvas => {
    canvas.remove();
  });
  console.log(`清理了 ${hiddenCanvases.length} 个隐藏的 canvas 元素`);
});

// ========================================
// 大头针辅助函数
// ========================================

/**
 * 处理阅读器点击（在选择模式下）
 */
const handleReaderClick = async (event) => {
  if (!isSelectingMode.value) {
    if (followPdfLink(event)) event.preventDefault();
    return;
  }
  
  // 如果点击的是大头针或其他 UI 元素，不处理
  if (event.target.closest('.annotation-pin, .pdf-note-marker, .selection-mode-hint')) {
    return;
  }
  
  // 使用工具函数查找点击位置所在的页面
  const pageInfo = findPageByPoint(
    event.clientX,
    event.clientY,
    pageCanvasRefs,
    totalPages.value
  );
  
  if (!pageInfo) {
    console.log('点击不在任何页面上，取消选择');
    cancelSelectionMode();
    return;
  }
  
  const { pageNum, canvas, rect } = pageInfo;
  
  // 计算点击位置相对于 canvas 的坐标
  const clickX = event.clientX - rect.left;
  const clickY = event.clientY - rect.top;
  
  console.log('创建大头针:', {
    pageNum,
    clickX,
    clickY,
    canvasWidth: rect.width,
    canvasHeight: rect.height
  });
  
  // 调用 handlePageClick 创建大头针
  await handlePageClick(pageNum, clickX, clickY, rect.width, rect.height);
};

/**
 * 处理右键菜单（在选择模式下取消）
 */
const handleReaderContextMenu = (event) => {
  if (isSelectingMode.value) {
    event.preventDefault();
    cancelSelectionMode();
    return;
  }

  const anchor = noteAnchor({ x: event.clientX, y: event.clientY });
  if (!anchor) return;
  event.preventDefault();
  const actions = pageActions(anchor, '', () => { noteMenu.value = null; });
  const point = { x: event.clientX, y: event.clientY };
  actions.unshift({
    id: 'pdf-sidebar-ask',
    icon: 'sidebar-chat',
    label: '在侧栏提问',
    run: async () => {
      const pdfAnchor = await pdfEvidence.captureLocation('', point);
      noteMenu.value = null;
      if (pdfAnchor) await props.insertSelectionIntoChat('', { pdfAnchor });
    },
  });
  const highlight = paintedPages.value.has(anchor.pageNum) &&
    highlightsByPage.value.get(anchor.pageNum)?.slice().reverse().find(rect =>
      anchor.x >= rect.x && anchor.x <= rect.x + rect.width &&
      anchor.y >= rect.y && anchor.y <= rect.y + rect.height);
  if (highlight) {
    actions.unshift({
      id: 'remove-highlight',
      icon: 'erase-highlight',
      label: '移除高亮',
      run: async () => {
        const menu = noteMenu.value;
        if (await removeHighlight(highlight.id) && noteMenu.value === menu) noteMenu.value = null;
      },
    });
  }
  openNoteMenu(event, actions);
};

/**
 * 获取指定页码的大头针列表
 */
const getPageAnnotations = (pageNum) => {
  const pins = annotations.value.filter(a => a.pageNum === pageNum);
  if (pins.length > 0) {
    console.log(`第 ${pageNum} 页有 ${pins.length} 个大头针:`, pins);
  }
  return pins;
};

const selectionUnderlines = computed(() => groupSelectionUnderlines({
  inline: inlineMarkers.value,
  note: notes.value,
  pin: annotations.value,
}));

const markerIndex = ref(null);
const flash = ref(null);
let flashTimer;
onBeforeUnmount(() => clearTimeout(flashTimer));

function jumpToMarker(point, panel) {
  const page = pageContainerRefs[point.pageNum];
  const reader = readerContainer.value;
  if (!page || !reader) return;
  const bounds = reader.getBoundingClientRect();
  const box = page.getBoundingClientRect();
  const x = point.x + (point.width || 0) / 2;
  const y = point.y + (point.height || 0) / 2;
  restoreReadingPosition({
    page: point.pageNum,
    top: reader.scrollTop + box.top + box.height * y - bounds.top - reader.clientHeight / 2,
    left: reader.scrollLeft + box.left + box.width * x - bounds.left - reader.clientWidth / 2,
  });
  const target = page.getBoundingClientRect();
  if (target.left + (point.x + (point.width || 0)) * target.width + 16 > panel.left &&
      target.top + y * target.height + 16 > panel.top &&
      target.top + y * target.height - 16 < panel.bottom) markerIndex.value.close();
  clearTimeout(flashTimer);
  flash.value = { page: markRaw(page), style: {
    left: x * 100 + '%', top: y * 100 + '%',
    width: (point.width || 0) * 100 + '%', height: (point.height || 0) * 100 + '%',
  } };
  flashTimer = setTimeout(() => { flash.value = null; }, 1400);
}

// 暴露给父组件的方法和属性
defineExpose({
  markerIndex,
  async prepareImport() {
    if (hasPendingInlineWork()) throw new Error('请先处理原地问中的回答或草稿。');
    if (!await flushNote()) throw new Error('笔记尚未保存，请先保存笔记。');
  },
  async refreshImported() {
    await refreshSynchronizedProgress(true);
    importRevision.value++;
    await loadAnnotations();
  },
  readingBookHash,
  finishReading,
  retryDeferredSync,
  async refreshSynchronized(records) {
    const hash = readingBookHash();
    if (!hash) records = null;
    const bookRecords = records?.filter(k => hash && k.ID.startsWith(hash + ':'));
    const includes = entity => !records || bookRecords.some(k => k.Entity === entity);
    const work = [];
    if (hash && (!records || records.some(k => k.Entity === 'reading_progress' && k.ID === hash))) {
      work.push(refreshSynchronizedProgress());
    }
    if (includes('notes')) work.push(refreshNotes());
    if (includes('highlights')) work.push(refreshHighlights());
    if (includes('annotations')) work.push(loadAnnotations(true));
    const inlinePrefix = 'inline:' + hash + ':';
    if (!records || hash) {
      work.push(refreshSynchronizedInline(records ? records.filter(k => k.Entity === 'chat_sessions' && k.ID.startsWith(inlinePrefix)).map(k => k.ID.slice(inlinePrefix.length)) : null));
    }
    const results = await Promise.allSettled(work);
    const failure = results.find(result => result.status === 'rejected');
    if (failure) throw failure.reason;
  },
  getPdfDocumentId: pdfEvidence.documentId,
  executePdfTool: pdfEvidence.executeTool,
  showPdfSource: pdfEvidence.showSource,
  flushNote,
  pdfDoc,           // PDF 文档对象
  totalPages,       // 总页数
  currentPage,      // 当前页码
  ZoomIn,           // 放大方法
  ZoomOut,          // 缩小方法
  FitWidth,         // 适应宽度方法
  openPdfFind,
  GoToPage,         // 跳转页面方法
  GoToNextPage,     // 下一页方法
  GoToPrevPage,     // 上一页方法
  captureCurrentPage,   // 截取当前页方法
  startAreaSelection,   // 开始区域选择方法
  showScreenshotDestinations,
  // 大头针相关
  loadAnnotations,
  isSelectingMode,      // 是否处于选择模式
  startSelectionMode,     // 开始选择模式
  cancelSelectionMode,    // 取消选择模式
});

</script>
<template>
  <MarkerIndex ref="markerIndex" :width="indexWidth" :notes="notes" :markers="inlineMarkers"
    :pins="annotations" @open-pin="handlePinDoubleClick"
    :highlights="highlights" :page="currentPage" :pdf="pdfDoc" @jump="jumpToMarker" />
  <Teleport v-if="flash" :to="flash.page">
    <div class="marker-flash" :style="flash.style" aria-hidden="true"></div>
  </Teleport>
  <div 
    class="reader-view" 
    ref="readerContainer"
    :class="{ 'selection-mode': isSelectingMode, 'markers-avoid-pointer': markersAvoidPointer }"
    @click="handleReaderClick"
    @contextmenu="handleReaderContextMenu"
    @pointermove="onLinkPointerMove"
    @pointerdown.capture="onTextPointerDown"
    @pointerdown="onLinkPointerDown"
    @pointerleave="hideLinkPreview"
    @scroll.passive="hideLinkPreview(); scheduleViewport()"
  >
    <!-- 选择模式提示 -->
    <div v-if="isSelectingMode" class="selection-mode-hint">
      👆 左键点击 PDF 页面放置大头针，右键取消
    </div>
    
    <div v-if="!inlineAsk && recoveredDrafts.length" class="inline-draft-recovery" role="status" @click.stop>
      <span>原地问已被对端删除</span>
      <button v-for="(draft, index) in recoveredDrafts" :key="draft.key" type="button" @click="restoreDraft(draft)">
        恢复第 {{ draft.anchor.pageNum }} 页草稿{{ recoveredDrafts.length > 1 ? ' ' + (index + 1) : '' }}
      </button>
    </div>
    <div v-if="loadError" class="note-load-error" role="alert">{{ loadError }}</div>
    <div v-if="highlightLoadError" class="note-load-error" role="alert">{{ highlightLoadError }}</div>
    <div v-if="inlineLoadError" class="note-load-error" role="alert">{{ inlineLoadError }}</div>
    <div class="pdf-canvas-container" ref="pdfCanvas">
      <PdfPageShell
        v-for="pageNum in totalPages"
        :key="pageNum"
        :pageNum="pageNum"
        :register="RegisterPageRefs"
        :annotations="getPageAnnotations(pageNum)"
        :notes="notesByPage.get(pageNum)"
        :underlines="selectionUnderlines.get(pageNum)"
        :highlights="highlightsByPage.get(pageNum)"
        :source-highlights="pdfSourceHighlight?.page === pageNum ? pdfSourceHighlight.rects : undefined"
        :find-highlights="pdfFindHighlight?.page === pageNum ? pdfFindHighlight.rects : undefined"
        :pdf-link-rects="linkRectsByPage.get(pageNum)"
        :inline-markers="inlineMarkersByPage.get(pageNum)"
        :editing-note="editing"
        :saving-note="saving"
        :note-save-error="saveError"
        :pageWidth="pageWidth"
        :page-aspect-ratio="pageAspectRatios[pageNum]"
        :painted="paintedPages.has(pageNum)"
        @pdf-link-focus="onLinkFocus"
        @pdf-link-blur="hideLinkPreview"
        @pdf-link-activate="activateLink"
        @pin-click="handlePinClick"
        @pin-dblclick="handlePinDoubleClick"
        @pin-contextmenu="handlePinContextMenu"
        @note-edit="editNote"
        @note-save="flushNote"
        @note-save-copy="saveNoteCopy"
        @note-draft="updateNoteDraft"
        @note-contextmenu="handleNoteContextMenu"
        @open-inline-ask="toggleInlineAsk"
        @inline-ask-contextmenu="handleInlineAskContextMenu"
        @open-note-conversation="openNoteConversation"
      />
    </div>


    <SelectionActionMenu
      v-if="showFormulaPopup && !hasJumped && !noteMenu && selectionActions.length"
      :heading="selectedFormula ? `公式 (${selectedFormula.number}) · 第 ${selectedFormula.pageNum} 页` : ''"
      :actions="selectionActions"
      :dictionary-entry="dictionaryEntry"
      :position="popupPosition"
      @close="dismissSelectionMenu"
      @editing-change="selectionInputActive = $event"
    />
    <Teleport v-if="noteMenu?.screenshotOutline" to="body">
      <div class="pdf-screenshot-selection pdf-screenshot-outline" :style="noteMenu.screenshotOutline" aria-hidden="true"></div>
    </Teleport>
    <SelectionActionMenu
      v-if="noteMenu"
      :actions="noteMenu.actions"
      :position="noteMenu.position"
      @close="noteMenu = null"
    />
    <InlineAskPopup
      v-if="inlineAsk"
      :key="inlineAsk.key"
      :conversation="inlineAsk"
      :model-profiles="modelProfiles"
      :save-inline-model="saveInlineModel"
      :model-selection="inlineSelection"
      :saving-api-settings="savingApiSettings"
      :save-reasoning-level="saveReasoningLevel"
      :document-id="pdfEvidence.documentId()"
      @locate="pdfEvidence.showSource"
      :page-canvas="pageCanvasRefs[inlineAsk.anchor.pageNum]"
      @close="closeInlineAsk"
      @rollback="rollbackInline(inlineAsk, $event)"
      @send="sendInlineQuestion(inlineAsk)"
      @continue-answer="sendInlineQuestion(inlineAsk, true)"
      @stop="stopInlineQuestion(inlineAsk)"
      @retry="loadInlineConversation(inlineAsk)"
      @update:question="inlineAsk.question = $event"
      @save-note="saveInlineAnswerAsNote"
      @toggle-underline="toggleInlineUnderline(inlineAsk)"
    />
    <Teleport to="body">
      <div v-if="pdfLinkPreview" class="pdf-link-preview" role="tooltip"
        :style="{
          left: pdfLinkPreview.x + 'px',
          top: pdfLinkPreview.above ? undefined : pdfLinkPreview.y + 14 + 'px',
          bottom: pdfLinkPreview.above ? 'calc(100vh - ' + (pdfLinkPreview.y - 12) + 'px)' : undefined,
        }"
      >{{ pdfLinkPreview.text }}</div>
    </Teleport>
    <Teleport v-if="readerContainer" :to="readerContainer.parentElement">
      <div v-if="pdfFindOpen" class="pdf-find-bar" role="search" aria-label="PDF 全文搜索" @keydown="handlePdfFindKey">
        <input ref="pdfFindInput" v-model="pdfFindQuery" type="search" aria-label="在当前 PDF 中搜索"
          placeholder="在 PDF 中搜索" autocomplete="off" />
        <span class="pdf-find-count" role="status">
          <template v-if="pdfFindQuery.trim()">
            {{ pdfFindSearching ? '搜索中…' : pdfFindFailed ? '搜索失败' : pdfFindCount.total ? `${pdfFindCount.current} / ${pdfFindCount.total}` : '0 处命中' }}
          </template>
        </span>
        <button type="button" title="上一处（Shift + Enter）" aria-label="上一处命中"
          :disabled="pdfFindSearching || pdfFindCount.total < 2" @click="stepPdfFind(true)">↑</button>
        <button type="button" title="下一处（Enter）" aria-label="下一处命中"
          :disabled="pdfFindSearching || pdfFindCount.total < 2" @click="stepPdfFind(false)">↓</button>
        <button type="button" title="关闭搜索（Esc）" aria-label="关闭 PDF 搜索" @click="closePdfFind">×</button>
      </div>
      <Transition name="formula-return">
        <div v-if="pdfSourceOrigin" class="pdf-source-navigation" role="group" aria-label="PDF 引用定位">
          <button type="button" @click="pdfEvidence.returnFromSource">
            <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor"
              stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <path d="m9 6-5 5 5 5M4 11h10a5 5 0 0 1 5 5" />
            </svg>
            返回原位
          </button>
        </div>
        <button
          v-else-if="hasJumped"
          class="formula-return-button"
          type="button"
          @click="returnToPreviousPosition"
        >
          <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor"
            stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <path d="m9 6-5 5 5 5M4 11h10a5 5 0 0 1 5 5" />
          </svg>
          返回原位
        </button>
      </Transition>
    </Teleport>
  </div>
</template>


<style>
.reader-view.markers-avoid-pointer .pdf-page-marker {
  pointer-events: none;
  opacity: 0.25;
}



.pdf-screenshot-selection {
  box-sizing: border-box;
  border: 2px dashed var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 10%, transparent);
  pointer-events: none;
}

.pdf-screenshot-outline {
  position: fixed;
  z-index: 9999;
}

.pdf-source-navigation {
  position: absolute;
  z-index: 110;
  top: 10px;
  left: 50%;
  transform: translateX(-50%);
  display: flex;
  padding: 3px;
  border: 1px solid var(--border-color);
  border-radius: 999px;
  background: var(--surface-raised);
  box-shadow: 0 3px 12px rgb(0 0 0 / 22%);
  white-space: nowrap;
}

.pdf-source-navigation button {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 5px 10px;
  border: 0;
  border-radius: 999px;
  background: transparent;
  color: var(--text-primary);
  font: inherit;
  font-size: 13px;
  cursor: pointer;
}

.pdf-source-navigation button:hover {
  background: var(--reader-tint);
}

.pdf-source-navigation button:focus-visible {
  outline: 2px solid var(--success);
  outline-offset: -2px;
}

.formula-return-button {
  position: absolute;
  z-index: 110;
  top: 10px;
  left: 50%;
  transform: translateX(-50%);
  display: inline-flex;
  align-items: center;
  gap: 7px;
  padding: 7px 14px;
  border: 1px solid var(--border-color);
  border-radius: 999px;
  background: var(--surface-raised);
  color: var(--text-primary);
  box-shadow: 0 3px 12px rgb(0 0 0 / 22%);
  font: inherit;
  font-size: 13px;
  white-space: nowrap;
  cursor: pointer;
}

.formula-return-button:hover {
  background: var(--reader-tint);
}

.formula-return-button:focus-visible {
  outline: 2px solid var(--accent-color);
  outline-offset: 2px;
}

.formula-return-enter-active,
.formula-return-leave-active {
  transition: opacity 180ms ease, transform 180ms ease;
}

.formula-return-enter-from,
.formula-return-leave-to {
  opacity: 0;
  transform: translate(-50%, -5px);
}

@media (prefers-reduced-motion: reduce) {
  .formula-return-enter-active,
  .formula-return-leave-active {
    transition: none;
  }
}

.pdf-link-preview {
  position: fixed;
  z-index: 9998;
  box-sizing: border-box;
  max-width: min(360px, calc(100vw - 16px));
  max-height: calc(50vh - 20px);
  overflow: auto;
  padding: 9px 12px;
  border: 1px solid var(--border-color);
  border-radius: 8px;
  background: var(--surface);
  color: var(--text-primary);
  box-shadow: 0 4px 16px rgb(0 0 0 / 18%);
  font-size: 13px;
  line-height: 1.5;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  pointer-events: none;
}

.reader-view.pdf-link-hover:not(.selection-mode) .textLayer :is(span, br) {
  cursor: pointer;
}

.marker-flash {
  position: absolute;
  pointer-events: none;
  z-index: 9;
  min-width: 32px;
  min-height: 24px;
  transform: translate(-50%, -50%);
  outline: 2px solid var(--reader-accent);
  border-radius: 6px;
  background: var(--reader-flash-fill);
}
.pdf-find-bar {
  position: absolute;
  z-index: 10;
  top: 10px;
  right: 14px;
  display: flex;
  align-items: center;
  gap: 4px;
  box-sizing: border-box;
  max-width: calc(100% - 28px);
  padding: 6px 8px;
  color: var(--text-primary);
  background: var(--surface);
  border: 1px solid var(--border-color);
  border-radius: 8px;
  box-shadow: 0 4px 16px rgb(0 0 0 / 18%);
}

.pdf-find-bar input {
  box-sizing: border-box;
  min-width: 0;
  width: 165px;
  padding: 5px 7px;
  font: inherit;
  font-size: 13px;
  border: 1px solid var(--border-color);
  border-radius: 5px;
}

.pdf-find-count {
  min-width: 48px;
  font-size: 12px;
  text-align: center;
  white-space: nowrap;
}

.pdf-find-bar button {
  flex: 0 0 25px;
  width: 25px;
  height: 26px;
  padding: 0;
  border: 0;
  border-radius: 4px;
  color: inherit;
  background: transparent;
  font-size: 16px;
  cursor: pointer;
}

.pdf-find-bar button:hover:not(:disabled) {
  background: var(--reader-group);
}

.pdf-find-bar button:disabled {
  opacity: .4;
  cursor: default;
}

.reader-view {
  height: 100%;
  width: 100%;
  box-sizing: border-box;
  overflow-y: auto;
  overflow-x: auto; /* 允许左右滚动缩放后的内容 */
  background: var(--reader-desk);
  display: block; /* 改为 block，避免 flex 布局导致的居中问题 */
  padding: 20px;
}

.inline-draft-recovery {
  position: absolute;
  bottom: 16px;
  left: 16px;
  z-index: 20;
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  max-width: calc(100% - 56px);
  max-height: 25%;
  overflow: auto;
  padding: 8px 12px;
  border-radius: 8px;
  background: var(--surface);
  color: var(--text-primary);
  font-size: 13px;
}

.inline-draft-recovery button {
  background: var(--reader-tint);
  color: var(--accent-color);
  padding: 4px 8px;
  border: 0;
  border-radius: 5px;
  cursor: pointer;
}

.note-load-error {
  color: var(--warning);
  margin-bottom: 8px;
}

.pdf-canvas-container {
  display: inline-flex; /* 改为 inline-flex，让容器宽度根据内容自适应 */
  flex-direction: column;
  align-items: center; /* 保持页面水平居中 */
  min-width: 100%; /* 确保容器至少占满整个视口宽度 */
}

/* 选择模式样式 */
.reader-view.selection-mode {
  cursor: crosshair;
}

.selection-mode-hint {
  position: fixed;
  top: 20px;
  left: 50%;
  transform: translateX(-50%);
  padding: 12px 24px;
  background: rgba(0, 0, 0, 0.8);
  color: var(--on-overlay);
  border-radius: 8px;
  font-size: 14px;
  z-index: 1000;
  pointer-events: none;
  box-shadow: 0 4px 12px rgba(0, 0, 0, 0.3);
}
</style>
