<template>
  <div class="library-view">
    <p v-if="sourceError" class="source-error" role="alert">{{ sourceError }}</p>
    <div v-if="!initialized" class="loading-state" role="status">正在加载书架…</div>
    <!-- 首次启动引导界面 -->
    <OnboardingGuide
      v-else-if="showOnboarding"
      :has-api-key="hasApiKey"
      :default-folder="scanDir"
      :busy="sourceBusy || loading"
      :has-libraries="libraries.length > 0"
      @settings-opened="openSettings"
      @choose-folder="chooseDir"
      @manage-libraries="managerOpen = true"
      @ready="hideOnboarding"
    />

    <!-- 正常书架界面 -->
    <template v-else>
      <!-- API Key 未设置提示 -->
      <div v-if="!hasApiKey" class="api-key-warning">
        <span class="warning-icon">⚠️</span>
        <div class="warning-content">
          <strong>API Key 未配置</strong>
          <span>AI 对话功能暂时不可用。</span>
          <button class="btn-link" @click="openSettings">立即设置</button>
        </div>
      </div>

      <div class="folder-bar">
        <button class="library-switch" type="button" :disabled="sourceBusy || loading" @click="managerOpen = true" aria-haspopup="dialog">书库</button>
        <div class="folder-path" :title="scanDir || '未选择文件夹'">
          {{ scanDir || '未选择文件夹' }}
        </div>
        <div v-if="hasZotero" class="library-tools" role="group" aria-label="书架模式">
          <button type="button" :disabled="loading || sourceBusy" :aria-pressed="!zoteroMode" @click="setZoteroMode(false)">文件夹</button>
          <button type="button" :disabled="loading || sourceBusy" :aria-pressed="zoteroMode" @click="setZoteroMode(true)">Zotero</button>
          <button v-if="zoteroMode" type="button" :disabled="zoteroLoading" @click="refreshZotero">刷新</button>
        </div>
      </div>

      <div v-if="hasZotero && !zoteroMode" class="zotero-notice" aria-live="polite">
        <p><strong>已检测到 Zotero 文库</strong>，可以按 Zotero 的集合浏览本地 PDF。</p>
        <button type="button" class="folder-btn" @click="setZoteroMode(true)">切换到 Zotero 模式</button>
      </div>

      <div v-if="loading" class="loading-state">正在扫描书籍…</div>

      <div v-else-if="zoteroMode && zoteroLoading" class="loading-state">正在读取 Zotero 文库…</div>
      <section v-else-if="zoteroMode && zoteroLibrary?.localApiSetup" class="zotero-setup"
        aria-labelledby="zotero-setup-title">
        <h2 id="zotero-setup-title">让 H-Reader 在 Zotero 运行时读取文库</h2>
        <p v-if="zoteroLibrary.localApiSetup === 'unavailable'">H-Reader 暂时无法连接 Zotero。请确认 Zotero 正在运行。</p>
        <p v-else>Zotero 正在使用文库。开启本地通信后，H-Reader 就能继续读取集合。</p>
        <ol>
          <li>在 Zotero 中打开「设置 → 高级」。</li>
          <li>勾选「允许此计算机上的其他应用与 Zotero 通信」。</li>
          <li>回到 H-Reader 点击「重新读取」。</li>
        </ol>
        <div class="zotero-setup-actions">
          <button type="button" class="folder-btn" @click="refreshZotero">重新读取</button>
          <button type="button" class="btn-link" @click="setZoteroMode(false)">返回文件夹模式</button>
        </div>
      </section>
      <p v-else-if="zoteroMode && zoteroError" class="empty-msg" role="alert">{{ zoteroError }}</p>

      <div v-else class="library-layout">
        <nav class="folder-nav" aria-label="书架目录">
          <button type="button" :aria-current="!activeFolder ? 'true' : undefined"
            @click="activeFolder = ''">
            <svg aria-hidden="true" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7">
              <path d="M4 4v16M9 4v16M14 4l5 16" />
            </svg>
            全部 PDF
          </button>
          <div v-for="folder in visibleFolders" :key="folder.path" class="folder-row"
            :style="{ paddingInlineStart: (folder.ancestors.length) * 12 + 'px' }">
            <button v-if="folder.hasChildren" type="button" class="folder-toggle"
              :aria-expanded="expandedFolders.has(folder.path)" :aria-label="folder.name + '的子目录'"
              @click="toggleFolder(folder.path)">{{ expandedFolders.has(folder.path) ? '▾' : '▸' }}</button>
            <span v-else class="folder-toggle"></span>
            <button type="button" :title="folder.label"
              :aria-current="activeFolder === folder.path ? 'true' : undefined"
              @click="activeFolder = folder.path">
              <svg aria-hidden="true" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6">
                <path d="M2.5 6a2 2 0 0 1 2-2h5l2.5 3h7.5a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2h-15a2 2 0 0 1-2-2Z" />
              </svg>
              <span>{{ folder.name }}</span>
            </button>
          </div>
        </nav>

        <section class="library-results" aria-label="书架结果">
          <div class="library-tools">
            <input v-model="query" type="search" :aria-label="searchLabel" :placeholder="searchLabel">
            <label><input v-model="searchAll" type="checkbox"> 搜索全书架</label>
            <button type="button" :aria-pressed="listView" @click="listView = !listView">列表视图</button>
            <button type="button" :aria-pressed="selecting" @click="toggleSelection">{{ selecting ? '取消多选' : '多选' }}</button>
            <button v-if="selecting" type="button" :disabled="exporting || !selected.size" @click="exportBooks([...selected])">导出阅读数据（{{ selected.size }}）</button>
          </div>
          <p v-if="selecting" class="location">仅导出所选书籍的阅读数据和聊天图片，不含 PDF、供应商和 API Key。</p>
          <div class="shelf-heading" aria-live="polite">
            <h2>{{ searchingEverywhere ? '全部 PDF' : activeFolderLabel }}</h2>
            <span>{{ visibleBooks.length }} 份</span>
          </div>
          <p v-if="zoteroMode && zoteroLibrary?.missing" class="location">
            文库中有 {{ zoteroLibrary.missing }} 份 PDF 缺少本地文件
          </p>
          <BookGrid v-if="visibleBooks.length" :active="active" :books="visibleBooks" :cover-cache="previewCache" :list-view="listView" :show-item-title="zoteroMode"  :selected="selecting ? selected : null"
            @toggle="toggleBook" @export="exportBooks([$event.path])" @select="selectBook" />
          <p v-else class="empty-msg">
            {{ searchTerm ? '没有匹配的 PDF' : zoteroMode ? '这里没有可打开的 PDF' : books.length ? '此目录下没有 PDF，可展开查看子目录' : '扫描目录中没有 PDF' }}
          </p>
        </section>
      </div>
    </template>
    <LibrarySources
      :open="managerOpen || Boolean(onboardingZotero)"
      :discovered-path="onboardingZotero"
      :entries="libraries"
      :active-id="activeLibrary?.id || ''"
      :busy="sourceBusy || loading"
      :error="sourceError"
      @close="closeSources"
      @accept="answerZoteroOffer(true)"
      @add="chooseFolder"
      @open="openSavedLibrary"
      @remove="removeLibrary"
    />
  </div>
