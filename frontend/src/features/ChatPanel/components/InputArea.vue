<template>
  <!--
    InputArea - 消息输入区域组件
    
    职责：
    - 提供文本输入框（支持多行、快捷键发送）
    - 显示和管理图片附件（预览、删除）
    - 支持粘贴截图和选择文件
    - 提供发送按钮和操作按钮
    - 显示错误消息
  -->
  <div class="chat-composer">
    <slot name="options" />
    <!-- 附件预览区：显示已选择的图片缩略图 -->
    <div v-if="attachments.length" class="attachment-strip">
      <div v-for="item in attachments" :key="item.id" class="attachment-thumb">
        <img 
          :src="item.compressedDataUrl" 
          :alt="item.name" 
          @click="previewAttachment(item)"
          style="cursor: pointer;"
        />
        <!-- 文件大小标签 -->
        <div class="attachment-size">{{ formatFileSize(item.size) }}</div>
        <!-- 移除附件按钮 -->
        <button type="button" class="attachment-remove" @click="removeAttachment(item.id)">×</button>
      </div>
    </div>
    

    <!-- 文本输入框：支持多行输入、快捷键发送和粘贴图片 -->
    <textarea
      ref="textareaRef"
      :value="draft"
      class="chat-input"
      rows="3"
      placeholder="输入问题，也可以粘贴截图…"
      aria-label="聊天消息"
      @input="updateDraft($event.target.value)"
      @keydown.enter="handleEnter"
      @paste="handlePaste"
    ></textarea>

    <!-- 操作按钮区：图片选择和发送按钮 -->
    <div class="composer-actions">
      <!-- 隐藏的文件选择器 -->
      <input
        ref="localFileInputRef"
        class="file-input"
        type="file"
        accept="image/*"
        multiple
        @change="handleFileInput"
      />
      <!-- 触发文件选择器 -->
      <button class="attachment-button" type="button" @click="handlePickImages" aria-label="添加图片" title="添加图片">
        <svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="1.7" aria-hidden="true"><rect x="3" y="3" width="18" height="18" rx="4"/><circle cx="8" cy="8" r="1.5"/><path d="m3 17 6-6 4 4 3-3 5 5"/></svg>
      </button>
      <div v-if="modelGroups.length" class="model-picker" @focusout="closeModelPickerOnBlur" @keydown.esc.stop="closeModelPicker">
        <button
          ref="modelButton"
          class="chat-header-btn model-button"
          type="button"
          :disabled="sending || sendDisabled"
          :aria-expanded="modelPickerOpen"
          :aria-label="modelSelection.model ? `切换模型，当前为 ${modelSelection.model}` : '选择模型'"
          :title="modelSelection.model || '选择模型'"
          @pointerdown.prevent
          @click="toggleModelPicker"
        >
          <span>{{ switchingModel ? '正在切换…' : modelSelection.model || '选择模型' }}</span>
          <svg viewBox="0 0 12 12" width="12" height="12" fill="none" stroke="currentColor" stroke-width="1.4" aria-hidden="true"><path d="m3 7.5 3-3 3 3"/></svg>
        </button>
        <div v-if="modelPickerOpen" ref="modelOptions" class="model-options" role="group" aria-label="切换右侧栏对话模型">
          <div v-for="profile in modelGroups" :key="profile.id" class="model-group" role="group" :aria-label="profile.name">
            <button class="model-group-label" type="button" :aria-expanded="expandedModelGroups.has(profile.id)"
              @pointerdown.prevent @click="toggleModelGroup(profile.id, $event)">
              <span>{{ profile.name }}</span>
              <svg viewBox="0 0 12 12" width="12" height="12" fill="none" stroke="currentColor" stroke-width="1.4" aria-hidden="true"><path d="m4.5 3 3 3-3 3"/></svg>
            </button>
            <div v-if="expandedModelGroups.has(profile.id)">
              <button
                v-for="model in profile.models"
                :key="model"
                class="model-option"
                type="button"
                :aria-pressed="isSelectedModel(profile.id, model)"
                @pointerdown.prevent
                @click="chooseModel(profile.id, model)"
              >
                <span>{{ model }}</span>
                <svg v-if="isSelectedModel(profile.id, model)" viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.7" aria-hidden="true"><path d="m3 8 3 3 7-7"/></svg>
              </button>
            </div>
          </div>
        </div>
      </div>
      <span class="composer-shortcut" :title="shortcutLabel">{{ shortcutLabel }}</span>
      <!-- 发送和停止共用一个按钮 -->
      <button class="chat-header-btn primary" type="button" @click="sending ? emit('stop-message') : sendMessage()" :disabled="sending ? stopping : sendDisabled">
        {{ sending ? '停止' : retryableAnswer ? '重试' : '发送' }}
      </button>
    </div>

    <!-- 错误消息显示 -->
    <p v-if="errorMessage" class="chat-error">{{ errorMessage }}</p>
  </div>
