<script setup>
import { ref, watch, onBeforeUnmount } from 'vue';
import { SaveDiagram } from '../../../../bindings/hreader/internal/app/exportservice.js';
import { copyText } from '../composables/chatCopy.js';
import { showNotice } from '../../../composables/useNotice.js';
import { renderDiagram } from '../diagrams/renderers.js';
import { svgPreview } from '../diagrams/svgPreview.js';
import DiagramViewer from './DiagramViewer.vue';

const props = defineProps({ language: String, source: String, state: String });
const url = ref('');
const error = ref('');
const complete = ref(false);
const image = ref(null);
let size;
const expanded = ref(false);
const showSource = ref(false);
const saving = ref(false);

let revision = 0;
let timer;
let lastPreview = '';

function replaceImage(next = '') {
  const previous = url.value;
  url.value = next;
  if (previous) URL.revokeObjectURL(previous);
}

function reset() {
  revision++;
  clearTimeout(timer);
  timer = undefined;
  lastPreview = '';
  expanded.value = showSource.value = false;
  error.value = '';
  complete.value = false;
  replaceImage();
}

onBeforeUnmount(reset);

async function draw(source, preview) {
  const current = ++revision;
  let next;
  try {
    const { svg, width, height } = await renderDiagram(props.language, source);
    if (current !== revision) return;
    next = URL.createObjectURL(new Blob([svg], { type: 'image/svg+xml' }));
    const decoded = new Image();
    decoded.src = next;
    await decoded.decode();
    if (current !== revision) return;
    size = { width, height };
    complete.value = !preview;
    replaceImage(next);
    next = undefined;
  } catch (err) {
    if (current === revision && !preview) {
      expanded.value = false;
      replaceImage();
      error.value = err.message || '无法绘制示意图';
    }
  } finally {
    if (next) URL.revokeObjectURL(next);
  }
}

function previewFrame() {
  timer = undefined;
  const frame = svgPreview(props.source);
  if (!frame || frame === lastPreview) return;
  lastPreview = frame;
  void draw(frame, true);
}

watch(() => [props.state, props.language, props.source], ([state, language, source], previous) => {
  // A partially received closing fence disappears from token.content once recognized.
  const appending = previous?.[0] === 'loading' && previous[1] === language &&
    source.startsWith(previous[2].replace(/(^|\n)[ \t]*[`~]+[ \t]*$/, '$1'));
  if (!appending) reset();
  if (state === 'loading') {
    if (language === 'svg' && timer === undefined) timer = setTimeout(previewFrame, 150);
    return;
  }
  clearTimeout(timer);
  timer = undefined;
  lastPreview = '';
  if (state === 'incomplete') {
    revision++;
    // Cancelled turns may be remounted in an unsaved row outside the chat history.
    error.value = '绘图代码块未闭合';
    if (language === 'svg') previewFrame();
    return;
  }
  void draw(source, false);
}, { immediate: true });

async function save() {
  saving.value = true;
  try {
    const img = image.value;
    const { width, height } = size;
    await img.decode();
    const canvas = document.createElement('canvas');
    canvas.width = width;
    canvas.height = height;
    const ctx = canvas.getContext('2d');
    ctx.fillStyle = 'white';
    ctx.fillRect(0, 0, canvas.width, canvas.height);
    ctx.drawImage(img, 0, 0, width, height);
    if (await SaveDiagram(canvas.toDataURL('image/png').split(',')[1])) showNotice('示意图已保存');
  } catch (err) {
    showNotice('保存失败，请重试');
    console.error(err);
  } finally {
    saving.value = false;
  }
}
</script>

<template>
  <section class="answer-diagram" @click.stop>
    <div v-if="error" role="alert">{{ error }}</div>
    <button v-if="url" type="button" class="drawing" aria-label="放大示意图" @click="expanded = true">
      <img ref="image" :src="url" :alt="language + ' 示意图'" @error="error = '图片加载失败'">
    </button>
    <div v-if="!error && !complete" role="status">正在绘制示意图…</div>
    <div v-if="error || complete" class="actions" :class="{ visible: error || showSource }">
      <button type="button" @click="showSource = !showSource">{{ showSource ? '隐藏源码' : '查看源码' }}</button>
      <button type="button" @click="copyText(source)">复制源码</button>
      <button v-if="complete && !error" type="button" :disabled="saving" @click="save">下载 PNG</button>
    </div>
    <pre v-if="showSource"><code>{{ source }}</code></pre>
    <DiagramViewer v-if="expanded" :url="url" @close="expanded = false" />
  </section>
</template>

<style scoped>
.answer-diagram { position: relative; margin: .85em 0; color: #64748b; font-size: 13px; }
[role=alert] { color: #b45309; }
button { font: inherit; color: inherit; cursor: pointer; border: 0; background: transparent; padding: 4px 6px; }
.drawing { display: block; width: 100%; padding: 0; cursor: zoom-in; background: white; }
.drawing img { display: block; width: 100%; height: auto; max-height: 65vh; object-fit: contain; }
.actions { display: flex; position: absolute; top: 0; right: 0; opacity: 0; background: #fffffff5; border-radius: 6px; box-shadow: 0 1px 6px #0002; font-size: 12px; }
.actions.visible { position: static; width: fit-content; box-shadow: none; }
.actions.visible, section:hover .actions, section:focus-within .actions { opacity: 1; }
.actions button:hover { color: #2563eb; }
pre { overflow: auto; max-height: 18em; }
@media (hover: none) { .actions { opacity: 1; position: static; } }
</style>