</template>

<script setup>
/**
 * Bookshelf.vue - 图书书架组件
 * 
 * 展示 PDF 图书列表，支持：
 * - 首次启动引导（设置 API Key 和选择文件夹）
 * - 选择扫描目录
 * - 显示图书卡片
 * - 双击打开图书
 */
import { computed, ref, shallowRef, watch } from 'vue';
import { exporting, exportData } from '../DataManagement/export.js';
import { useLibrary } from './composables';
import { BookService } from '../../../bindings/hreader/services/book';
import { BookGrid } from './components';
import OnboardingGuide from './OnboardingGuide.vue';
import LibrarySources from './components/LibrarySources.vue';

// 使用图书库管理 composable
const {
  books, loading, scanDir, showOnboarding, chooseDir, loadLibrary, hasZotero, zoteroMode, zoteroLibrary,
  zoteroLoading, zoteroError, setZoteroMode, refreshZotero,
  initialized, libraries, activeLibrary, onboardingZotero, sourceBusy, sourceError,
  chooseFolder, openLibrary, removeLibrary, answerZoteroOffer,
} = useLibrary(BookService);

const selecting = ref(false);
const selected = ref(new Set());
function toggleSelection() {
  selecting.value = !selecting.value;
  selected.value.clear();
}
function toggleBook(book) {
  if (selected.value.has(book.path)) selected.value.delete(book.path);
  else selected.value.add(book.path);
}
async function exportBooks(paths) {
  if (await exportData({ paths, full: false, providers: false, preferences: false }) && selecting.value) toggleSelection();
}
const managerOpen = ref(false);
function closeSources() {
  managerOpen.value = false;
  if (onboardingZotero.value) void answerZoteroOffer(false);
}
async function openSavedLibrary(entry) {
  if (await openLibrary(entry)) managerOpen.value = false;
}

