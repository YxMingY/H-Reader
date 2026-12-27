import { showNotice } from '../../../composables/useNotice.js';
import { noticePdfMarkerShortcut } from './noticePdfMarkerShortcut.js';
import { ref } from 'vue';
import { BookService, AnnotationService } from '../../../../bindings/hreader/services/book';
import { v4 as uuidv4 } from 'uuid';

/**
 * useAnnotations - PDF 大头针管理 Composable
 * 
 * 负责管理 PDF 页面上的标注（大头针），包括：
 * - 加载和保存大头针数据
 * - 添加、删除、更新大头针
 * - 双击导航到对应的 AI 对话
 */
export function useAnnotations(bookPathRef, emitNavigateToMessage) {
    const annotations = ref([]); // 所有大头针列表
    const isSelectingMode = ref(false); // 是否处于选择模式（等待用户点击 PDF）
    let loadVersion = 0;
    const savingUnderlines = new Set();
    let pendingAnnotationData = null; // 待创建的大头针数据（在选择模式下暂存）

    /**
     * 加载当前 PDF 的所有大头针
     */
    const loadAnnotations = async (retryOnFailure = false) => {
        const request = ++loadVersion;
        if (!bookPathRef.value) {
            annotations.value = [];
            return;
        }

        const bookPath = bookPathRef.value;
        try {
            const result = await AnnotationService.GetAnnotations(bookPath);
            if (request !== loadVersion || bookPathRef.value !== bookPath) return;
            annotations.value = result || [];
            console.log(`加载了 ${annotations.value.length} 个大头针`);
        } catch (err) {
            console.error('加载大头针失败:', err);
            if (request !== loadVersion || bookPathRef.value !== bookPath) return;
            if (retryOnFailure) throw err;
            annotations.value = [];
        }
    };

    // 选区和截图传入归一化坐标，手动放置时传入页面尺寸。
    const addAnnotation = async ({
        pageNum, x, y, sessionId, nodeId, messageIndex, pageWidth = 1, pageHeight = 1,
        messagePreview = '', bookPath = bookPathRef.value, selectionRegions,
    }) => {
        if (!bookPath) {
            console.warn('无法添加大头针：bookPath 为空');
            return;
        }

        // 归一化坐标（0-1 范围）
        const normalizedX = x / pageWidth;
        const normalizedY = y / pageHeight;

        const annotation = {
            id: uuidv4(),
            sessionId,
            ...(nodeId ? { nodeId } : {}),
            messageIndex,
            pageNum,
            x: normalizedX,
            y: normalizedY,
            createdAt: Date.now(),
            note: messagePreview || '',
            selectionRegions
        };

        try {
            await AnnotationService.AddAnnotation(bookPath, annotation);
            if (bookPath === bookPathRef.value) {
                annotations.value.push(annotation);
                noticePdfMarkerShortcut();
            }
            console.log('大头针添加成功:', annotation.id);
            return annotation;
        } catch (err) {
            console.error('添加大头针失败:', err);
            throw err;
        }
    };

    /**
     * 删除大头针
     * @param {string} annotationId - 大头针 ID
     */
    const removeAnnotation = async (annotationId) => {
        if (!bookPathRef.value) return;

        try {
            await AnnotationService.RemoveAnnotation(bookPathRef.value, annotationId);
            annotations.value = annotations.value.filter(a => a.id !== annotationId);
            console.log('大头针删除成功:', annotationId);
        } catch (err) {
            console.error('删除大头针失败:', err);
            throw err;
        }
    };

    /**
     * 将归一化坐标转换为实际像素坐标
     * @param {number} normalizedX - 归一化 X (0-1)
     * @param {number} normalizedY - 归一化 Y (0-1)
     * @param {number} pageWidth - 当前页面宽度
     * @param {number} pageHeight - 当前页面高度
     * @returns {Object} { x, y } 实际像素坐标
     */
    const convertToPixelCoords = (normalizedX, normalizedY, pageWidth, pageHeight) => {
        return {
            x: normalizedX * pageWidth,
            y: normalizedY * pageHeight
        };
    };

    /**
     * 开始选择模式（等待用户点击 PDF）
     * @param {string} sessionId - 会话 ID
     * @param {number} messageIndex - 消息索引（保留同轮消息的位置）
     * @param {string} messagePreview - 消息内容预览（可选）
     * @param {string} nodeId - 会话树节点 ID（可选）
     */
    const startSelectionMode = (sessionId, messageIndex, messagePreview = '', nodeId) => {
        isSelectingMode.value = true;
        pendingAnnotationData = { sessionId, nodeId, messageIndex, messagePreview };
        console.log('进入大头针选择模式，请点击 PDF 页面');
    };

    /**
     * 取消选择模式
     */
    const cancelSelectionMode = () => {
        isSelectingMode.value = false;
        pendingAnnotationData = null;
    };

    /**
     * 处理 PDF 页面点击（在选择模式下创建大头针）
     * @param {number} pageNum - 页码
     * @param {number} clickX - 点击的 X 坐标（像素）
     * @param {number} clickY - 点击的 Y 坐标（像素）
     * @param {number} pageWidth - 页面宽度
     * @param {number} pageHeight - 页面高度
     */
    const handlePageClick = async (pageNum, clickX, clickY, pageWidth, pageHeight) => {
        if (!isSelectingMode.value || !pendingAnnotationData) {
            return false; // 不在选择模式下
        }

        try {
            await addAnnotation({
                ...pendingAnnotationData, pageNum, x: clickX, y: clickY, pageWidth, pageHeight,
            });

            // 退出选择模式
            cancelSelectionMode();
            return true;
        } catch (err) {
            console.error('创建大头针失败:', err);
            cancelSelectionMode();
            return false;
        }
    };

    /**
     * 双击大头针，导航到对应的对话
     * @param {Object} annotation - 大头针对象
     */
    const handlePinDoubleClick = (annotation) => {
        const { sessionId, nodeId, messageIndex } = annotation;
        emitNavigateToMessage?.({ sessionId, nodeId, messageIndex });
    };

    async function handlePinClick(annotation) {
        showNotice('双击大头针可定位到右侧聊天消息', { key: 'pdf-pin-double-click', limit: 2 });
        const path = bookPathRef.value;
        if (!path || !annotation.selectionRegions?.length || savingUnderlines.has(annotation.id)) return;
        const hidden = !annotation.underlineHidden;
        savingUnderlines.add(annotation.id);
        try {
            await AnnotationService.SetAnnotationUnderlineHidden(path, annotation.id, hidden);
            if (path === bookPathRef.value) {
                annotations.value = annotations.value.map(pin =>
                    pin.id === annotation.id ? { ...pin, underlineHidden: hidden } : pin);
            }
        } catch (error) {
            if (path === bookPathRef.value) showNotice(`保存下划线状态失败：${error?.message || error}`);
        } finally {
            savingUnderlines.delete(annotation.id);
        }
    }

    return {
        annotations,
        handlePinClick,
        isSelectingMode,
        loadAnnotations,
        addAnnotation,
        removeAnnotation,
        startSelectionMode,
        cancelSelectionMode,
        handlePageClick,
        handlePinDoubleClick,
        convertToPixelCoords
    };
}
