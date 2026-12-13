<template>
  <div class="agent-settings settings-scope">
    <p v-if="error || operationError" class="settings-error" role="alert">{{ error || operationError }}</p>
    <p v-if="warning" class="settings-warning" role="status">{{ warning }}</p>
    <div v-if="activeInstall" class="settings-warning install-banner" role="status">
      <span>{{ activeInstall.message || '正在安装…' }}（{{ progressPercent(activeInstall.registryId) }}）</span>
      <button class="settings-button secondary" type="button" @click="cancelInstallID(activeInstall.registryId)">取消</button>
    </div>

    <section class="settings-section">
      <div class="section-heading">
        <div>
          <h4>已添加的 Agent</h4>
          <p class="settings-hint section-hint">外部 Agent 使用自己的登录和模型设置。ACP 握手成功与会话可用分别验证。</p>
        </div>
      </div>
      <p v-if="loading && !agents.length" class="settings-hint" role="status">正在读取设置…</p>

      <ul v-if="agents.length" class="agent-list">
        <li v-for="{ agent, repair } in agentCards" :key="agent.id" class="agent-card">
          <div class="agent-card-main">
            <div class="agent-title">
              <strong>{{ agent.name }}</strong>
              <span class="agent-badge" :class="`source-${agent.source}`">{{ sourceLabel(agent.source) }}</span>
              <span v-if="agent.version" class="agent-version">v{{ agent.version }}</span>
            </div>
            <p class="agent-path" :title="agentPath(agent)">{{ agentPath(agent) }}</p>
            <p class="agent-status" :class="{ 'is-error': agent.status === 'missing' }">{{ agentStatus(agent) }}</p>
            <p v-if="agent.sessionReady" class="agent-session-ready">会话已验证可用。</p>
            <p v-else-if="agent.sessionError" class="settings-error">会话状态：{{ agent.sessionError }}</p>
            <p v-if="agent.unverified" class="settings-warning">此版本安装时没有可用的校验值，完整性未校验。</p>
            <p v-if="!testState(agent.id).result && agent.authMethods?.length" class="settings-hint test-result">
              该 Agent 提供登录方式：{{ agent.authMethods.join('、') }}。登录仍在该 Agent 自身完成。
            </p>
            <p v-if="canUpdateAgent(agent)" class="agent-update">目录中有新版本 {{ catalogAgentFor(agent, catalog.agents)?.version }}，更新后新会话使用新版本。</p>
            <p v-if="repair.hint && repair.hint !== agent.launchError" class="settings-hint">{{ repair.hint }}</p>
          </div>
          <div class="agent-actions">
            <button class="settings-button secondary" type="button" :disabled="saving || testState(agent.id).loading" @click="testAgent(agent)">
              {{ testState(agent.id).loading ? '正在测试…' : '测试连接' }}
            </button>
            <button v-if="canUpdateAgent(agent)" class="settings-button secondary" type="button" :disabled="saving" @click="updateAgent(agent)">更新</button>
            <button v-if="repair.item" class="settings-button secondary" type="button" :disabled="saving" @click="reinstallCatalogItem(repair.item)">重新安装</button>
            <button v-if="agent.canEdit" class="settings-button secondary" type="button" :disabled="saving" @click="openEditor(agent)">编辑</button>
            <button class="settings-button secondary danger" type="button" :disabled="saving" @click="removeAgent(agent)">移除</button>
          </div>
          <p v-if="testState(agent.id).result" class="settings-hint test-result" role="status">
            {{ testSummary(testState(agent.id).result) }}
          </p>
          <p v-if="testState(agent.id).result?.authMethods?.length" class="settings-hint test-result">
            该 Agent 提供登录方式：{{ testState(agent.id).result.authMethods.join('、') }}。登录仍在该 Agent 自身完成；首次发送消息后会验证会话是否可用。
          </p>
          <p v-if="testState(agent.id).error" class="settings-error" role="alert">{{ testState(agent.id).error }}</p>
        </li>
      </ul>
      <p v-else class="settings-hint">还没有添加外部 Agent。可从下面的目录安装，或连接本机安装。</p>

      <div class="default-row">
        <div class="default-field">
          <label class="settings-label" for="acp-default-agent">新会话默认 Agent</label>
          <select id="acp-default-agent" v-model="defaultChoice" class="settings-select" :disabled="saving">
            <option value="">H-Reader 内置</option>
            <option v-for="agent in agents" :key="agent.id" :value="agent.id" :disabled="agent.status === 'missing'">
              {{ agent.name }}{{ agent.status === 'missing' ? '（不可用）' : '' }}
            </option>
          </select>
        </div>
        <button class="settings-button primary" type="button" :disabled="saving || !defaultChanged" @click="saveDefaultAgent">
          保存默认
        </button>
      </div>
      <p class="settings-hint">默认值只用于新建的右侧栏会话。原地问始终使用 H-Reader 内置 Agent。</p>
    </section>

    <section class="settings-section">
      <div class="section-heading">
        <h4>从官方目录安装</h4>
        <button class="settings-button secondary" type="button" :disabled="catalogLoading || saving" @click="refreshCatalog">
          {{ catalogLoading ? '正在读取…' : '刷新目录' }}
        </button>
      </div>
      <p class="settings-hint">目录由 ACP 官方稳定索引提供，按当前平台筛选。当前平台：{{ platformLabel }}。</p>
      <p v-if="catalog.warning" class="settings-warning" role="status">{{ catalog.warning }}</p>
      <p v-else-if="catalog.cached && catalog.fetchedAt" class="settings-hint">正在使用 {{ formatTime(catalog.fetchedAt) }} 的缓存目录。</p>
      <p v-if="!catalog.nodeAvailable" class="settings-warning">未找到 Node.js，npm 分发的 Agent 暂时不可安装。</p>

      <div class="catalog-toolbar">
        <input v-model.trim="query" class="settings-input" type="search" placeholder="搜索 Agent 名称或说明" spellcheck="false" aria-label="搜索 Agent 目录" />
        <span class="catalog-count">{{ catalog.agents.length }} 个平台条目</span>
      </div>

      <p v-if="catalogLoading && !catalog.agents.length" class="settings-hint" role="status">正在读取 Agent 目录…</p>
      <ul v-if="visibleAgents.length" class="catalog-list">
        <li v-for="item in visibleAgents" :key="item.id" class="catalog-card">
          <div class="catalog-main">
            <div class="agent-title">
              <strong>{{ item.name }}</strong>
              <span class="agent-version">v{{ item.version }}</span>
              <span class="agent-badge distribution">{{ item.distributionLabel || '当前平台不可用' }}</span>
              <span v-if="item.featured" class="agent-badge featured">推荐</span>
            </div>
            <p v-if="item.description" class="catalog-description">{{ item.description }}</p>
            <p v-if="item.installed && !item.installedReady" class="settings-error">安装文件缺失。</p>
            <p v-else-if="item.installed" class="agent-status">
              已添加{{ item.installedVersion ? ` v${item.installedVersion}` : '' }}{{ item.updateAvailable ? `，可更新到 v${item.version}` : '' }}。
            </p>
            <template v-else>
              <p v-if="item.local?.ready" class="agent-status">已找到本机 ACP 入口（{{ localSource(item.local.acp) }}）。</p>
              <p v-else-if="item.local?.cli" class="agent-status">{{ item.local.message }}</p>
              <p v-else-if="item.local?.message" class="settings-hint">{{ item.local.message }}</p>
              <p v-if="item.local?.cli && item.local.nextStep" class="settings-hint">建议：{{ item.local.nextStep }}</p>
            </template>
            <p v-if="item.distribution === 'binary' && !item.checksumAvailable" class="settings-hint">
              目录未提供 SHA-256。安装或更新时会尝试读取 GitHub Release digest；仍无法获取时跳过完整性校验。
            </p>
            <div v-if="item.distribution === 'npm' && !catalog.nodeAvailable" class="settings-hint">
              <span>需要 Node.js：</span>
              <button class="settings-button secondary" type="button" :disabled="saving" @click="openNodeDownload">打开 Node.js 下载页</button>
            </div>
            <p v-if="!item.installable && !item.installedReady && item.unavailableReason" class="settings-hint">{{ item.unavailableReason }}</p>
            <div v-if="progressFor(item.id)" class="install-progress">
              <div class="install-progress-track">
                <div class="install-progress-fill" :class="{ failed: progressFor(item.id).phase === 'failed' }" :style="{ width: progressPercent(item.id) }"></div>
              </div>
              <span>{{ progressLabel(progressFor(item.id)) }}</span>
            </div>
          </div>
          <div class="catalog-actions">
            <button v-if="item.local?.ready && !localAgentFor(item, agents)" class="settings-button secondary" type="button" :disabled="saving" @click="connectLocal(item)">
              连接本机安装
            </button>
            <button v-if="canInstallCatalogItem(item)" class="settings-button primary" type="button" :disabled="saving" @click="installCatalogItem(item)">
              安装
            </button>
            <button v-else-if="canReinstallCatalogItem(item)" class="settings-button secondary" type="button" :disabled="saving" @click="reinstallCatalogItem(item)">
              重新安装
            </button>
            <button v-if="item.installed && item.installedReady && item.updateAvailable && installedAgentFor(item, agents)" class="settings-button primary" type="button" :disabled="saving" @click="updateCatalogAgent(item)">
              更新到 v{{ item.version }}
            </button>
            <button class="settings-button secondary" type="button" :disabled="saving" @click="openEditorFromCatalog(item)">手动添加</button>
            <button v-if="isInstalling(item.id)" class="settings-button secondary" type="button" @click="cancelInstall(item)">取消</button>
            <span v-if="item.installed && item.installedReady && !item.updateAvailable" class="installed-tag">已添加</span>
            <span v-else-if="localAgentFor(item, agents)" class="installed-tag">本机已连接</span>
          </div>
        </li>
      </ul>
      <p v-else-if="!catalogLoading && !operationError" class="settings-hint">没有匹配的 Agent。</p>
    </section>

    <section class="settings-section">
      <div class="section-heading">
        <h4>添加自定义 Agent</h4>
        <button v-if="!editor" class="settings-button secondary" type="button" :disabled="saving" @click="openNewEditor">新增 Agent</button>
      </div>
      <p class="settings-hint">H-Reader 只以填写的可执行文件和参数启动程序，不经过 shell。Agent 使用自己的登录、模型和模式设置。</p>

      <form v-if="editor" class="agent-editor" @submit.prevent="saveEditor">
        <label class="settings-label" for="acp-agent-name">Agent 名称</label>
        <input id="acp-agent-name" v-model.trim="editor.name" class="settings-input" :disabled="saving" required />

        <label class="settings-label" for="acp-agent-executable">可执行文件</label>
        <div class="input-with-action">
          <input id="acp-agent-executable" v-model.trim="editor.executable" class="settings-input" spellcheck="false"
            placeholder="例如 codex-acp.exe、opencode 或完整路径" :disabled="saving" required />
          <button type="button" class="settings-button secondary" :disabled="saving" @click="chooseExecutable">选择文件</button>
        </div>
        <p class="settings-hint">名称会通过 PATH 查找，也可以填写绝对路径。启动 npm 安装的 JavaScript 入口时，请选择 node 可执行文件，并将入口路径填为参数。</p>
        <button v-if="editor.registryId" type="button" class="settings-button secondary" :disabled="saving" @click="redetectLocalAgent">
          重新检测本机入口
        </button>
        <p v-if="localDetectionMessage" class="settings-hint" role="status">{{ localDetectionMessage }}</p>

        <label class="settings-label">启动参数</label>
        <div v-for="(_, index) in editor.args" :key="index" class="arg-row">
          <input v-model="editor.args[index]" class="settings-input" spellcheck="false" :disabled="saving" :aria-label="`参数 ${index + 1}`" />
          <button type="button" class="settings-button secondary" :disabled="saving" @click="removeArg(index)">删除</button>
        </div>
        <button type="button" class="settings-button secondary" :disabled="saving" @click="addArg">添加参数</button>

        <div class="settings-actions">
          <button type="button" class="settings-button secondary" :disabled="saving || editorTest.loading" @click="testEditor">
            {{ editorTest.loading ? '正在连接…' : '测试连接' }}
          </button>
          <button type="button" class="settings-button secondary" :disabled="saving" @click="closeEditor">取消编辑</button>
          <button type="submit" class="settings-button primary" :disabled="saving">保存 Agent</button>
        </div>
        <p v-if="editorTest.error" class="settings-error" role="alert">{{ editorTest.error }}</p>
        <template v-else-if="editorTest.result">
          <p class="settings-hint test-result" role="status">{{ testSummary(editorTest.result) }}</p>
          <p v-if="editorTest.result.authMethods?.length" class="settings-hint test-result">
            该 Agent 提供登录方式：{{ editorTest.result.authMethods.join('、') }}。登录仍在该 Agent 自身完成。
          </p>
        </template>
      </form>
    </section>
  </div>
