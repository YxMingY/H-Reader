<script setup>
import { notice } from '../composables/useNotice';
</script>

<template>
  <Teleport to="body">
    <div class="notice-region" role="status" aria-live="polite" aria-atomic="true">
      <Transition name="notice">
        <div v-if="notice" class="notice-message">{{ notice.message }}</div>
      </Transition>
    </div>
  </Teleport>
</template>

<style scoped>
.notice-region {
  position: fixed;
  inset-inline: 16px;
  bottom: 24px;
  z-index: 10001;
  display: flex;
  justify-content: center;
  pointer-events: none;
}

.notice-message {
  max-width: 100%;
  box-sizing: border-box;
  padding: 9px 16px;
  border: 1px solid rgb(255 255 255 / 16%);
  border-radius: 10px;
  background: var(--text-primary);
  color: var(--surface);
  box-shadow: 0 3px 12px rgb(0 0 0 / 22%);
  font-size: 13px;
  line-height: 1.5;
  overflow-wrap: anywhere;
}

.notice-enter-active,
.notice-leave-active {
  transition: opacity 180ms ease, transform 180ms ease;
}

.notice-enter-from,
.notice-leave-to {
  opacity: 0;
  transform: translateY(6px);
}

@media (prefers-reduced-motion: reduce) {
  .notice-enter-active,
  .notice-leave-active {
    transition: none;
  }
}
</style>
