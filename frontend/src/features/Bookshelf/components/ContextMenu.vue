<template>
  <div class="menus" @keydown.esc.prevent="close">
    <div v-for="(level, depth) in levels" :key="level.id" v-position="level"
      class="sheet" role="menu" @scroll="truncate(depth)" @keydown="navigate($event,depth)">
      <template v-for="(item,i) in level.items" :key="i">
        <div v-if="!item" role="separator"></div>
        <button v-else role="menuitem" :class="{ danger:item.danger, current:item.disabled, chosen:level.index===i }"
          :disabled="item.disabled && !item.children" :aria-haspopup="item.children ? 'menu' : undefined"
          @pointerenter="hover($event.currentTarget,depth,i)" @click="pick($event,depth,i)">
          <svg viewBox="0 0 24 24" aria-hidden="true"><path :d="icons[item.icon]"/></svg>
          <span>{{ item.label }}</span>
          <small v-if="item.hint">{{ item.hint }}</small>
          <svg v-if="item.children" viewBox="0 0 24 24" aria-hidden="true"><path d="m9 6 6 6-6 6"/></svg>
        </button>
      </template>
    </div>
  </div>
</template>
<script setup>
import { shallowReactive, onBeforeUnmount, nextTick } from 'vue';
import { place } from './position.js';
const props = defineProps({ menu:Object });
const emit = defineEmits(['close']);
const icons = {
  open:'M4 5q4-2 8 0 4-2 8 0v15q-4-2-8 0-4-2-8 0zM12 5v15',
  folder:'M3 7V5h7l2 2h9v12H3z', add:'M3 7V5h7l2 2h9v12H3zM9 13h6m-3-3v6',
  reveal:'M17 10a7 7 0 1 1-14 0 7 7 0 1 1 14 0zm-2 5 6 6',
  rename:'m4 16 12-12 4 4-12 12H4zM14 6l4 4',
  move:'M3 7V5h7l2 2h9v4M3 7v12h8m1-3h9m-4-4 4 4-4 4',
  export:'M5 12v8h14v-8M12 15V3M7 8l5-5 5 5',
  trash:'M3 6h18M9 6V3h6v3M6 6l1 15h10l1-15M10 10v7m4-7v7',
  refresh:'M20 11a8 8 0 1 0-1 5M20 5v6h-6',
};
let serial = 0, timeout;
const levels = shallowReactive([{ ...props.menu, id:0 }]);
const vPosition = { mounted(el,{value}) {
  value.el = el;
  place(el,value);
  if (!value.id) el.querySelector('button:enabled')?.focus({ preventScroll:true });
}};
function close() { clearTimeout(timeout); emit('close'); }
function truncate(depth) {
  clearTimeout(timeout);
  levels.splice(depth+1);
  levels[depth].index = -1;
}
function expand(button,depth,index) {
  truncate(depth);
  const level = levels[depth];
  const item = level.items[index];
  if (!item.children) return;
  const rect = button.getBoundingClientRect();
  level.index = index;
  levels.push({ id:++serial, x:rect.right+4, y:rect.top-5, left:rect.left-4, items:item.children() });
}
function hover(button,depth,index) {
  clearTimeout(timeout);
  if (levels[depth].index !== index) timeout = setTimeout(() => expand(button,depth,index),135);
}
function pick(event,depth,index) {
  const item = levels[depth].items[index];
  if (!item.run || item.disabled) {
    if (item.children) expand(event.currentTarget,depth,index);
    return;
  }
  close();
  item.run(event);
}
function navigate(event,depth) {
  const buttons = [...levels[depth].el.querySelectorAll('button:enabled')];
  const i = buttons.indexOf(event.target);
  if (event.key === 'ArrowLeft' && depth) {
    truncate(depth-1);
    levels[depth-1].el.querySelector('button:enabled')?.focus();
  } else if (event.key === 'ArrowRight' && event.target.hasAttribute('aria-haspopup')) {
    const index = [...levels[depth].el.children].indexOf(event.target);
    expand(event.target,depth,index);
    nextTick(() => levels[depth+1]?.el.querySelector('button:enabled')?.focus());
  } else if (['ArrowDown','ArrowUp'].includes(event.key)) {
    buttons[(i+(event.key==='ArrowDown'?1:-1)+buttons.length)%buttons.length]?.focus();
  } else return;
  event.preventDefault();
}
onBeforeUnmount(() => clearTimeout(timeout));
</script>
<style scoped>
.sheet{width:184px; padding:5px; overflow-y:auto}
button{display:flex;align-items:center;gap:9px;padding:0 9px;width:100%;height:31px;color:inherit;font:inherit;background:none;border:0;border-radius:6px;text-align:left;cursor:pointer}
span{white-space:nowrap;text-overflow:ellipsis;overflow:hidden;flex:1}
svg{width:15px;height:15px;fill:none;stroke:currentColor;stroke-width:1.65;stroke-linecap:round;stroke-linejoin:round;opacity:.83}
small{font-size:11px;opacity:.6}
button:is(:hover,:focus-visible,.chosen){background:var(--reader-tint);color:var(--reader-accent);outline:none}
button.current{opacity:.45;cursor:default}
button.danger{color:var(--danger)}
button.danger:hover{background:var(--danger-tint)}
[role=separator]{height:1px;background:var(--reader-line);margin:4px 8px}
</style>
