/**
 * useReadingProgress - 阅读进度管理 Composable
 * 
 * 职责：
 * - 保存和恢复 PDF 阅读进度
 * - 使用 PDF 内容哈希作为唯一标识
 * - 等待 PDF 加载完成后翻页
 * - 自动保存（带防抖）
 * 
 * @param {Ref<string>} bookPath - 书籍文件路径
 * @param {Ref<number>} currentPage - 当前页码
 * @param {Ref<Object>} readerRef - Reader 组件引用
 * @returns {Object} 阅读进度管理相关的方法
 */

import { ref, watch, onBeforeUnmount } from 'vue';
import { BookService } from '../../../../bindings/hreader/services/book';

export function useReadingProgress(bookPath, currentPage, readerRef, captureViewport) {
  // ========================================
  // 状态管理
  // ========================================

  /**
   * 标记 PDF 是否已加载完成
   * 用于确保在 PDF 加载完成后再翻页
   */
  const isPdfLoaded = ref(false);

  /**
   * 防抖定时器
   * 用于延迟保存阅读进度，避免频繁写入
   */
  let saveProgressTimer = null;
  let imported = false;
  let token = '';
  let savedViewport;
  let frame;
  function recordViewport() {
    if (!token || imported || closing || !captureViewport) return;
    const page = currentPage.value;
    const viewport = captureViewport(page);
    if (!viewport) return;
    const id = token;
    tracking = tracking.then(() => BookService.TrackViewport(id, page, JSON.stringify(viewport)))
      .catch(error => console.warn('记录阅读位置失败', error));
  }
  function scheduleViewport() {
    if (frame || !token || closing) return;
    frame = requestAnimationFrame(() => {
      frame = null;
      recordViewport();
      if (restored && !imported && !closing && isPdfLoaded.value) {
        debouncedSaveProgress(currentPage.value);
      }
    });
  }
  let restored = false;
  let disposed = false;
  let opening;
  let closing;
  let tracking = Promise.resolve();
  function track(page) {
    const id = token;
    if (!id || closing) return;
    tracking = tracking.then(() => BookService.TrackReadingPage(id, page))
      .catch(error => console.warn('记录当前页失败', error));
  }
  let readingState = null;
  function preserveImportedProgress(fromImport) {
    clearTimeout(saveProgressTimer);
    saveProgressTimer = null;
    if (fromImport) { imported = true; track(0); }
  }
  async function refreshSynchronizedProgress(fromImport = false) {
    const path = bookPath.value;
    if (fromImport) preserveImportedProgress(true);
    const state = await BookService.ReadingState(path);
    if (!disposed && !closing && bookPath.value === path) {
      if (state.Revision !== readingState?.Revision) preserveImportedProgress(false);
      readingState = state;
      return state.Page;
    }
    return 0;
  }
  const readingBookHash = () => readingState?.BookHash || '';

  // ========================================
  // 核心方法
  // ========================================

  /**
   * 获取并恢复阅读进度
   * 
   * 在 PDF 加载前调用，获取保存的页码
   * 
   * @returns {Promise<number>} 恢复的页码
   */
  const restoreProgress = async () => {
    if (!bookPath.value || disposed || closing) return 1;

    const path = bookPath.value;
    readingState = null;
    restored = false;
    opening = BookService.BeginReading(path).then(async ({ Token: id, State: state, Viewport }) => {
      // finishReading waits for opening and owns the close, including retries.
      if (closing) {
        token = id;
        return 1;
      }
      if (disposed || path !== bookPath.value) {
        await BookService.EndReading(id, 0);
        return 1;
      }
      token = id;
      readingState = state;
      savedViewport = null;
      if (Viewport) {
        try { savedViewport = JSON.parse(Viewport); } catch { /* fallback to page */ }
      }
      restored = true;
      const savedPage = state.Page;
      console.log(`[阅读进度] 恢复: ${bookPath.value} - 第 ${savedPage} 页`);
      return savedPage;
    }).catch(err => {
      console.error('[阅读进度] 获取失败:', err);
      return 1;
    });
    return opening;
  };

  /**
   * 保存阅读进度
   * 
   * @param {number} page - 要保存的页码
   */
  const saveProgress = async (page) => {
    if (disposed || closing || !bookPath.value || !readingState || page < 1) {
      return;
    }

    try {
      const path = bookPath.value;
      const previous = readingState;
      await tracking;
      if (closing || imported || path !== bookPath.value || readingState !== previous || page !== currentPage.value) return;
      const saved = await BookService.SaveReadingState(token, page, previous.Revision);
      if (path === bookPath.value && readingState === previous) readingState = saved;
      console.log(`[阅读进度] 保存: ${bookPath.value} - 第 ${page} 页`);
    } catch (err) {
      if (String(err?.message || err).includes('该记录已在另一处修改')) {
        await refreshSynchronizedProgress().catch(() => {});
        return;
      }
      console.error('[阅读进度] 保存失败:', err);
    }
  };

  /**
   * 防抖保存阅读进度
   * 
   * 延迟 2 秒后保存，避免频繁写入
   * 如果在此期间再次调用，会重置定时器
   * 
   * @param {number} page - 要保存的页码
   */
  const debouncedSaveProgress = (page) => {
    // 清除之前的定时器
    if (saveProgressTimer) {
      clearTimeout(saveProgressTimer);
    }

    // 设置新的定时器（2秒后保存）
    saveProgressTimer = setTimeout(() => {
      saveProgress(page);
    }, 2000);
  };

  /**
   * 标记 PDF 已加载完成
   * 
   * 由 Reader 组件在 PDF 加载完成后调用
   */
  const markPdfLoaded = () => {
    isPdfLoaded.value = true;
  };

  /**
   * 跳转到指定页码（等待 PDF 加载完成）
   * 
   * @param {number} targetPage - 目标页码
   */
  const goToPage = async (targetPage) => {
    if (!isPdfLoaded.value) {
      console.warn('[阅读进度] PDF 尚未加载完成，等待中...');
      // 等待 PDF 加载完成
      await new Promise((resolve) => {
        const unwatch = watch(isPdfLoaded, (loaded) => {
          if (loaded) {
            unwatch();
            resolve();
          }
        });
      });
    }

    // 调用 Reader 的翻页方法
    if (readerRef.value && typeof readerRef.value.GoToPage === 'function') {
      readerRef.value.GoToPage(targetPage);
      console.log(`[阅读进度] 跳转到第 ${targetPage} 页`);
    }
  };

  // ========================================
  // 自动监听页码变化
  // ========================================

  /**
   * 监听页码变化，自动保存阅读进度
   * 
   * 当用户翻页时，自动触发防抖保存
   */
  const setupAutoSave = () => {
    if (disposed || closing) return;
    const stopWatch = watch(
      currentPage,
      (newPage) => {
        imported = false;
        // 只在 PDF 加载完成后才自动保存
        if (isPdfLoaded.value && newPage > 0) {
          track(newPage);
          debouncedSaveProgress(newPage);
        }
      },
      { flush: 'sync' }
    );

    return stopWatch;
  };

  // ========================================
  // Returning to the shelf must finish the write before a new preview starts.
  function finishReading() {
    if (closing) return closing;
    clearTimeout(saveProgressTimer);
    const page = !restored || imported || !isPdfLoaded.value ? 0 : currentPage.value;
    if (frame) cancelAnimationFrame(frame);
    if (page) recordViewport();
    closing = Promise.all([opening, tracking]).then(async () => {
      if (token) await BookService.EndReading(token, page);
      token = '';
    }).catch(error => {
      closing = null;
      throw error;
    });
    return closing;
  }
  onBeforeUnmount(() => {
    disposed = true;
    void finishReading().catch(error => console.error('保存退出进度失败', error));
  });

  // 公开 API
  // ========================================

  return {
    isPdfLoaded,
    finishReading,
    readingBookHash,
    refreshSynchronizedProgress,
    restoreProgress,
    saveProgress,
    debouncedSaveProgress,
    markPdfLoaded,
    goToPage,
    scheduleViewport, getSavedViewport: () => savedViewport,
    setupAutoSave,
  };
}
