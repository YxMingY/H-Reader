<template>
  <Teleport to="body">
    <div v-if="open" class="settings-layer" @click.self="close">
      <div class="settings-panel" :inert="update.phase === 'restarting'" role="dialog" aria-modal="true" aria-label="设置">
        <div class="settings-header">
          <h3 class="settings-title">设置</h3>
          <button class="settings-close" type="button" :disabled="saving || prompts.saving.value || closing" @click="close" aria-label="关闭设置">×</button>
        </div>

        <nav class="settings-tabs" aria-label="设置分类">
          <button type="button" :disabled="importBusy || saving || prompts.saving.value || closing" :aria-pressed="section === 'general'" @click="section = 'general'">通用</button>
          <button type="button" :disabled="importBusy || saving || prompts.saving.value || closing" :aria-pressed="section === 'ai'" @click="section = 'ai'">AI 配置</button>
          <button type="button" :disabled="importBusy || saving || prompts.saving.value || closing" :aria-pressed="section === 'prompts'" @click="section = 'prompts'">提示词</button>
          <button type="button" :disabled="importBusy || saving || prompts.saving.value || closing" :aria-pressed="section === 'data'" @click="section = 'data'">数据管理</button>
          <button type="button" :disabled="importBusy || saving || prompts.saving.value || closing" :aria-pressed="section === 'devices'" @click="section = 'devices'">设备连接</button>
          <button type="button" :disabled="importBusy || saving || prompts.saving.value || closing" :aria-pressed="section === 'updates'" @click="section = 'updates'">关于与更新</button>
        </nav>

        <section v-if="section === 'general'" class="settings-section">
          <h4 id="theme-heading">外观主题</h4>
          <div class="theme-options" role="radiogroup" aria-labelledby="theme-heading">
            <label v-for="theme in readingThemes" :key="theme.id" class="theme-card"
              :data-reading-theme="theme.id" :data-scheme="theme.scheme" :class="{ selected: readingTheme === theme.id }">
              <span class="theme-preview" aria-hidden="true"><span></span></span>
              <input v-model="readingTheme" type="radio" name="reading-theme" :value="theme.id" />
              {{ theme.label }}
            </label>
          </div>
          <h4 id="paper-heading">PDF 页面外观</h4>
          <div class="paper-options" role="radiogroup" aria-labelledby="paper-heading">
            <label v-for="paper in pdfAppearances" :key="paper.id">
              <input type="radio" name="pdf-paper" v-model="pdfAppearance" :value="paper.id" />
              {{ paper.label }}
            </label>
          </div>
          <p class="paper-tip">纸张变色会影响插图，可用工具栏的半圆按钮临时切换。截图保留原色。</p>
          <h4>AI 回答字号</h4>
          <div v-for="option in answerSizes" :key="option.id" class="answer-size">
            <label :for="option.id">{{ option.label }}</label>
            <input :id="option.id" v-model.number="option.size.value" type="range"
              :min="minAnswerSize" :max="maxAnswerSize" step="1" />
            <output :for="option.id">{{ option.size.value }} px</output>
            <button type="button" class="settings-button secondary"
              :aria-label="`恢复${option.label}回答默认字号`" :disabled="option.size.value === defaultAnswerSize"
              @click="option.size.value = defaultAnswerSize">恢复默认</button>
          </div>
          <h4>书架封面</h4>
          <button class="settings-button" type="button" @click="clearCovers">清理封面缓存 · {{ coverSize }}</button>
          <h4>远程书库</h4>
          <button class="settings-button" type="button" @click="remoteCache(true)">清理 PDF 缓存 · {{ remoteSize }}</button>
          <p class="settings-hint">包含未完成的传输。保留正在阅读的 PDF、已保存的副本和待补齐的附件。</p>
          <h4>聊天快捷键</h4>
          <label class="settings-label" for="sidebar-send-shortcut">右侧栏发送键</label>
          <select id="sidebar-send-shortcut" v-model="sidebarSendShortcut" class="settings-select">
            <option value="enter">Enter 发送</option>
            <option value="modified-enter">⌘ / Ctrl + Enter 发送</option>
          </select>
        </section>

        <section v-else-if="section === 'prompts'" class="settings-section">
          <p class="settings-hint prompt-intro">自定义 AI 的角色与回答风格。保存后从下一次请求起生效，适用于已有和新建的会话。自定义提示词会随阅读数据同步，并包含在完整备份中。</p>
          <p class="settings-hint">文档信息、工具权限和引用规则由应用自动管理。</p>
          <p v-if="prompts.loading.value" class="settings-hint" role="status">正在读取默认提示词…</p>
          <template v-else-if="prompts.loadError.value">
            <p class="settings-error" role="alert">{{ prompts.loadError.value }}</p>
            <button class="settings-button secondary" type="button" @click="prompts.load">重试</button>
          </template>
          <template v-else-if="activePromptEditor">
            <div class="prompt-tabs" role="group" aria-label="提示词入口">
              <button v-for="entry in promptEntries" :key="entry.id" type="button"
                :aria-pressed="activePromptId === entry.id" :disabled="closing"
                @click="activePromptId = entry.id">
                {{ entry.label }}<span v-if="prompts.editors[entry.id].draft !== prompts.editors[entry.id].saved" class="prompt-dirty"> · 未保存</span>
              </button>
            </div>
            <div :key="activePromptId" class="prompt-editor">
              <div class="prompt-header">
                <label class="prompt-title" :for="`${activePromptId}-system-prompt`">{{ activePromptEntry.label }}提示词</label>
                <span class="settings-hint prompt-status" role="status">
                  {{ activePromptEditor.custom ? '自定义' : '默认' }}<template v-if="activePromptEditor.draft !== activePromptEditor.saved"> · 未保存</template>
                </span>
              </div>
              <p class="settings-hint">{{ activePromptEntry.scope }}</p>
              <textarea :id="`${activePromptId}-system-prompt`" v-model="activePromptEditor.draft"
                class="settings-input prompt-input" rows="12" spellcheck="false"
                :disabled="activePromptEditor.saving || closing" @input="activePromptEditor.error = ''" />
              <p v-if="activePromptEditor.error" class="settings-error" role="alert">{{ activePromptEditor.error }}</p>
              <div class="prompt-footer">
                <span class="settings-hint prompt-count">{{ Array.from(activePromptEditor.draft).length }} 字符</span>
                <button class="settings-button secondary" type="button" :aria-label="`恢复${activePromptEntry.label}默认提示词`"
                  :disabled="activePromptEditor.saving || closing || (!activePromptEditor.custom && activePromptEditor.draft === activePromptEditor.defaultValue)"
                  @click="prompts.save(activePromptEntry, true)">恢复默认</button>
                <button class="settings-button primary" type="button" :aria-label="`保存${activePromptEntry.label}提示词`"
                  :disabled="activePromptEditor.saving || closing || activePromptEditor.draft === activePromptEditor.saved"
                  @click="prompts.save(activePromptEntry)">{{ activePromptEditor.saving ? '保存中…' : '保存' }}</button>
              </div>
            </div>
          </template>
        </section>

        <template v-else-if="section === 'updates'">
          <section class="settings-section">
            <div class="update-row">
              <strong>H-Reader</strong>
              <span v-if="update.info" class="settings-hint">
                {{ update.info.version === 'dev' ? '开发版' : '版本 ' + update.info.version + ' · 构建 ' + update.info.build }}
              </span>
            </div>
            <p class="settings-hint">项目主页
              <button class="project-link" @click="visit('https://github.com/YxMingY/H-Reader')">GitHub ↗</button>
              <button class="project-link" @click="visit('https://gitee.com/xming-kaede/hreader')">Gitee ↗</button>
            </p>
          </section>
          <section class="settings-section" :aria-busy="update.busy">
            <h4>软件更新</h4>
            <label class="update-auto"><input type="checkbox" v-model="update.auto" /> 启动时自动检查更新</label>
            <div class="update-options">
              <label>更新通道
                <select class="settings-select" v-model="update.channel" :disabled="update.busy || update.phase === 'mac-ready'">
                  <option value="stable">正式版</option><option value="beta">测试版（含正式版）</option>
                </select>
              </label>
              <label>更新来源
                <select class="settings-select" v-model="update.source" :disabled="update.busy || update.phase === 'mac-ready'">
                  <option value="auto">自动选择</option><option value="github">GitHub</option><option value="gitee">Gitee</option>
                </select>
              </label>
            </div>
            <div class="update-row">
              <span class="settings-hint">{{ update.last ? '上次检查：' + new Date(update.last).toLocaleString('zh-CN') : '尚未完成检查' }}</span>
              <button class="settings-button" :class="update.result ? 'secondary' : 'primary'"
                :disabled="!update.info || !!update.info.disabled || update.busy || update.phase === 'mac-ready'" @click="updates.check()">
                {{ update.busy && !update.result ? '正在检查…' : '检查更新' }}
              </button>
            </div>
            <p v-if="update.error" class="settings-error" role="alert">
              {{ update.error }}
              <button v-if="(update.info?.canInstall || update.info?.sparkle) && update.result" class="project-link" @click="visit(update.result.download)">手动下载 ↗</button>
            </p>
            <p v-else-if="update.info?.disabled || update.status" class="settings-hint" role="status">{{ update.info?.disabled || update.status }}</p>
          </section>
          <section v-if="update.result" class="settings-section" aria-live="polite">
            <h4>发现新版本 {{ update.result.version }}</h4>
            <p v-if="update.result.notes" class="update-notes">{{ update.result.notes }}</p>
            <p class="settings-hint">{{ update.result.source === 'github' ? 'GitHub' : 'Gitee' }} · {{ (update.result.size / 1048576).toFixed(1) }} MB</p>
            <p v-if="update.info.installHint" class="settings-hint">{{ update.info.installHint }}</p>
            <p v-if="update.phase === 'mac-active'" role="status" class="settings-hint">请在 macOS 更新窗口中继续。</p>
            <div v-else-if="update.phase === 'mac-ready'" class="settings-actions">
              <button class="settings-button primary" @click="updates.macUpdate(prepareUpdate)">继续安装并重启</button>
            </div>
            <template v-else-if="['downloading', 'cancelling'].includes(update.phase)">
              <progress class="update-progress" aria-label="下载进度" :value="update.received" :max="update.result.size" />
              <div class="update-row">
                <span role="status">正在下载 {{ Math.floor(update.received / update.result.size * 100) }}% · {{ (update.received / 1048576).toFixed(1) }} MB / {{ (update.result.size / 1048576).toFixed(1) }} MB</span>
                <button class="settings-button secondary" :disabled="update.phase === 'cancelling'" @click="updates.cancel()">取消下载</button>
              </div>
            </template>
            <template v-else-if="['ready', 'restarting'].includes(update.phase)">
              <h4 role="status">{{ update.busy ? '正在准备重启…' : '更新已准备就绪' }}</h4>
              <p class="settings-hint">重启后覆盖安装，保留阅读数据和设置。Windows 可能要求管理员授权。退出应用后需重新下载。</p>
              <div class="settings-actions update-actions">
                <button class="settings-button secondary" :disabled="update.busy" @click="close">稍后安装</button>
                <button class="settings-button primary" :disabled="update.busy" @click="updates.restart(prepareUpdate)">重启并更新</button>
              </div>
            </template>
            <div v-else class="settings-actions update-actions">
              <button class="project-link" @click="updates.skip()">跳过此版本</button>
              <button class="settings-button secondary" @click="visit(update.result.page)">查看发行说明</button>
              <button v-if="update.info.canInstall" class="settings-button primary" @click="updates.download()">立即更新</button>
              <button v-else-if="update.info.sparkle" class="settings-button primary" @click="updates.macUpdate(prepareUpdate)">立即更新</button>
              <button v-else class="settings-button primary" @click="visit(update.result.download)">前往下载 ↗</button>
            </div>
          </section>
        </template>
        <DevicePanel v-else-if="section === 'devices'" />
        <section v-else-if="section === 'data'" class="settings-section">
          <h4>导出备份</h4>
          <p class="settings-hint">将全部书籍的阅读记录、笔记、聊天、图片，以及自定义提示词和 AI 阅读模式保存为 .hreader 文件。备份不包含 PDF 原文件和书库路径。</p>
          <label><input type="checkbox" v-model="includeProviders"> 包含供应商、模型选择和 API Key</label>
          <p v-if="includeProviders" class="settings-hint">API Key 将以明文保存，请妥善保管备份文件。</p>
          <label><input type="checkbox" v-model="includePreferences"> 包含本机软件偏好</label>
          <div class="settings-actions">
            <button type="button" class="settings-button primary" :disabled="exporting || saving || importBusy"
              @click="exportData({ full: true, paths: [], providers: includeProviders, preferences: includePreferences })">导出备份</button>
          </div>
          <ImportPanel :before-import="beforeImport" :after-import="afterImport" @busy="importBusy = $event" />
        </section>

        <template v-else>
          <p v-if="loading" class="settings-hint" role="status">正在读取设置…</p>
          <p v-if="error && !editing" class="settings-error" role="alert">{{ error }}</p>

          <template v-if="!loading">
            <section class="settings-section">
              <h4>供应商配置</h4>
              <ul v-if="settings.profiles.length" class="profile-list">
                <li v-for="profile in settings.profiles" :key="profile.id" class="profile-row">
                  <div>
                    <strong>{{ profile.name }}</strong>
                    <small>{{ providers[profile.provider] || profile.provider }} · {{ profile.models.length }} 个模型 · {{ profile.hasKey ? '已设置 Key' : '未设置 Key' }}</small>
                  </div>
                  <div class="profile-actions">
                    <button type="button" title="编辑" :aria-label="`编辑 ${profile.name}`" :disabled="saving" @click="editProfile(profile)">
                      <svg viewBox="0 0 24 24" aria-hidden="true">
                        <path d="M15 5l4 4M3 21l5-1L21 7a2.8 2.8 0 0 0-4-4L4 16z" />
                      </svg>
                    </button>
                    <button type="button" class="delete-profile" title="删除" :aria-label="`删除 ${profile.name}`"
                      :disabled="saving || editing || selectionChanged" @click="confirmDeleteProfile(profile)">
                      <svg viewBox="0 0 24 24" aria-hidden="true">
                        <path d="M3 6h18M9 6V3h6v3M5 6l1 14q0 1 1 1h10q1 0 1-1l1-14M10 10v7m4-7v7" />
                      </svg>
                    </button>
                  </div>
                </li>
              </ul>
              <button v-if="!editing" class="settings-button secondary" type="button" :disabled="saving" @click="editProfile()">新增供应商</button>

              <form v-if="editing" class="profile-editor" @submit.prevent="submitProfile">
                <label class="settings-label" for="profile-name">配置名称</label>
                <input id="profile-name" v-model.trim="draft.name" class="settings-input" :disabled="saving" required />

                <label class="settings-label" for="profile-provider">供应商</label>
                <select id="profile-provider" v-model="draft.provider" class="settings-select" :disabled="saving || draft.loadingKey" @change="changeProvider">
                  <option v-if="!providers[draft.provider]" :value="draft.provider">{{ draft.provider }}</option>
                  <option v-for="(label, provider) in providers" :key="provider" :value="provider">{{ label }}</option>
                </select>

                <template v-if="draft.provider === 'custom'">
                  <label class="settings-label" for="profile-base-url">API 地址</label>
                  <input id="profile-base-url" v-model.trim="draft.baseUrl" class="settings-input" type="url" placeholder="https://example.com/v1" :disabled="saving || draft.loadingKey" required @input="clearSavedKeyOnAddressChange" />
                  <p class="settings-hint">支持 OpenAI 兼容的 Chat Completions 接口。</p>
                </template>

                <label class="settings-label" for="profile-api-key">API Key</label>
                <input
                  id="profile-api-key"
                  v-model.trim="draft.apiKey"
                  class="settings-input"
                  :type="draft.id ? 'text' : 'password'"
                  autocomplete="off"
                  spellcheck="false"
                  autocapitalize="off"
                  :placeholder="canKeepKey ? '留空保留已保存的 Key' : '输入 API Key'"
                  :required="!canKeepKey"
                  :disabled="saving || draft.loadingKey"
                />
                <p v-if="draft.loadingKey" class="settings-hint" role="status">正在读取 API Key…</p>
                <p v-if="draft.keyError" class="settings-error" role="alert">{{ draft.keyError }}</p>
                <label class="settings-label" for="new-model-name">模型列表</label>
                <ul v-if="draft.models.length" class="profile-list">
                  <li v-for="model in draft.models" :key="model" class="profile-row">
                    <small>{{ model }}</small>
                    <button type="button" class="settings-button secondary" :disabled="saving" :aria-label="`删除模型 ${model}`" @click="removeModel(model)">删除</button>
                  </li>
                </ul>
                <div class="model-input-row">
                  <input id="new-model-name" v-model.trim="modelName" class="settings-input" placeholder="输入模型名称" spellcheck="false" :disabled="saving" @keydown.enter.prevent="addModel" />
                  <button type="button" class="settings-button secondary" :disabled="saving || !canAddModel" @click="addModel">添加</button>
                </div>
                <button type="button" class="settings-button secondary" :disabled="!canFetchModels" @click="fetchModels">
                  {{ modelDiscovery.loading ? '正在获取模型列表…' : '获取模型列表' }}
                </button>
                <p v-if="modelDiscovery.error" class="settings-error" role="alert">{{ modelDiscovery.error }}</p>
                <p v-else-if="modelDiscovery.models && !availableFetchedModels.length" class="settings-hint" role="status">
                  {{ modelDiscovery.models.length ? '返回的模型均已添加。' : '供应商未返回模型，可以手动添加。' }}
                </p>
                <fieldset v-if="availableFetchedModels.length" class="fetched-models" aria-labelledby="fetched-model-label" :disabled="saving">
                  <div class="fetched-model-header">
                    <span id="fetched-model-label" class="settings-label">选择要添加的模型</span>
                    <button type="button" class="settings-button secondary" @click="toggleFetchedModels">
                      {{ allFetchedModelsSelected ? '取消全选' : '全选' }}
                    </button>
                  </div>
                  <div class="fetched-model-options">
                    <label v-for="model in availableFetchedModels" :key="model" class="fetched-model-option">
                      <input v-model="modelDiscovery.selected" type="checkbox" :value="model" />
                      <span>{{ model }}</span>
                    </label>
                  </div>
                  <div class="fetched-model-footer">
                    <button type="button" class="settings-button secondary" :disabled="!selectedFetchedModels.length" @click="addFetchedModels">添加所选模型</button>
                  </div>
                </fieldset>
                <select v-if="availablePresets.length" class="settings-select preset-select" aria-label="添加预置模型" :disabled="saving" @change="addPreset">
                  <option value="">添加预置模型</option>
                  <option v-for="model in availablePresets" :key="model.value" :value="model.value">{{ model.label }}</option>
                </select>
                <p v-if="clearedRoutes.length" class="settings-error" role="status">保存后，{{ clearedRoutes.join('、') }}需要重新选择模型。</p>
                <p v-if="error" class="settings-error" role="alert">{{ error }}</p>
                <div class="settings-actions">
                  <button class="settings-button secondary" type="button" :disabled="saving" @click="dismissEditor">取消编辑</button>
                  <button class="settings-button primary" type="submit" :disabled="saving || draft.loadingKey">保存配置</button>
                </div>
              </form>
            </section>

            <section class="settings-section">
              <h4>AI 阅读 PDF</h4>
              <label for="pdf-tool-limit" class="settings-label">每次提问最多调用工具</label>
              <select id="pdf-tool-limit" v-model.number="pdfToolLimit" class="settings-select">
                <option v-for="limit in pdfToolLimits" :key="limit" :value="limit">{{ limit }} 次</option>
              </select>
              <p class="settings-hint">右侧栏和原地问共用，修改后自动保存。较高的上限适合长文档，可能增加等待时间和 API 费用。</p>
            </section>

            <form class="settings-section" @submit.prevent="submitSelections">
              <h4>对话使用的配置</h4>
              <div class="settings-routes">
                <div v-for="route in routes" :key="route.id" class="routing-entry">
                  <label class="settings-label" :for="`${route.id}-api-profile`">{{ route.label }}供应商</label>
                  <select :id="`${route.id}-api-profile`" v-model="choices[route.id].profileId" class="settings-select" :disabled="saving || editing" @change="resetRouteModel(route.id)">
                    <option value="">未选择供应商</option>
                    <option v-for="profile in selectableProfiles" :key="profile.id" :value="profile.id">{{ profile.name }}</option>
                  </select>
                  <label class="settings-label" :for="`${route.id}-api-model`">{{ route.label }}模型</label>
                  <select :id="`${route.id}-api-model`" v-model="choices[route.id].model" @change="restoreLimits(route.id)" class="settings-select" :disabled="saving || editing || !choices[route.id].profileId">
                    <option value="">未选择模型</option>
                    <option v-for="model in modelsForRoute(route.id)" :key="model" :value="model">{{ modelLabel(route.id, model) }}</option>
                  </select>
                  <p v-if="route.id === 'sidebar'" class="settings-hint">使用截图提问时，请选择支持图片输入的模型。</p>
                  <fieldset class="reasoning-setting" :key="choices[route.id].profileId + '/' + choices[route.id].model" :disabled="saving || editing || !choices[route.id].model"
                    :aria-describedby="`${route.id}-reasoning-hint`">
                    <legend class="settings-label">思考强度<span class="sr-only">（{{ route.label }}）</span></legend>
                    <div class="reasoning-options">
                      <label v-for="level in reasoningOptions" :key="level.value">
                        <input type="radio" :name="`${route.id}-reasoning`" :value="level.value"
                          v-model="choices[route.id].reasoningLevel" />
                        <span>{{ level.label }}</span>
                      </label>
                    </div>
                    <p :id="`${route.id}-reasoning-hint`" class="settings-hint" role="status">{{ reasoningHint(route.id) }}</p>
                    <TokenLimit settings label="输入上限" input hint="不限（受模型容量约束）" :value="choices[route.id].inputLimit"
                      @change="choices[route.id].inputLimit = $event" />
                    <TokenLimit settings label="输出上限" :hint="route.id === 'sidebar' ? '默认 32K' : '默认 16K'" :value="choices[route.id].outputLimit"
                      @change="choices[route.id].outputLimit = $event" />
                    <p class="settings-hint">按模型保存。推理可能占用输出额度，实际容量由接口决定。</p>
                  </fieldset>
                </div>
              </div>
              <div v-if="!editing" class="settings-actions">
                <button class="settings-button secondary" type="button" :disabled="saving" @click="close">关闭</button>
                <button class="settings-button primary" type="submit" :disabled="saving || !selectionChanged">保存选择</button>
              </div>
            </form>
          </template>
        </template>
      </div>
    </div>
  </Teleport>
