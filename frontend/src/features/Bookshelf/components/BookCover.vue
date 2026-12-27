<template>
  <div ref="cover" class="book-cover">
    <img v-if="thumbnail" :src="thumbnail" alt="" @error="thumbnail = ''">
    <span v-else aria-hidden="true">PDF</span>
  </div>
</template>

<script>
import { readCover } from './coverCache.js';
import * as pdfjs from 'pdfjs-dist';
import { RemoteCover } from "../../../../bindings/hreader/internal/app/networkservice.js";
import { BookService } from '../../../../bindings/hreader/services/book';

// Limit concurrent full-file reads and keep only a bounded set of previews.
const queues = [Promise.resolve(), Promise.resolve()];
let nextQueue = 0;
const maxPreviews = 200;
</script>

<script setup>
import { onBeforeUnmount, onMounted, ref } from 'vue';

const props = defineProps({
  remote: Object,
  version: String,
  path: { type: String, required: true },
  cache: { type: Map, required: true },
});

const cover = ref(null);
const thumbnail = ref('');
let observer;
let mounted = true;

onMounted(() => {
  observer = new IntersectionObserver(entries => {
    if (!entries.some(entry => entry.isIntersecting)) return;
    observer.disconnect();
    void load();
  }, { rootMargin: '160px' });
  observer.observe(cover.value);
});

async function load() {
  const { path, version, cache } = props;
  const key = JSON.stringify([path, version]);
  let hit;
  try {
    hit = await readCover(cache, key, () => props.remote ? RemoteCover(props.remote.peer,props.remote.library,props.remote.id) : BookService.ShelfCover(path, version));
  } catch {
    // A stale file snapshot must not trigger a full PDF read.
    return;
  }
  if (!mounted) return;
  function show(image) {
    if (cache.size >= maxPreviews) cache.delete(cache.keys().next().value);
    cache.set(key, image);
    if (mounted) thumbnail.value = image;
  }
  if (hit) return show(hit);
  if (props.remote) return;
  const slot = nextQueue++ % queues.length;
  queues[slot] = queues[slot].then(async () => {
      if (!mounted) return;
      let task;
      try {
        const encoded = await BookService.LoadPDF(path);
        if (!mounted) return;
        const data = Uint8Array.from(atob(encoded), character => character.charCodeAt(0));
        task = pdfjs.getDocument({ data, isEvalSupported: false });
        const document = await task.promise;
        if (!mounted) return;
        const page = await document.getPage(1);
        const original = page.getViewport({ scale: 1 });
        const viewport = page.getViewport({ scale: Math.min(260 / original.width, 280 / original.height) });
        const canvas = window.document.createElement('canvas');
        canvas.width = Math.min(260, Math.ceil(viewport.width));
        canvas.height = Math.min(280, Math.ceil(viewport.height));
        await page.render({ canvas, viewport }).promise;
        const image = canvas.toDataURL('image/jpeg', 0.82);
        show(image);
        await BookService.StoreCover(path, version, image.split(',')[1]);
      } catch {
        // The file card remains usable when the first page cannot be rendered.
      } finally {
        await task?.destroy().catch(() => {});
      }
  });
}

onBeforeUnmount(() => {
  mounted = false;
  observer?.disconnect();
});
</script>

<style scoped>
.book-cover {
  width: 100%;
  height: 164px;
  background: var(--reader-group);
  border-radius: 10px;
  display: flex;
  align-items: center;
  justify-content: center;
  overflow: hidden;
  font: 600 16px var(--title-font);
  color: var(--text-secondary);
}
img {
  display: block;
  max-width: 84%;
  max-height: 132px;
  box-shadow: 0 2px 3px rgb(35 49 69 / 7%), 0 6px 14px rgb(38 49 72 / 12%);
}
@media (prefers-reduced-motion: no-preference) {
  img { transition: transform .16s ease; }
  .book-cover:hover img { transform: translateY(-3px); }
}
</style>
