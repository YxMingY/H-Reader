<script setup>
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue';
import SelectionActionIcon from './SelectionActionIcon.vue';
import { markerRows, extractHighlight } from '../composables/markerIndex.js';

const props = defineProps(['notes', 'markers', 'pins', 'highlights', 'page', 'pdf', 'width']);
const emit = defineEmits(['jump', 'open-pin']);
const filters = {
  all: { label: '全部标记', icon: 'marker-list' },
  ask: { label: '原地问', icon: 'ask-in-place' },
  note: { label: '笔记', icon: 'add-note' },
  pin: { label: '大头针', icon: 'pin' },
  highlight: { label: '高亮', icon: 'highlight' },
};
const opened = ref(false);
const panel = ref(null);
const input = ref(null);
const list = ref(null);
const query = ref('');
const type = ref('all');
const selected = ref('');
const recovered = ref({});
const limit = ref(80);
const rows = computed(() => markerRows(props.notes, props.markers, props.highlights, recovered.value, props.pins));
const matches = computed(() => rows.value.filter(row => row.search.includes(query.value.trim().toLowerCase())));
const shown = computed(() => matches.value.filter(row => type.value === 'all' || row.type === type.value));
const position = computed(() => shown.value.findIndex(row => row.key === selected.value));

watch([opened, () => props.pdf, () => props.highlights], async (_, __, cleanup) => {
  if (!opened.value || !props.pdf) return;
  let cancelled = false;
  cleanup(() => { cancelled = true; });
  const pages = new Map();
  for (const item of props.highlights) {
    if (item.text || item.id in recovered.value) continue;
    for (const rect of item.rects) {
      if (!pages.has(rect.pageNum)) pages.set(rect.pageNum, new Map());
      const group = pages.get(rect.pageNum);
      if (!group.has(item.id)) group.set(item.id, []);
      group.get(item.id).push(rect);
    }
  }
  const results = {};
  for (const [num, group] of pages) {
    if (cancelled) return;
    try {
      const page = await props.pdf.getPage(num);
      const { items } = await page.getTextContent();
      const viewport = page.getViewport({ scale: 1 });
      for (const [id, rects] of group) {
        results[id] = [results[id], extractHighlight(items, viewport, rects)].filter(Boolean).join(' ');
      }
    } catch { /* Keep coordinate-only navigation available. */ }
  }
  if (!cancelled) Object.assign(recovered.value, results);
});

async function choose(index) {
  const row = shown.value[index];
  selected.value = row?.key ?? '';
  limit.value = Math.max(limit.value, index + 1);
  await nextTick();
  list.value?.children[index]?.scrollIntoView({ block: 'nearest' });
}
watch([query, type], () => {
  limit.value = 80;
  choose(0);
});
watch(shown, items => {
  if (position.value < 0 && items.length && opened.value && !query.value && type.value === 'all') {
    const index = items.findIndex(row => row.point.pageNum >= props.page);
    choose(index < 0 ? items.length - 1 : index);
  } else if (position.value < 0 && opened.value) {
    choose(0);
  }
});
async function toggle() {
  opened.value = !opened.value;
  if (!opened.value) return;
  await nextTick();
  input.value?.focus();
  input.value?.select();
  if (position.value < 0) {
    const index = shown.value.findIndex(row => row.point.pageNum >= props.page);
    choose(index < 0 ? shown.value.length - 1 : index);
  }
}
// A first click can dismiss the panel when it covers the pin. Wait for
// a possible second click before moving the PDF in that case.
let pinTimer;
function cancelPinJump() {
  clearTimeout(pinTimer);
}
onBeforeUnmount(cancelPinJump);
watch([opened, query, type], cancelPinJump);

function activate(row, event) {
  const close = event.shiftKey || event.detail > 1;
  if (row.type === 'pin' && event.detail === 1 && !close) {
    cancelPinJump();
    selected.value = row.key;
    pinTimer = setTimeout(() => {
      if (selected.value === row.key) jump(shown.value[position.value], false);
    }, 350);
    return;
  }
  jump(row, close);
}

