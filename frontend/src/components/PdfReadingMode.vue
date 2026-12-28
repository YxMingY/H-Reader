<script setup>
import ComposerPicker from './ComposerPicker.vue';
import { computed } from 'vue';
import { pdfReadingMode } from '../composables/usePdfReadingMode.js';

defineProps({ disabled: Boolean });
const modes = [
  { value: 'disabled', label: '关闭', description: '禁止 AI 自行读取 PDF' },
  { value: 'allowed', label: '文字', description: '可搜索和阅读 PDF 文字' },
  { value: 'images', label: '图文', description: '可阅读文字并自行截取 PDF 图片' },
];
const index = computed(() => modes.findIndex(mode => mode.value === pdfReadingMode.value));
</script>

<template>
  <ComposerPicker hover title="AI 权限" :label="'AI 权限：' + modes[index].label" :disabled="disabled">
    <div class="permissions">
      <strong>AI 权限</strong>
      <div class="choices" :style="{ '--index': index }">
        <button v-for="(mode,i) in modes" :key="mode.value" type="button"
          :aria-pressed="index === i" @click="pdfReadingMode = mode.value">{{ mode.label }}</button>
      </div>
      <span>{{ modes[index].description }}</span>
    </div>
  </ComposerPicker>
</template>

<style scoped>
.permissions strong { font-weight: 500; }
.permissions span { font-size: 12px; opacity: .72; }
.choices { position:relative; display:grid; grid-template-columns:repeat(3,1fr); background:var(--reader-group); border:3px solid var(--reader-group); border-radius:11px; margin:10px 0; }
.choices::before { content:''; position:absolute; inset:0 auto 0 0; width:33.333%; transform:translateX(calc(var(--index)*100%)); background:var(--reader-surface); border-radius:8px; box-shadow:0 1px 4px #1623371a; transition:transform .18s; }
.permissions .choices button { position:relative; justify-content:center; background:transparent; }
.permissions .choices button[aria-pressed=true]::after { content:none; }
.permissions .choices button[aria-pressed=true] { font-weight:600; background:transparent; }
</style>
