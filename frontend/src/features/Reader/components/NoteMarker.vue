<script>
import { useTools } from '../../ChatPanel/composables/useTools';

const { renderMarkdown } = useTools();
</script>

<script setup>
import PanelHandles from './PanelHandles.vue';
import { useFloatingPanel } from '../composables/useFloatingPanel.js';
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue';

const props = defineProps({
  note: { type: Object, required: true },
  editing: Boolean,
  draft: { type: String, default: '' },
  saving: Boolean,
  canSaveCopy: Boolean,
  error: { type: String, default: '' },
});
const emit = defineEmits(['edit', 'save', 'save-copy', 'update:draft', 'contextmenu', 'open-conversation']);

const marker = ref(null);
const popup = ref(null);
const textarea = ref(null);
const reading = ref(false);
const keepReading = ref(false);
const { position, placePopup, start, reset, panelEvents } = useFloatingPanel(
  popup, 'note', () => marker.value?.getBoundingClientRect(),
  () => { keepReading.value = true; },
);
const visible = computed(() => props.editing || reading.value || keepReading.value);
const renderedNote = computed(() => renderMarkdown(props.note.text || '空笔记'));
let hideTimeout;

function showReading() {
  clearTimeout(hideTimeout);
  if (!props.editing) reading.value = true;
}

function hideReading() {
  clearTimeout(hideTimeout);
  hideTimeout = setTimeout(() => { reading.value = false; }, 120);
}

function edit() {
  clearTimeout(hideTimeout);
  reading.value = false;
  emit('edit', props.note);
}

function toggleEditing() {
  if (props.editing) {
    keepReading.value = true;
    emit('save');
  } else {
    edit();
  }
}

function editFromContent(event) {
  if (!event.target.closest('a')) edit();
}

function handleOutsidePointerDown(event) {
  if (popup.value?.contains(event.target) || marker.value?.contains(event.target)) return;
  keepReading.value = false;
  reading.value = false;
}

function openContext(event) {
  reading.value = false;
  keepReading.value = false;
  emit('contextmenu', event, props.note);
}

function closeNote() {
  clearTimeout(hideTimeout);
  keepReading.value = reading.value = false;
  if (props.editing) emit('save');
}

watch(visible, async (open) => {
  if (open) {
    document.addEventListener('pointerdown', handleOutsidePointerDown, true);
    await nextTick();
    placePopup();
  } else {
    document.removeEventListener('pointerdown', handleOutsidePointerDown, true);
  }
}, { immediate: true });

watch(() => props.editing, async (editing) => {
  if (editing) {
    reading.value = false;
  }
  await nextTick();
  placePopup();
  if (editing) textarea.value?.focus();
}, { immediate: true });
watch(() => props.error, placePopup, { flush: 'post' });
onBeforeUnmount(() => {
  clearTimeout(hideTimeout);
  document.removeEventListener('pointerdown', handleOutsidePointerDown, true);
});
</script>