</template>

<script setup>
import {
  defaultAnswerSize, minAnswerSize, maxAnswerSize, sidebarAnswerSize, inlineAnswerSize, reasoningOptions,
} from '../composables/useAppSettings.js';

import { computed, reactive, ref, watch } from 'vue';
import DevicePanel from './DeviceConnection/DevicePanel.vue';
import ImportPanel from './DataManagement/ImportPanel.vue';
import { exporting, exportData } from './DataManagement/export.js';
import TokenLimit from '../components/TokenLimit.vue';
import { pdfAppearance, pdfAppearances } from '../composables/usePdfAppearance.js';
import { readingThemes } from '../styles/themes.js';
import { readingTheme } from '../composables/useReadingTheme.js';
import { pdfToolLimit, pdfToolLimits } from '../composables/usePdfReadingMode.js';
import { sidebarSendShortcut } from '../composables/useChatShortcut';
import { ChatService } from '../../bindings/hreader/services/chat';
import { promptEntries, useSystemPrompts } from './useSystemPrompts.js';
import { confirm } from '../composables/useToast.js';

import { Browser } from '@wailsio/runtime';
const props = defineProps({
  updates: { type: Object, required: true },
  open: Boolean,
  currentPdf: String,
  beforeImport: Function,
  beforeUpdate: Function,
  afterImport: Function,
  settings: { type: Object, required: true },
  loading: Boolean,
  saving: Boolean,
  error: String,
  deleteProfile: { type: Function, required: true },
  saveProfile: { type: Function, required: true },
});

