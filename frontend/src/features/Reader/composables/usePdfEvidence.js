import { getPdfOutline } from './pdfOutline.js';
import { readPdfBatch } from './pdfBatchReading.js';
import { ref, watch, getCurrentScope, onScopeDispose } from 'vue';
import { readPdfTextItems } from './readPdfTextItems.js';
import { buildPageReading, readPagePart, selectionPart, partBounds } from './pdfPageReading.js';
import { buildPageStructure, searchStructure } from './pdfPageStructure.js';

const normalRect = ([x1, y1, x2, y2]) => [
  Math.min(x1, x2), Math.min(y1, y2), Math.max(x1, x2), Math.max(y1, y2),
];

// Percent coordinates follow the displayed page, including its rotation and crop.
export function pdfRectToPercent(rect, viewport) {
  const display = normalRect(viewport.convertToViewportRectangle(rect));
  return display.map((value, index) => {
    const extent = index % 2 === 0 ? viewport.width : viewport.height;
    return Math.round(Math.max(0, Math.min(100, value / extent * 100)) * 10000) / 10000;
  });
}

export function percentRectToViewport(rect, viewport) {
  if (!Array.isArray(rect) || rect.length !== 4 ||
      !rect.every(value => Number.isFinite(value) && value >= 0 && value <= 100) ||
      rect[0] > rect[2] || rect[1] > rect[3]) {
    throw new Error('无效的页面百分比坐标');
  }
  return rect.map((value, index) => value / 100 * (index % 2 === 0 ? viewport.width : viewport.height));
}

function enclose(rects) {
  return rects.reduce(([x1, y1, x2, y2], rect) => [
    Math.min(x1, rect[0]), Math.min(y1, rect[1]), Math.max(x2, rect[2]), Math.max(y2, rect[3]),
  ]);
}