<template>
  <button
    ref="marker"
    type="button"
    class="pdf-note-marker pdf-page-marker"
    :style="{ left: `${note.x * 100}%`, top: `${note.y * 100}%` }"
    aria-label="笔记"
    :aria-expanded="visible"
    :data-note-editing="editing ? 'true' : undefined"
    @pointerenter="showReading"
    @pointerleave="hideReading"
    @focus="showReading"
    @blur="hideReading"
    @click.stop="toggleEditing"
    @contextmenu.prevent.stop="openContext"
  ><span class="pdf-marker-icon" aria-hidden="true">✏️</span></button>
  <Teleport to="body">
    <div
      v-if="visible"
      ref="popup"
      class="pdf-note-popup"
      :style="position"
      v-on="panelEvents"
      :class="{ 'panel-sized': position.height, 'pdf-note-editor': editing }"
      @pointerenter="showReading"
      @pointerleave="hideReading"
    >
      <PanelHandles @resize="start" />
      <header class="panel-grip" title="拖动移动，双击恢复默认大小和位置" @pointerdown="start" @dblclick="reset">
        <strong>笔记</strong>
        <button type="button" aria-label="关闭笔记" :disabled="saving" @click="closeNote">×</button>
      </header>
      <template v-if="editing">
        <textarea
          ref="textarea"
          aria-label="编辑笔记"
          placeholder="输入笔记"
          :value="draft"
          :readonly="saving"
          @input="emit('update:draft', $event.target.value)"
        />
        <div v-if="error" class="note-error" role="alert">{{ error }}</div>
        <button v-if="canSaveCopy && draft.trim()" type="button" class="note-action" :disabled="saving" @click="emit('save-copy')">另存为新笔记</button>
      </template>
      <div v-else class="note-content" v-html="renderedNote" @click="editFromContent"></div>
      <button
        v-if="note.inlineConversationId"
        type="button"
        class="note-action"
        :disabled="saving"
        @click="reading = false; keepReading = false; emit('open-conversation', note)"
      >查看原问答</button>
    </div>
  </Teleport>
</template>

<style scoped>
.pdf-note-marker {
  position: absolute;
  z-index: 101;
  transform: translate(-50%, -50%);
  padding: 0;
  border: 0;
  background: transparent;
  font: inherit;
  cursor: pointer;
}

.pdf-note-popup {
  position: fixed;
  z-index: 10001;
  box-sizing: border-box;
  display: flex;
  flex-direction: column;
  overflow: hidden;
  max-width: calc(100vw - 16px);
  max-height: calc(100vh - 16px);
  width: min(280px, calc(100vw - 16px));
  padding: 8px;
  border: 1px solid var(--reader-highlight-line);
  border-radius: 8px;
  background: var(--surface-raised);
  color: var(--text-primary);
  box-shadow: 0 4px 18px rgb(0 0 0 / 18%);
}

.panel-grip {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding-left: 6px;
  color: var(--reader-highlight-ink);
  font-size: 13px;
}
.panel-grip button {
  background: transparent;
  border: 0;
  cursor: pointer;
  font-size: 18px;
  color: inherit;
  width: 26px;
  height: 26px;
}
.panel-grip button:hover { background: var(--reader-tint); border-radius: 4px; }
.panel-sized :is(.note-content, textarea) { flex: 1; min-height: 0; max-height: none; }
.note-action { align-self: flex-start; }
.pdf-note-popup textarea,
.note-content {
  box-sizing: border-box;
  width: 100%;
  padding: 6px;
  border: 0;
  background: transparent;
  color: inherit;
  font: 14px/1.5 system-ui, sans-serif;
  text-align: left;
}

.pdf-note-popup textarea {
  display: block;
  height: min(110px, 45vh);
  resize: none;
}

.note-content {
  display: block;
  max-height: min(180px, 45vh);
  overflow: auto;
  overflow-wrap: anywhere;
  cursor: text;
}

.note-content :deep(:is(h1, h2, h3)) {
  margin: 1em 0 0.5em;
  line-height: 1.4;
}

.note-content :deep(h1) {
  font-size: 1.5em;
}

.note-content :deep(h2) {
  font-size: 1.3em;
}

.note-content :deep(h3) {
  font-size: 1.15em;
}

.note-content :deep(> :first-child) {
  margin-top: 0;
}

.note-content :deep(> :last-child) {
  margin-bottom: 0;
}

.note-content :deep(pre),
.note-content :deep(.katex-display) {
  overflow-x: auto;
}

.note-action {
  margin: 4px 6px 0;
  padding: 4px 7px;
  border: 1px solid var(--reader-highlight-line);
  border-radius: 5px;
  background: var(--reader-tint);
  color: var(--reader-highlight-ink);
  cursor: pointer;
}

.note-error {
  overflow: auto;
  padding: 4px 6px;
  color: var(--danger);
  overflow-wrap: anywhere;
}
</style>
