import { ref, onMounted, onBeforeUnmount } from "vue";

/**
 * useScrollPage - 页面滚动和导航管理 Composable
 * 
 * 负责处理 PDF 页面的滚动行为和页面导航，包括：
 * - 当前页码跟踪
 * - 滚动到指定页面
 * - 上一页/下一页导航
 * - 基于滚动的页码自动更新
 */
export function useScrollPage({ 
    readerContainer,    // 阅读器容器元素
    totalPages,         // 总页数响应式变量
    pdfCanvas,          // PDF 画布容器元素
    pageContainerRefs,  // 页面容器引用集合
    currentPages,       // 含预加载范围的候选页
    emit                // 事件发射器
}) {
    const currentPage = ref(1); // 当前显示的页码（用于翻页）

    let frame;
    let settleTimer;
    let navigating = false;
    let observer;

    function resetPageTracking() {
        clearTimeout(settleTimer);
        cancelAnimationFrame(frame);
        navigating = false;
    }

    /**
     * 更新当前页码并通知外部：这是页码状态的唯一入口，避免多个地方各自改 currentPage
     * @param {number} pageNum - 新的页码
     * @param {boolean} notify - 是否触发事件通知
     */
    const setCurrentPage = (pageNum, notify = true) => {
        // 确保页码在有效范围内
        const nextPage = Math.min(Math.max(pageNum, 1), totalPages.value || 1);

        if (nextPage === currentPage.value) return;

        currentPage.value = nextPage;

        if (notify) {
            emit('pagechange', nextPage); // 触发页码变化事件
        }
    };

    function scheduleUpdate() {
        cancelAnimationFrame(frame);
        frame = requestAnimationFrame(() => {
            const reader = readerContainer.value;
            if (!reader || !totalPages.value || navigating) return;
            setCurrentPage(visiblePage(reader, pageContainerRefs, totalPages.value,
                currentPage.value, currentPages.value));
        });
    }

    // 平滑跳转期间保留目标页。停稳后若目标仍可见，等下一次滚动再按面积判定。
    function waitForNavigation() {
        clearTimeout(settleTimer);
        settleTimer = setTimeout(() => {
            navigating = false;
            const reader = readerContainer.value;
            if (!reader) return;
            const target = pageContainerRefs[currentPage.value]?.getBoundingClientRect();
            if (!target || !intersectionArea(viewport(reader), target)) scheduleUpdate();
        }, 150);
    }

    function selectTarget(page) {
        navigating = true;
        setCurrentPage(page);
        waitForNavigation();
    }

    function handleScroll() {
        if (navigating) waitForNavigation();
        else scheduleUpdate();
    }

    function interruptNavigation() {
        if (!navigating) return;
        resetPageTracking();
        scheduleUpdate();
    }

    /**
     * 滚动到指定页面
     * @param {number} pageNum - 目标页码
     */
    const GoToPage = (pageNum, regionTop, regionCenterX) => {
        if (pageNum < 1 || pageNum > totalPages.value) return;
        
        // 用 Vue refs 而不是 querySelector 获取页面容器
        const pageContainer = pageContainerRefs[pageNum];
        if (pageContainer && readerContainer.value) {
            // 翻页接口直接滚动到目标容器；页码显示交给 setCurrentPage 和滚动回调保持一致
            const reader = readerContainer.value;
            if (Number.isFinite(regionTop)) {
                const bounds = pageContainer.getBoundingClientRect();
                const pageTop = reader.scrollTop + bounds.top - reader.getBoundingClientRect().top;
                const readerBounds = reader.getBoundingClientRect();
                const regionX = bounds.left + bounds.width * regionCenterX;
                const horizontalOffset = regionX < readerBounds.left || regionX > readerBounds.right
                    ? regionX - (readerBounds.left + reader.clientWidth / 2)
                    : 0;
                reader.scrollTo({
                    left: reader.scrollLeft + horizontalOffset,
                    top: pageTop + Math.max(0, bounds.height * regionTop - reader.clientHeight / 3),
                    behavior: 'instant',
                });
            } else {
                pageContainer.scrollIntoView({ behavior: 'smooth', block: 'start' });
            }
            selectTarget(pageNum);
        }
    };

    /**
     * 翻到下一页
     */
    const GoToNextPage = () => {
        if (currentPage.value < totalPages.value) {
            GoToPage(currentPage.value + 1);
        }
    };

    /**
     * 翻到上一页
     */
    const GoToPrevPage = () => {
        if (currentPage.value > 1) {
            GoToPage(currentPage.value - 1);
        }
    };

    function getReadingPosition() {
        const reader = readerContainer.value;
        if (!reader) return null;
        return { top: reader.scrollTop, left: reader.scrollLeft, page: currentPage.value };
    }

    function restoreReadingPosition(position) {
        const reader = readerContainer.value;
        if (!reader) return;
        reader.scrollTo({ top: position.top, left: position.left, behavior: 'instant' });
        selectTarget(position.page);
    }

    const inputs = ['wheel', 'pointerdown', 'touchstart', 'keydown'];
    onMounted(() => {
        const reader = readerContainer.value;
        reader.addEventListener('scroll', handleScroll, { passive: true });
        for (const event of inputs) reader.addEventListener(event, interruptNavigation, { passive: true });
        observer = new ResizeObserver(scheduleUpdate);
        observer.observe(reader);
        observer.observe(pdfCanvas.value);
    });

    onBeforeUnmount(() => {
        const reader = readerContainer.value;
        reader?.removeEventListener('scroll', handleScroll);
        for (const event of inputs) reader?.removeEventListener(event, interruptNavigation);
        observer?.disconnect();
        resetPageTracking();
    });

    return {
        currentPage,
        GoToPage,
        GoToNextPage,
        GoToPrevPage,
        resetPageTracking,
        getReadingPosition,
        restoreReadingPosition,
    };
}
function viewport(reader) {
    const rect = reader.getBoundingClientRect();
    const top = rect.top + reader.clientTop;
    const left = rect.left + reader.clientLeft;
    return { top, left, bottom: top + reader.clientHeight, right: left + reader.clientWidth };
}

