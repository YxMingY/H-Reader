<template>
  <Teleport to="body">
    <Transition name="toast-fade">
      <div
        v-if="visible"
        class="toast-overlay"
        :class="{ 'toast-overlay-anchored': options.anchor }"
        @click.self="options.anchor && handleCancel()"
      >
        <div
          ref="panel"
          class="toast-confirm"
          :class="{ 'toast-confirm-anchored': options.anchor }"
          :style="options.anchor ? position : undefined"
          :role="options.anchor ? 'alertdialog' : undefined"
          :aria-modal="options.anchor ? 'true' : undefined"
          :aria-labelledby="options.anchor ? 'toast-confirm-title' : undefined"
          :aria-describedby="options.anchor ? 'toast-confirm-message' : undefined"
          @keydown="handleKeydown"
        >
          <div class="toast-header">
            <span v-if="!options.anchor" class="toast-icon">{{ options.icon }}</span>
            <h3 id="toast-confirm-title" class="toast-title">{{ options.title }}</h3>
          </div>
          
          <div class="toast-content">
            <p id="toast-confirm-message">{{ options.message }}</p>
          </div>
          
          <div class="toast-actions">
            <button
              ref="cancelButton"
              type="button"
              class="toast-btn toast-btn-cancel"
              @click="handleCancel"
            >
              {{ options.cancelText || '取消' }}
            </button>
            <button
              ref="confirmButton"
              type="button"
              class="toast-btn toast-btn-confirm"
              :class="{ 'toast-btn-danger': options.anchor && options.danger }"
              @click="handleConfirm"
            >
              {{ options.confirmText || '确定' }}
            </button>
          </div>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>

<script setup>
import { nextTick, onBeforeUnmount, ref } from 'vue';

const visible = ref(false);
const options = ref({});
const panel = ref(null);
const cancelButton = ref(null);
const confirmButton = ref(null);
const position = ref({});
let resolvePromise = null;

function positionPanel() {
  const anchor = options.value.anchor;
  if (!anchor || !panel.value) return;

  const { clientWidth, clientHeight } = document.documentElement;
  const { width, height } = panel.value.getBoundingClientRect();
  const gap = 8;
  const rect = anchor.trigger.getBoundingClientRect();
  const x = anchor.pointer?.x ?? rect.right;
  const below = (anchor.pointer?.y ?? rect.bottom) + gap;
  const above = (anchor.pointer?.y ?? rect.top) - gap - height;
  const top = below + height <= clientHeight - gap ? below : above;
  position.value = {
    left: `${Math.max(gap, Math.min(x - width, clientWidth - width - gap))}px`,
    top: `${Math.max(gap, Math.min(top, clientHeight - height - gap))}px`,
  };
}

/**
 * 显示确认框
 * @param {Object} opts - 配置选项
 * @param {string} opts.title - 标题（可选）
 * @param {string} opts.message - 消息内容
 * @param {string} opts.icon - 图标 emoji（可选，默认 ⚠️）
 * @param {string} opts.confirmText - 确认按钮文本（可选，默认 "确定"）
 * @param {string} opts.cancelText - 取消按钮文本（可选，默认 "取消"）
 * @returns {Promise<boolean>} 用户点击确定返回 true，取消返回 false
 */
const show = (opts) => {
  if (resolvePromise) settle(false);

  return new Promise((resolve) => {
    options.value = {
      title: opts.title || '确认操作',
      message: opts.message,
      icon: opts.icon || '⚠️',
      confirmText: opts.confirmText || '确定',
      cancelText: opts.cancelText || '取消',
      anchor: opts.anchor,
      danger: opts.danger,
    };
    position.value = { visibility: 'hidden' };
    visible.value = true;
    resolvePromise = resolve;

    if (opts.anchor) {
      nextTick(async () => {
        if (resolvePromise !== resolve) return;
        positionPanel();
        window.addEventListener('resize', positionPanel);
        await nextTick();
        if (resolvePromise === resolve) cancelButton.value?.focus({ preventScroll: true });
      });
    }
  });
};

function settle(confirmed) {
  const trigger = options.value.anchor?.trigger;
  window.removeEventListener('resize', positionPanel);
  visible.value = false;
  const resolve = resolvePromise;
  resolvePromise = null;
  if (trigger?.isConnected) trigger.focus({ preventScroll: true });
  resolve?.(confirmed);
}

const handleConfirm = () => settle(true);
const handleCancel = () => settle(false);

function handleKeydown(event) {
  if (!options.value.anchor) return;

  if (event.key === 'Escape') {
    event.preventDefault();
    event.stopPropagation();
    handleCancel();
  } else if (event.key === 'Tab') {
    event.preventDefault();
    const nextButton = document.activeElement === cancelButton.value ? confirmButton : cancelButton;
    nextButton.value?.focus();
  }
}

