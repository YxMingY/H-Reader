<script setup>
/**
 * AnnotationPin.vue - PDF 大头针组件
 * 
 * 该组件负责在 PDF 页面上显示一个大头针图标，支持：
 * - 双击导航到对应的 AI 对话
 * - 右键菜单删除大头针
 * - Hover 显示提示信息
 */
import { nextTick, onBeforeUnmount, ref } from 'vue';

// 定义组件属性
const props = defineProps({
    annotation: {
        type: Object,
        required: true, // 大头针数据对象
    },
});

// 定义组件事件
const emit = defineEmits(['single-click', 'dblclick', 'contextmenu']);

const pin = ref(null);
const tooltip = ref(null);
const tooltipPosition = ref(null);
const isHovered = ref(false);
let clickTimer;

function placeTooltip() {
    if (!pin.value || !tooltip.value) return;
    const anchor = pin.value.getBoundingClientRect();
    const { offsetWidth: width, offsetHeight: height } = tooltip.value;
    const gap = 8;
    const above = anchor.top - height - gap;
    const top = above >= gap ? above : anchor.bottom + gap;
    const left = anchor.left + (anchor.width - width) / 2;
    tooltipPosition.value = {
        top: `${Math.max(gap, Math.min(top, window.innerHeight - height - gap))}px`,
        left: `${Math.max(gap, Math.min(left, window.innerWidth - width - gap))}px`,
    };
}

async function showTooltip() {
    isHovered.value = true;
    window.addEventListener('resize', placeTooltip);
    window.addEventListener('scroll', placeTooltip, true);
    await nextTick();
    placeTooltip();
}

function hideTooltip() {
    isHovered.value = false;
    tooltipPosition.value = null;
    window.removeEventListener('resize', placeTooltip);
    window.removeEventListener('scroll', placeTooltip, true);
}

onBeforeUnmount(() => {
    clearTimeout(clickTimer);
    hideTooltip();
});

function handleClick(event) {
    clearTimeout(clickTimer);
    if (event.detail === 0) {
        emit('single-click', props.annotation);
    } else if (event.detail === 1) {
        clickTimer = setTimeout(() => emit('single-click', props.annotation), 500);
    }
}

/**
 * 处理双击事件
 */
const handleDoubleClick = (event) => {
    event.stopPropagation();
    clearTimeout(clickTimer);
    emit('dblclick', props.annotation);
};

/**
 * 处理右键菜单
 */
const handleContextMenu = (event) => {
    event.preventDefault();
    event.stopPropagation();
    
    clearTimeout(clickTimer);
    hideTooltip();
    emit('contextmenu', event, props.annotation);
};
</script>

<template>
    <button
        ref="pin"
        type="button"
        aria-label="大头针"
        :aria-pressed="annotation.selectionRegions?.length ? !annotation.underlineHidden : undefined"
        class="annotation-pin pdf-page-marker"
        :style="{ 
            left: annotation.x * 100 + '%',
            top: annotation.y * 100 + '%'
        }"
        @click.stop="handleClick"
        @dblclick="handleDoubleClick"
        @contextmenu="handleContextMenu"
        @mouseenter="showTooltip"
        @mouseleave="hideTooltip"
    >
        <!-- 大头针图标 -->
        <span class="pdf-marker-icon" aria-hidden="true">📌</span>
    </button>
    <Teleport to="body">
        <div v-if="isHovered" ref="tooltip" class="pin-tooltip" :style="tooltipPosition || { visibility: 'hidden' }">
            <div class="tooltip-title">{{ annotation.note || 'AI 对话标记' }}</div>
            <div class="tooltip-info">双击跳转到对话</div>
            <div class="tooltip-info">右键删除标记</div>
        </div>
    </Teleport>
</template>

<style scoped>
.annotation-pin {
    position: absolute;
    z-index: 100;
    cursor: pointer;
    padding: 0;
    border: 0;
    background: transparent;
    font: inherit;
    transform: translate(-50%, -50%); /* 居中定位 */
}

.pin-tooltip {
    position: fixed;
    z-index: 10000;
    box-sizing: border-box;
    width: max-content;
    max-width: min(280px, calc(100vw - 16px));
    max-height: calc(100vh - 16px);
    overflow: hidden;
    padding: 8px 12px;
    border: 1px solid var(--border-color);
    border-radius: 8px;
    background: var(--surface);
    color: var(--text-primary);
    font-size: 12px;
    overflow-wrap: anywhere;
    pointer-events: none;
    box-shadow: 0 4px 16px rgb(0 0 0 / 14%);
}

.tooltip-title {
    display: -webkit-box;
    overflow: hidden;
    -webkit-box-orient: vertical;
    -webkit-line-clamp: 5;
    white-space: pre-line;
    font-weight: 600;
    margin-bottom: 4px;
}

.tooltip-info {
    color: var(--text-secondary);
    font-size: 11px;
}
</style>