const emit = defineEmits(['update:open', 'save-selections']);

const providers = {
  aliyun: '阿里云百炼',
  deepseek: 'DeepSeek',
  glm: '智谱 GLM',
  openai: 'OpenAI',
  moonshot: 'Moonshot',
  custom: '自定义供应商',
};

const modelOptions = {
  aliyun: [
    { value: 'qwen3.8-flash', label: 'Qwen 3.8 Flash', multimodal: true },
    { value: 'qwen4-max', label: 'Qwen 4 Max', multimodal: true },
    { value: 'qwen3.8-max-0902', label: 'Qwen 3.8 Max (0902)' },
    { value: 'qwen3.7-plus', label: 'Qwen 3.7 Plus', multimodal: true },
    { value: 'kimi-k3.1-pro', label: 'Kimi K3.1 Pro' },
    { value: 'deepseek-v4.1-flash-1017', label: 'DeepSeek V4.1 Flash (1017)' },
    { value: 'deepseek-v4.1-flash', label: 'DeepSeek V4.1 Flash' },
    { value: 'glm-5.3', label: 'GLM-5.3' },
  ],
  deepseek: [
    { value: 'deepseek-flash', label: 'DeepSeek V4.1 Flash', multimodal: true },
    { value: 'deepseek-v4-pro', label: 'DeepSeek V4 Pro' },
  ],
  glm: [
    { value: 'glm-5.3-flash', label: 'GLM-5.3 Flash', multimodal: true },
    { value: 'glm-5.3-flashx', label: 'GLM-5.3 FlashX', multimodal: true },
    { value: 'glm-5.3', label: 'GLM-5.3' },
    { value: 'glm-5.2', label: 'GLM-5.2' },
  ],
};

