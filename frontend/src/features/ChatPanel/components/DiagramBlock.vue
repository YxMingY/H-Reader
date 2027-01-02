<script setup>
import { ref, watch, onBeforeUnmount } from 'vue';
import { SaveDiagram } from '../../../../bindings/hreader/internal/app/exportservice.js';
import { copyText } from '../composables/chatCopy.js';
import { showNotice } from '../../../composables/useNotice.js';
import { readingTheme } from '../../../composables/useReadingTheme.js';
import { renderDiagram } from '../diagrams/renderers.js';
import { svgPreview } from '../diagrams/svgPreview.js';
import DiagramViewer from './DiagramViewer.vue';

const props = defineProps({ language: String, source: String, state: String });
const url = ref('');
const background = ref();
const error = ref('');
const complete = ref(false);
const drawing = ref(null);
const ratio = ref('');
let image;
let size;
const expanded = ref(false);
const showSource = ref(false);
const saving = ref(false);
const trigger = ref(null);
const menu = ref(null);
const open = ref(false);

function closeMenu(restore = true) {
  open.value = false;
  if (restore) trigger.value?.focus({ preventScroll: true });
}

function positionMenu() {
  const el = menu.value;
  const button = trigger.value.getBoundingClientRect();
  const frame = drawing.value.getBoundingClientRect();
  const margin = 8;
  const width = el.offsetWidth;
  const height = el.offsetHeight;
  const right = Math.max(frame.right, button.right) + margin;
  const left = Math.min(frame.left, button.left) - width - margin;
  let x = button.right - width;
  let y = button.bottom + 4;
  if (right + width <= window.innerWidth - margin || left >= margin) {
    x = right + width <= window.innerWidth - margin ? right : left;
    y = button.top;
  } else if (button.top >= height + margin + 4) {
    y = button.top - height - 4;
  } else if (frame.bottom + height + margin * 2 <= window.innerHeight) {
    y = frame.bottom + margin;
  }
  el.style.left = Math.max(margin, Math.min(x, window.innerWidth - width - margin)) + 'px';
  el.style.top = Math.max(margin, Math.min(y, window.innerHeight - height - margin)) + 'px';
}

function navigate(event) {
  const step = { ArrowUp: -1, ArrowDown: 1 }[event.key];
  if (!step) return;
  event.preventDefault();
  const items = [...menu.value.querySelectorAll('button:enabled')];
  items[(items.indexOf(document.activeElement) + step + items.length) % items.length].focus();
}

watch(menu, (el, _, onCleanup) => {
  if (!el) return;
  positionMenu();
  el.querySelector('button').focus({ preventScroll: true });
  function outside(event) {
    if (!el.contains(event.target) && !trigger.value?.contains(event.target)) closeMenu(false);
  }
  function escape(event) {
    if (event.key !== 'Escape') return;
    event.stopPropagation();
    closeMenu();
  }
  document.addEventListener('pointerdown', outside, true);
  window.addEventListener('keydown', escape, true);
  window.addEventListener('resize', positionMenu);
  window.addEventListener('scroll', positionMenu, true);
  onCleanup(() => {
    document.removeEventListener('pointerdown', outside, true);
    window.removeEventListener('keydown', escape, true);
    window.removeEventListener('resize', positionMenu);
    window.removeEventListener('scroll', positionMenu, true);
  });
}, { flush: 'post' });

let revision = 0;
let timer;
let lastPreview = '';
let renderedSvg = '';
let readingSize = false;
let active;
let pending;

function replaceImage(next = '') {
  const previous = url.value;
  url.value = next;
  if (previous) URL.revokeObjectURL(previous);
}

function reset() {
  revision++;
  clearTimeout(timer);
  timer = undefined;
  active = pending = undefined;
  lastPreview = '';
  renderedSvg = '';
  readingSize = false;
  ratio.value = '';
  image = size = undefined;
  background.value = undefined;
  drawing.value?.replaceChildren();
  expanded.value = showSource.value = false;
  error.value = '';
  complete.value = false;
  replaceImage();
}

onBeforeUnmount(reset);

