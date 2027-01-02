<script setup>
/**
 * PdfPageShell.vue - PDF 页面容器组件
 * 
 * 该组件负责创建单个 PDF 页面的 DOM 结构，包括：
 * - Canvas 元素用于渲染 PDF 内容
 * - 文本层用于支持文本选择和复制
 * - 大头针标注显示
 * - 向父组件注册 DOM 引用以便管理
 */
import { computed, ref, onMounted, onBeforeUnmount } from 'vue';
import AnnotationPin from './AnnotationPin.vue';
import NoteMarker from './NoteMarker.vue';

// 定义组件属性
const props = defineProps({
  pageNum: {
    type: Number,
    required: true, // 页码，必须提供
  },
  register: {
    type: Function,
    required: true, // 注册函数，用于向父组件注册 DOM 引用
  },
  annotations: {
    type: Array,
    default: () => [], // 当前页的大头针列表
  },
  underlines: { type: Array, default: () => [] },
  highlights: { type: Array, default: () => [] },
  findHighlights: { type: Array, default: () => [] },
  sourceHighlights: { type: Array, default: () => [] },
  pdfLinkRects: { type: Array, default: () => [] },
  notes: { type: Array, default: () => [] },
  inlineMarkers: { type: Array, default: () => [] },
  editingNote: { type: Object, default: null },
  savingNote: Boolean,
  noteSaveError: { type: String, default: '' },
  pageWidth: {
    type: Number,
    default: 600, // 页面宽度
  },
  pageAspectRatio: { type: Number, default: 1.4 },
  painted: Boolean,
});

// 定义组件事件
const emit = defineEmits(['pdf-link-focus', 'pdf-link-blur', 'pdf-link-activate', 'pin-click', 'pin-dblclick', 'pin-contextmenu', 'note-edit', 'note-save', 'note-save-copy', 'note-draft', 'note-contextmenu', 'open-inline-ask', 'inline-ask-contextmenu', 'open-note-conversation']);

// DOM 元素引用
const container = ref(null); // 页面容器元素
const canvas = ref(null);    // Canvas 元素，用于渲染 PDF 页面
const textLayer = ref(null); // 文本层元素，用于文本选择

// 组件挂载时注册 DOM 引用
onMounted(() => {
  props.register(props.pageNum, {
    container: container.value,
    canvas: canvas.value,
    textLayer: textLayer.value,
  });
});

// 组件卸载时清除引用
onBeforeUnmount(() => {
  props.register(props.pageNum, null);
});

// Both PDF markers use the same 12px icon size at a page width of 732px.
const markerSize = computed(() => 12 * Math.max(0.5, Math.min(2, props.pageWidth / 732)));
const inlineMarkerPositions = computed(() => {
  const counts = new Map();
  const keyFor = ({ x, y }) => `${x}:${y}`;
  for (const note of props.notes) counts.set(keyFor(note), 1);

  return props.inlineMarkers.map(marker => {
    const key = keyFor(marker);
    const offset = counts.get(key) ?? 0;
    counts.set(key, offset + 1);
    return { marker, offset };
  });
});

/**
 * 处理大头针双击
 */
const handlePinDoubleClick = (annotation) => {
  emit('pin-dblclick', annotation);
};
</script>