</template>

<script setup>
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue';
import { Browser, Dialogs, Events } from '@wailsio/runtime';
import { ChatService } from '../../../bindings/hreader/services/chat';
import { confirmDanger, confirmDelete } from '../../composables/useToast';
import {
  canInstallCatalogItem, canReinstallCatalogItem, catalogAgentFor, catalogRepair,
  catalogUpdateVersion, filterCatalogAgents, installedAgentFor, localAgentFor,
} from './agentCatalog.js';

const props = defineProps({
  acpSettings: { type: Object, default: () => ({ agents: [], defaultAgent: '' }) },
  loading: Boolean,
  saving: Boolean,
  error: String,
  warning: String,
  saveAcpAgent: { type: Function, required: true },
  setDefaultAcpAgent: { type: Function, required: true },
  installAcpAgent: { type: Function, required: true },
  updateAcpAgent: { type: Function, required: true },
  removeAcpAgent: { type: Function, required: true },
  connectLocalAcpAgent: { type: Function, required: true },
});

const emptyCatalog = { agents: [], warning: '', cached: false, fetchedAt: '', platform: '', nodeAvailable: true, npmAvailable: true };
const catalog = ref({ ...emptyCatalog });
const catalogLoading = ref(false);
const operationError = ref('');
const query = ref('');
const progress = reactive({});
const testStates = reactive({});
const editor = ref(null);
const editorTest = reactive({ loading: false, error: '', result: null });
const localDetectionMessage = ref('');
const defaultChoice = ref('');
let stopProgress;

