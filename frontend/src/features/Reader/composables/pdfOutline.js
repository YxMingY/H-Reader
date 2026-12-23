// Cache PDF.js data per document, including named destinations resolved on demand.
const outlines = new WeakMap();

async function flatten(doc) {
  const stack = (await doc.getOutline() ?? []).map(item => ({ item, level: 1 })).reverse();
  const rows = [];
  while (stack.length) {
    const { item, level } = stack.pop();
    rows.push({ title: [...String(item.title ?? '')].slice(0, 300).join(''), level, dest: item.dest });
    for (let i = (item.items?.length ?? 0) - 1; i >= 0; i--) {
      stack.push({ item: item.items[i], level: level + 1 });
    }
  }
  return rows;
}

async function resolvePage(doc, dest) {
  try {
    if (typeof dest === 'string') dest = await doc.getDestination(dest);
    if (!Array.isArray(dest) || dest[0] == null) return null;
    const index = Number.isInteger(dest[0]) ? dest[0] : await doc.getPageIndex(dest[0]);
    return Number.isInteger(index) && index >= 0 && index < doc.numPages ? index + 1 : null;
  } catch {
    return null; // A broken bookmark should not hide its siblings.
  }
}

export async function getPdfOutline(doc, { depth = 3, offset = 0, limit = 100 }, check) {
  if (![depth, offset, limit].every(Number.isSafeInteger) || depth < 1 || offset < 0 || limit < 1 || limit > 100) {
    throw new Error('目录层级须为正整数，偏移量须非负，每次可获取 1–100 项');
  }
  if (!outlines.has(doc)) {
    const pending = flatten(doc);
    outlines.set(doc, pending);
    pending.catch(() => outlines.delete(doc));
  }
  const rows = (await outlines.get(doc)).filter(row => row.level <= depth);
  check();
  const entries = [];
  for (const row of rows.slice(offset, offset + limit)) {
    row.page ??= resolvePage(doc, row.dest);
    entries.push({ title: row.title, level: row.level, page: await row.page });
    check();
  }
  return { outline: { total: rows.length, offset, entries } };
}
