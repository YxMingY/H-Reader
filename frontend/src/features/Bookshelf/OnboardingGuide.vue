<template>
  <section class="guide" aria-labelledby="onboarding-title">
    <h1 id="onboarding-title">欢迎使用 H-Reader</h1>

    <section class="guide-row" aria-labelledby="onboarding-folder">
      <div class="row-copy">
        <h2 id="onboarding-folder">书库</h2>
        <p v-if="defaultFolder" class="folder-path">{{ defaultFolder }}</p>
        <p v-else>支持普通 PDF 文件夹和 Zotero，添加书库开始阅读。</p>
      </div>
      <div v-if="defaultFolder" class="actions">
        <button v-if="hasLibraries" class="guide-button" :disabled="busy" @click="emit('manage-libraries')">切换书库</button>
        <button class="guide-button" :disabled="busy" @click="chooseFolder">添加书库</button>
        <button class="guide-button primary" @click="emit('ready')">进入书架</button>
      </div>
      <div v-else class="actions">
        <button v-if="hasLibraries" class="guide-button" :disabled="busy" @click="emit('manage-libraries')">打开已有书库</button>
        <button class="guide-button primary" :disabled="busy" @click="chooseFolder">添加书库</button>
      </div>
    </section>

    <section class="guide-row" aria-labelledby="onboarding-ai">
      <div class="row-copy">
        <h2 id="onboarding-ai">AI 设置</h2>
        <p>{{ hasApiKey ? '已保存 API Key' : '可稍后配置，阅读 PDF 无需 API Key。' }}</p>
      </div>
      <button class="guide-button" @click="emit('settings-opened')">打开设置</button>
    </section>
  </section>
</template>

<script setup>
defineProps({
  busy: Boolean,
  hasLibraries: Boolean,
  hasApiKey: {
    type: Boolean,
    required: true
  },
  defaultFolder: {
    type: String,
    default: ''
  }
});

const emit = defineEmits(['settings-opened', 'choose-folder', 'manage-libraries', 'ready']);
const chooseFolder = () => emit('choose-folder');
</script>

<style scoped>
.guide {
  max-width: 640px;
  margin: 16px auto 0;
  padding: 24px;
  border: 1px solid var(--border-color);
  border-radius: 12px;
  background: var(--header-bg);
  box-shadow: var(--shadow-sm);
  color: var(--text-primary);
}

.guide h1 {
  margin: 0 0 8px;
  font-size: 24px;
  font-weight: 650;
  line-height: 1.3;
}

.guide-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  padding-block: 16px;
}

.guide-row + .guide-row {
  border-top: 1px solid var(--border-color);
  padding-bottom: 0;
}

.row-copy {
  min-width: 0;
}

.guide h2 {
  margin: 0 0 4px;
  font-size: 15px;
  font-weight: 600;
}

.guide p {
  margin: 0;
  color: var(--text-secondary);
  font-size: 13px;
  line-height: 1.5;
}

.folder-path {
  overflow-wrap: anywhere;
}

.actions {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  flex-shrink: 0;
}

.guide-button {
  flex-shrink: 0;
  min-height: 34px;
  padding: 0 14px;
  border: 1px solid var(--border-color);
  border-radius: 8px;
  background: var(--bg-color);
  color: var(--text-primary);
  font: inherit;
  font-size: 13px;
  cursor: pointer;
}

.guide-button:hover,
.guide-button:focus-visible {
  border-color: var(--accent-color);
}

.guide-button.primary {
  border-color: var(--accent-color);
  background: var(--accent-color);
  color: var(--on-accent);
}

.guide-button.primary:hover {
  opacity: 0.9;
}

@media (max-width: 620px) {
  .guide {
    margin-top: 0;
    padding: 16px;
  }

  .guide-row {
    flex-direction: column;
    align-items: flex-start;
    gap: 10px;
  }
}
</style>