const routes = [
  { id: 'sidebar', label: '右侧栏对话' },
  { id: 'inline', label: '原地问' },
];
const importBusy = ref(false);
import { BookService } from '../../bindings/hreader/services/book';
import { RemoteCache } from '../../bindings/hreader/internal/app/networkservice';
const remoteSize = ref('读取中');
async function remoteCache(clear) {
  try {
    const bytes = await RemoteCache(clear, props.currentPdf || '');
    if(clear)window.dispatchEvent(new Event('remote-cache-cleared'));
    remoteSize.value = (bytes / 1048576).toFixed(1) + ' MB';
  } catch { remoteSize.value = clear ? '清理失败' : '无法读取'; }
}
const coverSize = ref('读取中');
watch(() => props.open, open => {
  if (open) void remoteCache(false);
  if (open) BookService.CoverCacheSize().then(bytes => coverSize.value = (bytes / 1048576).toFixed(1) + ' MB').catch(() => coverSize.value = '无法读取');
});
async function clearCovers() {
  try {
    await BookService.ClearCoverCache();
    window.dispatchEvent(new Event('covers-cleared'));
    coverSize.value = '0 MB';
  } catch { coverSize.value = '清理失败'; }
}
const update = props.updates.state;
async function visit(url) {
  try { await Browser.OpenURL(url); }
  catch { update.error = '无法打开浏览器，请检查系统默认浏览器设置。'; }
}
const section = ref('general');
const prompts = useSystemPrompts(() => ChatService.GetDefaultSystemPrompts());
const activePromptId = ref('sidebar');
const activePromptEntry = computed(() => promptEntries.find(entry => entry.id === activePromptId.value));
const activePromptEditor = computed(() => prompts.editors[activePromptId.value]);
const closing = ref(false);
watch(section, next => {
  if (next === 'prompts') void prompts.load();
});
const includeProviders = ref(true);
const includePreferences = ref(false);
const draft = ref(null);
const modelDiscovery = ref({});
const modelName = ref('');
const choices = reactive({});
const editing = computed(() => draft.value !== null);
const selectableProfiles = computed(() => props.settings.profiles.filter(profile => profile.hasKey));
const canAddModel = computed(() => modelName.value !== '' && !draft.value?.models.includes(modelName.value));
const availablePresets = computed(() => (modelOptions[draft.value?.provider] || [])
  .filter(model => !draft.value.models.includes(model.value)));