const agents = computed(() => props.acpSettings.agents || []);
const agentCards = computed(() => agents.value.map(agent => ({
  agent,
  repair: catalogRepair(agent, catalog.value),
})));
const defaultChanged = computed(() => defaultChoice.value !== (props.acpSettings.defaultAgent || ''));
const activeInstall = computed(() =>
  Object.values(progress).find(state => state && !['done', 'failed', 'cancelled'].includes(state.phase))
);
const platformLabel = computed(() => {
  const labels = {
    'windows-x86_64': 'Windows x64',
    'windows-aarch64': 'Windows ARM64',
    'darwin-aarch64': 'macOS Apple Silicon',
    'darwin-x86_64': 'macOS Intel',
    'linux-x86_64': 'Linux x64',
    'linux-aarch64': 'Linux ARM64',
    'linux-x86_64-musl': 'Linux x64 (musl)',
    'linux-aarch64-musl': 'Linux ARM64 (musl)',
  };
  return labels[catalog.value.platform] || catalog.value.platform || '未知';
});
const visibleAgents = computed(() => filterCatalogAgents(catalog.value.agents, {
  query: query.value,
}));

watch(() => props.acpSettings.defaultAgent, (value) => {
  if (!defaultChanged.value) defaultChoice.value = value || '';
});