function intersectionArea(box, rect) {
    const width = Math.min(box.right, rect.right) - Math.max(box.left, rect.left);
    const height = Math.min(box.bottom, rect.bottom) - Math.max(box.top, rect.top);
    return Math.max(0, width) * Math.max(0, height);
}

// 页面按页码垂直排列。快速拖动时预加载集合可能尚未更新，二分定位首个相交页。
function firstVisible(refs, count, top, candidates) {
    const first = Math.min(...candidates);
    if (first <= count && refs[first]?.getBoundingClientRect().bottom > top &&
        (first === 1 || refs[first - 1]?.getBoundingClientRect().bottom <= top)) return first;
    let low = 1;
    let high = count;
    while (low < high) {
        const mid = Math.floor((low + high) / 2);
        const rect = refs[mid]?.getBoundingClientRect();
        if (!rect) return null;
        if (rect.bottom <= top) low = mid + 1;
        else high = mid;
    }
    return low;
}

export function visiblePage(reader, refs, count, current, candidates) {
    const range = reader.scrollHeight - reader.clientHeight;
    if (range > 1 && reader.scrollTop <= 0) return 1;
    if (range > 1 && reader.scrollTop >= range - 1) return count;

    const box = viewport(reader);
    const first = firstVisible(refs, count, box.top, candidates);
    if (!first) return current;
    let best = current;
    let bestArea = 0;
    let currentArea = 0;
    let fullyVisible = 0;
    let distance = Infinity;
    for (let page = first; page <= count; page++) {
        const rect = refs[page]?.getBoundingClientRect();
        if (!rect || rect.top >= box.bottom) break;
        const area = intersectionArea(box, rect);
        if (!area) continue;
        if (rect.top >= box.top && rect.bottom <= box.bottom) fullyVisible++;
        if (page === current) currentArea = area;
        const offset = Math.abs(rect.top + rect.bottom - box.top - box.bottom);
        if (area > bestArea || (area === bestArea && offset < distance)) {
            best = page;
            bestArea = area;
            distance = offset;
        }
    }
    // 两页交界处保留 10% 视口面积的缓冲；多页完整可见时按中心距离打破平局。
    const threshold = reader.clientWidth * reader.clientHeight * 0.1;
    if (fullyVisible < 2 && currentArea && bestArea - currentArea < threshold) return current;
    return best;
}
