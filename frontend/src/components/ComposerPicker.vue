<script setup>
import { ref, nextTick, watch, onBeforeUnmount } from 'vue';

const props = defineProps({ title: String, label: String, disabled: Boolean, saving: Boolean, wide: Boolean, hover: Boolean });
const emit = defineEmits(['open']);
const trigger = ref(null);
const menu = ref(null);
const open = ref(false);

let timer;
let observer;
function cancel() { clearTimeout(timer); }
function leave() {
  if (props.hover) timer = setTimeout(() => close(false), 180);
}
function enter(event) {
  cancel();
  if (props.hover && event.pointerType === 'mouse' && !open.value && !props.disabled) toggle(true);
}
function close(restore = true) {
  open.value = false;
  if (restore) trigger.value?.focus();
}
function outside(event) {
  if (!menu.value?.contains(event.target) && !trigger.value?.contains(event.target)) close(false);
}
function position() {
  if (!menu.value || !trigger.value) return;
  const rect = trigger.value.getBoundingClientRect();
  const el = menu.value;
  const above = rect.top >= Math.min(270, innerHeight - rect.bottom);
  el.style.maxHeight = Math.min(300, Math.max(80, (above ? rect.top : innerHeight - rect.bottom) - 16)) + 'px';
  el.style.left = Math.max(8, Math.min(rect.left, innerWidth - el.offsetWidth - 8)) + 'px';
  el.style.top = (above ? rect.top - el.offsetHeight - 6 : rect.bottom + 6) + 'px';
}
async function toggle(passive = false) {
  if (open.value) return props.hover ? cancel() : close();
  emit('open');
  open.value = true;
  await nextTick();
  position();
  const el = menu.value;
  if (!el) return;
  observer = new ResizeObserver(position);
  observer.observe(el);
  if (!passive) (el.querySelector('[aria-pressed="true"]') || el.querySelector('button'))?.focus({ preventScroll: true });
}
function navigate(event) {
  if (event.target.matches('input')) return;
  const step = { ArrowUp: -1, ArrowDown: 1 }[event.key];
  if (!step) return;
  event.preventDefault();
  const items = [...menu.value.querySelectorAll('button')];
  items[(items.indexOf(document.activeElement) + step + items.length) % items.length].focus();
}
function escape(event) {
  if (event.key !== 'Escape') return;
  event.stopPropagation();
  close();
}
function cleanup() {
  cancel();
  observer?.disconnect();
  document.removeEventListener('keydown', escape, true);
  document.removeEventListener('pointerdown', outside, true);
  window.removeEventListener('resize', position);
  window.removeEventListener('scroll', position, true);
}
watch(open, visible => {
  if (!visible) return cleanup();
  document.addEventListener('keydown', escape, true);
  document.addEventListener('pointerdown', outside, true);
  window.addEventListener('resize', position);
  window.addEventListener('scroll', position, true);
});
watch(() => props.disabled, disabled => { if (disabled) close(false); });
onBeforeUnmount(cleanup);
</script>

<template>
  <button ref="trigger" type="button" class="picker" :class="{ wide }" :disabled="disabled"
    :title="title + ' · ' + label" :aria-label="title + '，当前为 ' + label" :aria-expanded="open" @click="toggle()" @pointerenter="enter" @pointerleave="leave">
    <span><slot name="label">{{ label }}</slot></span>
  </button>
  <Teleport to="body">
    <div v-if="open" ref="menu" class="picker-menu" role="group" :aria-label="title" :aria-busy="saving"
      @click.capture="saving && $event.stopPropagation()"
      @pointerenter="cancel" @pointerleave="leave"
      @focusout="!$event.currentTarget.contains($event.relatedTarget) && $event.relatedTarget && $event.relatedTarget !== trigger && close(false)"
      @keydown.stop="navigate" @click.stop="nextTick(position)">

      <slot />
    </div>
  </Teleport>
</template>

<style scoped>
.picker {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex: none;
  height: 30px;
  padding: 0 8px;
  border: 0;
  border-radius: 9px;
  background: transparent;
  color: var(--reader-ink);
  font: 13px system-ui, sans-serif;
  cursor: pointer;
}
.picker.wide { flex: 0 1 auto; min-width: 0; max-width: calc(100% - 78px); }
.picker span { overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
.picker:disabled { opacity: .55; cursor: default; }
.picker-menu {
  position: fixed;
  z-index: 10100;
  width: min(240px, calc(100vw - 16px));
  box-sizing: border-box;
  padding: 12px;
  overflow: auto;
  overscroll-behavior: contain;
  background: var(--reader-surface);
  border: 1px solid var(--reader-line);
  border-radius: 14px;
  box-shadow: var(--reader-popover-shadow);
  color: var(--reader-ink);
  font: 400 13px/18px system-ui, sans-serif;
}
.picker-menu :deep(button) {
  display: flex;
  align-items: center;
  justify-content: space-between;
  width: 100%;
  gap: 6px;
  min-height: 32px;
  padding: 5px 8px;
  background: transparent;
  border: 0;
  border-radius: 8px;
  color: inherit;
  text-align: left;
  overflow-wrap: anywhere;
  font: inherit;
  cursor: pointer;
}
.picker-menu :deep(button[aria-pressed="true"]::after) { content: '✓'; }
.picker-menu :deep(button[aria-pressed="true"]), .picker-menu :deep(button:hover),
.picker-menu :deep(button:focus-visible), .picker[aria-expanded="true"], .picker:hover:enabled {
  background: var(--reader-tint);
  color: var(--reader-active);
}
</style>