</template>

<script setup>
/**
 * InputArea - 消息输入区域组件
 * 
 * 功能说明：
 * - 多行文本输入，支持可配置的发送快捷键
 * - 图片附件管理：添加、预览、删除
 * - 支持剪贴板粘贴截图（通过 handlePaste）
 * - 使用 :value + @input 模式实现 prop 双向绑定
 */

import { computed, nextTick, ref, watch } from 'vue';
import { sidebarShortcutLabel } from '../../../composables/keyboardPlatform.js';
import { sidebarSendShortcut } from '../../../composables/useChatShortcut';
import { previewImage } from '../../../composables/useImagePreview';

// ========================================
// Props 定义
// ========================================

const props = defineProps({
  modelProfiles: { type: Array, default: () => [] },
  modelSelection: { type: Object, default: () => ({}) },
  switchingModel: Boolean,
  sendDisabled: Boolean,
  /** 当前输入的文本内容（使用 :value + @update:draft 实现双向绑定） */
  draft: {
    type: String,
    required: true
  },
  /** 已选择的图片附件列表（包含原始和压缩数据） */
  attachments: {
    type: Array,
    required: true
  },
  stopping: Boolean,
  retryableAnswer: Boolean,
  /** 是否正在发送消息 */
  sending: {
    type: Boolean,
    default: false
  },
  /** 错误消息 */
  errorMessage: {
    type: String,
    default: ''
  },
  /** 输入时清除错误的回调函数 */
  clearErrorOnInput: {
    type: Function,
    required: true
  },
  /** 处理粘贴事件的回调函数 */
  handlePaste: {
    type: Function,
    required: true
  },
  /** 移除附件的回调函数 */
  removeAttachment: {
    type: Function,
    required: true
  },
  /** 处理文件选择的回调函数 */
  handleFileInput: {
    type: Function,
    required: true
  },
  /** 更新附件质量的回调函数 */
  updateAttachmentQuality: {
    type: Function,
    required: true
  }
});

// ========================================
// 本地响应式状态
// ========================================

/** 本地文件选择器 ref（用于模板绑定） */
const localFileInputRef = ref(null);

// ========================================
// 工具函数
// ========================================

/**
 * 格式化文件大小为人类可读的格式
 * @param {number} bytes - 文件大小（字节）
 * @returns {string} 格式化后的文件大小字符串
 */
const formatFileSize = (bytes) => {
  if (!bytes || bytes === 0) return '0 B';
  
  const units = ['B', 'KB', 'MB', 'GB'];
  let size = bytes;
  let unitIndex = 0;
  
  while (size >= 1024 && unitIndex < units.length - 1) {
    size /= 1024;
    unitIndex++;
  }
  
  // 保留一位小数，如果是整数则不显示小数点
  const formatted = size % 1 === 0 ? size.toFixed(0) : size.toFixed(1);
  return `${formatted} ${units[unitIndex]}`;
};

// ========================================
// 事件定义
// ========================================

const emit = defineEmits([
  /** 用户点击发送按钮时触发 */
  'send-message',
  'stop-message',
  /** 输入内容变化时触发（用于 v-model 双向绑定） */
  'update:draft',
  'select-model',
]);

const modelButton = ref(null);
const modelOptions = ref(null);
const modelPickerOpen = ref(false);
const expandedModelGroups = ref(new Set());
const modelGroups = computed(() => props.modelProfiles.filter(profile => profile.hasKey && profile.models.length));
const shortcutLabel = computed(() => sidebarShortcutLabel(sidebarSendShortcut.value));

const isSelectedModel = (profileId, model) =>
  props.modelSelection.profileId === profileId && props.modelSelection.model === model;

function closeModelPicker() {
  if (!modelPickerOpen.value) return;
  modelPickerOpen.value = false;
  modelButton.value?.focus();
}

function closeModelPickerOnBlur(event) {
  if (!event.currentTarget.contains(event.relatedTarget)) modelPickerOpen.value = false;
}

