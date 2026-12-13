<template>
  <dialog ref="dialog" class="update-dialog" aria-labelledby="update-title" @cancel.prevent="dismiss">
    <h3 id="update-title">{{ update.version ? `发现新版本 ${update.version}` : '更新失败' }}</h3>
    <p v-if="update.currentVersion">当前版本 {{ update.currentVersion }}</p>
    <p v-if="update.installing" role="status">正在下载并校验安装包，完成后 H-Reader 会重启。</p>
    <p v-else-if="update.canInstall">更新将自动下载安装，随后重启 H-Reader。</p>
    <p v-else-if="update.version">当前安装方式暂无可用的自动更新包。</p>
    <p v-if="update.installError" class="update-error" role="alert">{{ update.installError }}</p>
    <div class="update-actions">
      <button v-if="update.releaseURL && !update.canInstall" type="button" @click="$emit('release')">打开 Release</button>
      <button type="button" autofocus :disabled="update.installing" @click="dismiss">{{ update.version ? '暂不更新' : '关闭' }}</button>
      <button v-if="update.canInstall" class="update-primary" type="button" :disabled="update.installing" @click="$emit('install')">更新</button>
    </div>
  </dialog>
</template>

<script setup>
import { ref, watch } from 'vue';

const props = defineProps({ open: Boolean, update: { type: Object, required: true } });
const emit = defineEmits(['dismiss', 'install', 'release']);
const dialog = ref(null);

watch(() => props.open, (open) => {
  if (open) dialog.value.showModal();
  else dialog.value.close();
}, { flush: 'post' });

function dismiss() {
  if (!props.update.installing) emit('dismiss');
}
</script>

<style scoped>
.update-dialog {
  width: min(28rem, calc(100% - 2rem));
  padding: 1.5rem;
  color: #17263d;
  background: #fff;
  border: 1px solid #d7dfea;
  border-radius: 12px;
  box-sizing: border-box;
}
.update-dialog::backdrop { background: #17263d70; }
.update-dialog h3 { margin: 0 0 0.75rem; }
.update-dialog p { margin: 0 0 0.75rem; overflow-wrap: anywhere; }
.update-error { color: #a32c2c; }
.update-actions { display: flex; flex-wrap: wrap; justify-content: flex-end; gap: 0.5rem; margin-top: 1rem; }
.update-actions button { padding: 0.4rem 0.75rem; border: 1px solid #cdd8e8; border-radius: 6px; background: #f6f8fb; color: inherit; }
.update-actions .update-primary { background: #2459a7; border-color: #2459a7; color: #fff; }
.update-actions button:disabled { opacity: 0.6; }
</style>
