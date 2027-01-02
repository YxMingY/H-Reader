<script setup>
import { ref, onMounted, onBeforeUnmount } from 'vue';

defineProps({ url: String, background: String });
const emit = defineEmits(['close']);
const scale = ref(1);
const x = ref(0);
const y = ref(0);
let drag;
function reset() {
  scale.value = 1;
  x.value = y.value = 0;
}
function zoom(factor, cx = 0, cy = 0) {
  const next = Math.max(.25, Math.min(12, scale.value * factor));
  x.value = cx + (x.value - cx) * next / scale.value;
  y.value = cy + (y.value - cy) * next / scale.value;
  scale.value = next;
}
function wheel(event) {
  zoom(event.deltaY < 0 ? 1.15 : 1 / 1.15, event.clientX - innerWidth / 2, event.clientY - innerHeight / 2);
}
function start(event) {
  if (event.button !== 0) return;
  event.currentTarget.setPointerCapture(event.pointerId);
  drag = { x: event.clientX - x.value, y: event.clientY - y.value };
}
function move(event) {
  if (!drag) return;
  x.value = event.clientX - drag.x;
  y.value = event.clientY - drag.y;
}
function escape(event) {
  if (event.key === 'Escape') {
    event.stopImmediatePropagation();
    emit('close');
  }
}
const dialog = ref(null);
onMounted(() => {
  dialog.value.showModal();
  window.addEventListener('keydown', escape, true);
});
onBeforeUnmount(() => {
  window.removeEventListener('keydown', escape, true);
  dialog.value.close();
});
</script>

<template>
  <Teleport to="body">
    <dialog ref="dialog" aria-label="查看示意图" @cancel.prevent="emit('close')" @wheel.stop.prevent="wheel">
      <div class="stage" :style="{ backgroundColor: background }" @pointerdown="start" @pointermove="move" @lostpointercapture="drag = null">
        <img :src="url" draggable="false" alt="示意图"
          :style="{ transform: 'translate(' + x + 'px,' + y + 'px) scale(' + scale + ')' }">
      </div>
      <nav>
        <button type="button" aria-label="缩小" @click="zoom(.8)">−</button>
        <button type="button" @click="reset">重置 {{ Math.round(scale * 100) }}%</button>
        <button type="button" aria-label="放大" @click="zoom(1.25)">＋</button>
        <button type="button" @click="emit('close')">关闭</button>
      </nav>
    </dialog>
  </Teleport>
</template>

<style scoped>
dialog { inset: 0; width: 100%; height: 100%; max-width: none; max-height: none; border: none; padding: 0; background: var(--reader-group); overflow: hidden; }
.stage { position: absolute; inset: 0; display: grid; place-items: center; cursor: grab; touch-action: none; }
.stage:active { cursor: grabbing; }
img { width: 90vw; height: 82vh; object-fit: contain; user-select: none; pointer-events: none; }
nav { position: absolute; bottom: 18px; left: 50%; transform: translateX(-50%); display: flex; padding: 5px; background: var(--surface); box-shadow: 0 3px 20px #0002; border-radius: 10px; white-space: nowrap; }
button { background: none; border: 0; color: var(--text-primary); padding: 7px 12px; cursor: pointer; border-radius: 6px; }
button:hover { background: var(--reader-group); }
</style>
