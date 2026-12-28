<script setup>
import TokenLimit from '../../../components/TokenLimit.vue';
import { computed, onMounted, onBeforeUnmount, ref, watch } from 'vue';

const props = defineProps({
  preview: Object,
  settings: { type: Object, required: true },
  estimated: { type: Number, default: null },
  mayCompact: Boolean,
  inputTooLarge: Boolean,
  timing: Object,
  usage: { type: Array, default: () => [] },
  busy: Boolean,
});
const emit = defineEmits(['change-budget']);

const bar = ref(null);
const budgetButton = ref(null);
let leaveTimer;
const open = ref('');
const input = ref(0);
const output = ref(0);
const format = new Intl.NumberFormat('zh-CN');
const compact = new Intl.NumberFormat('en', { notation: 'compact', maximumFractionDigits: 1 });
const percent = new Intl.NumberFormat('zh-CN', { style: 'percent', maximumFractionDigits: 1 });

const capacity = computed(() => props.settings.modelCapacity || 0);
const occupation = computed(() => capacity.value && props.estimated != null
  ? percent.format(props.estimated / capacity.value)
  : '');
const contextLabel = computed(() => {
  if (props.estimated == null) return '上下文 · 暂无估算';
  const used = format.format(props.estimated);
  if (!capacity.value) return '上下文约 ' + used + ' token';
  return '上下文 ' + used + ' / ' + format.format(capacity.value) + '（' + occupation.value + '）';
});

function duration(ms) {
  return ms < 1000 ? ms + ' 毫秒' : (ms / 1000).toFixed(1) + ' 秒';
}

function cacheStats(requests) {
  const known = requests.filter(request => request.inputTokens != null && request.cachedTokens != null);
  const input = known.reduce((total, request) => total + request.inputTokens, 0);
  const cached = known.reduce((total, request) => total + request.cachedTokens, 0);
  return {
    ratio: input ? percent.format(cached / input) : '—',
    detail: input
      ? `${format.format(cached)} / ${format.format(input)} token${known.length < requests.length ? '（部分请求）' : ''}`
      : '未提供',
  };
}

const fields = {
  system: '系统提示词', document: '文档信息与阅读规则', history: '历史对话',
  summary: '历史摘要', tools: '工具定义', evidence: '摘录与工具记录',
  images: '图片（估算）', framing: '消息格式', draft: '当前输入',
};
const details = computed(() => Object.entries(fields)
  .map(([key, label]) => ({ label, tokens: props.preview?.breakdown?.[key] }))
  .filter(row => row.tokens > 0));
const lastActual = computed(() => props.usage.at(-1)?.inputTokens);
const lastCache = computed(() => cacheStats(props.usage));

function fitPopover() {
  const row = bar.value;
  if (!row?.parentElement) return;
  const space = row.getBoundingClientRect().top - row.parentElement.getBoundingClientRect().top;
  row.style.setProperty('--available-height', Math.max(0, space - 12) + 'px');
}

watch(open, (mode, previous, cleanup) => {
  if (!mode) return;
  fitPopover();
  const observer = new ResizeObserver(fitPopover);
  observer.observe(bar.value.parentElement);
  if (bar.value.previousElementSibling) observer.observe(bar.value.previousElementSibling);
  cleanup(() => observer.disconnect());
});

function showPanel(mode) {
  clearTimeout(leaveTimer);
  if (props.busy || open.value === 'pinned') return;
  if (!open.value) {
    input.value = props.settings.inputOverride || 0;
    output.value = props.settings.outputOverride || 0;
  }
  open.value = mode;
}

function enter(event) {
  if (event.pointerType === 'mouse') showPanel('hover');
}

function leave() {
  clearTimeout(leaveTimer);
  leaveTimer = setTimeout(() => {
    if (open.value === 'hover') open.value = '';
  }, 200);
}

function togglePanel() {
  if (open.value === 'pinned') open.value = '';
  else showPanel('pinned');
}

function applyLimits() {
  if (props.busy) return;
  open.value = '';
  budgetButton.value?.focus();
  emit('change-budget', { input: input.value, output: output.value });
}

function closeOnOutside(event) {
  if (open.value && !bar.value?.contains(event.target)) open.value = '';
}

function closeOnEscape(event) {
  if (!open.value || event.key !== 'Escape') return;
  open.value = '';
  budgetButton.value?.focus();
}

watch(() => props.settings.sessionId, () => { open.value = ''; });
onMounted(() => document.addEventListener('pointerdown', closeOnOutside, true));
onBeforeUnmount(() => {
  clearTimeout(leaveTimer);
  document.removeEventListener('pointerdown', closeOnOutside, true);
});
</script>