async function toggleModelPicker() {
  if (modelPickerOpen.value) {
    closeModelPicker();
    return;
  }
  const { profileId, model } = props.modelSelection;
  const defaultGroup = modelGroups.value.find(profile => profile.id === profileId && profile.models.includes(model))
    ?? modelGroups.value[0];
  expandedModelGroups.value = new Set(defaultGroup ? [defaultGroup.id] : []);
  modelPickerOpen.value = true;
  await nextTick();
  modelOptions.value?.querySelector('.model-group-label[aria-expanded="true"]')?.focus();
}

function toggleModelGroup(profileId, event) {
  event.currentTarget.focus();
  if (expandedModelGroups.value.has(profileId)) expandedModelGroups.value.delete(profileId);
  else expandedModelGroups.value.add(profileId);
}

function chooseModel(profileId, model) {
  closeModelPicker();
  if (!isSelectedModel(profileId, model)) emit('select-model', { profileId, model });
}

watch(() => props.sending || props.sendDisabled, (busy) => {
  if (busy) modelPickerOpen.value = false;
});

// ========================================
// 事件处理函数
// ========================================

/**
 * 处理点击“添加图片”按钮
 * 使用本地 ref 触发文件选择器
 */
const handlePickImages = () => {
  console.log('InputArea: 触发文件选择器');
  console.log('localFileInputRef.value:', localFileInputRef.value);
  localFileInputRef.value?.click();
};

/**
 * 预览附件图片
 * @param {Object} attachment - 附件对象（包含原始和压缩数据）
 */
const previewAttachment = (attachment) => {
  // 传递完整的附件对象，以便在预览中进行质量调节
  previewImage(attachment.compressedDataUrl, attachment.name, attachment);
};

/**
 * 处理质量滑块变化
 * @param {string} id - 附件 ID
 * @param {string|number} value - 质量百分比 (50-100)
 */
const handleQualityChange = (id, value) => {
  const quality = Math.max(0.5, Math.min(1.0, Number(value) / 100));
  props.updateAttachmentQuality(id, quality);
};

function updateDraft(value) {
  emit('update:draft', value);
  props.clearErrorOnInput();
}

function handleEnter(event) {
  if (event.isComposing || event.keyCode === 229) return;
  const command = event.metaKey || event.ctrlKey;
  const sends = !event.shiftKey && !event.altKey &&
    (sidebarSendShortcut.value === 'enter' ? !command : command);

  if (sends) {
    event.preventDefault();
    if (!event.repeat) sendMessage();
  } else if (command || event.altKey || event.shiftKey) {
    // Modified Enter does not consistently insert a newline in WebView.
    event.preventDefault();
    const input = event.currentTarget;
    input.setRangeText('\n', input.selectionStart, input.selectionEnd, 'end');
    updateDraft(input.value);
  }
}

/**
 * 发送消息
 * 触发 send-message 事件，由父组件处理实际发送逻辑
 */
const sendMessage = () => {
  if (!props.sending && !props.sendDisabled) emit('send-message');
};

const textareaRef = ref(null);

function focusAtEnd() {
  const textarea = textareaRef.value;
  if (!textarea) return;

  const end = textarea.value.length;
  textarea.focus();
  textarea.setSelectionRange(end, end);
  textarea.scrollTop = textarea.scrollHeight;
}

defineExpose({ focusAtEnd });
</script>

<style scoped>
.chat-composer {
  flex-shrink: 0;
  border: 1px solid var(--reader-line);
  border-radius: 14px;
  background: #fff;
  box-shadow: 0 2px 8px rgb(29 42 65 / 4%);
  transition: border-color .15s, box-shadow .15s;
}

.chat-composer:focus-within {
  border-color: var(--reader-accent);
  box-shadow: 0 0 0 3px var(--reader-tint);
}

.chat-header-btn {
  border: 1px solid rgba(0, 0, 0, 0.08);
  background: rgba(255, 255, 255, 0.9);
  color: var(--text-primary);
  border-radius: 10px;
  height: 30px;
  padding: 0 10px;
  font-size: 12px;
  cursor: pointer;
}

.chat-header-btn.primary {
  background: var(--accent-color);
  color: #fff;
  border-color: transparent;
}

.attachment-strip {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(80px, 1fr));
  gap: 8px;
  margin: 10px 12px 0;
}

