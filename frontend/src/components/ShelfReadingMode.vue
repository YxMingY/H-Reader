<script setup>
import ComposerPicker from './ComposerPicker.vue';
import { pdfReadingMode } from '../composables/usePdfReadingMode.js';
defineProps({ allowed: Boolean, globalChats: Boolean });
defineEmits(['change']);
</script>

<template>
  <ComposerPicker hover title="书架 AI 权限"
    :label="'查阅书架：' + (!allowed || pdfReadingMode === 'disabled' ? '关闭' : pdfReadingMode === 'images' ? '图文' : '文字')">
    <div class="permissions">
      <label><input type="checkbox" :checked="allowed" @change="$emit('change', $event.target.checked)" />{{ globalChats ? '允许查阅所有可访问书库' : '允许查阅当前书库' }}</label>
      <p>开启后，AI 可将{{ globalChats ? '获准书库（含在线共享库）的' : '本库' }}书目和正文片段发送给所选模型。图文模式还可发送页面截图。</p>
      <span>PDF 阅读权限（与书内共用）</span>
      <div class="choices">
        <button v-for="(label, mode) in { disabled: '关闭', allowed: '文字', images: '图文' }" :key="mode"
          type="button" :aria-pressed="pdfReadingMode === mode" @click="pdfReadingMode = mode">{{ label }}</button>
      </div>
    </div>
  </ComposerPicker>
</template>

<style scoped>
.permissions { max-width: 240px; white-space: normal; }
label { display:flex; gap:6px; align-items:center; font-weight:500; }
input { accent-color:var(--reader-accent); }
p, span { font-size:12px; opacity:.76; line-height:1.6; }
.choices { display:grid; grid-template-columns:repeat(3,1fr); padding:3px; margin-top:6px; border-radius:11px; background:var(--reader-group); }
.choices button { justify-content:center; border-radius:8px; }
.choices button[aria-pressed=true] { background:var(--reader-surface); box-shadow:0 1px 4px #1623371a; }
.choices button[aria-pressed=true]::after { content:none; }
</style>