watch([() => props.saving, () => props.acpSettings.agents], () => {
  if (!props.saving) void loadCatalog();
}, { deep: true });

onMounted(() => {
  defaultChoice.value = props.acpSettings.defaultAgent || '';
  stopProgress = Events.On('acp_install_progress', ({ data }) => {
    if (!data?.registryId) return;
    progress[data.registryId] = data;
  });
  void loadCatalog();
});

onBeforeUnmount(() => {
  stopProgress?.();
});

async function loadCatalog(refresh = false) {
  catalogLoading.value = true;
  operationError.value = '';
  try {
    catalog.value = refresh ? await ChatService.RefreshACPRegistry() : await ChatService.ListACPRegistry();
  } catch (error) {
    operationError.value = error?.message || '读取 Agent 目录失败，请稍后重试。';
  } finally {
    catalogLoading.value = false;
  }
}

function refreshCatalog() {
  return loadCatalog(true);
}

function sourceLabel(source) {
  return source === 'registry' ? '应用托管' : source === 'local' ? '本机连接' : '自定义';
}

function agentPath(agent) {
  if (!agent.executable) return '安装文件缺失';
  const args = Array.isArray(agent.args) && agent.args.length ? ` ${agent.args.join(' ')}` : '';
  return agent.executable + args;
}