const selectionChanged = computed(() => routes.some(({ id }) =>
  !sameSelection(choices[id], props.settings.selections[id])
));
const clearedRoutes = computed(() => routes.filter(({ id }) => {
  const current = props.settings.selections[id];
  return draft.value?.id && current.profileId === draft.value.id &&
    current.model && !draft.value.models.includes(current.model);
}).map(route => route.label));
const canKeepKey = computed(() => props.settings.profiles.some(profile =>
  profile.id === draft.value?.id && profile.provider === draft.value.provider &&
  profile.baseUrl === draft.value.baseUrl && profile.hasKey
));
const canFetchModels = computed(() => draft.value && props.open && !props.saving &&
  !draft.value.loadingKey && !modelDiscovery.value.loading &&
  (draft.value.apiKey || canKeepKey.value) &&
  (draft.value.provider !== 'custom' || draft.value.baseUrl));
const availableFetchedModels = computed(() => (modelDiscovery.value.models || [])
  .filter(model => !draft.value?.models.includes(model)));
const selectedFetchedModels = computed(() => {
  const selected = new Set(modelDiscovery.value.selected);
  return availableFetchedModels.value.filter(model => selected.has(model));
});
const allFetchedModelsSelected = computed(() =>
  availableFetchedModels.value.length > 0 &&
  selectedFetchedModels.value.length === availableFetchedModels.value.length
);

watch([draft, () => draft.value?.provider, () => draft.value?.baseUrl, () => draft.value?.apiKey], () => {
  modelDiscovery.value = {};
}, { flush: 'sync' });

async function fetchModels() {
  if (!canFetchModels.value) return;
  const discovery = reactive({ loading: true, models: null, selected: [], error: '' });
  modelDiscovery.value = discovery;
  const { provider, baseUrl, apiKey, savedKey } = draft.value;
  try {
    discovery.models = await ChatService.ListAPIModels({ provider, baseUrl, apiKey: apiKey || savedKey });
  } catch (error) {
    discovery.error = error?.message || '获取模型列表失败，请重试或手动添加模型。';
  } finally {
    discovery.loading = false;
  }
}

function toggleFetchedModels() {
  modelDiscovery.value.selected = allFetchedModelsSelected.value ? [] : [...availableFetchedModels.value];
}

function addFetchedModels() {
  draft.value.models.push(...selectedFetchedModels.value);
  modelDiscovery.value.selected = [];
}

function sameSelection(a, b) {
  return a.profileId === b.profileId && a.model === b.model &&
    (a.inputLimit || 0) === (b.inputLimit || 0) && (a.outputLimit || 0) === (b.outputLimit || 0) &&
    (a.reasoningLevel || '') === (b.reasoningLevel || '');
}