const previewCache = shallowRef(new Map());
watch([books, zoteroLibrary], () => {
  previewCache.value = new Map();
});

const activeFolder = ref('');
const expandedFolders = ref(new Set());
const query = ref('');
const searchAll = ref(false);
const listView = ref(false);
const searchTerm = computed(() => query.value.trim().toLowerCase());
const searchingEverywhere = computed(() => Boolean(searchTerm.value && searchAll.value));

const searchLabel = computed(() => zoteroMode.value ? '搜索 Zotero 标题或文件名' : '搜索 PDF 文件名');

watch([scanDir, zoteroMode], () => {
  if (selecting.value) toggleSelection();
  activeFolder.value = '';
  expandedFolders.value = new Set();
  query.value = '';
  searchAll.value = false;
});

const fileBooks = computed(() => {
  // Use the native path separator so Unix filenames can contain backslashes.
  const separator = books.value[0]?.path.startsWith('/') ? '/' : '\\';
  const normalizedRoot = separator === '/' ? scanDir.value : scanDir.value.replaceAll('/', separator);
  const root = normalizedRoot.endsWith(separator) ? normalizedRoot : normalizedRoot + separator;
  return books.value.map(book => {
    const pathParts = book.path.split(separator);
    const filename = pathParts.at(-1);
    const parts = book.path.startsWith(root) ? book.path.slice(root.length).split(separator).slice(0, -1) : [];
    return { book, parts, folder: parts.join('/'), filename };
  });
});

const fileFolders = computed(() => {
  const entries = new Map();
  for (const { parts } of fileBooks.value) {
    parts.forEach((name, index) => {
      const ancestors = parts.slice(0, index).map((_, depth) => parts.slice(0, depth + 1).join('/'));
      const path = parts.slice(0, index + 1).join('/');
      entries.set(path, { name, path, label: path, ancestors, hasChildren: index < parts.length - 1 || entries.get(path)?.hasChildren });
    });
  }
  return [...entries.values()];
});

const unfiled = 'zotero:unfiled';
const zoteroFolders = computed(() => {
  const children = new Map();
  for (const collection of zoteroLibrary.value?.collections || []) {
    if (!children.has(collection.parentId)) children.set(collection.parentId, []);
    children.get(collection.parentId).push(collection);
  }

  const entries = [{ name: '未归类', path: unfiled, label: '未归类', ancestors: [], hasChildren: false }];
  function append(parentId, ancestors, names) {
    for (const collection of children.get(parentId) || []) {
      const path = String(collection.id);
      const labels = [...names, collection.name];
      entries.push({
        path, name: collection.name, label: labels.join(' › '), ancestors,
        hasChildren: children.has(collection.id),
      });
      append(collection.id, [...ancestors, path], labels);
    }
  }
  append(0, [], []);
  return entries;
});

const folders = computed(() => zoteroMode.value ? zoteroFolders.value : fileFolders.value);
const folderByPath = computed(() => new Map(folders.value.map(folder => [folder.path, folder])));
const activeFolderLabel = computed(() => folderByPath.value.get(activeFolder.value)?.label || '全部 PDF');
watch(folders, () => {
  if (!folderByPath.value.has(activeFolder.value)) activeFolder.value = '';
});

