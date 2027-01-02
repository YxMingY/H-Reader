<template>
  <div class="book-grid" :class="{ 'list-view': listView }">
    <div v-for="{ book, folder, filename, owner, attachments, author, year, pinned } in books" :key="JSON.stringify([book.path,book.version])" draggable="false" @dragstart.prevent
      @pointerdown="$emit('drag', book, $event)"
      @keydown.f2.prevent="editable && !showItemTitle && startName(book)" v-progress="book.remote ? null : book.path" class="book-card"
       :role="attachments?.length ? 'group' : 'button'" tabindex="0" :aria-label="folder ? folder + '/' + filename : filename"
      :aria-pressed="selected?.has(book.path)"
      @click="selected && $emit('toggle', book)"
      @contextmenu.prevent="openMenu($event, book)"
      @dblclick="!selected && $emit('select', book)"
      @keydown.enter.prevent="$emit(selected ? 'toggle' : 'select', book)"
      @keydown.space.prevent="$emit(selected ? 'toggle' : 'select', book)">
      <input v-if="selected" class="selection" type="checkbox" tabindex="-1" aria-hidden="true" :checked="selected.has(book.path)">
      <BookCover :remote="book.remote" v-if="!listView" :path="book.path" :version="book.version" :cache="coverCache" />
      <div class="book-meta">
        <form v-if="rename?.path === book.path && !rename.child" class="rename" @submit.prevent="submitName"
          @click.stop @dblclick.stop @contextmenu.stop @keydown.stop @keydown.esc.prevent="cancelName">
          <input v-focus-name required v-model.trim="rename.name" :aria-label="showItemTitle ? '文献标题' : '新文件名'" :readonly="rename.busy" @blur="cancelName">
          <small v-if="rename.error" role="alert">{{ rename.error }}</small>
        </form>
        <div v-else class="title" :title="filename">{{ listView && !showItemTitle ? filename : book.title }}</div>
        <div v-if="listView && showItemTitle && book.title !== filename" class="book-folder">{{ filename }}</div>
        <div v-if="book.remote" class="book-folder">☁ {{ book.remote.device }}</div>
        <div v-if="author || year" class="book-folder">{{ [author,year].filter(Boolean).join(' · ') }}</div>
        <button v-if="attachments?.length" class="attachments" :aria-expanded="expanded.has(owner)" @click.stop="toggle(owner)" @dblclick.stop @keydown.stop>
          {{ expanded.has(owner) ? '▾' : '▸' }} {{ attachments.length }} 份 PDF
        </button>
        <div v-if="attachments?.length && expanded.has(owner)" class="children" @click.stop @dblclick.stop @keydown.stop>
          <div v-for="item in attachments" :key="item.key + item.book.version" v-progress="item.book.remote ? null : item.book.path" @pointerdown.stop="$emit('drag',item.book,$event)" @contextmenu.prevent.stop="openMenu($event,item.book,true)">
            <form v-if="rename?.child && rename.path===item.book.path" class="rename" @submit.prevent="submitName" @keydown.esc.prevent="cancelName">
              <input v-focus-name v-model.trim="rename.name" required aria-label="附件标题" :readonly="rename.busy" @blur="cancelName">
            </form>
            <button v-else :title="item.filename" @click="$emit(selected ? 'toggle' : 'select', item.book)">
              {{ selected?.has(item.book.path) ? '✓ ' : '' }}{{ item.attachmentTitle || item.filename }}{{item.book.remote?' · '+item.book.remote.device:''}}
              <small v-if="pages.get(item.book.path) != null">{{ pages.get(item.book.path) ? '第 '+pages.get(item.book.path)+' 页' : '未读' }}</small>
            </button>
            <button :aria-label="(item.key === pinned ? '取消默认 ' : '设为默认 ') + item.filename" :title="item.key === pinned ? '取消默认' : '设为默认 PDF'" @click="$emit('pin',item)">{{ item.key === pinned ? '★' : '☆' }}</button>
          </div>
        </div>
        <div class="book-details">
          <span class="book-folder" :title="folder">{{ folder || '扫描根目录' }}</span>
          <span v-if="pages.get(book.path) != null" class="progress">
            {{ pages.get(book.path) ? '第 ' + pages.get(book.path) + ' 页' : '未读' }}
          </span>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup>
import { ref } from 'vue';
import { BookService } from '../../../../bindings/hreader/services/book';
import { useShelfProgress } from '../composables/useShelfProgress.js';
import BookCover from './BookCover.vue';