<template>
  <div
    ref="container"
    class="pdf-page-container"
    :data-page-num="pageNum"
    :style="{
      width: pageWidth + 'px',
      height: pageWidth * pageAspectRatio + 'px',
      '--pdf-marker-size': markerSize + 'px',
    }"
  >
    <canvas ref="canvas" class="pdf-page-canvas" :class="{ 'is-painted': painted }"></canvas>
    <div v-if="painted && highlights.length" class="pdf-highlight-layer" aria-hidden="true">
      <div
        v-for="rect in highlights"
        :key="rect.key"
        class="pdf-highlight-rect"
        :style="{
          left: `${rect.x * 100}%`, top: `${rect.y * 100}%`,
          width: `${rect.width * 100}%`, height: `${rect.height * 100}%`,
        }"
      />
    </div>
    <div v-if="painted && findHighlights.length" class="pdf-find-layer" aria-hidden="true">
      <div
        v-for="(rect, index) in findHighlights"
        :key="index"
        class="pdf-find-rect"
        :style="{
          left: `${rect.x * 100}%`, top: `${rect.y * 100}%`,
          width: `${rect.width * 100}%`, height: `${rect.height * 100}%`,
        }"
      />
    </div>
    <div v-if="painted && sourceHighlights.length" class="pdf-source-layer" aria-hidden="true">
      <div
        v-for="rect in sourceHighlights"
        :key="rect.key"
        class="pdf-source-rect"
        :style="{
          left: `${rect.x * 100}%`, top: `${rect.y * 100}%`,
          width: `${rect.width * 100}%`, height: `${rect.height * 100}%`,
        }"
      />
    </div>
    <div v-if="painted && pdfLinkRects.length" class="pdf-link-layer">
      <component v-for="rect in pdfLinkRects" :key="rect.key" :is="rect.focusable ? 'button' : 'span'"
        class="pdf-link-rect"
        :type="rect.focusable ? 'button' : undefined"
        :aria-hidden="rect.focusable ? undefined : true"
        :aria-label="rect.focusable ? (rect.kind === 'citation' ? '引文 ' : '公式 ') + rect.link.number : undefined"
        @focus="emit('pdf-link-focus', $event, rect.link)"
        @blur="emit('pdf-link-blur')"
        @click.stop="rect.focusable && emit('pdf-link-activate', rect.link)"
        :class="[rect.kind, { 'jump-target': rect.selected, 'hit-only': rect.hitOnly }]"
        :style="{
          left: rect.x * 100 + '%', top: rect.y * 100 + '%',
          width: rect.width * 100 + '%', height: rect.height * 100 + '%',
        }"
      />
    </div>
    <div v-if="painted && underlines.length" class="selection-underline-layer" aria-hidden="true">
      <span v-for="{ kind, rect, key } in underlines" :key="key"
        :class="['selection-underline', kind]"
        :style="{ left: rect[0] + '%', top: rect[3] + '%', width: (rect[2] - rect[0]) + '%' }"
      />
    </div>
    <div ref="textLayer" class="pdf-text-layer-host"></div>
    
    <!-- 渲染当前页的大头针 -->
    <AnnotationPin
      v-for="annotation in painted ? annotations : []"
      :key="annotation.id"
      :annotation="annotation"
      @single-click="emit('pin-click', $event)"
      @dblclick="handlePinDoubleClick"
      @contextmenu="(event, annotation) => emit('pin-contextmenu', event, annotation)"
    />
    <NoteMarker
      v-for="note in notes"
      :key="note.id"
      :note="note"
      :editing="editingNote?.note.id === note.id"
      :draft="editingNote?.text"
      :saving="savingNote"
      :error="noteSaveError"
      :can-save-copy="editingNote?.note.id === note.id && !!editingNote?.conflicted"
      @save-copy="emit('note-save-copy')"
      @edit="emit('note-edit', $event)"
      @save="emit('note-save')"
      @update:draft="emit('note-draft', $event)"
      @contextmenu="(event, item) => emit('note-contextmenu', event, item)"
      @open-conversation="emit('open-note-conversation', $event)"
    />
    <button
      v-for="{ marker, offset } in inlineMarkerPositions"
      :key="marker.id"
      type="button"
      class="pdf-inline-marker pdf-page-marker"
      :style="{ left: `${marker.x * 100}%`, top: `${marker.y * 100}%`, marginLeft: `${offset * markerSize * 1.4}px` }"
      aria-label="打开原地问对话"
      @click.stop="emit('open-inline-ask', marker)"
      @contextmenu.prevent.stop="emit('inline-ask-contextmenu', $event, marker)"
    ><span class="pdf-marker-icon" aria-hidden="true">💬</span></button>
  </div>
</template>

<style scoped>
  
.pdf-page-container {
  background: var(--paper-bg, white);
  isolation: isolate;
  margin-bottom: 20px;
  box-shadow: 0 1px 3px rgb(27 39 52 / 10%), 0 5px 20px rgb(27 39 52 / 7%);
  flex: none;
  
  position: relative;
  left: 0;
  top: 0;
  right: 0;
  bottom: 0;
}

.pdf-page-container :deep(.pdf-page-marker) {
  transition: filter 0.2s ease;
}

.pdf-page-container :deep(.pdf-page-marker:hover) {
  filter: brightness(1.2) drop-shadow(0 4px 8px rgba(0, 0, 0, 0.4));
}

.pdf-page-container :deep(.pdf-marker-icon) {
  display: block;
  font-size: var(--pdf-marker-size);
  filter: drop-shadow(0 2px 4px rgba(0, 0, 0, 0.3));
  user-select: none;
  opacity: 0.7;
}

.pdf-inline-marker {
  position: absolute;
  z-index: 102;
  transform: translate(-50%, -50%);
  padding: 0;
  border: 0;
  background: transparent;
  font: inherit;
  cursor: pointer;
}

.pdf-page-canvas {
  /* Only the displayed bitmap changes. Selection and screenshots use the original. */
  filter: var(--paper-filter, none);
  mix-blend-mode: var(--paper-blend, normal);
  display: block;
  width: 100%;
  height: 100%;
  visibility: hidden;
}

.pdf-page-canvas.is-painted {
  visibility: visible;
}

.selection-underline-layer {
  position: absolute;
  inset: 0;
  z-index: 1;
  pointer-events: none;
}

.selection-underline {
  position: absolute;
  height: 2px;
  background: #1974c3;
  border-radius: 1px;
}

.selection-underline.note {
  background: #ad7000;
  margin-top: 2px;
}

.selection-underline.pin {
  background: #d62e3c;
  margin-top: 4px;
}