function paint(decoded, width, height) {
  const frame = drawing.value;
  if (props.language !== 'svg') {
    frame.replaceChildren(decoded);
    return;
  }
  let canvas = frame.firstElementChild;
  if (!canvas || canvas.width !== width || canvas.height !== height) {
    canvas = document.createElement('canvas');
    canvas.width = width;
    canvas.height = height;
  }
  // Replace transparent pixels too, without clearing the visible frame first.
  const ctx = canvas.getContext('2d');
  ctx.globalCompositeOperation = 'copy';
  ctx.drawImage(decoded, 0, 0, width, height);
  if (!canvas.parentNode) frame.replaceChildren(canvas);
}

async function draw(source, preview) {
  // Let the current decode finish. Only the newest waiting frame is useful.
  if (active) {
    pending = { source, preview };
    return;
  }
  const current = revision;
  active = true;
  let next;
  try {
    const { svg, width, height, background: paper } = await renderDiagram(props.language, source);
    if (current !== revision) return;
    if (svg !== renderedSvg) {
      next = URL.createObjectURL(new Blob([svg], { type: 'image/svg+xml' }));
      const decoded = new Image();
      decoded.alt = props.language + ' 示意图';
      decoded.src = next;
      await decoded.decode();
      if (current !== revision) return;
      paint(decoded, width, height);
      size = { width, height };
      ratio.value = width + ' / ' + height;
      image = decoded;
      renderedSvg = svg;
      replaceImage(next);
      next = undefined;
    }
    background.value = paper;
    complete.value = !preview && props.state === 'ready';
  } catch (err) {
    if (current === revision && !preview && props.state === 'ready') {
      complete.value = false;
      error.value = err.message || '无法绘制示意图';
    }
  } finally {
    if (next) URL.revokeObjectURL(next);
    if (current === revision) {
      active = false;
      const queued = pending;
      pending = undefined;
      if (queued) void draw(queued.source, queued.preview);
    }
  }
}