watch(() => props.open, (open) => {
  if (open) section.value = 'general';
  else {
    dismissEditor();
    prompts.clear();
    activePromptId.value = 'sidebar';
  }
  for (const { id } of routes) choices[id] = { ...props.settings.selections[id], reasoningLevel: props.settings.selections[id].reasoningLevel || '' };
}, { immediate: true });

watch(() => props.settings.selections, (next, previous) => {
  for (const { id } of routes) {
    if (!sameSelection(next[id], previous[id])) choices[id] = { ...next[id], reasoningLevel: next[id].reasoningLevel || '' };
  }
});

function profileForRoute(id) {
  return selectableProfiles.value.find(profile => profile.id === choices[id].profileId);
}

function resetRouteModel(id) {
  choices[id].model = '';
  restoreLimits(id);
}

function restoreLimits(id) {
  const target = choices[id];
  const saved = props.settings.preferences?.[id + '/' + target.profileId + '/' + target.model];
  Object.assign(target, { inputLimit: saved?.inputLimit || 0, outputLimit: saved?.outputLimit || 0, reasoningLevel: saved?.reasoningLevel || '' });
}

function reasoningHint(id) {
  if (!choices[id].model) return '选择模型后可设置思考强度。';
  const level = choices[id].reasoningLevel;
  if (level === 'off') return '请求关闭推理。部分模型可能忽略或拒绝该选项。';
  if (!level) return '跟随供应商和模型的默认行为。';
  const value = profileForRoute(id)?.reasoningLevels?.[choices[id].model]?.[level];
  if (!value) return '接口拒绝此档位时，对话会显示错误，可切回默认。';
  if (/^\d+$/.test(value)) return `思考预算 ${value} token。`;
  return value === level ? '保存后从下一次提问生效。' : `当前档位按供应商的 ${value} 档执行。`;
}

function modelsForRoute(id) {
  return profileForRoute(id)?.models || [];
}

function modelLabel(id, name) {
  const options = modelOptions[profileForRoute(id)?.provider] || [];
  const preset = options.find(model => model.value === name);
  return preset?.multimodal ? `${name} · 支持图片` : name;
}

function changeProvider() {
  draft.value.baseUrl = '';
  draft.value.apiKey = '';
  draft.value.models = (modelOptions[draft.value.provider] || []).map(model => model.value);
  modelName.value = '';
}

function clearSavedKeyOnAddressChange(event) {
  const original = props.settings.profiles.find(profile => profile.id === draft.value.id);
  if (original && event.target.value.trim() !== original.baseUrl &&
    draft.value.apiKey === draft.value.savedKey) {
    draft.value.apiKey = '';
  }
}

async function editProfile(profile) {
  modelName.value = '';
  if (profile) {
    const editor = reactive({
      ...profile, models: [...profile.models], apiKey: '', savedKey: '',
      loadingKey: profile.hasKey, keyError: '',
    });
    draft.value = editor;
    if (!profile.hasKey) return;
    try {
      editor.savedKey = await ChatService.GetAPIProfileKey(profile.id);
      if (draft.value === editor) editor.apiKey = editor.savedKey;
    } catch {
      if (draft.value === editor) editor.keyError = '读取已保存的 API Key 失败，请重新打开编辑。';
    } finally {
      editor.loadingKey = false;
    }
    return;
  }
  const provider = Object.keys(providers)[0];
  draft.value = { id: '', name: '', provider, apiKey: '', baseUrl: '', models: [] };
  changeProvider();
}

function addModel() {
  if (!canAddModel.value || props.saving) return;
  draft.value.models.push(modelName.value);
  modelName.value = '';
}

function addPreset(event) {
  if (event.target.value) draft.value.models.push(event.target.value);
  event.target.value = '';
}

function removeModel(model) {
  draft.value.models = draft.value.models.filter(name => name !== model);
}

function dismissEditor() {
  draft.value = null;
  modelName.value = '';
}

async function prepareUpdate() {
  if (exporting.value || importBusy.value || props.saving || prompts.saving.value) {
    throw new Error('请等待导入、导出或保存完成后再更新。');
  }
  if (prompts.dirty.value || editing.value || selectionChanged.value) {
    throw new Error('请先处理未保存的提示词或 AI 配置。');
  }
  await props.beforeUpdate();
}

async function canClose() {
  if (update.phase === 'restarting' || props.saving || importBusy.value || prompts.saving.value || closing.value) return false;
  if (!prompts.dirty.value) return true;
  closing.value = true;
  try {
    return await confirm({
      title: '未保存的提示词',
      message: '关闭设置将丢弃未保存的提示词修改。',
      confirmText: '放弃修改',
      cancelText: '继续编辑',
    });
  } finally {
    closing.value = false;
  }
}

async function close() {
  if (!await canClose()) return;
  dismissEditor();
  emit('update:open', false);
}

defineExpose({ close });

async function confirmDeleteProfile(profile) {
  const affected = routes.filter(({ id }) => props.settings.selections[id].profileId === profile.id);
  const warning = affected.length ? `同时将清空${affected.map(route => route.label).join('和')}的供应商选择。` : '';
  if (await confirm({
    title: '删除供应商',
    message: `确定删除「${profile.name}」及其保存的 API Key 和模型列表吗？${warning}聊天记录将保留。`,
    confirmText: '删除',
    cancelText: '取消',
  })) await props.deleteProfile(profile.id);
}

async function submitProfile() {
  if (props.saving || draft.value.loadingKey) return;
  addModel();
  const { id, name, provider, baseUrl, models, apiKey } = draft.value;
  if (await props.saveProfile({ id, name, provider, baseUrl, models, apiKey })) dismissEditor();
}

async function submitSelections() {
  if (!await canClose()) return;
  emit('save-selections', { sidebar: { ...choices.sidebar }, inline: { ...choices.inline } });
}

const answerSizes = [
  { id: 'sidebar-answer-size', label: '右侧聊天栏', size: sidebarAnswerSize },
  { id: 'inline-answer-size', label: '原地问', size: inlineAnswerSize },
];
</script>

<style scoped>
.answer-size {
  display: grid;
  grid-template-columns: 5em minmax(0, 1fr) 3em auto;
  align-items: center;
  gap: 10px;
  font-size: 14px;
  font-variant-numeric: tabular-nums;
}

