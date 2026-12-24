import { readPagePart, PAGE_READ_LIMIT } from './pdfPageReading.js';

export function batchPages({ pages, startPage, endPage }, count) {
  if (pages === undefined) {
    if (!Number.isInteger(startPage) || !Number.isInteger(endPage) ||
        endPage < startPage || endPage - startPage >= 10) throw new Error('请指定连续的 1–10 页');
    pages = Array.from({ length: endPage - startPage + 1 }, (_, i) => startPage + i);
  } else if (startPage !== undefined || endPage !== undefined) {
    throw new Error('页码列表与连续页范围不能同时指定');
  }
  if (!Array.isArray(pages) || !pages.length || pages.length > 10 || new Set(pages).size !== pages.length ||
      !pages.every(page => Number.isInteger(page) && page >= 1 && page <= count)) {
    throw new Error('请指定 1–10 个不重复的有效页码');
  }
  return pages;
}

export async function readPdfBatch(doc, args, pageReading, check) {
  const pages = batchPages(args, doc.numPages);
  const offset = args.offset === undefined ? 0 : args.offset;
  if (!Number.isSafeInteger(offset) || offset < 0 || (args.offset !== undefined && pages.length !== 1)) {
    throw new Error('续读偏移量必须为非负整数且仅支持单页');
  }
  const sources = [];
  let remaining = 30000;
  for (let i = 0; i < pages.length && remaining; i += 3) {
    check();
    const group = await Promise.all(pages.slice(i, i + 3).map(page => pageReading(doc, page)));
    check();
    for (const { reading, toPDF } of group) {
      const source = readPagePart(reading, 'full', offset, Math.min(PAGE_READ_LIMIT, remaining));
      sources.push({ ...source, rects: source.rects.map(toPDF) });
      remaining -= [...source.text].length;
      if (!remaining) break;
    }
  }
  return { sources, unreadPages: pages.slice(sources.length) };
}
