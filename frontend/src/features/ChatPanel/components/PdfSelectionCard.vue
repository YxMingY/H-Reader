<template>
  <div class="pdf-selection" :class="{ compact }" @keydown.esc="expanded = false">
    <div class="selection-header">
      <button
        v-if="compact"
        type="button"
        class="selection-preview"
        :aria-expanded="expanded"
        :title="previewText"
        @click="expanded = !expanded"
      >
        <svg viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="1.5" aria-hidden="true">
          <path d="M5 2.5h6l4 4v11H5z"/><path d="M11 2.5v4h4M7.5 10h5M7.5 13h5"/>
        </svg>
        <span class="selection-page">{{ pageLabel }}</span>
        <span class="selection-snippet">{{ anchor.quote || '已选择 PDF 位置' }}</span>
        <svg class="selection-chevron" :class="{ expanded }" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" aria-hidden="true"><path d="m4 6 4 4 4-4"/></svg>
      </button>
      <span v-else class="selection-page">{{ pageLabel }} · 引用原文</span>
      <button v-if="removable" class="selection-remove" type="button" aria-label="移除 PDF 选区" title="移除选区" @click="$emit('remove')">
        <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" aria-hidden="true"><path d="m4 4 8 8M12 4l-8 8"/></svg>
      </button>
    </div>
    <blockquote v-if="!compact || expanded" class="selection-quote">{{ anchor.quote || '已选择 PDF 位置，没有选中文字。' }}</blockquote>
  </div>
</template>

<script setup>
import { computed, ref } from 'vue';

const props = defineProps({
  anchor: { type: Object, required: true },
  compact: { type: Boolean, default: false },
  removable: { type: Boolean, default: false },
});
defineEmits(['remove']);
const expanded = ref(false);
const pageLabel = computed(() => {
  const pages = [...new Set((props.anchor.regions || []).map(region => region.page))];
  return pages.length ? `第 ${pages.join('、')} 页` : 'PDF 选区';
});
const previewText = computed(() => `${pageLabel.value}\n${props.anchor.quote || '已选择 PDF 位置，没有选中文字。'}`);
</script>

<style scoped>
.pdf-selection {
  min-width: 0;
  padding: 9px 11px;
  border-left: 2px solid var(--border-color);
  border-radius: 0 7px 7px 0;
  background: rgba(109, 151, 129, .07);
  color: var(--text-primary);
}
.selection-header { display: flex; align-items: center; gap: 6px; min-width: 0; }
.selection-page { flex-shrink: 0; font-size: 11px; font-weight: 500; color: var(--text-secondary); }
.selection-quote {
  margin: 5px 0 0;
  max-height: 160px;
  overflow: auto;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  font-size: 12px;
  line-height: 1.65;
}
.compact { margin: 8px 10px 0; padding: 4px 5px 4px 8px; border: 1px solid var(--border-color); border-radius: 8px; background: var(--reader-group); }
.selection-preview {
  display: flex;
  align-items: center;
  gap: 7px;
  min-width: 0;
  flex: 1;
  padding: 3px 0;
  border: 0;
  background: transparent;
  color: inherit;
  text-align: left;
  cursor: pointer;
}
.selection-preview > svg { flex-shrink: 0; width: 16px; height: 16px; color: var(--text-secondary); }
.selection-snippet { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: 12px; color: var(--text-secondary); }
.selection-preview .selection-chevron { width: 13px; height: 13px; margin-left: auto; transition: transform .15s; }
.selection-chevron.expanded { transform: rotate(180deg); }
.selection-remove { display: grid; place-items: center; flex-shrink: 0; width: 24px; height: 24px; border: 0; border-radius: 5px; background: transparent; color: var(--text-secondary); cursor: pointer; }
.selection-remove svg { width: 14px; height: 14px; }
.selection-remove:hover { background: var(--reader-tint); color: var(--text-primary); }
.selection-preview:focus-visible, .selection-remove:focus-visible { outline: 2px solid var(--accent-color); outline-offset: 2px; }
</style>
