<script setup>
import { computed, ref, watch } from 'vue';
import { pdfSourceLabel, sourceIcons } from '../composables/pdfSourceLabel.js';

const props = defineProps({ sources: { type: Array, required: true }, documentId: String });
defineEmits(['locate']);
const expanded = ref(false);
watch(() => props.sources, () => { expanded.value = false; });
const visible = computed(() => (expanded.value ? props.sources : props.sources.slice(0, 4)).map(source => {
  const icon = sourceIcons[source.sourceType];
  const label = (source.shelfName ? source.shelfName + ' · ' : '') +
    (source.bookTitle ? '《' + source.bookTitle + '》 · ' : '') + pdfSourceLabel(source);
  return { source, icon, label, title: [icon?.name, label, source.id].filter(Boolean).join(' · ') };
}));
</script>

<template>
  <div class="pdf-message-sources">
    <button v-for="{ source, icon, label, title } in visible" :key="source.id"
      class="pdf-source-link" type="button" :title="title" :aria-label="title"
      :disabled="!source.shelfId && (!documentId || source.documentId !== documentId)" @click="$emit('locate', source)">
      <svg v-if="icon" viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor"
        stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
        <path :d="icon.path" />
      </svg>
      <span>{{ label }}</span><span class="pdf-source-id">{{ source.id }}</span>
    </button>
    <button v-if="sources.length > 4" class="pdf-source-link" type="button"
      :aria-expanded="expanded" @click="expanded = !expanded">
      {{ expanded ? '收起来源 ▴' : `展开其余 ${sources.length - 4} 个来源 ▾` }}
    </button>
  </div>
</template>

<style scoped>
.pdf-message-sources {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 12px;
  margin-top: 8px;
}

.pdf-source-link {
  display: inline-flex;
  align-items: center;
  max-width: 100%; overflow-wrap: anywhere; text-align: left;
  gap: 5px;
  padding: 2px 0;
  border: 0;
  border-radius: 2px;
  background: transparent;
  color: var(--success);
  font: inherit;
  font-size: 12px;
  cursor: pointer;
}

.pdf-source-link:hover:not(:disabled) span:first-of-type,
.pdf-source-link:focus-visible span:first-of-type {
  text-decoration: underline;
  text-underline-offset: 3px;
}

.pdf-source-link:focus-visible {
  outline: 2px solid currentColor;
  outline-offset: 3px;
}

.pdf-source-link:disabled {
  opacity: .55;
  cursor: default;
}

.pdf-source-id {
  opacity: .75;
  font-size: 11px;
}


</style>