function agentStatus(agent) {
  return agent.status === 'missing' ? agent.launchError || '无法启动' : '可启动';
}

function localSource(candidate) {
  if (!candidate) return '本机';
  if (candidate.source === 'npm') return 'npm 全局安装';
  if (candidate.source === 'PATH') return 'PATH';
  return candidate.source;
}

function canUpdateAgent(agent) {
  return !!catalogUpdateVersion(agent, catalog.value.agents);
}

function testState(id) {
  return testStates[id] || { loading: false, error: '', result: null };
}

async function testAgent(agent) {
  if (testStates[agent.id]?.loading) return;
  testStates[agent.id] = { loading: true, error: '', result: null };
  try {
    testStates[agent.id].result = await ChatService.TestACPSavedAgent(agent.id);
  } catch (error) {
    testStates[agent.id].error = error?.message || String(error);
  } finally {
    testStates[agent.id].loading = false;
  }
}

function testSummary(result) {
  const pieces = [
    `ACP 握手通过：${result.agentName || '外部 Agent'}`,
    `协议 v${result.protocolVersion}`,
    result.supportsImages ? '支持图片' : '不支持图片',
    result.supportsResume ? '支持恢复' : result.supportsLoad ? '支持载入' : '不支持恢复',
  ];
  return pieces.join(' · ');
}

function progressFor(id) {
  return progress[id];
}

function isInstalling(id) {
  const state = progress[id];
  return !!state && !['done', 'failed', 'cancelled'].includes(state.phase);
}

function progressPercent(id) {
  const value = progress[id]?.percent || 0;
  return `${Math.max(0, Math.min(100, value))}%`;
}

function progressLabel(state) {
  if (state.phase === 'failed') return state.message || '安装失败';
  if (state.phase === 'done') return state.message || '安装完成';
  if (state.phase === 'cancelled') return state.message || '安装已取消';
  return state.message || '正在安装…';
}

async function runRegistryOperation(registryID, preparingMessage, doneMessage, operation) {
  if (props.saving) return false;
  progress[registryID] = { registryId: registryID, phase: 'download', percent: 0, message: preparingMessage };
  const ok = await operation();
  if (ok) {
    if (!progress[registryID] || progress[registryID].phase !== 'done') {
      progress[registryID] = { registryId: registryID, phase: 'done', percent: 100, message: doneMessage };
    }
    await loadCatalog();
  } else if (progress[registryID] && !['failed', 'cancelled'].includes(progress[registryID].phase)) {
    delete progress[registryID];
  }
  return ok;
}

const INSTALL_CONFIRMATION = { verb: '安装', confirmText: '仍然安装' };
const UPDATE_CONFIRMATION = { verb: '更新', confirmText: '仍然更新' };
const REINSTALL_CONFIRMATION = { verb: '重新安装', confirmText: '仍然重新安装' };

function needsUnverifiedConfirmation(item) {
  return item.distribution === 'binary' && !item.checksumAvailable;
}

async function confirmUnverifiedInstall(item, confirmation) {
  if (!needsUnverifiedConfirmation(item)) return true;
  return confirmDanger({
    title: '无法确认安装包完整性',
    message: `${item.name} 的目录条目没有 SHA-256。${confirmation.verb}时会尝试读取 GitHub Release digest；如果仍无法获取，将跳过完整性校验。是否继续？`,
    confirmText: confirmation.confirmText,
    cancelText: '取消',
  });
}

async function installCatalogItem(item, confirmation = INSTALL_CONFIRMATION) {
  if (props.saving) return;
  if (!await confirmUnverifiedInstall(item, confirmation)) return;
  const verb = confirmation.verb;
  await runRegistryOperation(item.id, `正在准备${verb}`, `${verb}完成`, () => props.installAcpAgent(item.id));
}

async function runUpdate(agentID, registryID) {
  return runRegistryOperation(registryID, '正在准备更新', '更新完成', () => props.updateAcpAgent(agentID));
}

async function updateCatalogAgent(item) {
  const agent = installedAgentFor(item, agents.value);
  if (!agent || props.saving) return;
  if (!await confirmUnverifiedInstall(item, UPDATE_CONFIRMATION)) return;
  await runUpdate(agent.id, item.id);
}