.attachment-thumb {
  position: relative;
  aspect-ratio: 1 / 1;
  border-radius: 14px;
  overflow: hidden;
  border: 1px solid rgba(0, 0, 0, 0.08);
  background: #fff;
}

.attachment-thumb img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}

.attachment-size {
  position: absolute;
  bottom: 0;
  left: 0;
  right: 0;
  padding: 2px 6px;
  background: rgba(0, 0, 0, 0.6);
  color: white;
  font-size: 10px;
  text-align: center;
  backdrop-filter: blur(4px);
}

.attachment-remove {
  position: absolute;
  top: 4px;
  right: 4px;
  width: 20px;
  height: 20px;
  border: none;
  border-radius: 999px;
  background: rgba(0, 0, 0, 0.58);
  color: #fff;
  cursor: pointer;
  z-index: 2;
}

.chat-input {
  width: 100%;
  box-sizing: border-box;
  display: block;
  resize: vertical;
  min-height: 88px;
  max-height: 200px;
  border-radius: 12px;
  border: 0;
  padding: 12px;
  font: inherit;
  font-size: 14px;
  line-height: 1.6;
  color: var(--text-primary);
  background: rgba(255, 255, 255, 0.96);
  outline: none;
}

.chat-input:focus {
  outline: none;
}

.composer-actions {
  padding: 0 10px 10px;
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 8px;
}

.attachment-button {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 30px;
  height: 30px;
  border: 0;
  border-radius: 8px;
  color: #617184;
  background: transparent;
  cursor: pointer;
}
.attachment-button:hover { background: var(--reader-tint); }
.model-picker {
  position: relative;
  flex: 0 1 auto;
  min-width: 0;
  max-width: 48%;
}
.model-button {
  display: flex;
  align-items: center;
  gap: 6px;
  width: 100%;
}
.model-button span, .composer-shortcut {
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}
.model-button svg, .model-option svg, .model-group-label svg {
  flex: none;
}
.model-button:hover:not(:disabled), .model-button[aria-expanded="true"] {
  background: var(--reader-tint);
}
.model-button:disabled {
  opacity: .55;
  cursor: default;
}
.model-options {
  position: absolute;
  z-index: 2;
  box-sizing: border-box;
  bottom: calc(100% + 8px);
  left: -30px;
  width: min(280px, calc(var(--chat-panel-width, 420px) - 64px));
  max-height: min(260px, 35vh);
  overflow: auto;
  padding: 5px;
  border: 1px solid var(--reader-line);
  border-radius: 12px;
  background: #fff;
  box-shadow: 0 8px 24px rgb(29 42 65 / 14%);
}
.model-group + .model-group {
  margin-top: 4px;
  border-top: 1px solid var(--border-color);
}
.model-group-label, .model-option {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  width: 100%;
  border: 0;
  border-radius: 8px;
  padding: 7px 8px;
  background: transparent;
  color: var(--text-primary);
  font: inherit;
  font-size: 12px;
  text-align: left;
  overflow-wrap: anywhere;
  cursor: pointer;
}
.model-group-label {
  color: var(--text-secondary);
  font-weight: 600;
}
.model-group-label[aria-expanded="true"] svg {
  transform: rotate(90deg);
}
.model-group-label:hover, .model-group-label:focus-visible,
.model-option:hover, .model-option:focus-visible, .model-option[aria-pressed="true"] {
  background: var(--reader-tint);
}
.model-option[aria-pressed="true"] {
  color: var(--accent-color);
}
.composer-shortcut {
  min-width: 0;
  margin-right: auto;
  color: #697686;
  font-size: 11px;
  line-height: 1.4;
}

.composer-actions > button {
  flex-shrink: 0;
  white-space: nowrap;
}
.chat-input::placeholder { color: #9aa4af; }
.chat-header-btn.primary:disabled { opacity: .55; cursor: default; }

.file-input {
  display: none;
}

.chat-error {
  -webkit-user-select: text;
  user-select: text;
  margin: 0 10px 10px;
  padding: 8px 12px;
  font-size: 13px;
  line-height: 1.5;
  color: #b42318;
  background: rgba(180, 35, 24, 0.08);
  border: 1px solid rgba(180, 35, 24, 0.2);
  border-radius: 8px;
  word-break: break-word;
  animation: errorFadeIn 0.3s ease-in;
}

@keyframes errorFadeIn {
  from {
    opacity: 0;
    transform: translateY(-5px);
  }
  to {
    opacity: 1;
    transform: translateY(0);
  }
}
</style>