const visibleFolders = computed(() => folders.value.filter(folder =>
  folder.ancestors.every(path => expandedFolders.value.has(path))
));

function toggleFolder(path) {
  const expanded = expandedFolders.value;
  if (expanded.has(path)) expanded.delete(path);
  else expanded.add(path);
}

const libraryBooks = computed(() => {
  if (!zoteroMode.value) {
    return fileBooks.value.map(entry => ({ ...entry, folderIds: [entry.folder] }));
  }
  return (zoteroLibrary.value?.pdfs || []).map(({ book, filename, collectionIds }) => {
    const folderIds = collectionIds.map(String).filter(path => folderByPath.value.has(path));
    if (!folderIds.length) folderIds.push(unfiled);
    const labels = folderIds.map(path => folderByPath.value.get(path).label);
    return { book, filename, folderIds, folder: labels.join(' · ') };
  });
});

const visibleBooks = computed(() => libraryBooks.value.filter(({ book, folderIds, filename }) => {
  const inScope = !activeFolder.value || searchingEverywhere.value || folderIds.some(path =>
    path === activeFolder.value ||
    (searchTerm.value && folderByPath.value.get(path)?.ancestors.includes(activeFolder.value))
  );
  return inScope && (filename.toLowerCase().includes(searchTerm.value) ||
    (zoteroMode.value && book.title.toLowerCase().includes(searchTerm.value)));
}));

const props = defineProps({
  active: { type: Boolean, default: true },
  /** API Key 是否已设置 */
  hasApiKey: {
    type: Boolean,
    default: false
  }
});

const emit = defineEmits(['select', 'settings-opened']);

/**
 * 隐藏引导界面
 */
const hideOnboarding = () => {
  showOnboarding.value = false;
};

/**
 * 打开设置面板
 */
const openSettings = () => {
  emit('settings-opened');
};

/**
 * 选择图书并触发事件
 * @param {Object} book - 选中的图书记录
 */
const selectBook = (book) => {
  emit('select', book);
};

// 暴露方法供外部调用
defineExpose({
  chooseDir,
  loadLibrary       // 暴露加载图书的方法
});
</script>

<style scoped>
/* --- 书架样式 --- */
.library-view { 
  height: 100%; 
  min-height: 0;
  overflow-y: auto; 
  padding: 16px 22px 28px;
  background: var(--reader-surface);
  box-sizing: border-box;
}

.source-error { color: var(--text-primary); border-inline-start: 3px solid #b97930; padding: 10px 14px; font-size: 13px; line-height: 1.6; overflow-wrap: anywhere; }
.library-switch { display: inline-flex; align-items: center; gap: 10px; height: 34px; padding: 0 12px; border: 1px solid var(--border-color); border-radius: 8px; background: var(--bg-color); color: var(--text-primary); font: inherit; font-size: 13px; cursor: pointer; }
.library-switch:hover { border-color: var(--accent-color); }
button:disabled { opacity: .5; cursor: default; }

/* --- API Key 未设置提示条 --- */
.api-key-warning {
  display: flex;
  gap: 12px;
  padding: 8px 12px;
  margin-bottom: 16px;
  border-radius: 10px;
  background: rgba(255, 193, 7, 0.12);
  border: 1px solid rgba(255, 193, 7, 0.3);
  align-items: flex-start;
}

.warning-icon {
  font-size: 20px;
  flex-shrink: 0;
  line-height: 1.5;
}

.warning-content {
  flex: 1;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  font-size: 14px;
  color: var(--text-primary);
  line-height: 1.5;
}

.warning-content strong {
  font-weight: 600;
  color: #875410;
}

.btn-link {
  padding: 4px 12px;
  border: none;
  background: transparent;
  color: var(--accent-color);
  font-size: 14px;
  font-weight: 600;
  cursor: pointer;
  text-decoration: underline;
  transition: opacity 0.2s;
}

.btn-link:hover {
  opacity: 0.8;
}

.folder-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 16px;
  margin-bottom: 16px;
  padding-bottom: 12px;
  border-bottom: 1px solid var(--reader-line);
}