onBeforeUnmount(() => settle(false));

// 暴露方法给外部使用
defineExpose({
  show
});
</script>

<style scoped>
.toast-overlay {
  position: fixed;
  top: 0;
  left: 0;
  right: 0;
  bottom: 0;
  background: rgba(0, 0, 0, 0.5);
  display: flex;
  align-items: center;
  justify-content: center;
  z-index: 9999;
  backdrop-filter: blur(2px);
}

/* 原地问也通过 Teleport 挂在 body 下，确认框需要盖住它。 */
.toast-overlay-anchored {
  z-index: 10004;
}

.toast-confirm {
  background: var(--surface);
  border-radius: 12px;
  box-shadow: 0 8px 32px rgba(0, 0, 0, 0.2);
  min-width: 320px;
  max-width: 480px;
  animation: slideIn 0.3s ease-out;
}

@keyframes slideIn {
  from {
    opacity: 0;
    transform: translateY(-20px) scale(0.95);
  }
  to {
    opacity: 1;
    transform: translateY(0) scale(1);
  }
}

.toast-header {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 20px 24px 12px;
  border-bottom: 1px solid var(--reader-group);
}

.toast-icon {
  font-size: 24px;
}

.toast-title {
  margin: 0;
  font-size: 16px;
  font-weight: 600;
  color: var(--text-primary);
}

.toast-content {
  padding: 20px 24px;
}

.toast-content p {
  margin: 0;
  font-size: 14px;
  line-height: 1.6;
  color: var(--text-primary);
}

.toast-actions {
  display: flex;
  gap: 12px;
  padding: 16px 24px 20px;
  justify-content: flex-end;
}

.toast-btn {
  padding: 8px 20px;
  font-size: 14px;
  font-weight: 500;
  border: none;
  border-radius: 6px;
  cursor: pointer;
  transition: all 0.2s ease;
}

.toast-btn-cancel {
  background: var(--reader-group);
  color: var(--text-secondary);
}

.toast-btn-cancel:hover {
  background: var(--reader-tint);
}

.toast-btn-confirm {
  background: var(--accent-color);
  color: var(--on-accent);
}

.toast-btn-confirm:hover {
  background: var(--reader-active);
  transform: translateY(-1px);
  box-shadow: 0 2px 8px rgba(24, 144, 255, 0.3);
}

/* Transition 动画 */
.toast-fade-enter-active,
.toast-fade-leave-active {
  transition: opacity 0.3s ease;
}

.toast-fade-enter-from,
.toast-fade-leave-to {
  opacity: 0;
}

.toast-fade-enter-active .toast-confirm {
  animation: slideIn 0.3s ease-out;
}

.toast-fade-leave-active .toast-confirm {
  animation: slideOut 0.3s ease-in;
}

.toast-overlay-anchored {
  background: transparent;
  backdrop-filter: none;
}

.toast-confirm.toast-confirm-anchored {
  position: fixed;
  box-sizing: border-box;
  width: 256px;
  min-width: 0;
  max-width: calc(100vw - 16px);
  max-height: calc(100vh - 16px);
  overflow: auto;
  border: 1px solid var(--border-color);
  border-radius: 10px;
  box-shadow: 0 4px 14px rgb(24 32 44 / 12%);
  animation: none;
}

.toast-confirm-anchored .toast-header {
  padding: 12px 14px 0;
  border: 0;
}

.toast-confirm-anchored .toast-title {
  font-size: 14px;
}

.toast-confirm-anchored .toast-content {
  padding: 6px 14px 10px;
}

.toast-confirm-anchored .toast-content p {
  font-size: 13px;
  color: var(--text-secondary);
}

.toast-confirm-anchored .toast-actions {
  gap: 6px;
  padding: 0 14px 12px;
}

.toast-confirm-anchored .toast-btn {
  padding: 5px 10px;
  font-size: 13px;
  transition: background-color 0.12s ease;
}

.toast-confirm-anchored .toast-btn-confirm {
  background: var(--reader-tint);
  color: var(--text-primary);
}

.toast-confirm-anchored .toast-btn-confirm:hover {
  background: var(--reader-tint);
  transform: none;
  box-shadow: none;
}

.toast-confirm-anchored .toast-btn-danger {
  background: var(--danger-tint);
  color: var(--danger);
}

.toast-confirm-anchored .toast-btn-danger:hover {
  background: var(--danger-tint);
}

.toast-overlay-anchored.toast-fade-enter-active,
.toast-overlay-anchored.toast-fade-leave-active {
  transition-duration: 0.12s;
}

.toast-overlay-anchored.toast-fade-leave-active {
  pointer-events: none;
}

@keyframes slideOut {
  from {
    opacity: 1;
    transform: translateY(0) scale(1);
  }
  to {
    opacity: 0;
    transform: translateY(-20px) scale(0.95);
  }
}
</style>