async function reserveSpace() {
  // Use the same dimensions as the final image as soon as the root is available.
  const root = /^\s*(?:<\?xml[^?]*\?>\s*)?(<svg(?=[\s>])(?:[^"'>]|"[^"]*"|'[^']*')*>)/.exec(props.source);
  if (!root || root[1].endsWith('/>')) return;
  const current = revision;
  readingSize = true;
  try {
    const { width, height } = await renderDiagram('svg', root[1] + '</svg>');
    if (current === revision && !image) ratio.value = width + ' / ' + height;
  } catch {
    // Keep the placeholder until the first validated frame supplies dimensions.
  }
}

function previewFrame() {
  timer = undefined;
  const frame = svgPreview(props.source);
  if (!frame) {
    if (!readingSize && !ratio.value) void reserveSpace();
    return;
  }
  if (frame === lastPreview) return;
  lastPreview = frame;
  void draw(frame, true);
}

watch(() => [props.state, props.language, props.source], ([state, language, source], previous) => {
  open.value = false;
  // A partially received closing fence disappears from token.content once recognized.
  const appending = previous?.[1] === language && (previous[0] === 'loading' ||
    (language === 'svg' && previous[0] === 'ready' && state === 'loading')) &&
    source.startsWith(previous[2].replace(/(^|\n)[ \t]*[`~]+[ \t]*$/, '$1'));
  if (!appending) reset();
  error.value = '';
  complete.value = false;
  if (state === 'loading') {
    if (pending && !pending.preview) pending = undefined;
    if (language === 'svg' && timer === undefined) timer = setTimeout(previewFrame, 150);
    return;
  }
  clearTimeout(timer);
  timer = undefined;
  if (state === 'incomplete') {
    // Cancelled turns may be remounted in an unsaved row outside the chat history.
    error.value = '绘图代码块未闭合';
    if (language === 'svg') previewFrame();
    return;
  }
  void draw(source, false);
}, { immediate: true });

// Keep the previous image (and zoom level) until its replacement has decoded.
watch(readingTheme, () => {
  if (props.language !== 'mermaid' || props.state !== 'ready') return;
  error.value = '';
  void draw(props.source, false);
}, { flush: 'post' });

async function save() {
  saving.value = true;
  try {
    const img = image;
    const paper = background.value;
    const { width, height } = size;
    await img.decode();
    const canvas = document.createElement('canvas');
    canvas.width = width;
    canvas.height = height;
    const ctx = canvas.getContext('2d');
    ctx.fillStyle = paper ?? 'white';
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
  <section class="answer-diagram" :class="{ 'svg-diagram': language === 'svg' }" @click.stop>
    <div class="frame" :class="{ failed: error }">
      <div v-if="error" role="alert">{{ error }}</div>
      <button v-show="language === 'svg' || url" ref="drawing" type="button" class="drawing"
        :style="{ backgroundColor: background, aspectRatio: ratio || '16 / 9' }" :disabled="!url"
        aria-label="放大示意图" @click="expanded = true"></button>
      <button v-if="error || complete" ref="trigger" type="button" class="more"
        aria-label="示意图更多操作" title="更多操作" :aria-expanded="open"
        @click="open ? closeMenu() : open = true">⋯</button>
    </div>
    <div v-if="!error && !complete" role="status">正在绘制示意图…</div>
    <Teleport to="body">
      <div v-if="open" ref="menu" class="actions" role="group" aria-label="示意图操作"
        @focusout="$event.relatedTarget && !$event.currentTarget.contains($event.relatedTarget) && closeMenu(false)"
        @keydown.stop="navigate" @click.stop="closeMenu()">
        <button type="button" @click="showSource = !showSource">{{ showSource ? '隐藏源码' : '查看源码' }}</button>
        <button type="button" @click="copyText(source)">复制源码</button>
        <button v-if="complete && !error" type="button" :disabled="saving" @click="save">下载 PNG</button>
      </div>
    </Teleport>
    <pre v-if="showSource"><code>{{ source }}</code></pre>
    <DiagramViewer v-if="expanded" :url="url" :background="background" @close="expanded = false" />
  </section>
</template>

<style scoped>
.answer-diagram { position: relative; margin: .85em 0; color: var(--text-secondary); font-size: 13px; }
/* The chat bubble normally shrinks to its contents. Reserve the full drawing
   width before the first image contributes its intrinsic size. */
:global(.chat-message.assistant:has(.svg-diagram)) { width: 100%; }
.svg-diagram:has(.more):not(:has(pre, [role=alert])) { padding-bottom: 1lh; }
.frame { position: relative; }
[role=alert] { color: var(--warning); padding-right: 32px; min-height: 28px; }
button { font: inherit; color: inherit; cursor: pointer; border: 0; background: transparent; padding: 4px 6px; }
.drawing { display: block; width: 100%; max-height: 65vh; padding: 0; cursor: zoom-in; background: var(--surface); }
.drawing:disabled { cursor: default; }
.drawing :deep(img), .drawing :deep(canvas) { display: block; width: 100%; height: 100%; object-fit: contain; }
.more {
  position: absolute; top: 4px; right: 4px; width: 24px; height: 24px;
  display: grid; place-items: center; padding: 0; font: bold 18px/1 system-ui;
  background: var(--surface-raised); border-radius: 6px; box-shadow: 0 1px 6px #0002;
  opacity: 0; pointer-events: none;
}
.frame:hover .more, .frame:focus-within .more, .more[aria-expanded=true], .failed .more {
  opacity: 1; pointer-events: auto;
}
.actions {
  position: fixed; z-index: 10100; display: grid; width: min(120px, calc(100vw - 16px));
  max-height: calc(100vh - 16px); overflow: auto; box-sizing: border-box; padding: 4px;
  background: var(--reader-surface); color: var(--reader-ink); border: 1px solid var(--reader-line);
  border-radius: 9px; box-shadow: var(--reader-popover-shadow); font: 13px/18px system-ui, sans-serif;
}
.actions button { text-align: left; padding: 7px 9px; border-radius: 5px; }
.actions button:hover, .actions button:focus-visible, .more:hover { background: var(--reader-tint); color: var(--reader-active); }
pre { overflow: auto; max-height: 18em; }
@media (hover: none) { .more { opacity: 1; pointer-events: auto; width: 32px; height: 32px; } }
</style>
