<script setup>
import { pdfReadingMode } from '../composables/usePdfReadingMode.js';

defineProps({ disabled: Boolean });
</script>

<template>
  <label class="pdf-reading-mode">
    AI 阅读 PDF
    <select v-model="pdfReadingMode" :disabled="disabled">
      <option value="disabled">禁止</option>
      <option value="allowed">允许</option>
      <option value="encouraged">鼓励</option>
    </select>
  </label>
</template>

<style scoped>
.pdf-reading-mode {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  white-space: nowrap;
}

select {
  appearance: none;
  box-sizing: border-box;
  min-inline-size: 5.5em;
  min-block-size: 24px;
  padding: 2px 22px 2px 7px;
  border: 1px solid var(--border-color, #d8e0e9);
  border-radius: 6px;
  background: #fff url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='10' height='10' viewBox='0 0 10 10'%3E%3Cpath fill='none' stroke='%23536278' stroke-linecap='round' stroke-linejoin='round' stroke-width='1.25' d='m2 4 3 3 3-3'/%3E%3C/svg%3E") no-repeat right 7px center;
  font: inherit;
  color: var(--text-primary, #202731);
  cursor: pointer;
}

select:hover:enabled {
  border-color: #9eafc2;
}

select:focus-visible {
  outline: 2px solid var(--accent-color, #007acc);
  outline-offset: 1px;
}

select:disabled {
  opacity: 0.6;
  cursor: default;
}

@media (forced-colors: active) {
  select {
    appearance: auto;
    background-image: none;
    padding-inline-end: 4px;
  }
}
</style>