.pdf-highlight-layer {
  position: absolute;
  inset: 0;
  pointer-events: none;
  z-index: 1;
  opacity: 0.34;
  mix-blend-mode: var(--paper-blend, multiply);
}

.pdf-highlight-rect {
  position: absolute;
  background: var(--reader-mark);
}

.pdf-find-layer {
  position: absolute;
  inset: 0;
  z-index: 2;
  pointer-events: none;
  mix-blend-mode: var(--paper-blend, multiply);
}

.pdf-find-rect {
  position: absolute;
  border-radius: 2px;
  background: var(--paper-match, #ffd0e1);
}

.pdf-source-layer {
  position: absolute;
  inset: 0;
  z-index: 2;
  pointer-events: none;
}

.pdf-source-rect {
  position: absolute;
  box-sizing: border-box;
  border: 1px solid #3c9362;
  border-radius: 2px;
  background: rgb(127 220 166 / 35%);
}

.pdf-link-layer {
  position: absolute;
  inset: 0;
  z-index: 1;
  pointer-events: none;
  mix-blend-mode: var(--paper-blend, multiply);
}

.pdf-link-rect {
  position: absolute;
  box-sizing: border-box;
  padding: 0;
  border: 0;
  border-bottom: 1px solid var(--pdf-link-line);
  background: var(--pdf-link-fill);
}

.pdf-link-rect.hit-only {
  border: 0;
  background: transparent;
}

.pdf-link-rect:focus-visible {
  outline: 2px solid var(--pdf-link-line);
  outline-offset: 1px;
}

.pdf-link-rect.citation {
  --pdf-link-line: #237bd7;
  --pdf-link-fill: rgb(70 157 255 / 20%);
  --pdf-target-fill: rgb(70 157 255 / 38%);
}

.pdf-link-rect.formula {
  --pdf-link-line: #854cce;
  --pdf-link-fill: rgb(154 96 232 / 20%);
  --pdf-target-fill: rgb(154 96 232 / 38%);
}

.pdf-link-rect.jump-target {
  border: 0;
  border-radius: 2px;
  background: var(--pdf-target-fill);
}

.pdf-text-layer-host {
  position: absolute;
  inset: 0;
  z-index: 2;
}

.pdf-text-layer-host :deep(.textLayer) {
  position: absolute;
  left: 0;
  top: 0;
  width: 100%;
  height: 100%;
  pointer-events: auto;
  user-select: text;
  -webkit-user-select: text;
  color: transparent;
  /* PDF.js TextLayer 必需样式 */
  --csstools-color-scheme--light: initial;
  color-scheme: only light;
  text-align: initial;
  inset: 0;
  overflow: clip;
  opacity: 1;
  line-height: 1;
  -webkit-text-size-adjust: none;
  -moz-text-size-adjust: none;
  text-size-adjust: none;
  forced-color-adjust: none;
  transform-origin: 0 0;
  caret-color: CanvasText;
  /* PDF.js TextLayer 字体缩放变量 */
  --scale-round-x: 1px;
  --scale-round-y: 1px;
  --min-font-size: 1;
  --text-scale-factor: calc(var(--total-scale-factor, 1) * var(--min-font-size));
  --min-font-size-inv: calc(1 / var(--min-font-size));
}

.pdf-text-layer-host :deep(.textLayer :is(span, br)) {
  color: transparent;
  position: absolute;
  white-space: pre;
  cursor: text;
  transform-origin: 0% 0%;
  user-select: text;
  -webkit-user-select: text;
}

.pdf-text-layer-host :deep(.textLayer > :not(.markedContent, .endOfContent)),
.pdf-text-layer-host :deep(.textLayer .markedContent span:not(.markedContent)) {
  z-index: 1;
  --font-height: 0;
  font-size: calc(var(--text-scale-factor) * var(--font-height));
  --scale-x: 1;
  --rotate: 0deg;
  transform: rotate(var(--rotate)) scaleX(var(--scale-x)) scale(var(--min-font-size-inv));
}

.pdf-text-layer-host :deep(.markedContent) {
  display: contents;
}

.pdf-text-layer-host :deep(.textLayer ::selection) {
  background: rgba(54, 122, 255, 0.32);
}

.pdf-text-layer-host :deep(.textLayer br::selection) {
  background: transparent;
}

.pdf-text-layer-host :deep(.endOfContent) {
  position: absolute;
  inset: 100% 0 0;
  z-index: 0;
  -webkit-user-select: none;
  user-select: none;
}

.pdf-text-layer-host :deep(.textLayer.selecting .endOfContent) {
  top: 0;
}

.pdf-text-layer-host :deep([data-main-rotation="90"]) {
  transform: rotate(90deg) translateY(-100%);
}

.pdf-text-layer-host :deep([data-main-rotation="180"]) {
  transform: rotate(180deg) translate(-100%, -100%);
}

.pdf-text-layer-host :deep([data-main-rotation="270"]) {
  transform: rotate(270deg) translateX(-100%);
}
</style>