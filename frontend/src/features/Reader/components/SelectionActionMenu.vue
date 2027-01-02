<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import SelectionActionIcon from './SelectionActionIcon.vue';

const props = defineProps({
  heading: { type: String, default: '' },
  position: { type: Object, required: true },
  actions: { type: Array, required: true },
  dictionaryEntry: { type: Object, default: null },
});

const emit = defineEmits(['close', 'editing-change']);
const menu = ref(null);
const toolbar = ref(null);
const above = ref(false);
const chatButton = ref(null);
const chatPanel = ref(null);
const chatPlacement = ref({});
const chatLocked = ref(false);
let openedByHover = false;
const placement = ref({ left: '0px', top: '0px' });
const pending = ref(false);
const error = ref('');
const inputAction = ref(null);
const inputValue = ref('');
const actionInput = ref(null);
const moreOpen = ref(false);
const primaryActions = computed(() => props.actions.filter(action => !action.secondary));
const secondaryActions = computed(() => props.actions.filter(action => action.secondary));

async function openChat(hover = false) {
  if (pending.value || moreOpen.value) return;
  openedByHover = hover;
  moreOpen.value = true;
  await nextTick();
  placeChat();
}

function closeChat() {
  moreOpen.value = false;
  chatPlacement.value = {};
  chatLocked.value = false;
  openedByHover = false;
}

function leaveChat(event) {
  if (event.pointerType === 'mouse' && !chatLocked.value) closeChat();
}

function blurChat(event) {
  if (!event.currentTarget.contains(event.relatedTarget)) closeChat();
}

async function toggleChat() {
  if (moreOpen.value && !openedByHover) {
    closeChat();
    return;
  }
  chatLocked.value = true;
  openedByHover = false;
  await openChat();
}

async function focusChat() {
  chatLocked.value = true;
  await openChat();
  chatPanel.value?.querySelector('button')?.focus();
}

function placeChat() {
  if (!chatPanel.value || !chatButton.value) return;
  const button = chatButton.value.getBoundingClientRect();
  const panel = chatPanel.value.getBoundingClientRect();
  const margin = 8;
  const fitsRight = button.right + panel.width <= window.innerWidth - margin;
  const beside = fitsRight || button.left - panel.width >= margin;
  const left = fitsRight ? button.right : button.left - panel.width;
  const top = beside
    ? button.top
    : above.value ? button.top - panel.height : button.bottom;
  chatPlacement.value = {
    left: `${Math.max(margin, Math.min(left, window.innerWidth - panel.width - margin)) - button.left}px`,
    top: `${Math.max(margin, Math.min(top, window.innerHeight - panel.height - margin)) - button.top}px`,
  };
}

async function placeMenu() {
  if (!menu.value) return;
  const { offsetWidth, offsetHeight } = menu.value;
  const { x, top, bottom } = props.position;
  const margin = 8;
  const gap = 6;
  const below = window.innerHeight - margin - bottom - gap;
  const spaceAbove = top - gap - margin;
  above.value = offsetHeight > below && spaceAbove > below;
  const rowWidth = toolbar.value?.scrollWidth || offsetWidth;
  const preferredTop = above.value ? top - offsetHeight - gap : bottom + gap;
  placement.value = {
    left: `${Math.max(margin, Math.min(x - rowWidth / 2, window.innerWidth - offsetWidth - margin))}px`,
    top: `${Math.max(margin, Math.min(preferredTop, window.innerHeight - offsetHeight - margin))}px`,
  };
  await nextTick();
  placeChat();
}

async function chooseAction(action) {
  if (action.inputPlaceholder) {
    closeChat();
    inputAction.value = action;
    inputValue.value = '';
    error.value = '';
    emit('editing-change', true);
    await nextTick();
    placeMenu();
    actionInput.value?.focus();
    return;
  }
  await runAction(action);
}

function cancelInput() {
  if (pending.value) return;
  inputAction.value = null;
  error.value = '';
  emit('editing-change', false);
  nextTick(placeMenu);
}

function handleInputEscape(event) {
  if (event.isComposing) return;
  event.stopPropagation();
  cancelInput();
}

function handleMenuEscape(event) {
  if (event.key === 'Escape' && !event.isComposing && !inputAction.value && !pending.value) {
    if (moreOpen.value) {
      closeChat();
      chatButton.value?.focus();
    }
    else emit('close');
  }
}

async function submitInput() {
  const value = inputValue.value.trim();
  if (!inputAction.value || !value) return;
  await runAction(inputAction.value, value);
}

async function runAction(action, value) {
  if (pending.value) return;
  pending.value = true;
  error.value = '';
  try {
    await action.run(value);
  } catch (err) {
    error.value = err?.message || '操作失败，请重试。';
  } finally {
    pending.value = false;
  }
}

watch(() => props.position, () => {
  closeChat();
  error.value = '';
  nextTick(placeMenu);
});
watch([error, () => props.dictionaryEntry], placeMenu, { flush: 'post' });
onMounted(() => {
  placeMenu();
  window.addEventListener('resize', placeMenu);
  document.addEventListener('keydown', handleMenuEscape);
});
onBeforeUnmount(() => {
  window.removeEventListener('resize', placeMenu);
  document.removeEventListener('keydown', handleMenuEscape);
  if (inputAction.value) emit('editing-change', false);
});
</script>

