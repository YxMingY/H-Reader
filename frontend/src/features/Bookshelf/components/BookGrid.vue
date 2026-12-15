<template>
  <div class="book-grid" :class="{ 'list-view': listView }">
    <div v-for="{ book, folder, filename } in books" :key="book.path" v-progress="book.path" class="book-card"
      role="button" tabindex="0" :aria-label="folder ? folder + '/' + filename : filename"
      :aria-pressed="selected?.has(book.path)"
      @click="selected && $emit('toggle', book)"
      @contextmenu.prevent="openMenu($event, book)"
      @dblclick="!selected && $emit('select', book)"
      @keydown.enter.prevent="$emit(selected ? 'toggle' : 'select', book)"
      @keydown.space.prevent="$emit(selected ? 'toggle' : 'select', book)">
      <input v-if="selected" class="selection" type="checkbox" tabindex="-1" aria-hidden="true" :checked="selected.has(book.path)">
      <BookCover v-if="!listView" :path="book.path" :cache="coverCache" />
      <div class="book-meta">
        <div class="title" :title="filename">{{ listView && !showItemTitle ? filename : book.title }}</div>
        <div v-if="listView && showItemTitle && book.title !== filename" class="book-folder">{{ filename }}</div>
        <div class="book-details">
          <span class="book-folder" :title="folder">{{ folder || '扫描根目录' }}</span>
          <span v-if="pages.get(book.path) != null" class="progress">
            {{ pages.get(book.path) ? '第 ' + pages.get(book.path) + ' 页' : '未读' }}
          </span>
        </div>
      </div>
    </div>
  </div>
  <Teleport to="body">
    <div v-if="menu" class="menu-layer" @click="menu = null" @contextmenu.prevent="menu = null" @keydown.esc="menu = null">
      <button ref="menuButton" type="button" :style="{ left: menu.x + 'px', top: menu.y + 'px' }"
        @click="$emit('export', menu.book)">导出阅读数据</button>
    </div>
  </Teleport>
</template>

<script setup>
import { nextTick, ref } from 'vue';
import { BookService } from '../../../../bindings/hreader/services/book';
import { useShelfProgress } from '../composables/useShelfProgress.js';
import BookCover from './BookCover.vue';

const menu = ref(null);
const menuButton = ref(null);
function openMenu(event, book) {
  menu.value = { book, x: Math.min(event.clientX, window.innerWidth - 170), y: Math.min(event.clientY, window.innerHeight - 52) };
  nextTick(() => menuButton.value?.focus());
}
const props = defineProps({
  active: { type: Boolean, default: true },
  selected: { type: Set, default: null },
  books: { type: Array, required: true },
  coverCache: { type: Map, required: true },
  showItemTitle: { type: Boolean, default: false },
  listView: { type: Boolean, default: false },
});

const { pages, vProgress } = useShelfProgress(props, BookService.ReadingState);

defineEmits(['select', 'toggle', 'export']);
</script>

<style scoped>
.book-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(min(155px, 100%), 1fr));
  gap: 22px 16px;
}

.menu-layer { position: fixed; inset: 0; z-index: 5000; }
.menu-layer button {
  position: absolute; padding: 12px 24px; background: var(--reader-surface); color: var(--reader-ink);
  cursor: pointer; border: 1px solid var(--reader-line); border-radius: 8px; box-shadow: 0 3px 16px #20304720;
}
.menu-layer button:hover { background: var(--reader-tint); }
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
