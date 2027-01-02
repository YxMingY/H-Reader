<script setup>
import { computed } from 'vue'
import { state } from './devices'

defineProps({ syncFeedback: Boolean, hasUpdate: Boolean })
const emit = defineEmits(['feedback-end'])
const count = computed(() => Object.keys(state.value.peers ?? {}).filter(id => state.value.online?.[id]).length)
const label = computed(() => state.value.online
  ? `设置 · 已连接 ${count.value} 台设备`
  : '设置')
</script>

<template>
  <button
    class="btn-icon btn-square settings-btn"
    :title="hasUpdate ? label + ' · 有新版本' : label"
    :aria-label="hasUpdate ? label + ' · 有新版本' : label"
  >
    <svg
      viewBox="0 0 24 24"
      aria-hidden="true"
      :class="{ online: count > 0, 'sync-feedback': syncFeedback }"
      @animationend="emit('feedback-end')"
      @animationcancel="emit('feedback-end')"
    >
      <path d="M12 8.5a3.5 3.5 0 1 0 0 7 3.5 3.5 0 0 0 0-7Z"/>
      <path d="M9.7 2.8h4.6l.5 2.6 1.5.9 2.5-.9 2.3 4-2 1.7v1.8l2 1.7-2.3 4-2.5-.9-1.5.9-.5 2.6H9.7l-.5-2.6-1.5-.9-2.5.9-2.3-4 2-1.7v-1.8l-2-1.7 2.3-4 2.5.9 1.5-.9.5-2.6Z"/>
    </svg>
    <span v-if="hasUpdate" class="update-dot" aria-hidden="true" />
  </button>
</template>

<style scoped>
.settings-btn { position: relative; }
.update-dot {
  position: absolute;
  right: 2px;
  top: 2px;
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: var(--reader-accent);
  box-shadow: 0 0 0 2px var(--header-bg);
}
.settings-btn svg {
  width: 20px;
  height: 20px;
  color: var(--text-secondary);
  fill: none;
  stroke: currentColor;
  stroke-width: 1.65;
  stroke-linejoin: round;
}

.settings-btn svg.online {
  color: var(--device-connected);
}

.settings-btn svg.sync-feedback {
  transform-origin: center;
  animation: sync-complete 1s ease-in-out;
}

@keyframes sync-complete {
  0% { stroke: var(--device-sync); transform: rotate(0deg); }
  75% { stroke: var(--device-sync); }
  100% { stroke: currentColor; transform: rotate(var(--sync-turn, 1turn)); }
}

@media (prefers-reduced-motion: reduce) {
  .settings-btn svg.sync-feedback { --sync-turn: 0deg; }
}
</style>
