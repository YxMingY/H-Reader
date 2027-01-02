<template>
  <div class="library-view">
    <p v-if="remoteError" class="source-error">{{remoteError}}</p>
    <div v-if="pending" class="transfer" role="region">
      <strong>{{pending.action==='restore'?'补齐到本机 Zotero':'下载到本地'}} · {{pending.files.length}} 份 PDF · {{pending.size<1048576 ? Math.ceil(pending.size/1024)+' KB' : (pending.size/1048576).toFixed(1)+' MB'}}</strong>
      <span>{{pending.action==='restore'?'将写入已有附件，离线时暂存，Zotero 可能继续同步这些文件。':'同名不同内容将保留两份。'+(pending.whole?'所选目录将添加为本地书库。':'')}}</span>
      <button @click="pending=null">取消</button>
      <button @click="remote.run(pending)">{{pending.action==='restore'?'确认补齐':'选择保存目录…'}}</button>
    </div>
    <div v-if="job" class="transfer" role="status">{{job.label}} {{progress}} <button @click="remote.cancel">{{job.saving?'暂停':'取消'}}</button></div>
    <div v-if="failure" class="transfer" role="status">{{failure}} <button v-if="resumePlan && !job" @click="remote.run(resumePlan)">继续下载</button><button @click="failure='';resumePlan=null">关闭</button></div>
    <p v-if="refreshError" class="source-error" role="alert">{{ refreshError }}</p>
    <p v-if="sourceError" class="source-error" role="alert">{{ sourceError }}</p>
    <div v-if="!initialized" class="loading-state" role="status">正在加载书架…</div>
    <!-- 首次启动引导界面 -->
    <OnboardingGuide
      v-else-if="showOnboarding"
      :has-api-key="hasApiKey"
      :default-folder="scanDir"
      :busy="sourceBusy || loading"
      :has-libraries="libraries.length > 0 || sources.length > 0"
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
        <div class="folder-location">
          <div class="folder-path" :title="scanDir || '未选择文件夹'">
            {{ scanDir || '未选择文件夹' }}
          </div>
          <span v-if="!current && zoteroMode && zoteroLibrary && !zoteroLibrary.localApiSetup"
            class="connection-status" tabindex="0" role="img" :aria-label="zoteroStatusLabel"
            aria-describedby="zotero-status-tooltip" @mouseenter="positionZoteroTooltip" @focus="positionZoteroTooltip">
            <span class="connection-dot" :class="{ connected: zoteroLibrary.server, warning: zoteroLibrary.syncError || queueError }" aria-hidden="true"></span>
            <span id="zotero-status-tooltip" class="connection-tooltip" :style="zoteroTooltipStyle" role="tooltip">{{ zoteroStatusLabel }}</span>
          </span>
        </div>
        <div v-if="current" class="library-tools">
          <button :disabled="job || !remotePDFs.length" @click="remote.prepare(remotePDFs,'save',true)">下载整个书库</button>
          <button @click="remote.refresh">刷新</button>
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
      <p v-else-if="!current && zoteroMode && zoteroError" class="empty-msg" role="alert">{{ zoteroError }}</p>

      <div v-else class="library-layout">
        <nav class="folder-nav" aria-label="书架目录" @contextmenu.self="folderMenu($event,activeFolder,true)">
          <div v-if="editable || canEditZotero" class="nav-head">
            {{ zoteroMode ? '分类' : '书架目录' }}
            <button type="button" :title="zoteroMode?'新建分类':'新建文件夹'" :aria-label="zoteroMode?'新建分类':'新建文件夹'" @click="begin(activeFolder)">
              <svg width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round"><path d="M8 3v10M3 8h10"/></svg>
            </button>
          </div>
          <button type="button" @contextmenu="folderMenu($event,'')" :class="{ 'drop-target':over==='' }"
            data-shelf-path="" v-bind="dropTarget('')" :aria-current="!activeFolder ? 'true' : undefined"
            @click="activeFolder = ''">
            <svg aria-hidden="true" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7">
              <path d="M4 4v16M9 4v16M14 4l5 16" />
            </svg>
            {{ allLabel }}
          </button>
          <template v-for="folder in navRows" :key="folder.path">
          <form v-if="folder.input && draft" class="folder-input" @submit.prevent="saveFolder"
            :style="{ paddingInlineStart: 10 + folder.depth * 12 + 'px' }">
            <input v-folder-focus :placeholder="zoteroMode?'新建分类':'新建文件夹'" v-model.trim="draft.name" required :readonly="busy"
              :aria-label="draft.folder ? '修改文件夹名称' : '新文件夹名称'"
              @keydown.esc.prevent="draft=null" @blur="!busy && (draft=null)">
          </form>
          <div v-else class="folder-row" @contextmenu="folderMenu($event,folder.path)"
            :style="{ paddingInlineStart: (folder.ancestors.length) * 12 + 'px' }">
            <button v-if="folder.hasChildren" type="button" class="folder-toggle"
              :aria-expanded="expandedFolders.has(folder.path)" :aria-label="folder.name + '的子目录'"
              @click="toggleFolder(folder.path)">{{ expandedFolders.has(folder.path) ? '▾' : '▸' }}</button>
            <span v-else class="folder-toggle"></span>
            <button type="button" :title="folder.label"
              :data-shelf-path="folder.path" v-bind="dropTarget(folder.path)" :class="{'drop-target':over===folder.path}"
              :aria-current="activeFolder === folder.path ? 'true' : undefined"
              @click="activeFolder = folder.path">
              <svg aria-hidden="true" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6">
                <path d="M2.5 6a2 2 0 0 1 2-2h5l2.5 3h7.5a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2h-15a2 2 0 0 1-2-2Z" />
              </svg>
              <span>{{ folder.name }}</span>
            </button>
          </div>
          </template>
        </nav>

        <section v-bind="dropTarget(searchingEverywhere ? '' : activeFolder)" class="library-results" aria-label="书架结果" @contextmenu="blankMenu">
          <div class="library-tools">
            <input v-model="query" type="search" :aria-label="searchLabel" :placeholder="searchLabel">
            <label><input v-model="searchAll" type="checkbox"> 搜索全书架</label>
            <button type="button" :aria-pressed="listView" @click="listView = !listView">列表视图</button>
            <button type="button" :aria-pressed="selecting" @click="toggleSelection">{{ selecting ? '取消多选' : '多选' }}</button>
            <button v-if="selecting && canEditZotero && !remoteSelection.length" :disabled="!selected.size || busy" @click="z.batch($event)">整理分类…</button>
            <template v-if="selecting && editable">
              <button :disabled="!selection.length" @click="batch('move',$event)">移动到…</button>
              <button :disabled="!selection.length" @click="batch('trash',$event)">移到回收站…</button>
            </template>
            <button v-if="selecting && remoteSelection.length" :disabled="!!job" @click="remote.prepare(remoteSelection,'save')">下载所选 PDF（{{remoteSelection.length}}）</button>
            <button v-if="selecting && !current && !remoteSelection.length" type="button" :disabled="exporting || !selected.size" @click="exportBooks([...selected])">导出阅读数据（{{ selected.size }}）</button>
          </div>
          <p v-if="selecting && !current" class="location"><template v-if="editable">可批量管理所选文件。</template>导出只包含阅读记录和聊天图片。</p>
          <div class="shelf-heading" aria-live="polite">
            <h2>{{ searchingEverywhere ? allLabel : activeFolderLabel }}</h2>
            <span v-if="zoteroMode">{{ visibleBooks.length }} 条文献 · {{ attachmentCount }} 份 PDF</span>
            <span v-else>{{ visibleBooks.length }} 份</span>
          </div>
          <p v-if="zoteroMode && busy && !syncing" class="location" role="status">正在更新，请留意 Zotero 授权提示…</p>
          <div v-if="zoteroMode && !current && zoteroLibrary?.pending?.length" class="location">
            待同步 {{ zoteroLibrary.pending.length }} 项 · {{ zoteroLibrary.pending.at(-1) }}
            <span v-if="zoteroLibrary.syncError || queueError">{{ zoteroLibrary.syncError || queueError }}</span>
            <button class="btn-link" v-if="zoteroLibrary.server && queueError" :disabled="busy" @click="syncQueue">重试</button>
            <button class="btn-link" :disabled="busy" @click="undoLastBatch">撤销最后一批…</button>
          </div>
          <p v-if="zoteroMode && zoteroLibrary?.missing" class="location">
            文库中有 {{ zoteroLibrary.missing }} 份 PDF 缺少本地文件
            <button v-if="available.length" class="btn-link" :disabled="!!job" @click="remote.prepare(available,'restore')">从已连接设备补齐 {{ available.length }} 份…</button>
          </p>
          <BookGrid ref="bookGrid" v-if="visibleBooks.length" :active="active" :books="visibleBooks" :cover-cache="previewCache" :list-view="listView" :show-item-title="zoteroMode"  :selected="selecting ? selected : null"
            :library-id="activeLibrary?.id" @changed="changed" :editable="editable || canEditZotero" @drag="(b,e)=>!b.remote && drag(b,e)" @menu="openFileMenu" @pin="pin"
            @toggle="toggleBook" @export="exportBooks([$event.path])" @select="selectBook" />
          <p v-else class="empty-msg">
            {{ searchTerm ? '没有匹配的 PDF' : zoteroMode ? '这里没有可打开的 PDF' : books.length ? '此目录下没有 PDF，可展开查看子目录' : '扫描目录中没有 PDF' }}
          </p>
        </section>
      </div>
    </template>
    <Teleport to="body">
      <div v-if="popup" class="shelf-layer" @pointerdown.self="popup=null" @contextmenu.prevent.self="popup=null"
        @keydown.esc="popup=null" @keydown.tab.prevent="popup=null">
        <ContextMenu v-if="popup.items" :menu="popup" @close="popup=null" />
        <ZoteroItemPicker v-else-if="popup.targets" :picker="popup" />
        <ConfirmPopover v-else :confirm="popup" @close="popup=null" />
      </div>
      <div v-if="notice && active" class="shelf-notice" role="status">
        {{ notice.message }}
        <button v-if="notice.undo" @click="notice.undo">撤销</button>
      </div>
    </Teleport>
    <LibrarySources
      :open="managerOpen || Boolean(onboardingZotero)"
      :discovered-path="onboardingZotero"
      :entries="libraries" :remote="sources" @remote-open="remote.open" @download="downloadSource"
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
import { computed, ref, shallowRef, watch, onMounted, onBeforeUnmount } from 'vue';
import { exporting, exportData } from '../DataManagement/export.js';
import { useLibrary } from './composables';
import { BookService } from '../../../bindings/hreader/services/book';
import { BookGrid } from './components';
import OnboardingGuide from './OnboardingGuide.vue';
import ZoteroItemPicker from './components/ZoteroItemPicker.vue';
import { useShelfImport } from './composables/useShelfImport.js';
import { useShelfDrag } from './composables/useShelfDrag.js';
import { useZoteroOperations } from './composables/useZoteroOperations.js';
import ContextMenu from './components/ContextMenu.vue';
import ConfirmPopover from './components/ConfirmPopover.vue';
import { useFileOperations } from './composables/useFileOperations';
import { groupPDFs } from './composables/zoteroGroups';
import { useRemoteLibraries } from './composables/useRemoteLibraries';
import { useShelfUpdates } from './composables/useShelfUpdates';
import LibrarySources from './components/LibrarySources.vue';

