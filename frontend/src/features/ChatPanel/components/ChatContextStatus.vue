<script setup>
import { computed, onMounted, onBeforeUnmount, ref, watch } from 'vue';

const props = defineProps({
  preview: Object,
  settings: { type: Object, required: true },
  estimated: { type: Number, default: null },
  mayCompact: Boolean,
  inputTooLarge: Boolean,
  usage: { type: Array, default: () => [] },
  busy: Boolean,
});
const emit = defineEmits(['change-budget']);

const bar = ref(null);
const budgetButton = ref(null);
const cacheButton = ref(null);
const open = ref('');
const customLimit = ref(null);
const format = new Intl.NumberFormat('zh-CN');
const compact = new Intl.NumberFormat('en', { notation: 'compact', maximumFractionDigits: 1 });
const percent = new Intl.NumberFormat('zh-CN', { style: 'percent', maximumFractionDigits: 1 });

const reserve = computed(() => props.settings.budget - props.settings.inputLimit);
const inputOptions = computed(() => props.settings.budgets.map(budget => budget - reserve.value));
const budgetHint = computed(() => [
  `输入上限 ${format.format(props.settings.inputLimit)} token，另为回答预留 ${format.format(reserve.value)} token`,
  props.mayCompact ? '本次发送将压缩旧对话' : '',
].filter(Boolean).join('。'));
const validCustomLimit = computed(() => Number.isInteger(customLimit.value) &&
  customLimit.value >= props.settings.minInputLimit && customLimit.value <= props.settings.maxInputLimit);

