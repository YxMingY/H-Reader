import { computed, ref, watch } from 'vue';
import { HighlightService } from '../../../../bindings/hreader/services/book';

function selectionRects(reader, range) {
  const fragment = range.cloneRange();
  const rects = [];
  for (const layer of reader.querySelectorAll('.pdf-text-layer-host .textLayer')) {
    if (!range.intersectsNode(layer)) continue;
    const page = layer.closest('.pdf-page-container');
    const bounds = page.getBoundingClientRect();
    if (!bounds.width || !bounds.height) continue;

    const walker = document.createTreeWalker(layer, NodeFilter.SHOW_TEXT);
    while (walker.nextNode()) {
      const node = walker.currentNode;
      if (!range.intersectsNode(node)) continue;
      fragment.setStart(node, node === range.startContainer ? range.startOffset : 0);
      fragment.setEnd(node, node === range.endContainer ? range.endOffset : node.length);
      if (!fragment.toString().trim()) continue;

      for (const rect of fragment.getClientRects()) {
        const left = Math.max(rect.left, bounds.left);
        const right = Math.min(rect.right, bounds.right);
        const top = Math.max(rect.top, bounds.top);
        const bottom = Math.min(rect.bottom, bounds.bottom);
        if (right <= left || bottom <= top) continue;
        rects.push({
          pageNum: Number(page.dataset.pageNum),
          x: (left - bounds.left) / bounds.width,
          y: (top - bounds.top) / bounds.height,
          width: (right - left) / bounds.width,
          height: (bottom - top) / bounds.height,
        });
      }
    }
  }
  return rects;
}

export function useHighlights(bookPath, readerContainer, revision = ref(0)) {
  const highlights = ref([]);
  const highlightLoadError = ref('');
  let activeBook;
  let loadVersion = 0;

  function refreshHighlights() {
    const version = ++loadVersion;
    const book = activeBook;
    highlightLoadError.value = '';
    const request = book.path ? HighlightService.GetHighlights(book.path).then(result => {
      if (version === loadVersion && book === activeBook) highlights.value = result;
    }).catch(error => {
      if (version !== loadVersion || book !== activeBook) return;
      highlightLoadError.value = `读取高亮失败：${error?.message || error}`;
      throw error;
    }) : Promise.resolve();
    book.ready = request.catch(() => {});
    return request;
  }

  watch([bookPath, revision], ([path], previous) => {
    activeBook = { path };
    if (path !== previous?.[0]) highlights.value = [];
    void refreshHighlights().catch(() => {});
  }, { immediate: true, flush: 'sync' });

  const highlightsByPage = computed(() => {
    const pages = new Map();
    for (const { id, rects } of highlights.value) {
      for (const [index, rect] of rects.entries()) {
        if (!pages.has(rect.pageNum)) pages.set(rect.pageNum, []);
        pages.get(rect.pageNum).push({ ...rect, id, key: `${id}:${index}` });
      }
    }
    return pages;
  });

  async function addHighlight() {
    const book = activeBook;
    const selection = window.getSelection();
    if (!selection?.rangeCount || selection.isCollapsed || !readerContainer.value) {
      throw new Error('没有可高亮的文本');
    }
    const range = selection.getRangeAt(0);
    const rects = selectionRects(readerContainer.value, range);
    if (!rects.length) throw new Error('没有可高亮的文本');
    await book.ready;
    if (book !== activeBook) return false;
    const saved = await HighlightService.AddHighlight(book.path, rects, range.toString().trim());
    if (book !== activeBook) return false;
    highlights.value = [...highlights.value, saved];
    if (selection.rangeCount && selection.getRangeAt(0) === range) selection.removeAllRanges();
    return true;
  }

  async function removeHighlight(id) {
    const book = activeBook;
    await book.ready;
    if (book !== activeBook) return false;
    await HighlightService.RemoveHighlight(book.path, id);
    if (book !== activeBook) return false;
    highlights.value = highlights.value.filter(item => item.id !== id);
    return true;
  }

  return { highlights, highlightsByPage, highlightLoadError, addHighlight, removeHighlight, refreshHighlights };
}