// 使用图书库管理 composable
const props = defineProps({
  active: { type: Boolean, default: true },
  /** API Key 是否已设置 */
  hasApiKey: {
    type: Boolean,
    default: false
  }
});

const shelf = useLibrary(BookService);
const {
  reconcile, loading, showOnboarding, chooseDir,
  zoteroLoading, zoteroError, setZoteroMode, refreshZotero,
  initialized, libraries, onboardingZotero, sourceBusy, sourceError,
  chooseFolder, openLibrary, removeLibrary, answerZoteroOffer,
} = shelf;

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
const remote = useRemoteLibraries(shelf, BookService, () => props.active, managerOpen);
const { current, sources, scanDir, activeLibrary, books, directories, zoteroMode, zoteroLibrary,
  pending, failure, resumePlan, job, progress, error:remoteError } = remote;
const hasZotero = computed(()=>!current.value && shelf.hasZotero.value);
const remotePDFs = computed(()=>current.value ? remote.rows.value?.pdfs || [] : (zoteroLibrary.value?.pdfs || []).filter(p=>p.book.remote));
const available = computed(()=>remotePDFs.value.filter(p=>p.book.remote.target));
const remoteSelection = computed(()=>remotePDFs.value.filter(p=>selected.value.has(p.book.path)));
async function downloadSource(source) {
  await remote.open(source);
  if (current.value===source && !managerOpen.value) remote.prepare(remotePDFs.value,'save',true);
}