const expanded = ref(new Set());
function toggle(path) {
  if (expanded.value.has(path)) expanded.value.delete(path);
  else expanded.value.add(path);
}
function openMenu(event, book, child=false) {
  emit('menu', event, book, (b,save)=>startName(b,save,child), child);
}
const props = defineProps({
  editable: Boolean,
  libraryId: String,
  active: { type: Boolean, default: true },
  selected: { type: Set, default: null },
  books: { type: Array, required: true },
  coverCache: { type: Map, required: true },
  showItemTitle: { type: Boolean, default: false },
  listView: { type: Boolean, default: false },
});

const { pages, vProgress, refreshProgress } = useShelfProgress(props, BookService.ShelfState);
defineExpose({ refreshProgress });

const rename = ref(null);
const vFocusName = { mounted(el) { el.focus(); el.select(); } };
function startName(book,save,child) {
  if (!rename.value?.busy) rename.value = { ...book,save,child, name: book.title, busy: false };
}
function cancelName() {
  if (!rename.value?.busy) rename.value = null;
}
async function submitName() {
  const item = rename.value;
  if (item.busy) return;
  item.busy = true;
  try {
    if (item.save) await item.save(item.name);
    else await BookService.ChangePDF(props.libraryId, item.path, item.version, 'rename', item.name);
    rename.value = null;
    if (!item.save) emit('changed');
  } catch (error) {
    item.error = String(error);
    item.busy = false;
  }
}
const emit = defineEmits(['changed','menu','pin','drag','select', 'toggle', 'export']);
</script>

<style scoped>
.book-card { user-select:none; -webkit-user-select:none }
.book-card :deep(img) { -webkit-user-drag:none }
.rename { display:flex; flex-wrap:wrap; gap:5px; }
.rename input { flex:1 0 100%; min-width:0; width:100%; box-sizing:border-box; }
.rename input { padding:5px; border:1px solid var(--reader-line); border-radius:6px; background:var(--reader-surface); color:var(--reader-ink); }
.rename input:focus { outline:1px solid var(--reader-accent); }
.rename small { color:var(--danger); overflow-wrap:anywhere; }
.book-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(min(155px, 100%), 1fr));
  gap: 22px 16px;
}


.children > div{display:flex;align-items:center;border-top:1px solid var(--reader-line)}
.children button,.attachments{font:inherit;font-size:13px;color:var(--reader-accent);cursor:pointer;background:transparent;border:0;padding:6px 2px;text-align:left;overflow-wrap:anywhere}
.children button:first-child{flex:1}
.selection {
  position: absolute;
  top: 8px;
  left: 8px;
  margin: 0;
  z-index: 1;
  pointer-events: none;
  accent-color: var(--reader-accent);
}

.book-card {
  position: relative;
  min-width: 0;
  cursor: pointer;
  border-radius: 10px;
}
.book-card:focus-visible { outline: 2px solid var(--reader-accent); outline-offset: 3px; }
.book-card[aria-pressed="true"] .book-cover {
  background: var(--reader-tint);
  box-shadow: inset 0 0 0 2px var(--reader-accent);
}
.book-card:hover .title { color: var(--reader-accent); }
.book-meta { margin: 9px 3px 0; }
.title {
  font-family: var(--title-font);
  font-size: 16px;
  font-weight: 600;
  color: var(--text-primary);
  white-space: nowrap;
  text-overflow: ellipsis;
  overflow: hidden;
}
.book-details { display: flex; align-items: baseline; gap: 6px; margin-top: 5px; }
.book-folder, .progress { font-size: 12px; white-space: nowrap; }
.book-folder { color: var(--text-secondary); overflow: hidden; text-overflow: ellipsis; }
.progress { margin-inline-start: auto; color: var(--reader-accent); font-variant-numeric: tabular-nums; }
.list-view { grid-template-columns: minmax(0, 1fr); gap: 0; }
.list-view .book-card {
  padding: 12px 10px;
  border-bottom: 1px solid var(--reader-line);
  border-radius: 5px;
}
.list-view .book-card:hover { background: var(--reader-group); }
.list-view .book-card[aria-pressed] { padding-left: 34px; }
.list-view .selection { top: 50%; transform: translateY(-50%); }
.list-view .book-card[aria-pressed="true"] { background: var(--reader-tint); }
.list-view .book-meta { margin: 0; }
.list-view .title, .list-view .book-folder { white-space: normal; overflow-wrap: anywhere; }
</style>
