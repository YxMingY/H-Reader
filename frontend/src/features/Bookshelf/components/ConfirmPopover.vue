<template>
  <div ref="panel" class="sheet confirmation" role="alertdialog" :aria-label="confirm.action || '移到回收站'" @keydown.esc="$emit('close')">
    <div>{{ confirm.label }}</div>
    <footer>
      <button ref="cancel" @click="$emit('close')">取消</button>
      <button class="danger" @click="$emit('close'); confirm.run()">{{ confirm.action || '移到回收站' }}</button>
    </footer>
  </div>
</template>
<script setup>
import { ref, onMounted } from 'vue';
import { place } from './position.js';
const props = defineProps({ confirm:Object });
defineEmits(['close']);
const panel = ref(null), cancel = ref(null);
onMounted(() => {
  place(panel.value, props.confirm);
  cancel.value.focus({ preventScroll:true });
});
</script>
<style scoped>
.confirmation{width:246px;padding:14px;line-height:1.55;overflow-wrap:anywhere;overflow:auto}
footer{display:flex;justify-content:flex-end;gap:6px;margin-top:12px}
button{font:inherit;cursor:pointer;color:inherit;background:transparent;border:0;padding:5px 10px;border-radius:6px}
button:hover{background:var(--reader-group)}
button.danger{color:var(--danger);background:var(--danger-tint)}
button.danger:hover{background:var(--danger-tint)}
</style>