export function usePdfEvidence({ pdfDoc, bookPath, pageCanvasRefs, GoToPage, getReadingPosition, restoreReadingPosition }) {
  const highlight = ref(null);
  const origin = ref(null);
  let pendingJump;
  let highlightTimer;
  if (getCurrentScope()) onScopeDispose(resetSourceNavigation);
  const textCache = new Map();
  const structureCache = new Map();
  const readingCache = new Map();
  const documentId = () => pdfDoc.value?.fingerprints?.[0];
  watch(pdfDoc, () => {
    textCache.clear();
    structureCache.clear();
    readingCache.clear();
    resetSourceNavigation();
  }, { flush: 'sync' });

  watch(bookPath, resetSourceNavigation, { flush: 'sync' });

  function clearSourceHighlight() {
    clearTimeout(highlightTimer);
    pendingJump = undefined;
    highlight.value = null;
  }

  function resetSourceNavigation() {
    clearSourceHighlight();
    origin.value = null;
  }

  function returnFromSource() {
    const position = origin.value;
    resetSourceNavigation();
    if (position) restoreReadingPosition(position);
  }

  function activeDocument(documentIdExpected, expectedPath) {
    if (!pdfDoc.value || documentId() !== documentIdExpected || bookPath.value !== expectedPath) {
      throw new Error('PDF 已切换或尚未载入');
    }
    return pdfDoc.value;
  }

  function captureLocation(quote, point) {
    const doc = pdfDoc.value;
    const selection = window.getSelection();
    if (!doc || (!point && !selection?.rangeCount)) return Promise.resolve(null);

    const selectionRects = point
      ? [new DOMRect(point.x, point.y, 0, 0)]
      : [...selection.getRangeAt(0).getClientRects()].filter(rect => rect.width && rect.height);
    const pending = Object.entries(pageCanvasRefs).flatMap(([number, canvas]) => {
      const bounds = canvas.getBoundingClientRect();
      if (!bounds.width || !bounds.height) return [];
      const local = selectionRects.map(rect => [
        Math.max(0, rect.left - bounds.left),
        Math.max(0, rect.top - bounds.top),
        Math.min(bounds.width, rect.right - bounds.left),
        Math.min(bounds.height, rect.bottom - bounds.top),
      ]).filter(([x1, y1, x2, y2]) => point ? x2 >= x1 && y2 >= y1 : x2 > x1 && y2 > y1);
      if (!local.length) return [];
      const page = Number(number);
      return [doc.getPage(page).then(proxy => {
        const viewport = proxy.getViewport({ scale: 1 });
        const convert = (x, y) => viewport.convertToPdfPoint(
          x * viewport.width / bounds.width, y * viewport.height / bounds.height,
        );
        const rects = local.slice(0, 64).map(([x1, y1, x2, y2]) => (
          normalRect([...convert(x1, y1), ...convert(x2, y2)])
        ));
        return { page, rects };
      })];
    });
    return Promise.all(pending).then(async regions => {
      const selected = regions.slice(0, 8);
      for (const region of selected) {
        const { reading, toDisplay } = await pageReading(doc, region.page);
        region.part = selectionPart(reading, region.rects.map(toDisplay));
        region.layout = reading.layout;
        const viewport = (await doc.getPage(region.page)).getViewport({ scale: 1 });
        region.rects = region.rects.map(rect => pdfRectToPercent(rect, viewport));
        region.coordinateSpace = 'percent';
      }
      return selected.length && doc === pdfDoc.value
        ? { documentId: doc.fingerprints[0], regions: selected, quote: [...quote].slice(0, 2000).join('') }
        : null;
    });
  }

  function pageText(doc, page) {
    if (pdfDoc.value !== doc) throw new Error('PDF 已切换');
    if (!textCache.has(page)) {
      if (textCache.size >= 64) textCache.delete(textCache.keys().next().value);
      const pending = doc.getPage(page).then(async proxy => {
        const items = await readPdfTextItems(proxy);
        return items.filter(item => item.str && item.transform).map(item => {
          const [a, b, c, d, x, y] = item.transform;
          const scale = Math.hypot(a, b) || 1;
          const along = [a / scale * item.width, b / scale * item.width];
          const corners = [[x, y], [x + along[0], y + along[1]],
            [x + c, y + d], [x + along[0] + c, y + along[1] + d]];
          return {
            text: item.str + (item.hasEOL ? '\n' : ' '),
            rect: enclose(corners.map(([px, py]) => [px, py, px, py])),
            rotated: Math.abs(b) > Math.abs(a) * 0.1,
          };
        });
      });
      textCache.set(page, pending);
      pending.catch(() => {
        if (textCache.get(page) === pending) textCache.delete(page);
      });
    }
    return textCache.get(page);
  }

  async function pageStructure(doc, page) {
    if (!Number.isInteger(page) || page < 1 || page > doc.numPages) throw new Error('页码超出范围');
    if (!structureCache.has(page)) {
      if (structureCache.size >= 64) structureCache.delete(structureCache.keys().next().value);
      const pending = Promise.all([pageText(doc, page), doc.getPage(page)]).then(([items, proxy]) =>
        buildPageStructure(items, page, doc.fingerprints[0], proxy.view));
      structureCache.set(page, pending);
      pending.catch(() => {
        if (structureCache.get(page) === pending) structureCache.delete(page);
      });
    }
    return structureCache.get(page);
  }

  async function pageReading(doc, page) {
    if (!Number.isInteger(page) || page < 1 || page > doc.numPages) throw new Error('页码超出范围');
    if (!readingCache.has(page)) {
      if (readingCache.size >= 64) readingCache.delete(readingCache.keys().next().value);
      const pending = Promise.all([pageText(doc, page), doc.getPage(page)]).then(([items, proxy]) => {
        const viewport = proxy.getViewport({ scale: 1 });
        const height = viewport.height;
        const toDisplay = rect => {
          const [x1, y1, x2, y2] = viewport.convertToViewportRectangle(rect);
          return normalRect([x1, height - y1, x2, height - y2]);
        };
        const toPDF = rect => normalRect([
          ...viewport.convertToPdfPoint(rect[0], height - rect[1]),
          ...viewport.convertToPdfPoint(rect[2], height - rect[3]),
        ]);
        const reading = buildPageReading(items.map(item => ({ ...item, rect: toDisplay(item.rect) })),
          page, doc.fingerprints[0], [0, 0, viewport.width, height]);
        return { reading, toDisplay, toPDF };
      });
      readingCache.set(page, pending);
      pending.catch(() => { if (readingCache.get(page) === pending) readingCache.delete(page); });
    }
    return readingCache.get(page);
  }

  function inlinePdfContext(anchor, path) {
    const id = documentId();
    const doc = activeDocument(id, path);
    if (anchor.selection?.documentId === id) {
      return { documentId: id, pageCount: doc.numPages, anchor: anchor.selection };
    }
    const x = anchor.x * 100;
    const y = anchor.y * 100;
    return {
      documentId: id,
      pageCount: doc.numPages,
      anchor: {
        documentId: id,
        quote: [...(anchor.quote || '')].slice(0, 2000).join(''),
        regions: [{ page: anchor.pageNum, coordinateSpace: 'percent', rects: [[x, y, x, y]] }],
      },
    };
  }

  async function executeTool(request, path, signal) {
    const result = await executeToolRaw(request, path, signal);
    const doc = activeDocument(request.documentId, path);
    result.sources = await Promise.all((result.sources ?? []).map(async source => {
      if (source.coordinateSpace === 'percent') return source;
      const viewport = (await doc.getPage(source.page)).getViewport({ scale: 1 });
      return { ...source, coordinateSpace: 'percent',
        rects: source.rects?.map(rect => pdfRectToPercent(rect, viewport)) };
    }));
    signal?.throwIfAborted();
    activeDocument(request.documentId, path);
    return result;
  }

  async function executeToolRaw(request, path, signal) {
    const doc = activeDocument(request.documentId, path);
    const args = request.args;
    const validPage = page => Number.isInteger(page) && page >= 1 && page <= doc.numPages;
    const ensureActive = () => {
      signal?.throwIfAborted();
      activeDocument(request.documentId, path);
    };
    ensureActive();

    switch (request.name) {
      case 'get_pdf_outline': return getPdfOutline(doc, args, ensureActive);
      case 'read_pdf_pages': return readPdfBatch(doc, args, pageReading, ensureActive);
      case 'search_pdf': {
        const word = typeof args.query === 'string' && args.query.trim().toLowerCase();
        if (!word || word.length > 200) throw new Error('请输入要查找的词或短语');
        const sources = [];
        const shelf = !!request.deadline;
        const start = shelf ? args.startPage ?? 1 : 1;
        const offset = shelf ? args.offset ?? 0 : 0;
        const limit = shelf && args.hitLimit ? Math.min(6, args.hitLimit) : 6;
        if (!validPage(start) || !Number.isSafeInteger(offset) || offset < 0) throw new Error('无效的搜索位置');
        let hasText = false;
        for (let page = start; page <= doc.numPages && sources.length < limit; page++) {
          if (shelf && Date.now() >= request.deadline) return { sources, nextPage: page, nextOffset: page === start ? offset : 0 };
          ensureActive();
          const structure = await pageStructure(doc, page);
          hasText ||= structure.blocks.length > 0;
          const skip = page === start ? offset : 0;
          const remaining = limit - sources.length;
          const matches = searchStructure(structure, word, skip + remaining + 1, shelf).slice(skip);
          if (!matches.length) continue;
          const { reading, toDisplay } = await pageReading(doc, page);
          sources.push(...matches.slice(0, remaining).map(match => ({
            page, rects: match.rects, text: match.text, sourceType: 'search',
            part: selectionPart(reading, match.rects.map(toDisplay)), layout: reading.layout,
          })));
          if (shelf && matches.length > remaining) return { sources, nextPage: page, nextOffset: skip + remaining };
          if (shelf && sources.length === limit && page < doc.numPages) return { sources, nextPage: page + 1 };
        }
        ensureActive();
        return shelf && !hasText ? { sources, notice: 'NO_TEXT' } : { sources };
      }
      case 'read_pdf_page': // Legacy calls in saved conversations.
      case 'read_pdf_half': {
        if (request.name === 'read_pdf_half' && !['left', 'right', 'top', 'bottom'].includes(args.part)) {
          throw new Error('请选择半页读取范围');
        }
        const { reading, toPDF } = await pageReading(doc, args.page);
        const part = args.part ?? 'full';
        const source = readPagePart(reading, part, args.offset ?? 0);
        ensureActive();
        return { sources: [{ ...source, rects: source.rects.map(toPDF) }] };
      }
      case 'render_pdf_region': {
        if (!validPage(args.page)) throw new Error('页码超出范围');
        if ([args.part, args.rect, args.rectPercent].filter(value => value !== undefined).length > 1) {
          throw new Error('半页、PDF 坐标和百分比区域不能同时使用');
        }
        const proxy = await doc.getPage(args.page);
        const natural = proxy.getViewport({ scale: 1 });
        let source;
        let area;
        if (args.rectPercent !== undefined) {
          area = percentRectToViewport(args.rectPercent, natural);
          if (area[2] <= area[0] || area[3] <= area[1]) throw new Error('截图区域必须大于零');
          source = { page: args.page, rects: [args.rectPercent], coordinateSpace: 'percent' };
        } else if (args.rect !== undefined) {
          if (!Array.isArray(args.rect) || args.rect.length !== 4 || !args.rect.every(Number.isFinite)) {
            throw new Error('请输入有效的 PDF 区域');
          }
          const [left, bottom, right, top] = proxy.view;
          const [x1, y1, x2, y2] = normalRect(args.rect);
          const rect = [Math.max(x1, left), Math.max(y1, bottom), Math.min(x2, right), Math.min(y2, top)];
          if (rect[2] <= rect[0] || rect[3] <= rect[1]) throw new Error('区域超出页面范围');
          area = normalRect(natural.convertToViewportRectangle(rect));
          source = { page: args.page, rects: [rect] };
        } else {
          const { reading, toPDF } = await pageReading(doc, args.page);
          const part = args.part ?? 'full';
          const rect = toPDF(partBounds(reading, part));
          area = normalRect(natural.convertToViewportRectangle(rect));
          source = { page: args.page, rects: [rect], part, layout: reading.layout };
        }
        ensureActive();
        const scale = Math.min(3, 1100 / Math.max(area[2] - area[0], area[3] - area[1]));
        const viewport = proxy.getViewport({ scale });
        const canvas = document.createElement('canvas');
        canvas.width = Math.ceil((area[2] - area[0]) * scale);
        canvas.height = Math.ceil((area[3] - area[1]) * scale);
        const task = proxy.render({
          canvasContext: canvas.getContext('2d'), viewport,
          // Tool rendering must also finish while the desktop window is inactive.
          intent: 'print',
          transform: [1, 0, 0, 1, -area[0] * scale, -area[1] * scale],
        });
        const cancel = () => task.cancel();
        signal?.addEventListener('abort', cancel, { once: true });
        try {
          await task.promise;
          ensureActive();
          return {
            sources: [source],
            image: canvas.toDataURL('image/jpeg', 0.82),
          };
        } finally {
          signal?.removeEventListener('abort', cancel);
        }
      }
      default: throw new Error('未知的 PDF 工具');
    }
  }

  async function showSource(source) {
    const doc = pdfDoc.value;
    if (!doc || source.documentId !== documentId() || source.page < 1 || source.page > doc.numPages) return;
    const position = getReadingPosition();
    if (!position) return;
    clearSourceHighlight();
    const jump = Symbol();
    pendingJump = jump;
    let rects = [];
    if (source.rects?.length) {
      const proxy = await doc.getPage(source.page);
      if (pendingJump !== jump) return;
      const viewport = proxy.getViewport({ scale: 1 });
      const minExtent = source.coordinateSpace === 'percent' ? 0 : 0.004;
      rects = source.rects.map((rect, index) => {
        const [x1, y1, x2, y2] = (source.coordinateSpace === 'percent'
          ? percentRectToViewport(rect, viewport)
          : normalRect(viewport.convertToViewportRectangle(rect)));
        return { key: `pdf-source-${index}`, x: x1 / viewport.width, y: y1 / viewport.height,
          width: Math.max(minExtent, (x2 - x1) / viewport.width),
          height: Math.max(minExtent, (y2 - y1) / viewport.height) };
      });
    }
    origin.value ??= position;
    GoToPage(source.page, rects[0]?.y ?? 0);
    highlight.value = rects.length ? { page: source.page, rects } : null;
    highlightTimer = setTimeout(clearSourceHighlight, 1000);
  }

  return {
    documentId, captureLocation, executeTool, showSource, inlinePdfContext,
    highlight, origin, clearSourceHighlight, returnFromSource,
  };
}