function closeSources() {
  managerOpen.value = false;
  if (onboardingZotero.value) void answerZoteroOffer(false);
}
async function openSavedLibrary(entry) {
  if (await openLibrary(entry)) { current.value=null; managerOpen.value=false; }
}

const previewCache = shallowRef(new Map());
const clearMemory = () => previewCache.value.clear();
onMounted(() => window.addEventListener('covers-cleared',clearMemory));
onBeforeUnmount(() => window.removeEventListener('covers-cleared',clearMemory));
const preferences = ref({});
const preferenceKey = computed(() => 'attachments/' + activeLibrary.value?.id);
watch(preferenceKey, key => {
  try { preferences.value = JSON.parse(localStorage.getItem(key) || '{}'); }
  catch { preferences.value = {}; }
});
function remember(item, field, key) {
  preferences.value[item.owner] = { ...preferences.value[item.owner], [field]:key };
  try { localStorage.setItem(preferenceKey.value, JSON.stringify(preferences.value)); } catch {}
}
function pin(item) {
  remember(item, 'pinned', preferences.value[item.owner]?.pinned === item.key ? null : item.key);
}
const selection = computed(() => books.value.filter(b => selected.value.has(b.path)));
function changed() {
  selected.value.clear();
  void update();
}


const activeFolder = ref('');
const expandedFolders = ref(new Set());
const query = ref('');
const searchAll = ref(false);
const listView = ref(false);
const searchTerm = computed(() => query.value.trim().toLowerCase());
const searchingEverywhere = computed(() => Boolean(searchTerm.value && searchAll.value));

