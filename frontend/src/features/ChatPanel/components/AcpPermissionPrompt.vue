<template>
  <Teleport to="body">
    <div v-if="current" class="acp-permission-layer" @click.self="deny" @keydown.esc.stop.prevent="deny">
      <div
        ref="dialogRef"
        class="acp-permission-dialog"
        role="dialog"
        aria-modal="true"
        :aria-labelledby="titleId"
        :aria-describedby="descriptionId"
      >
        <h3 :id="titleId" class="acp-permission-title">外部 Agent 请求权限</h3>
        <p :id="descriptionId" class="acp-permission-description">
          Agent 需要你确认后才会继续。此次选择只对本次操作有效。
        </p>
        <dl class="acp-permission-details">
          <dt>操作</dt>
          <dd>{{ operationTitle }}</dd>
          <dt>类型</dt>
          <dd>{{ kindLabel(current.kind) }}</dd>
        </dl>
        <div class="acp-permission-actions">
          <button ref="denyButton" type="button" class="acp-permission-btn deny" :disabled="busy" @click="deny">
            拒绝
          </button>
          <button
            v-if="grantOption"
            type="button"
            class="acp-permission-btn allow"
            :disabled="busy"
            @click="grant"
          >
            允许一次
          </button>
        </div>
      </div>
    </div>
  </Teleport>
</template>

<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';

const props = defineProps({
  requests: { type: Array, default: () => [] },
  resolve: { type: Function, required: true },
});

const titleId = 'acp-permission-title';
const descriptionId = 'acp-permission-description';
const dialogRef = ref(null);
const denyButton = ref(null);
const busy = ref(false);
let previousFocus;

const current = computed(() => props.requests[0] || null);
const grantOption = computed(() => (current.value?.options || []).find(option => option.kind === 'allow_once'));
const denyOption = computed(() => (current.value?.options || []).find(option => option.kind === 'reject_once'));
const operationTitle = computed(() => {
  const title = typeof current.value?.title === 'string' ? current.value.title.trim() : '';
  return title || '未提供操作说明';
});

watch(() => current.value?.permissionId, async (id) => {
  busy.value = false;
  if (!id) {
    restoreFocus();
    return;
  }
  if (!previousFocus) previousFocus = document.activeElement;
  await nextTick();
  denyButton.value?.focus();
}, { immediate: true });

onMounted(() => document.addEventListener('keydown', handleDocumentKeydown, true));
onBeforeUnmount(() => {
  document.removeEventListener('keydown', handleDocumentKeydown, true);
  restoreFocus();
});

function deny() {
  choose(denyOption.value?.id || '');
}

function grant() {
  if (grantOption.value) choose(grantOption.value.id);
}

async function choose(optionID) {
  const request = current.value;
  if (!request || busy.value) return;
  busy.value = true;
  try {
    await props.resolve(request.permissionId, optionID);
  } finally {
    busy.value = false;
  }
}

function kindLabel(kind) {
  switch (kind) {
    case 'execute': return '执行操作';
    case 'edit': return '修改内容';
    case 'delete': return '删除内容';
    case 'move': return '移动内容';
    case 'read': return '读取内容';
    case 'search': return '搜索内容';
    case 'fetch': return '访问外部数据';
    default: return '其他操作';
  }
}

function restoreFocus() {
  const target = previousFocus;
  previousFocus = undefined;
  if (target && document.contains(target) && typeof target.focus === 'function') {
    target.focus();
  }
}

function handleDocumentKeydown(event) {
  if (!current.value) return;
  if (event.key === 'Escape') {
    event.preventDefault();
    event.stopPropagation();
    deny();
    return;
  }
  if (event.key !== 'Tab') return;
  const buttons = [...(dialogRef.value?.querySelectorAll('button:not(:disabled)') || [])];
  if (!buttons.length) return;
  const first = buttons[0];
  const last = buttons[buttons.length - 1];
  if (event.shiftKey && document.activeElement === first) {
    event.preventDefault();
    last.focus();
  } else if (!event.shiftKey && document.activeElement === last) {
    event.preventDefault();
    first.focus();
  }
}
</script>

<style scoped>
.acp-permission-layer {
  position: fixed;
  inset: 0;
  z-index: 1200;
  display: grid;
  place-items: center;
  padding: 24px;
  background: rgba(15, 23, 36, 0.32);
  backdrop-filter: blur(2px);
}

.acp-permission-dialog {
  width: min(460px, 100%);
  box-sizing: border-box;
  border: 1px solid rgba(0, 0, 0, 0.1);
  border-radius: 16px;
  background: #fff;
  box-shadow: 0 18px 48px rgba(20, 30, 45, 0.22);
  padding: 20px;
  color: var(--text-primary);
}

.acp-permission-title {
  margin: 0;
  font-size: 16px;
  line-height: 1.3;
}

.acp-permission-description {
  margin: 8px 0 0;
  color: var(--text-secondary);
  font-size: 13px;
  line-height: 1.55;
}

.acp-permission-details {
  display: grid;
  grid-template-columns: max-content minmax(0, 1fr);
  gap: 6px 12px;
  margin: 16px 0 0;
  padding: 12px;
  border-radius: 10px;
  background: #f6f8fb;
  font-size: 13px;
}

.acp-permission-details dt {
  color: var(--text-secondary);
}

.acp-permission-details dd {
  margin: 0;
  overflow-wrap: anywhere;
}

.acp-permission-actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 18px;
}

.acp-permission-btn {
  min-width: 84px;
  height: 34px;
  border-radius: 10px;
  border: 1px solid rgba(0, 0, 0, 0.1);
  padding: 0 14px;
  font: inherit;
  font-size: 13px;
  cursor: pointer;
}

.acp-permission-btn.deny {
  background: #fff;
  color: var(--text-primary);
}

.acp-permission-btn.allow {
  background: var(--accent-color);
  border-color: transparent;
  color: #fff;
}

.acp-permission-btn:disabled {
  opacity: 0.55;
  cursor: default;
}
</style>