.folder-path {
  flex: 1;
  min-width: 0;
  font-size: 13px;
  color: var(--text-secondary);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.folder-btn {
  flex-shrink: 0;
  min-width: 96px;
  flex: 0 0 auto;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border: none;
  height: 34px;
  padding: 0 14px;
  border-radius: 8px;
  background: var(--accent-color);
  color: white;
  font-size: 13px;
  line-height: 1;
  white-space: nowrap;
  word-break: keep-all;
  cursor: pointer;
  transition: transform 0.15s ease, opacity 0.15s ease, box-shadow 0.15s ease;
  box-shadow: var(--shadow-sm);
}

.folder-btn:hover {
  transform: translateY(-1px);
  opacity: 0.95;
}

.folder-btn:active {
  transform: translateY(0);
}

.zotero-notice, .zotero-setup {
  border: 1px solid var(--accent-color);
  border-radius: 12px;
  padding: 14px 16px;
  margin-bottom: 16px;
  background: var(--bg-color);
  color: var(--text-primary);
  font-size: 14px;
  line-height: 1.6;
}
.zotero-notice, .zotero-setup-actions {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 12px;
}
.zotero-notice { justify-content: space-between; }
.zotero-notice p, .zotero-setup p { margin: 0; }
.zotero-setup { max-width: 640px; }
.zotero-setup h2 { font-size: 16px; margin: 0 0 6px; }
.zotero-setup ol { margin: 10px 0 14px; padding-inline-start: 24px; }

.library-layout {
  display: grid;
  grid-template-columns: clamp(155px, 21%, 260px) minmax(0, 1fr);
  gap: 20px;
  min-height: calc(100% - 110px);
}

.folder-nav {
  min-width: 0;
  padding: 10px 8px;
  border-radius: 12px;
  background: var(--reader-group);
  overflow-x: auto;
}
.folder-row { display: flex; align-items: center; margin-top: 3px; }
.folder-nav button, .library-tools button {
  border: 0;
  border-radius: 8px;
  background: transparent;
  color: var(--text-primary);
  text-align: start;
  cursor: pointer;
  padding: 9px 8px;
  font-size: 13px;
}
.folder-nav button:not(.folder-toggle) {
  display: flex;
  align-items: center;
  gap: 7px;
  width: 100%;
  min-width: 75px;
}
.folder-nav svg { flex: none; }
.folder-nav button span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.folder-toggle { flex: 0 0 20px; }
button.folder-toggle { padding-inline: 4px; }
.folder-nav button:hover, .library-tools button:hover { background: var(--reader-line); }
.folder-nav [aria-current="true"], .library-tools [aria-pressed="true"] {
  background: var(--reader-tint);
  color: var(--accent-color);
  font-weight: 600;
  box-shadow: inset 3px 0 var(--accent-color);
}
.library-tools { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.library-tools > input {
  min-width: 150px;
  flex: 1;
  padding: 9px 12px;
  border: 1px solid var(--reader-line);
  border-radius: 9px;
  background: white;
  font-size: 13px;
}
.library-tools > input:focus { outline: 2px solid var(--reader-accent); outline-offset: 1px; }
.library-tools input { accent-color: var(--reader-accent); }
.library-tools label, .location { font-size: 13px; color: var(--text-secondary); }
.location { overflow-wrap: anywhere; }
.shelf-heading { display: flex; align-items: baseline; gap: 10px; margin: 20px 0 14px; }
.shelf-heading h2 { margin: 0; font-size: 20px; color: var(--reader-ink); overflow-wrap: anywhere; }
.shelf-heading span { font-size: 12px; color: var(--text-secondary); white-space: nowrap; }
@media (max-width: 620px) {
  .library-view { padding: 12px; }
  .library-layout { grid-template-columns: minmax(0, 1fr); min-height: 0; gap: 12px; }
  .folder-nav { max-height: 130px; overflow-y: auto; }
}
.empty-msg {
  text-align: center;
  color: var(--text-secondary);
  padding: 48px 16px;
  background: var(--reader-group);
  border-radius: 12px;
  font-size: 14px;
}

.loading-state {
  text-align: center;
  color: var(--text-secondary);
  margin-top: 100px;
}
</style>