.answer-size input {
  width: 100%;
  margin: 0;
}

.fetched-models {
  min-width: 0;
  margin: 10px 0 0;
  padding: 0;
  border: 1px solid var(--border-color);
  border-radius: 10px;
  background: var(--surface);
}

.fetched-model-header, .fetched-model-footer {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 8px 10px;
}

.fetched-model-header .settings-label {
  margin: 0;
}

.fetched-model-footer {
  justify-content: flex-end;
}

.fetched-model-options {
  max-height: 200px;
  overflow: auto;
  border-block: 1px solid var(--border-color);
}

.fetched-model-option {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 9px 12px;
  color: var(--text-primary);
  font-size: 13px;
  overflow-wrap: anywhere;
  cursor: pointer;
}

.fetched-model-option + .fetched-model-option {
  border-top: 1px solid var(--border-color);
}

.fetched-model-option:hover {
  background: var(--reader-group);
}

.fetched-model-option:has(input:checked) {
  background: color-mix(in srgb, var(--accent-color) 9%, var(--surface));
}

.fetched-model-option input {
  flex: none;
  margin: 0;
  accent-color: var(--accent-color);
}

.settings-layer {
  position: fixed;
  inset: 0;
  z-index: 1000;
  background: rgba(13, 18, 28, 0.22);
  backdrop-filter: blur(2px);
}

.settings-panel {
  position: fixed;
  top: 72px;
  right: 20px;
  width: min(620px, calc(100vw - 40px));
  box-sizing: border-box;
  max-height: calc(100dvh - 88px);
  overflow: auto;
  border-radius: 16px;
  border: 1px solid rgba(0, 0, 0, 0.08);
  background: var(--surface);
  box-shadow: 0 16px 48px rgba(0, 0, 0, 0.18);
  padding: 18px;
  color: var(--text-primary);
}

.settings-header {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
}

.settings-title {
  margin: 0;
  font-size: 16px;
  line-height: 1.2;
}

.settings-close {
  width: 30px;
  height: 30px;
  border: none;
  border-radius: 8px;
  background: transparent;
  color: var(--text-secondary);
  cursor: pointer;
  font-size: 22px;
  line-height: 1;
}

.settings-close:hover {
  background: rgba(0, 0, 0, 0.05);
  color: var(--text-primary);
}

.settings-section, .profile-editor {
  margin: 16px 0 0;
  padding: 14px 0 0;
  border: 0;
  border-top: 1px solid var(--border-color);
}

.settings-section h4 {
  margin: 0 0 12px;
  font-size: 14px;
}

.paper-options { display: flex; flex-wrap: wrap; gap: 14px; font-size: 14px; }
.paper-options label { cursor: pointer; }
.paper-tip { color: var(--text-secondary); font-size: 12px; margin: 8px 0 20px; }
.theme-options {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(86px, 1fr));
  gap: 12px;
  margin-bottom: 20px;
}

.theme-card {
  display: block;
  padding: 6px 6px 10px;
  border: 1px solid var(--reader-line);
  border-radius: 12px;
  background: var(--reader-surface);
  color: var(--reader-ink);
  font-size: 14px;
  cursor: pointer;
}

.theme-card:hover, .theme-card.selected { border-color: var(--reader-accent); }
.theme-card.selected { box-shadow: inset 0 0 0 1px var(--reader-accent); }
.theme-card input { margin: 0 5px; vertical-align: middle; accent-color: var(--reader-accent); }

.theme-preview {
  display: flex;
  height: 74px;
  overflow: hidden;
  margin-bottom: 9px;
  border-radius: 7px;
  background: var(--reader-desk);
}

.theme-preview span {
  width: 52%;
  margin: 11px auto 0;
  background: var(--reader-paper);
  box-shadow: 0 2px 8px rgb(30 42 60 / 10%);
}

.theme-preview span::before {
  content: "";
  display: block;
  width: 70%;
  height: 3px;
  margin: 12px auto;
  background: var(--reader-ink);
  box-shadow: 0 11px var(--reader-line), 0 18px color-mix(in srgb, var(--reader-mark) 55%, var(--reader-paper)),
              0 25px var(--reader-line), 0 32px var(--reader-line);
}

.theme-preview::after {
  content: "";
  width: 26%;
  border: 1px solid var(--reader-line);
  background: linear-gradient(var(--reader-accent), var(--reader-accent)) right 7px top 10px / 55% 8px no-repeat,
              linear-gradient(var(--reader-bubble), var(--reader-bubble)) center 26px / 80% 23px no-repeat,
              var(--reader-surface);
}

.model-input-row {
  display: flex;
  align-items: center;
  gap: 8px;
}

.preset-select {
  margin-top: 8px;
}

.settings-tabs {
  display: flex;
  gap: 8px;
  flex-wrap: wrap;
  margin-top: 12px;
}

.settings-tabs button {
  border: 0;
  border-radius: 8px;
  background: transparent;
  padding: 7px 13px;
  color: var(--text-secondary);
  cursor: pointer;
  font: inherit;
}

.settings-tabs button:hover {
  background: rgba(0, 0, 0, 0.05);
}

.settings-tabs button[aria-pressed="true"] {
  background: var(--reader-tint);
  color: var(--reader-accent);
}

.settings-routes {
  display: grid;
  gap: 16px;
}

@media (min-width: 570px) {
  .settings-routes {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}

.profile-list {
  display: grid;
  gap: 8px;
  padding: 0;
  margin: 0 0 10px;
  list-style: none;
}

.profile-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  border: 1px solid var(--border-color);
  border-radius: 10px;
  padding: 8px 10px;
}

.profile-actions {
  display: flex;
  gap: 4px;
}

.profile-actions button {
  display: grid;
  place-items: center;
  width: 32px;
  height: 32px;
  border: none;
  border-radius: 6px;
  background: transparent;
  color: var(--text-secondary);
  cursor: pointer;
}

.profile-actions button:disabled {
  opacity: .45;
  cursor: default;
}

.profile-actions button:enabled:hover {
  background: color-mix(in srgb, currentColor 10%, transparent);
}

.profile-actions .delete-profile:enabled:hover {
  color: var(--danger);
}