function budgetLabel(input) {
  return input % 1024 === 0 ? `${input / 1024}K` : format.format(input);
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

const groups = [
  ['基础开销', { system: '系统提示词', document: '文档信息与阅读规则', tools: '工具定义', framing: '消息格式' }],
  ['会话内容', { history: '历史对话', summary: '历史摘要', evidence: '摘录与工具记录', images: '图片（估算）', draft: '当前输入' }],
];
const details = computed(() => groups.map(([label, fields]) => {
  const rows = Object.entries(fields).map(([key, name]) => [name, props.preview?.breakdown?.[key] ?? 0]);
  return { label, rows, total: rows.reduce((sum, [, value]) => sum + value, 0) };
}));
const lastActual = computed(() => props.usage.at(-1)?.inputTokens);
const remaining = computed(() => Math.max(0, props.settings.inputLimit - props.estimated -
  (props.preview?.safetyTokens || 0) - (props.preview?.toolReserve || 0)));
const lastCache = computed(() => cacheStats(props.usage));

function togglePanel(panel) {
  if (open.value === panel) {
    open.value = '';
    return;
  }
  if (panel === 'budget') customLimit.value = props.settings.inputLimit;
  open.value = panel;
}

function chooseLimit(input) {
  if (props.busy) return;
  open.value = '';
  budgetButton.value?.focus();
  if (input !== props.settings.inputLimit) emit('change-budget', input + reserve.value);
}

function closeOnOutside(event) {
  if (open.value && !bar.value?.contains(event.target)) open.value = '';
}

function closeOnEscape(event) {
  if (!open.value || event.key !== 'Escape') return;
  const trigger = open.value === 'budget' ? budgetButton.value : cacheButton.value;
  open.value = '';
  trigger?.focus();
}

watch(() => props.settings.sessionId, () => { open.value = ''; });
onMounted(() => document.addEventListener('pointerdown', closeOnOutside, true));
onBeforeUnmount(() => document.removeEventListener('pointerdown', closeOnOutside, true));
</script>

<template>
  <div ref="bar" class="chat-context-status" @keydown="closeOnEscape">
    <div class="chat-context-size" :title="budgetHint">
      <span>预计输入</span>
      <span class="estimate-accessible">{{ estimated == null ? '暂无估算' : format.format(estimated) }}</span>
      <span class="estimated-full" aria-hidden="true">{{ estimated == null ? '—' : format.format(estimated) }}</span>
      <span class="estimated-short" aria-hidden="true">{{ estimated == null ? '—' : compact.format(estimated) }}</span>
      <span aria-hidden="true">/</span>
      <button
        ref="budgetButton"
        type="button"
        class="context-trigger"
        :class="{ 'context-warning': mayCompact }"
        :disabled="busy"
        :aria-expanded="open === 'budget'"
        :aria-label="budgetHint"
        @click="togglePanel('budget')"
      >
        {{ budgetLabel(settings.inputLimit) }} <span aria-hidden="true">▾</span>
      </button>
    </div>
    <span v-if="mayCompact || inputTooLarge" class="compaction-notice" role="status">
      {{ inputTooLarge ? '输入过长' : '本次将压缩' }}
    </span>
    <button
      ref="cacheButton"
      type="button"
      class="context-trigger"
      :aria-expanded="open === 'cache'"
      :title="lastCache.detail"
      @click="togglePanel('cache')"
    >缓存 {{ lastCache.ratio }}</button>

    <div v-if="open === 'budget'" class="context-popover context-popover-left">
      <section v-if="preview?.breakdown && estimated != null" class="usage-details">
        <strong>预计输入 {{ format.format(estimated) }}<span>{{ percent.format(estimated / settings.inputLimit) }}</span></strong>
        <progress :max="settings.inputLimit" :value="estimated" aria-label="预计输入占比" />
        <template v-for="group in details" :key="group.label">
          <strong>{{ group.label }}<span>{{ format.format(group.total) }}</span></strong>
          <div v-for="[name, value] in group.rows" :key="name">{{ name }}<span>{{ format.format(value) }}</span></div>
        </template>
        <strong>剩余可用<span>{{ format.format(remaining) }}</span></strong>
        <small>已扣除安全余量 {{ format.format(preview.safetyTokens) }} 和工具预留 {{ format.format(preview.toolReserve) }}，另为回答预留 {{ format.format(reserve) }}。</small>
        <div v-if="lastActual != null">上次请求实际输入<span>{{ format.format(lastActual) }}</span></div>
      </section>
      <div class="context-note">输入上限</div>
      <div class="context-presets" aria-label="常用输入上限">
        <button
          v-for="input in inputOptions"
          :key="input"
          type="button"
          class="context-preset"
          :disabled="busy"
          :aria-pressed="input === settings.inputLimit"
          @click="chooseLimit(input)"
        >{{ budgetLabel(input) }}</button>
      </div>
      <form class="custom-limit" @submit.prevent="validCustomLimit && chooseLimit(customLimit)">
        <label>
          自定义输入上限
          <input
            v-model.number="customLimit"
            type="number"
            step="1"
            :min="settings.minInputLimit"
            :max="settings.maxInputLimit"
            :disabled="busy"
            required
          >
        </label>
        <button type="submit" :disabled="busy || !validCustomLimit">应用</button>
      </form>
      <div class="context-note">{{ format.format(settings.minInputLimit) }}–{{ format.format(settings.maxInputLimit) }} token</div>
    </div>

    <div v-else-if="open === 'cache'" class="context-popover context-popover-right">
      <div>上一轮缓存 {{ lastCache.detail }}</div>
      <ol v-if="usage.length > 1">
        <li v-for="(request, index) in usage" :key="index">请求 {{ index + 1 }} · {{ cacheStats([request]).detail }}</li>
      </ol>
    </div>
  </div>
</template>

<style scoped>
.chat-context-status {
  position: relative;
  container-type: inline-size;
  display: flex;
  flex: none;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  padding: 4px 2px;
  color: #46566a;
  font-size: 12px;
  line-height: 18px;
  white-space: nowrap;
}

.chat-context-size {
  display: flex;
  align-items: center;
  gap: 3px;
}

.context-trigger {
  padding: 0 2px;
  border: 0;
  border-radius: 3px;
  background: transparent;
  color: #365477;
  font: inherit;
  cursor: pointer;
  white-space: nowrap;
}

.context-trigger:hover:not(:disabled), .context-trigger[aria-expanded='true'] {
  background: #e8edf5;
}

.context-trigger:disabled {
  opacity: .6;
  cursor: default;
}

.compaction-notice { color: #92651b; font-size: 11px; margin-left: auto; }

.context-warning {
  color: #825514;
}

.estimate-accessible {
  position: absolute;
  width: 1px;
  height: 1px;
  overflow: hidden;
  clip-path: inset(50%);
}

.estimated-short {
  display: none;
}

@container (max-width: 370px) {
  .estimated-full {
    display: none;
  }
  .estimated-short {
    display: inline;
  }
}

.context-popover {
  position: absolute;
  z-index: 5;
  bottom: calc(100% + 4px);
  box-sizing: border-box;
  width: min(100%, 290px);
  max-height: min(55vh, 240px);
  overflow: auto;
  padding: 8px;
  border: 1px solid #dfe5ea;
  border-radius: 8px;
  background: #fff;
  box-shadow: 0 4px 16px rgb(29 42 65 / 15%);
  white-space: normal;
}

.context-popover-left { left: 0; max-height: min(55vh, 490px); }
.usage-details { color: #526170; font-size: 12px; line-height: 1.6; font-variant-numeric: tabular-nums; }
.usage-details strong, .usage-details div { display: flex; justify-content: space-between; }
.usage-details strong { margin-top: 4px; color: #24374b; }
.usage-details div { padding-left: 8px; }
.usage-details progress { width: 100%; height: 6px; accent-color: #277865; }
.usage-details small { display: block; margin: 4px 0; font-size: 11px; }
.context-popover-right { right: 0; }

.context-presets, .custom-limit {
  display: flex;
  flex-wrap: wrap;
  gap: 5px;
  align-items: end;
}

.context-preset, .custom-limit button {
  padding: 2px 7px;
  border: 1px solid #d6dee9;
  border-radius: 4px;
  background: #f7f9fc;
  color: inherit;
  font: inherit;
  cursor: pointer;
}

.context-preset[aria-pressed='true'] {
  background: #e4eefc;
  border-color: #adc3e1;
}

.custom-limit {
  margin-top: 8px;
}

.custom-limit label {
  display: grid;
  gap: 2px;
}

.custom-limit input {
  box-sizing: border-box;
  width: 108px;
  font: inherit;
}

.context-note {
  margin-top: 3px;
}

ol {
  margin: 4px 0 0;
  padding: 0;
  list-style: none;
}
</style>