const searchLabel = computed(() => zoteroMode.value ? '搜索标题、作者或附件' : '搜索 PDF 文件名');

watch([scanDir, zoteroMode], () => {
  if (selecting.value) toggleSelection();
  activeFolder.value = '';
  expandedFolders.value = new Set();
  query.value = '';
  searchAll.value = false;
});

const fileBooks = computed(() => {
  // Use the native path separator so Unix filenames can contain backslashes.
  if (current.value) return remotePDFs.value.map(({book,filename})=>({book,filename,folder:book.remote.relative.split('/').slice(0,-1).join('/')}));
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
  for (const dir of directories.value) {
    const parts = dir.path.split('/');
    const name = parts.pop();
    const parent = entries.get(parts.join('/'));
    if (parent) parent.hasChildren = true;
    const ancestors = parent ? [...parent.ancestors, parent.path] : [];
    entries.set(dir.path, { ...dir, name, label: dir.path, ancestors, hasChildren: false });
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
        remote:collection.remote,key:collection.remote?'':collection.key,version:collection.version,path, name: collection.name, label: labels.join(' › '), ancestors,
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
const allLabel = computed(() => zoteroMode.value ? '全部文献' : '全部 PDF');
const activeFolderLabel = computed(() => folderByPath.value.get(activeFolder.value)?.label || allLabel.value);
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
  return groupPDFs(zoteroLibrary.value?.pdfs || [], preferences.value).map(item => {
    const { collectionIds } = item;
    const folderIds = collectionIds.map(String).filter(path => folderByPath.value.has(path));
    if (!folderIds.length) folderIds.push(unfiled);
    const labels = folderIds.map(path => folderByPath.value.get(path).label);
    return { ...item, folderIds, folder: labels.join(' · ') };
  });
});

const visibleBooks = computed(() => libraryBooks.value.filter(({ book, folderIds, filename, attachments, author }) => {
  const inScope = !activeFolder.value || searchingEverywhere.value || folderIds.some(path =>
    path === activeFolder.value ||
    (searchTerm.value && folderByPath.value.get(path)?.ancestors.includes(activeFolder.value))
  );
  return inScope && (filename.toLowerCase().includes(searchTerm.value) ||
    (zoteroMode.value && [book.title,author,...attachments.flatMap(a => [a.filename,a.attachmentTitle])].some(s => s?.toLowerCase().includes(searchTerm.value))));
}));

const attachmentCount = computed(() => visibleBooks.value.reduce((n, item) => n + (item.attachments?.length || 1), 0));

const { update, refreshError } = useShelfUpdates(BookService, () => props.active && !current.value, shelf.scanDir, shelf.zoteroMode,
  () => loading.value || zoteroLoading.value || sourceBusy.value, reconcile);
const local =
  useFileOperations(BookService, activeLibrary, fileFolders, activeFolder, expandedFolders, selected, selection, update);

const { editable, popup, draft, notice, busy, over, batch, reset } = local;
const z = useZoteroOperations(BookService,local,activeLibrary,computed(()=>current.value ? null : shelf.zoteroLibrary.value),folderByPath,activeFolder,expandedFolders,selected,searchingEverywhere,update);
const syncing = ref(false);
const queueError = ref('');
const zoteroTooltipStyle = ref({});
function positionZoteroTooltip(event) {
  const anchor = event.currentTarget.getBoundingClientRect();
  const width = Math.min(300, window.innerWidth - 24);
  const left = Math.max(12, Math.min(anchor.left, window.innerWidth - width - 12));
  zoteroTooltipStyle.value = { left: `${left}px`, top: `${anchor.bottom + 4}px`, maxWidth: `${width}px` };
}
const zoteroStatusLabel = computed(() => {
  const error = zoteroLibrary.value?.syncError || queueError.value;
  if (error) return `Zotero 同步暂停：${error}`;
  return zoteroLibrary.value?.server ? 'Zotero 已连接' : 'Zotero 离线';
});
function undoLastBatch(event) {
  const id = activeLibrary.value.id;
  popup.value = { x:event.clientX, y:event.clientY, label:'撤销最后一批待同步操作？已写入 Zotero 的修改会保留。', action:'撤销',
    run:async () => {
      if (busy.value || activeLibrary.value?.id !== id) return;
      busy.value = true;
      try {
        await BookService.ChangeZotero(id,'offline',[],'last');
        queueError.value = '';
      } catch(e) { local.notify(String(e)); }
      finally { busy.value = false; await update(); }
    },
  };
}
async function syncQueue() {
  const id = activeLibrary.value?.id;
  if (!id || syncing.value || local.busy.value || !zoteroLibrary.value?.server) return;
  syncing.value = true;
  local.busy.value = true;
  queueError.value = '';
  try {
    const result = await BookService.ChangeZotero(id,'offline',[],'sync');
    if (id === activeLibrary.value?.id) queueError.value = result.problem || '';
  } catch (err) {
    if (id === activeLibrary.value?.id) queueError.value = err.message || String(err);
  } finally {
    local.busy.value = false;
    await update();
    syncing.value = false;
  }
}
watch(() => activeLibrary.value?.id, () => { queueError.value = ''; });
watch(() => zoteroLibrary.value, library => {
  if (library && !library.pending?.length && !library.syncError) queueError.value = '';
});
watch([() => zoteroLibrary.value?.server, () => zoteroLibrary.value?.pending?.length, zoteroMode, () => props.active], ([server,count,enabled,visible]) => {
  if (!current.value && server && count && enabled && visible && !zoteroLibrary.value.syncError) void syncQueue();
}, {flush:'post'});
const canEditZotero = computed(()=>!current.value && zoteroMode.value && z.allowed.value);
const operation = name => (...args) => {
  if (!current.value && name==='folderMenu' && folderByPath.value.get(args[1])?.remote) return;
  if (!current.value) return (zoteroMode.value ? z : local)[name](...args);
  if (name==='folderMenu') {
    const [event,path]=args;
    const pdfs=remotePDFs.value.filter(p=>!path || (zoteroMode.value ?
      (path===unfiled?!p.collectionIds.length:p.collectionIds.some(id=>String(id)===path || folderByPath.value.get(String(id))?.ancestors.includes(path))) :
      p.book.remote.relative.startsWith(path+'/')));
    if(pdfs.length)popup.value={x:event.clientX,y:event.clientY,items:[{label:'下载此目录',icon:'folder',run:()=>remote.prepare(pdfs,'save',true)}]};
  }
};
const [begin, saveFolder, folderMenu, fileMenu] = ['begin','saveFolder','folderMenu','fileMenu'].map(operation);
const drag=useShelfDrag(BookService,activeLibrary,zoteroMode,()=>props.active,selected,books,shelf.zoteroLibrary,local,z);
const dropTarget = useShelfImport(BookService, local, update, activeLibrary, zoteroMode, zoteroLibrary, folderByPath,
  () => props.active && !managerOpen.value && !onboardingZotero.value && !sourceBusy.value && !loading.value &&
    !zoteroLoading.value && !popup.value && !draft.value && !busy.value);
const navRows = computed(() => {
  const rows = visibleFolders.value;
  const edit = draft.value;
  if (!edit) return rows;
  const index = edit.folder ? rows.findIndex(row => row.path === edit.folder.path) : edit.parent ? rows.findIndex(r => r.path === edit.parent) + 1 : 0;
  if (index < 0) return rows;
  const result = [...rows];
  result.splice(index, edit.folder ? 1 : 0, { path:null, input:true, depth:edit.parent ? (zoteroMode.value ? (folderByPath.value.get(edit.parent)?.ancestors.length || 0)+1 : edit.parent.split('/').length) : 0 });
  return result;
});
const vFolderFocus = { mounted(el) { el.focus(); el.select(); el.scrollIntoView({block:'nearest'}); } };
function blankMenu(event) {
  if (!event.target.closest('button, input, label, .book-card')) folderMenu(event,activeFolder,true);
}
function openFileMenu(event,book,rename,child) {
  if(book.remote) {
    const pdf=remotePDFs.value.find(p=>p.book.path===book.path);
    if(!pdf)return;
    const items=[{label:'打开阅读',icon:'open',run:()=>selectBook(book)},
      {label:'下载到本地…',icon:'folder',run:()=>remote.prepare([pdf],'save')}];
    if(book.remote.target)items.push({label:'补齐到本机 Zotero…',icon:'add',run:()=>remote.prepare([pdf],'restore')});
    popup.value={x:event.clientX,y:event.clientY,items};
    return;
  }
  fileMenu(event,book,rename,selectBook,exportBooks,child);
}
watch(() => props.active, visible => { if (!visible) reset(); });
watch([books,zoteroLibrary], () => {
  const available = new Set(zoteroMode.value ? zoteroLibrary.value?.pdfs?.map(p => p.book.path) : books.value.map(b => b.path));
  for (const path of selected.value) if (!available.has(path)) selected.value.delete(path);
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
  if(book.remote){
    if(!job.value)void remote.run({files:[{pdf:{book,filename:book.title},paths:['']}],action:'read'},b=>emit('select',b));
    else local.notify('正在传输，请稍候或暂停下载');
    return;
  }
  if (zoteroMode.value) {
    const item = zoteroLibrary.value.pdfs.find(a => a.book.path === book.path);
    if (item) remember(item,'recent',item.key);
  }
  emit('select', book);
};

const bookGrid = ref(null);
defineExpose({
  chatLibrary: computed(() => activeLibrary.value?.id || ''),
  chatName: computed(() => current.value ? current.value.path : activeLibrary.value?.name),
  chatMode: computed(() => current.value ? sources.value.find(s => s.id === current.value.id)?.Chats || 'none' : 'local'),
  chatFolder: activeFolder,
  chooseDir,
  refreshProgress: hashes => bookGrid.value?.refreshProgress(hashes),
});
</script>

<style scoped>
.transfer { display:flex; align-items:center; flex-wrap:wrap; gap:10px; position:sticky; top:0; z-index:5; background:var(--reader-group); color:var(--reader-ink); font-size:13px; padding:12px; border-radius:8px; margin-bottom:12px; overflow-wrap:anywhere; }
.transfer button { cursor:pointer; background:var(--reader-surface); border:1px solid var(--reader-line); color:var(--reader-accent); padding:5px 10px; border-radius:6px; }

.shelf-layer { position:fixed; inset:0; z-index:5000; }
.shelf-layer :deep(.sheet), .shelf-notice {
  position:fixed; box-sizing:border-box; max-width:calc(100vw - 16px); max-height:calc(100vh - 16px);
  background:var(--reader-surface); border:1px solid var(--reader-line); border-radius:10px;
  color:var(--reader-ink); font:400 13px/1.4 -apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif;
  box-shadow:var(--reader-popover-shadow); animation:shelf-fade .12s ease-out;
}
@keyframes shelf-fade { from { opacity:0 } }
.shelf-notice { z-index:4900; bottom:24px; left:50%; transform:translateX(-50%); padding:9px 14px; overflow-wrap:anywhere; }
.shelf-notice button { border:0; background:none; color:var(--reader-accent); cursor:pointer; margin-left:8px; font:inherit; }
.nav-head { display:flex; justify-content:space-between; align-items:center; color:var(--text-secondary); font-size:12px; padding:0 3px 5px 9px; }
.folder-nav .nav-head button:not(.folder-toggle) { width:auto; min-width:0; padding:5px; color:var(--reader-accent); }
.folder-input { margin:4px 0; }
.folder-input input { box-sizing:border-box; padding:6px; width:100%; color:var(--reader-ink); background:var(--reader-surface); border:1px solid var(--reader-accent); border-radius:6px; outline:none; font-size:13px; }
.library-results.file-drop-target-active, .folder-nav button.file-drop-target-active {
  outline: 1px dashed var(--reader-accent);
  outline-offset: -2px;
  background: color-mix(in srgb, var(--reader-accent) 7%, transparent);
  border-radius: 8px;
}
.folder-nav button.drop-target { background:var(--reader-tint); outline:1px solid var(--reader-accent); }
.folder-nav button > * { pointer-events:none; }

/* --- 书架样式 --- */
.library-view { 
  height: 100%; 
  min-height: 0;
  overflow-y: auto; 
  padding: 16px 22px 28px;
  background: var(--reader-surface);
  box-sizing: border-box;
}

.source-error { color: var(--text-primary); border-inline-start: 3px solid var(--warning); padding: 10px 14px; font-size: 13px; line-height: 1.6; overflow-wrap: anywhere; }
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
  color: var(--warning);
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

.folder-location {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 8px;
}

.folder-path {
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
  color: var(--on-accent);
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

.connection-status {
  position: relative;
  flex: 0 0 18px;
  height: 24px;
  display: inline-flex;
  align-items: center;
  cursor: help;
}
.connection-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: var(--text-secondary);
}
.connection-dot.connected { background: var(--success); }
.connection-dot.warning { background: var(--warning); }
.connection-tooltip {
  position: fixed;
  z-index: 20;
  width: max-content;
  box-sizing: border-box;
  padding: 8px 10px;
  border: 1px solid var(--reader-line);
  border-radius: 8px;
  background: var(--reader-surface);
  box-shadow: var(--reader-popover-shadow);
  color: var(--text-primary);
  font-size: 12px;
  line-height: 1.5;
  overflow-wrap: anywhere;
  visibility: hidden;
  opacity: 0;
  pointer-events: none;
}
.connection-status:hover .connection-tooltip,
.connection-status:focus .connection-tooltip {
  visibility: visible;
  opacity: 1;
}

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
  background: var(--surface);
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

<style>
.shelf-ghost{position:fixed;top:0;left:0;pointer-events:none;z-index:10000;width:52px;height:68px;background:var(--surface);color:var(--text-primary);display:grid;place-items:center;font-size:12px;border-radius:4px;box-shadow:0 3px 12px #0003}
.shelf-ghost canvas{width:100%;height:100%;object-fit:cover;border-radius:inherit}
.shelf-ghost[data-count]{box-shadow:3px 3px var(--surface),4px 4px #0003,7px 7px var(--surface),8px 8px 14px #0003}
.shelf-ghost[data-count]::after,.shelf-ghost.copy::before{position:absolute;top:-7px;right:-7px;content:attr(data-count);padding:3px 6px;border-radius:12px;background:var(--accent-color);color:var(--on-accent)}
.shelf-ghost.copy::before{content:'+';left:-7px;right:auto;background:var(--success)}
</style>
