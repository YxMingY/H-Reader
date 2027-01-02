<template>
  <Teleport to="body">
    <aside v-if="status" class="export-status" role="status">
      <div>
        <strong>{{ status.stage }}</strong>
        <span v-if="status.total"> {{ status.done }} / {{ status.total }}</span>
        <button v-if="exporting" type="button" @click="cancelExport">取消</button>
        <button v-else type="button" @click="status = null">关闭</button>
      </div>
      <progress v-if="exporting" :value="status.total ? status.done : undefined" :max="status.total || 1" />
      <p v-if="status.detail">{{ status.detail }}</p>
    </aside>
  </Teleport>
</template>
<script setup>
import { status, exporting, cancelExport } from './export.js';
</script>
<style scoped>
.export-status {
  position: fixed; bottom: 20px; right: 20px; z-index: 100000;
  width: min(350px, 85vw); padding: 16px; border-radius: 12px;
  background: var(--surface); color: var(--text-primary); box-shadow: 0 5px 30px #12274633;
  border: 1px solid var(--border-color); font-size: 14px;
}
.export-status div { display: flex; align-items: center; gap: 8px; }
button { margin-left: auto; cursor: pointer; background: transparent; border: 0; color: var(--accent-color); }
progress { margin-top: 12px; width: 100%; }
p { overflow-wrap: anywhere; user-select: text; margin: 8px 0 0; font-size: 13px; }
</style>