.profile-actions svg {
  width: 17px;
  height: 17px;
  fill: none;
  stroke: currentColor;
  stroke-width: 1.8;
  stroke-linecap: round;
  stroke-linejoin: round;
}

.profile-row strong, .profile-row small {
  display: block;
  overflow-wrap: anywhere;
}

.profile-row strong {
  font-size: 13px;
}

.profile-row small {
  margin-top: 2px;
  color: var(--text-secondary);
  font-size: 12px;
}

.settings-error {
  color: var(--danger);
  font-size: 13px;
  overflow-wrap: anywhere;
}

.settings-label:not(:first-child) {
  margin-top: 12px;
}

.settings-section :deep(.settings-label) {
  display: block;
  margin-bottom: 8px;
  font-size: 12px;
  font-weight: 600;
  color: var(--text-secondary);
}

.settings-section :deep(.settings-input) {
  width: 100%;
  box-sizing: border-box;
  border: 1px solid var(--border-color);
  border-radius: 10px;
  background: var(--surface);
  padding: 11px 12px;
  font-size: 14px;
  color: var(--text-primary);
  outline: none;
}

.settings-section :deep(.settings-input:focus) {
  border-color: var(--accent-color);
  box-shadow: 0 0 0 3px var(--reader-tint);
}

.settings-section :deep(.settings-select) {
  width: 100%;
  box-sizing: border-box;
  border: 1px solid var(--border-color);
  border-radius: 10px;
  background: var(--surface);
  padding: 11px 12px;
  font-size: 14px;
  color: var(--text-primary);
  outline: none;
  cursor: pointer;
  appearance: none;
  background-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='12' height='12' viewBox='0 0 12 12'%3E%3Cpath fill='%23666' d='M6 8L1 3h10z'/%3E%3C/svg%3E");
  background-repeat: no-repeat;
  background-position: right 12px center;
  padding-right: 36px;
}

.settings-section :deep(.settings-select:focus) {
  border-color: var(--accent-color);
  box-shadow: 0 0 0 3px var(--reader-tint);
}

.reasoning-setting {
  min-width: 0;
  margin: 14px 0 0;
  padding: 0;
  border: 0;
}

.reasoning-setting legend {
  padding: 0;
}

.reasoning-setting .sr-only,
.reasoning-options input {
  position: absolute;
  width: 1px;
  height: 1px;
  padding: 0;
  overflow: hidden;
  clip-path: inset(50%);
  white-space: nowrap;
}

.reasoning-options {
  display: grid;
  grid-template-columns: repeat(5, minmax(0, 1fr));
  gap: 4px;
  padding: 4px;
  border: 1px solid var(--border-color);
  border-radius: 10px;
  background: var(--reader-tint);
}

.reasoning-options label {
  position: relative;
}

.reasoning-options span {
  display: block;
  padding: 6px 2px;
  border: 1px solid transparent;
  border-radius: 7px;
  color: var(--text-secondary);
  font-size: 13px;
  text-align: center;
  cursor: pointer;
}

.reasoning-options input:checked + span {
  border-color: var(--accent-color);
  background: var(--reader-surface);
  color: var(--text-primary);
  font-weight: 600;
}

.reasoning-options input:focus-visible + span {
  outline: 2px solid var(--accent-color);
  outline-offset: 1px;
}

.reasoning-options input:disabled + span {
  opacity: 0.5;
  cursor: default;
}

.settings-hint {
  margin: 10px 0 0;
  font-size: 12px;
  line-height: 1.5;
  color: var(--text-secondary);
}

.prompt-intro {
  margin-top: 0;
}

.prompt-tabs {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 4px;
  margin-top: 16px;
  padding: 4px;
  border: 1px solid var(--border-color);
  border-radius: 10px;
  background: var(--reader-group);
}

.prompt-tabs button {
  min-width: 0;
  border: 0;
  border-radius: 7px;
  padding: 7px 8px;
  background: transparent;
  color: var(--text-secondary);
  cursor: pointer;
  font: inherit;
  overflow-wrap: anywhere;
}

.prompt-tabs button[aria-pressed="true"] {
  background: var(--surface);
  color: var(--reader-accent);
  box-shadow: 0 1px 3px rgb(30 42 60 / 12%);
}

.prompt-dirty {
  font-size: 12px;
}

.prompt-editor {
  margin-top: 16px;
}

.prompt-header, .prompt-footer {
  display: flex;
  align-items: center;
  gap: 10px;
}

.prompt-header {
  justify-content: space-between;
}

.prompt-title {
  font-size: 14px;
  font-weight: 600;
}

.prompt-status, .prompt-count {
  margin: 0;
}

.prompt-input {
  margin-top: 8px;
  resize: vertical;
  min-height: 110px;
  font-family: inherit;
  line-height: 1.5;
}

.prompt-footer {
  margin-top: 8px;
  flex-wrap: wrap;
}

.prompt-count {
  margin-right: auto;
}

.settings-actions {
  margin-top: 18px;
  display: flex;
  justify-content: flex-end;
  gap: 10px;
}

.settings-button {
  min-width: 78px;
  height: 34px;
  border: none;
  border-radius: 10px;
  padding: 0 14px;
  font-size: 13px;
  cursor: pointer;
}

.settings-button.secondary {
  background: var(--reader-group);
  color: var(--text-primary);
}

.settings-button.primary {
  background: var(--accent-color);
  color: var(--on-accent);
}

.settings-button:disabled {
  opacity: 0.55;
  cursor: default;
}

.settings-button:not(:disabled):hover {
  opacity: 0.95;
}



.update-row, .update-auto {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  font-size: 14px;
}
.update-row { justify-content: space-between; }
.update-auto input { margin: 0; accent-color: var(--reader-accent); }
.update-options {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 200px), 1fr));
  gap: 12px;
  margin: 16px 0;
  font-size: 13px;
}
.update-options select { margin-top: 6px; }
.project-link {
  background: none;
  border: 0;
  padding: 4px 6px;
  font-size: 13px;
  color: var(--reader-accent);
  cursor: pointer;
}
.project-link:hover { text-decoration: underline; }
.update-notes {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  font-size: 14px;
  line-height: 1.65;
}
.update-progress { width: 100%; height: 8px; margin: 8px 0 12px; accent-color: var(--reader-accent); }
.update-actions { flex-wrap: wrap; }
.update-actions .project-link { margin-right: auto; }
</style>