async function updateAgent(agent) {
  if (props.saving) return;
  const item = catalogAgentFor(agent, catalog.value.agents);
  if (!item) return;
  if (!await confirmUnverifiedInstall(item, UPDATE_CONFIRMATION)) return;
  await runUpdate(agent.id, agent.registryId);
}

function reinstallCatalogItem(item) {
  return installCatalogItem(item, REINSTALL_CONFIRMATION);
}

async function cancelInstall(item) {
  await cancelInstallID(item.id);
}

async function cancelInstallID(registryID) {
  try {
    await ChatService.CancelACPAgentInstall(registryID);
    progress[registryID] = { registryId: registryID, phase: 'cancelled', percent: 0, message: '正在取消…' };
  } catch (error) {
    operationError.value = error?.message || String(error);
  }
}

async function connectLocal(item) {
  if (props.saving) return;
  await props.connectLocalAcpAgent(item.id);
}

async function removeAgent(agent) {
  if (props.saving) return;
  if (!await confirmDelete(agent.name, false)) return;
  if (await props.removeAcpAgent(agent.id)) {
    delete testStates[agent.id];
    if (defaultChoice.value === agent.id) defaultChoice.value = '';
    await loadCatalog();
  }
}

async function saveDefaultAgent() {
  await props.setDefaultAcpAgent(defaultChoice.value);
}

function beginEditor(name = '', registryId = '') {
  editor.value = { id: '', name, executable: '', args: [], registryId };
  resetEditorTest();
  localDetectionMessage.value = '';
}

function openNewEditor() {
  beginEditor();
}

function openEditorFromCatalog(item) {
  beginEditor(item.name, item.id || '');
}

async function openNodeDownload() {
  try {
    await Browser.OpenURL('https://nodejs.org/en/download');
  } catch (error) {
    operationError.value = error?.message || String(error);
  }
}

async function redetectLocalAgent() {
  if (!editor.value?.registryId) return;
  localDetectionMessage.value = '';
  try {
    const discovery = await ChatService.GetACPLocalDiscovery(editor.value.registryId);
    if (!discovery.ready || !discovery.acp) {
      localDetectionMessage.value = discovery.message || '未找到可用的本机 ACP 入口。';
      return;
    }
    editor.value.executable = discovery.acp.executable;
    editor.value.args = [...(discovery.acp.args || [])];
    localDetectionMessage.value = '已填入本机 ACP 入口。';
  } catch (error) {
    localDetectionMessage.value = error?.message || String(error);
  }
}

async function chooseExecutable() {
  try {
    const selected = await Dialogs.OpenFile({
      Title: '选择 Agent 可执行文件',
      CanChooseFiles: true,
      CanChooseDirectories: false,
      AllowsMultipleSelection: false,
    });
    const path = Array.isArray(selected) ? selected[0] : selected;
    if (path) editor.value.executable = path;
  } catch (error) {
    const message = error?.message || String(error);
    if (!/cancel/i.test(message)) editorTest.error = message;
  }
}

function openEditor(agent) {
  beginEditor(agent.name, agent.registryId || '');
  editor.value.id = agent.id;
  editor.value.executable = agent.executable || '';
  editor.value.args = [...(agent.args || [])];
}

function closeEditor() {
  editor.value = null;
  resetEditorTest();
  localDetectionMessage.value = '';
}

function resetEditorTest() {
  editorTest.loading = false;
  editorTest.error = '';
  editorTest.result = null;
}

function addArg() {
  if (!editor.value || props.saving) return;
  editor.value.args.push('');
}

function removeArg(index) {
  editor.value?.args.splice(index, 1);
}

async function testEditor() {
  if (!editor.value || editorTest.loading) return;
  editorTest.loading = true;
  editorTest.error = '';
  editorTest.result = null;
  try {
    editorTest.result = await ChatService.TestACPAgent({
      id: editor.value.id,
      name: editor.value.name,
      executable: editor.value.executable,
      args: [...editor.value.args],
    });
  } catch (error) {
    editorTest.error = error?.message || String(error);
  } finally {
    editorTest.loading = false;
  }
}

async function saveEditor() {
  if (!editor.value || props.saving) return;
  const { id, name, registryId, executable, args } = editor.value;
  if (await props.saveAcpAgent({ id, name, registryId, executable, args: [...args] })) {
    if (id) delete testStates[id];
    closeEditor();
  }
}