<template>
  <div ref="bar" class="chat-context-status" @keydown="closeOnEscape">
    <button
      ref="budgetButton"
      type="button"
      class="context-trigger context-size"
      :class="{ 'context-warning': mayCompact }"
      :disabled="busy"
      :aria-expanded="!!open"
      :aria-label="contextLabel"
      @pointerenter="enter"
      @pointerleave="leave"
      @click="togglePanel"
    >
      <span class="ring" aria-hidden="true" :style="{ '--used': capacity ? Math.min(100, estimated / capacity * 100) + '%' : '0%' }"></span>
      <span v-if="estimated != null">
        {{ compact.format(estimated) }}<template v-if="capacity"> / {{ compact.format(capacity) }}</template>
      </span>
      <span v-else>—</span>

    </button>
    <span v-if="mayCompact || inputTooLarge" class="compaction-notice" role="status">
      {{ inputTooLarge ? '输入过长' : '本次将压缩' }}
    </span>
    <div class="permission"><slot /></div>

    <div v-if="open" class="context-popover"
      @pointerenter="enter" @pointerleave="leave" @focusin="showPanel('pinned')">
      <section class="usage-details">
        <strong>
          预计上下文占用
          <span>{{ estimated == null ? '—' : format.format(estimated) + ' token' }}</span>
        </strong>
        <template v-if="occupation">
          <progress :max="capacity" :value="estimated" aria-label="预计上下文占比" />
          <div class="capacity">总容量 {{ format.format(capacity) }} token<span>{{ occupation }}</span></div>
        </template>
        <template v-if="estimated != null">
          <div v-for="row in details" :key="row.label">{{ row.label }}<span>{{ format.format(row.tokens) }}</span></div>
        </template>
        <div v-if="lastActual != null" class="actual">上次请求实际输入<span>{{ format.format(lastActual) }} token</span></div>
      </section>
      <section class="usage-details">
        <strong>上一轮缓存命中率<span>{{ lastCache.ratio }}</span></strong>
        <p>{{ lastCache.detail }}</p>
        <ol v-if="usage.length > 1">
          <li v-for="(request, index) in usage" :key="index">请求 {{ index + 1 }} · {{ cacheStats([request]).detail }}</li>
        </ol>
      </section>
      <section v-if="timing" class="usage-details">
        <strong>上一轮总用时<span>{{ duration(timing.totalMs) }}</span></strong>
        <div v-if="timing.firstTextMs != null">首字等待（最后一次请求）<span>{{ duration(timing.firstTextMs) }}</span></div>
        <div v-if="timing.textSpanMs != null">正文输出<span>{{ duration(timing.textSpanMs) }}</span></div>
      </section>
      <form @submit.prevent="applyLimits">
        <strong>本会话额度</strong>
        <TokenLimit label="本会话输入上限" hint="跟随模型设置" input :value="input" @change="input = $event" />
        <TokenLimit label="本会话输出上限" hint="跟随模型设置" :max="settings.maxOutputLimit" :value="output" @change="output = $event" />
        <button type="submit" :disabled="busy" class="apply">应用</button>
      </form>
    </div>
  </div>
</template>

<style scoped>
.chat-context-status {
  position: relative;
  display: flex;
  flex: none;
  align-items: center;
  justify-content: flex-start;
  flex-wrap: wrap;
  gap: 2px 6px;
  margin-bottom: calc(2px - var(--chat-gap, 10px));
  padding: 0 4px;
  color: color-mix(in srgb, var(--reader-ink) 70%, var(--reader-surface));
  font-weight: 400;
  font-size: 12px;
  line-height: 18px;
  white-space: nowrap;
}

.permission { display: flex; margin-left: auto; }
.permission:empty { display: none; }
.permission :deep(.picker) {
  font: inherit;
  color: inherit;
  height: 24px;
  padding: 0 4px;
}
.ring { flex: none; width:12px; height:12px; border-radius:50%; background:conic-gradient(var(--reader-accent) var(--used),var(--reader-line) 0); mask:radial-gradient(transparent 44%,black 50%); }
.context-trigger {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 24px;
  padding: 0 4px;
  border: 0;
  border-radius: 7px;
  background: transparent;
  color: inherit;
  font: inherit;
  cursor: pointer;
  white-space: nowrap;
}

.context-trigger:hover:not(:disabled), .context-trigger[aria-expanded='true'] {
  color: var(--reader-ink);
  background: var(--reader-tint);
}

.context-trigger:disabled {
  opacity: .6;
  cursor: default;
}

.compaction-notice { color: #92651b; font-size: 11px; }

.context-warning {
  color: #825514;
}

.context-size {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  font-variant-numeric: tabular-nums;
}

.context-popover {
  position: absolute;
  z-index: 5;
  bottom: calc(100% + 4px);
  box-sizing: border-box;
  width: min(100%, 290px);
  left: 0;
  max-height: min(var(--available-height, 55vh), 490px);
  overflow: auto;
  padding: 8px;
  border: 1px solid var(--reader-line);
  border-radius: 8px;
  background: var(--reader-surface);
  box-shadow: 0 4px 16px rgb(29 42 65 / 15%);
  white-space: normal;
}

.usage-details p { margin: 2px 0; }
.usage-details { color: var(--reader-ink); font-size: 12px; line-height: 1.6; font-variant-numeric: tabular-nums; }
.usage-details strong, .usage-details div { display: flex; justify-content: space-between; }
.usage-details strong { margin-top: 4px; color: var(--reader-ink); }
.usage-details div { padding-left: 8px; }
.usage-details progress { width: 100%; height: 6px; accent-color: var(--reader-accent); }
.usage-details .capacity, .usage-details .actual { padding-left: 0; }
.usage-details .capacity { margin-bottom: 8px; }
.usage-details .actual { margin-top: 8px; }
.usage-details + .usage-details, .context-popover form { border-top: 1px solid var(--reader-line); margin-top: 10px; padding-top: 10px; }


.apply { background: var(--reader-accent); color: white; padding: 5px 14px; margin-top: 10px; border: 0; border-radius: 6px; cursor: pointer; }

ol {
  margin: 4px 0 0;
  padding: 0;
  list-style: none;
}
</style>
