<script setup>
import { ref, watch, onScopeDispose, nextTick } from 'vue';

const props = defineProps({ text: String, active: Boolean, elapsed: Number });
const expanded = ref(false);
const seconds = ref(0);
const body = ref(null);
let timer;
let accumulated = 0;
let started;
watch(() => props.active, active => {
  clearInterval(timer);
  expanded.value = active;
  if (active) {
    started = Date.now();
    timer = setInterval(() => { seconds.value = Math.floor((accumulated + Date.now() - started) / 1000); }, 1000);
  } else if (started != null) {
    accumulated += Date.now() - started;
    started = null;
  }
}, { immediate: true });
watch(() => props.text, async () => {
  const el = body.value;
  if (!props.active || !el || el.scrollHeight - el.scrollTop - el.clientHeight > 32) return;
  await nextTick();
  el.scrollTop = el.scrollHeight;
});
onScopeDispose(() => clearInterval(timer));
</script>

<template>
  <div class="thinking">
    <button type="button" :aria-expanded="expanded" @click="expanded = !expanded">
      <span aria-hidden="true">{{ expanded ? '▾' : '▸' }}</span>
      {{ active ? '正在思考' : '已思考' }} · {{ active ? seconds : Math.floor((elapsed || accumulated) / 1000) }} 秒
    </button>
    <div v-if="expanded" ref="body" class="thoughts">{{ text }}</div>
  </div>
</template>

<style scoped>
.thinking { color: color-mix(in srgb, var(--reader-ink) 72%, var(--reader-surface)); margin: 4px 0 10px; font-size: 13px; }
.thinking button { border: 0; padding: 3px 0; color: inherit; background: transparent; cursor: pointer; font: inherit; }
.thinking button:hover { color: var(--reader-accent); }
.thoughts { margin-top: 5px; padding: 0 10px; border-left: 2px solid var(--reader-line); white-space: pre-wrap; overflow-wrap: anywhere; max-height: min(28vh, 220px); overflow-y: auto; line-height: 1.7; }
</style>