function formatTime(value) {
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? value : date.toLocaleString('zh-CN');
}
</script>

<style scoped>
.agent-settings {
  min-width: 0;
  max-width: 100%;
}

.section-heading {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 10px;
}

.section-heading h4 {
  margin: 0;
}

.section-hint {
  margin-top: 4px;
}

.install-banner {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.install-banner .settings-button {
  flex: none;
  height: 28px;
  min-width: 62px;
  padding: 0 10px;
}

.settings-actions {
  flex-wrap: wrap;
}

.agent-session-ready {
  margin: 5px 0 0;
  color: #1d6b2f;
  font-size: 12px;
}

.catalog-count {
  align-self: center;
  color: var(--text-secondary);
  font-size: 12px;
  white-space: nowrap;
}

.agent-list,
.catalog-list {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 8px;
  padding: 0;
  margin: 0;
  list-style: none;
}

.agent-card,
.catalog-card {
  min-width: 0;
  max-width: 100%;
  box-sizing: border-box;
  border: 1px solid var(--border-color);
  border-radius: 10px;
  padding: 10px;
  display: flex;
  flex-wrap: wrap;
  align-items: flex-start;
  justify-content: space-between;
  gap: 10px;
}

.agent-card-main,
.catalog-main {
  flex: 1 1 260px;
  min-width: 0;
  max-width: 100%;
}

.agent-title {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}

.agent-title strong {
  font-size: 13px;
}

.agent-version {
  color: var(--text-secondary);
  font-size: 12px;
}

.agent-badge {
  display: inline-block;
  border-radius: 999px;
  padding: 1px 7px;
  font-size: 11px;
  background: #eef1f5;
  color: var(--text-secondary);
}

.agent-badge.source-registry {
  background: #e7f2fa;
  color: #075a92;
}

.agent-badge.source-local {
  background: #eaf5ec;
  color: #1d6b2f;
}

.agent-badge.featured {
  background: #fff1dc;
  color: #875100;
}

.agent-path,
.catalog-description {
  margin: 5px 0 0;
  color: var(--text-secondary);
  font-size: 12px;
  line-height: 1.45;
  overflow-wrap: anywhere;
}

.agent-path {
  max-width: 100%;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.agent-status {
  margin: 5px 0 0;
  font-size: 12px;
  color: #1d6b2f;
}

.agent-status.is-error {
  color: #a22626;
}

.agent-update {
  margin: 5px 0 0;
  color: #075a92;
  font-size: 12px;
}

.agent-actions,
.catalog-actions {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  align-items: center;
  gap: 6px;
  flex: 0 1 auto;
  min-width: 0;
  max-width: 100%;
}

.test-result {
  flex-basis: 100%;
  margin-top: 2px;
}

.installed-tag {
  color: var(--text-secondary);
  font-size: 12px;
}

.default-row {
  display: flex;
  align-items: flex-end;
  flex-wrap: wrap;
  gap: 10px;
  margin-top: 14px;
}

.default-field {
  flex: 1;
  min-width: 0;
}

.default-row .settings-button {
  flex: none;
}

.catalog-toolbar {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-top: 12px;
}

.catalog-toolbar .settings-input {
  flex: 1 1 220px;
  min-width: 0;
}

.catalog-toolbar .settings-button {
  flex: none;
}

.install-progress {
  margin-top: 8px;
  display: grid;
  gap: 4px;
}

.install-progress-track {
  height: 4px;
  border-radius: 999px;
  background: #e7eaee;
  overflow: hidden;
}

.install-progress-fill {
  height: 100%;
  width: 0;
  border-radius: inherit;
  background: var(--accent-color);
  transition: width 0.2s ease;
}

.install-progress-fill.failed {
  background: #a22626;
}

.install-progress span {
  color: var(--text-secondary);
  font-size: 11px;
}

.agent-editor {
  margin-top: 14px;
}

.input-with-action {
  display: flex;
  align-items: center;
  gap: 8px;
}

.input-with-action .settings-input {
  flex: 1;
  min-width: 0;
}

.input-with-action .settings-button {
  flex: none;
}

.arg-row {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 8px;
}

.arg-row .settings-button {
  flex: none;
}

@media (max-width: 520px) {
  .default-row,
  .catalog-toolbar {
    align-items: stretch;
    flex-direction: column;
  }
}
</style>