function jump(row, close) {
  cancelPinJump();
  if (!row) return;
  selected.value = row.key;
  if (close && row.type === 'pin') {
    opened.value = false;
    emit('open-pin', row.point);
    return;
  }
  emit('jump', row.point, panel.value.getBoundingClientRect());
  if (close) opened.value = false;
}
function keys(event) {
  if (event.key === 'Escape' && !event.isComposing) {
    event.preventDefault();
    opened.value = false;
    return;
  }
  if (event.isComposing || event.altKey || event.metaKey || event.ctrlKey) return;
  if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
    event.preventDefault();
    choose(Math.max(0, Math.min(shown.value.length - 1, position.value + (event.key === 'ArrowDown' ? 1 : -1))));
    input.value.focus();
  } else if (event.key === 'Enter' && event.target === input.value) {
    event.preventDefault();
    jump(shown.value[position.value], event.shiftKey);
  }
}
function extend() {
  const el = list.value;
  if (el.scrollHeight - el.scrollTop - el.clientHeight < 160) limit.value += 80;
}
defineExpose({ toggle, close: () => { opened.value = false; }, opened });
</script>

<template>
  <Teleport to="body">
    <section v-show="opened" ref="panel" class="marker-index" aria-label="标记索引"
      :style="{ width: width + 'px' }" @keydown="keys">
      <header>
        <input ref="input" v-model="query" type="search" aria-label="搜索标记" placeholder="搜索原地问、笔记、大头针和高亮…">
        <button aria-label="关闭标记索引" title="关闭 (Esc)" @click="toggle">
          <svg viewBox="0 0 24 24"><path d="M6 6l12 12M18 6L6 18"/></svg>
        </button>
      </header>
      <nav aria-label="筛选标记">
        <button v-for="({ label, icon }, id) in filters" :key="id" :title="label" :aria-label="label"
          :aria-pressed="type === id" @click="type = id; input.focus()">
          <SelectionActionIcon :name="icon" />
          {{ id === 'all' ? matches.length : matches.filter(row => row.type === id).length }}
        </button>
      </nav>
      <div ref="list" class="results" @scroll="extend">
        <button v-for="row in shown.slice(0, limit)" :key="row.key" class="entry"
          :class="{ active: selected === row.key }" :aria-current="selected === row.key"
          :title="row.type === 'pin' ? '单击定位，双击或 Shift + Enter 查看原消息' : undefined"
          @click="activate(row, $event)">
          <SelectionActionIcon :name="filters[row.type].icon" />
          <span>{{ row.title }}<small v-if="row.detail">{{ row.detail }}</small></span>
          <small :class="{ current: row.point.pageNum === page }">第 {{ row.point.pageNum }} 页</small>
        </button>
        <p v-if="!shown.length">{{ rows.length ? '没有匹配的标记' : '这份 PDF 暂无标记' }}</p>
      </div>
    </section>
  </Teleport>
</template>

<style scoped>
.marker-index {
  position: fixed;
  top: 70px;
  right: 12px;
  z-index: 100;
  display: flex;
  flex-direction: column;
  box-sizing: border-box;
  max-width: calc(100vw - 24px);
  max-height: calc(100vh - 86px);
  padding: 8px;
  background: var(--reader-surface);
  color: var(--reader-ink);
  border: 1px solid var(--reader-line);
  border-radius: 8px;
  box-shadow: var(--reader-popover-shadow);
  font-size: 13px;
}
header, nav, button { display: flex; align-items: center; gap: 6px; }
input::placeholder { color: var(--reader-muted); }
input:focus, button:focus-visible { outline: 2px solid var(--reader-accent); outline-offset: 1px; }
input { background: var(--reader-surface); color: inherit; caret-color: var(--reader-accent); flex: 1; min-width: 0; font: inherit; padding: 6px 8px; border: 1px solid var(--reader-line); border-radius: 5px; }
nav { padding: 7px 0; border-bottom: 1px solid var(--reader-group); }
button { justify-content: center; border: 0; background: transparent; color: inherit; font: inherit; padding: 6px; border-radius: 5px; cursor: pointer; }
nav button { gap: 4px; padding-inline: 2px; flex: 1; color: var(--reader-muted); }
button:hover { background: var(--reader-group); }
button[aria-pressed=true], button.active { background: var(--reader-tint); color: var(--reader-active); }
svg { width: 16px; height: 16px; stroke: currentColor; stroke-width: 1.65; fill: none; stroke-linecap: round; stroke-linejoin: round; flex: none; }
.results { overflow: auto; overscroll-behavior: contain; padding-top: 4px; }
.entry { align-items: flex-start; width: 100%; padding: 10px 8px; gap: 9px; text-align: left; line-height: 1.5; }
.entry svg { margin-top: 2px; }
.current { color: var(--reader-accent); }
span { flex: 1; min-width: 0; overflow-wrap: anywhere; display: -webkit-box; -webkit-box-orient: vertical; -webkit-line-clamp: 3; overflow: hidden; }
small { display: block; font-size: 12px; color: var(--reader-muted); }
span small { overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
p { text-align: center; color: var(--reader-muted); padding: 24px 0; }
</style>
