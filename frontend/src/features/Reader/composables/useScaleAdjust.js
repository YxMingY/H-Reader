import { fittedWidth } from './readingViewport.js';
import { nextTick, ref, onMounted, onBeforeUnmount } from "vue";

/**
 * useScaleAdjust - 页面缩放管理 Composable
 * 
 * 负责处理 PDF 页面的缩放功能，包括：
 * - 放大/缩小控制
 * - 适应宽度
 * - 滚轮缩放
 * - 窗口大小调整
 */
export function useScaleAdjust(
    RerenderVisiblePages, // 重新渲染可见页面的函数
    readerContainer,      // 阅读器容器元素
    pageWidth,            // 页面宽度响应式变量
    SetPageWidth,         // 更新布局并保持缩放锚点
) {
    const MIN_PAGE_WIDTH = 200;   // 最小页面宽度（像素）
    const MAX_PAGE_WIDTH = 4800;  // 最大页面宽度（像素）
    const ZOOM_STEP = 1.1;        // 缩放步长（10%）

    const autoFit = ref(true);
    let observer;
    let wheelTimeout = null;   // 滚轮事件节流定时器

    let layoutVersion = 0;
    let lastPointer = null;
    let gestureStartWidth = null;

    const resizePages = (nextWidth, pointer, fit = false) => {
        autoFit.value = fit;
        const clamped = Math.min(Math.max(nextWidth, MIN_PAGE_WIDTH), MAX_PAGE_WIDTH);
        const version = ++layoutVersion;
        if (clamped !== pageWidth.value) {
            SetPageWidth(clamped, pointer);
            RerenderVisiblePages();
        } else if (!fit) {
            return;
        }

        const container = readerContainer.value;
        if (!container || pointer || (!fit && clamped > container.clientWidth)) return;
        nextTick(() => {
            if (version !== layoutVersion || container !== readerContainer.value) return;
            // The flex wrapper centers smaller pages. Overflowing layers can extend
            // scrollWidth beyond the PDF, so only count the page and its gutters.
            container.scrollLeft = Math.max(0, (clamped + 40 - container.clientWidth) / 2);
        });
    };

    const zoomAtCenter = (width) => {
        const container = readerContainer.value;
        if (!container) return;
        const rect = container.getBoundingClientRect();
        resizePages(width, {
            x: rect.left + container.clientLeft + container.clientWidth / 2,
            y: rect.top + container.clientTop + container.clientHeight / 2,
        });
    };
    const ZoomIn = () => zoomAtCenter(pageWidth.value * ZOOM_STEP);
    const ZoomOut = () => zoomAtCenter(pageWidth.value / ZOOM_STEP);

    /**
     * 根据窗口大小自适应画布宽度
     */
    const FitWidth = () => {
        if (!readerContainer.value) return;
        const containerWidth = fittedWidth(readerContainer.value.clientWidth);
        resizePages(containerWidth, null, true);
    };

    /**
     * 处理 Ctrl+滚轮缩放
     * @param {WheelEvent} event - 滚轮事件对象
     */
    const HandleWheel = (event) => {
        if (!event.ctrlKey && !event.metaKey) return;
        event.preventDefault();
        if (gestureStartWidth !== null || wheelTimeout || !event.deltaY) return;

        wheelTimeout = setTimeout(() => {
            wheelTimeout = null;
        }, 100);

        const step = event.deltaY < 0 ? ZOOM_STEP : 1 / ZOOM_STEP;
        resizePages(pageWidth.value * step, { x: event.clientX, y: event.clientY });
    };

    const rememberPointer = (event) => {
        lastPointer = { x: event.clientX, y: event.clientY };
    };

    const handleGestureStart = (event) => {
        event.preventDefault();
        layoutVersion++;
        gestureStartWidth = pageWidth.value;
    };

    const handleGestureChange = (event) => {
        if (gestureStartWidth === null) return;
        event.preventDefault();
        if (!Number.isFinite(event.scale) || event.scale <= 0) return;

        const rect = reader.getBoundingClientRect();
        const inReader = (point) => point && point.x >= rect.left && point.x < rect.right &&
            point.y >= rect.top && point.y < rect.bottom;
        const gesturePoint = { x: event.clientX, y: event.clientY };
        const center = { x: (rect.left + rect.right) / 2, y: (rect.top + rect.bottom) / 2 };
        const pointer = inReader(gesturePoint) ? gesturePoint : lastPointer;
        resizePages(gestureStartWidth * event.scale, inReader(pointer) ? pointer : center);
    };

    const handleGestureEnd = (event) => {
        event.preventDefault();
        gestureStartWidth = null;
    };

    /**
     * 处理窗口大小改变
     */
    const HandleResize = () => {
        if (autoFit.value && reader?.clientWidth) FitWidth();
    };

    const readerListeners = {
        wheel: HandleWheel,
        pointerenter: rememberPointer,
        pointermove: rememberPointer,
        gesturestart: handleGestureStart,
        gesturechange: handleGestureChange,
        gestureend: handleGestureEnd,
    };
    let reader;
    onMounted(() => {
        reader = readerContainer.value;
        observer = new ResizeObserver(HandleResize);
        if (reader) observer.observe(reader);
        for (const [name, listener] of Object.entries(readerListeners)) {
            reader?.addEventListener(name, listener, { passive: false });
        }
    });

    onBeforeUnmount(() => {
        observer?.disconnect();
        for (const [name, listener] of Object.entries(readerListeners)) {
            reader?.removeEventListener(name, listener);
        }
        clearTimeout(wheelTimeout);
        layoutVersion++;
    });

    return {
        autoFit, setManualWidth: width => resizePages(width),
        ZoomIn,
        ZoomOut,
        FitWidth,
        HandleWheel,
        HandleResize,
    }
};