<template>
  <Teleport to="body">
    <div
      ref="menu"
      class="selection-action-menu"
      :class="{ above, expanded: inputAction || dictionaryEntry }"
      :style="placement"
      role="group"
      aria-label="PDF 选区操作"
      :aria-busy="pending"
    >
      <form v-if="inputAction" class="selection-input-form" @submit.prevent="submitInput" @keydown.esc="handleInputEscape">
        <input
          ref="actionInput"
          v-model="inputValue"
          type="text"
          :aria-label="inputAction.inputPlaceholder"
          :placeholder="inputAction.inputPlaceholder"
          :readonly="pending"
        />
        <div class="selection-actions">
          <button type="submit" :disabled="pending || !inputValue.trim()">发送</button>
          <button type="button" :disabled="pending" @click="cancelInput">取消</button>
        </div>
      </form>
      <div v-else ref="toolbar" class="selection-actions selection-toolbar" @mousedown.prevent>
        <button
          v-for="action in primaryActions"
          :key="action.id"
          type="button"
          :class="{ 'icon-button': action.icon }"
          :aria-label="action.icon ? action.label : undefined"
          :title="action.icon ? action.label : undefined"
          :disabled="pending"
          @click="chooseAction(action)"
        >
          <SelectionActionIcon v-if="action.icon" :name="action.icon" />
          <template v-else>{{ action.label }}</template>
        </button>
        <div v-if="secondaryActions.length" class="chat-actions"
          @pointerleave="leaveChat" @focusout="blurChat">
          <button
            ref="chatButton"
            type="button"
            class="icon-button"
            aria-label="右侧聊天"
            title="右侧聊天"
            :disabled="pending"
            :aria-expanded="moreOpen"
            @pointerenter="$event.pointerType === 'mouse' && openChat(true)"
            @click="toggleChat"
            @keydown.down.prevent="focusChat"
          ><SelectionActionIcon name="sidebar-chat" /></button>
          <div v-if="moreOpen" ref="chatPanel" class="chat-branches" :style="chatPlacement"
            role="group" aria-label="右侧聊天操作">
            <button
              v-for="action in secondaryActions"
              :key="action.id"
              type="button"
              :disabled="pending"
              @click="chooseAction(action)"
            >{{ action.label }}</button>
          </div>
        </div>
      </div>
      <div v-if="heading" class="selection-heading">{{ heading }}</div>
      <div v-if="dictionaryEntry && !inputAction" class="dictionary-entry">
        <strong lang="en">{{ dictionaryEntry.word }}</strong>
        <span v-if="dictionaryEntry.phonetic" class="dictionary-phonetic">{{ dictionaryEntry.phonetic }}</span>
        <div class="dictionary-translation" lang="zh">{{ dictionaryEntry.translation }}</div>
      </div>
      <div v-if="error" class="selection-error" role="alert">{{ error }}</div>
    </div>
  </Teleport>
</template>

<style scoped>
.selection-action-menu {
  display: flex;
  flex-direction: column;
  position: fixed;
  z-index: 10000;
  box-sizing: border-box;
  width: max-content;
  max-width: min(260px, calc(100vw - 16px));
  padding: 4px;
  border: 1px solid var(--reader-line);
  border-radius: 8px;
  background: var(--reader-surface);
  color: var(--reader-ink);
  box-shadow: var(--reader-popover-shadow);
  font-size: 13px;
}

.selection-action-menu.expanded {
  width: min(300px, calc(100vw - 16px));
  max-width: calc(100vw - 16px);
}

.selection-action-menu.above {
  flex-direction: column-reverse;
}

.selection-heading,
.selection-error {
  margin: 4px;
}

.dictionary-entry {
  border-top: 1px solid var(--reader-line);
  padding: 6px 5px;
}

.dictionary-phonetic {
  margin-left: 8px;
  color: var(--reader-muted);
}

.dictionary-translation {
  margin-top: 4px;
  max-height: min(160px, 35vh);
  overflow: auto;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.selection-input-form {
  display: grid;
  gap: 6px;
}

.selection-input-form input {
  box-sizing: border-box;
  width: 100%;
  min-width: 0;
  padding: 6px 9px;
  border: 1px solid var(--reader-line);
  border-radius: 5px;
  font: inherit;
}

.selection-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 3px;
}

.above .dictionary-entry {
  border-top: 0;
  border-bottom: 1px solid var(--reader-line);
}

.selection-toolbar {
  align-self: flex-start;
  width: max-content;
  max-width: 100%;
}

.chat-actions {
  position: relative;
}

.chat-branches {
  position: absolute;
  z-index: 1;
  display: grid;
  min-width: max-content;
  padding: 3px;
  border: 1px solid var(--reader-line);
  border-radius: 7px;
  background: var(--reader-surface);
  box-shadow: var(--reader-popover-shadow);
}

.chat-branches button {
  text-align: left;
  white-space: nowrap;
}

.selection-actions .icon-button {
  display: grid;
  place-items: center;
  width: 32px;
  height: 32px;
  padding: 0;
  color: var(--reader-ink);
}

.selection-actions button {
  min-height: 28px;
  padding: 3px 6px;
  border: 1px solid transparent;
  border-radius: 4px;
  background: transparent;
  color: var(--reader-accent);
  cursor: pointer;
}

.selection-actions button:hover:not(:disabled) {
  background: var(--reader-tint);
}

.selection-actions button:disabled {
  opacity: 0.65;
  cursor: wait;
}

.selection-error {
  color: var(--reader-danger);
  overflow-wrap: anywhere;
}
</style>
