export function boundsOf(rects) {
  return rects.reduce((a, b) => [Math.min(a[0], b[0]), Math.min(a[1], b[1]),
    Math.max(a[2], b[2]), Math.max(a[3], b[3])]);
}

export const STRUCTURE_VERSION = 'blocks-v1';
const clean = text => text.replace(/\s+/gu, ' ').trim();
const median = values => [...values].sort((a, b) => a - b)[Math.floor(values.length / 2)] || 1;
const height = item => item.rect[3] - item.rect[1];
const rowCount = items => new Set(items.map(item => Math.round(item.rect[1] / 3))).size;

function hash(text) {
  let value = 2166136261;
  for (const character of text) value = Math.imul(value ^ character.codePointAt(0), 16777619);
  return (value >>> 0).toString(16);
}

// Find gutters before joining items into lines. A few headings or figure labels
// may cross a gutter; keep those separate instead of collapsing both columns.
export function splitTextColumns(items, depth = 0) {
  if (depth >= 3 || items.length < 6) return [{ items }];
  const rect = boundsOf(items.map(item => item.rect));
  const font = median(items.map(height));
  const edges = [...new Set(items.flatMap(item => [item.rect[0], item.rect[2]]))].sort((a, b) => a - b);
  let best;
  for (let index = 1; index < edges.length; index++) {
    const gap = edges[index] - edges[index - 1];
    const x = (edges[index] + edges[index - 1]) / 2;
    if (gap < Math.max(5, font * 0.55) || Math.min(x - rect[0], rect[2] - x) < (rect[2] - rect[0]) * 0.2) continue;
    const left = items.filter(item => item.rect[2] <= x);
    const right = items.filter(item => item.rect[0] >= x);
    const crossing = items.filter(item => item.rect[0] < x && item.rect[2] > x);
    const rows = new Map();
    for (const [side, values] of [['left', left], ['right', right]]) {
      for (const item of values) {
        const y = Math.round(item.rect[1] / (font * 1.5));
        const row = rows.get(y) || { left: 0, right: 0 };
        row[side] += item.rect[2] - item.rect[0];
        rows.set(y, row);
      }
    }
    const supported = [...rows].filter(([, row]) => Math.min(row.left, row.right) > (rect[2] - rect[0]) * 0.15).map(([y]) => y);
    const support = supported.length;
    if (support < 3) continue;
    const low = Math.min(...supported), high = Math.max(...supported);
    const obstacles = rowCount(crossing.filter(item => item.rect[1] / (font * 1.5) >= low && item.rect[1] / (font * 1.5) <= high));
    if (obstacles > Math.max(2, support * 0.3)) continue;
    const score = gap * Math.sqrt(support) / (1 + obstacles);
    if (!best || score > best.score) best = { left, right, crossing, score };
  }
  if (!best) return [{ items }];
  return [
    ...splitTextColumns(best.left, depth + 1),
    ...splitTextColumns(best.right, depth + 1),
    ...(best.crossing.length ? [{ items: best.crossing, uncertain: true }] : []),
  ];
}

function linesFrom(items) {
  const lines = [];
  for (const item of [...items].sort((a, b) => b.rect[1] - a.rect[1] || a.rect[0] - b.rect[0])) {
    const last = lines.at(-1);
    if (last && Math.abs(last.baseline - item.rect[1]) <= Math.max(1.5, Math.max(height(item), height(last)) * 0.65)) {
      last.items.push(item);
      last.rect = boundsOf([last.rect, item.rect]);
    } else lines.push({ baseline: item.rect[1], rect: item.rect, items: [item] });
  }
  return lines.flatMap(line => {
    const segments = [];
    for (const item of line.items.sort((a, b) => a.rect[0] - b.rect[0])) {
      let segment = segments.at(-1);
      if (!segment || item.rect[0] - segment.rect[2] > Math.max(8, height(item) * 1.5)) {
        segment = { ...line, items: [], rect: item.rect };
        segments.push(segment);
      }
      segment.items.push(item);
      segment.rect = boundsOf([segment.rect, item.rect]);
    }
    return segments.flatMap(segment => {
      const text = clean(segment.items.map(item => item.text).join(' '));
      const characters = [...text];
      const fragments = [];
      for (let offset = 0; offset < characters.length; offset += 600) {
        fragments.push({ ...segment, text: characters.slice(offset, offset + 600).join(''), offset,
          font: median(segment.items.map(height)),
          uncertain: segments.length > 1 || segment.items.some(item => item.rotated),
        });
      }
      return fragments;
    });
  });
}

function lineKind(line, font, view) {
  if (line.rect[3] < view[1] + (view[3] - view[1]) * 0.045 || line.rect[1] > view[3] - (view[3] - view[1]) * 0.045) return 'margin';
  if (/^(fig(?:ure)?\.?\s*\d|图\s*\d)/iu.test(line.text)) return 'caption';
  if (line.font < font * 0.82) return 'small_text';
  if (line.font > font * 1.25) return 'heading';
  return 'text';
}

export function buildPageStructure(items, page, documentId, view) {
  const valid = items.filter(item => clean(item.text) && item.rect.every(Number.isFinite));
  const pageBounds = view || (valid.length ? boundsOf(valid.map(item => item.rect)) : [0, 0, 1, 1]);
  const groups = splitTextColumns(valid);
  const font = median(valid.map(height));
  const blocks = [];
  groups.forEach((group, groupIndex) => {
    const lines = linesFrom(group.items);
    const gaps = lines.slice(1).map((line, index) => lines[index].baseline - line.baseline).filter(gap => gap > font * 0.5);
    const spacing = median(gaps);
    let block;
    lines.forEach((line, index) => {
      const previous = lines[index - 1];
      const kind = lineKind(line, font, pageBounds);
      const indent = previous && line.rect[0] - previous.rect[0];
      const separate = !block || line.uncertain || previous?.uncertain || line.offset > 0 || kind !== block.kind || line.baseline + Math.min(spacing * 1.6, font * 3) < previous.baseline ||
        Math.abs(line.font - previous.font) > font * 0.22 ||
        (indent > font * 0.8 && previous.rect[2] - line.rect[2] > font) ||
        block.lines.length >= 6 || [...block.text, ...line.text].length > 600;
      if (separate) {
        block = { page, region: `R${groupIndex + 1}`, kind, lines: [], rects: [], text: '', uncertain: Boolean(group.uncertain), offset: line.offset };
        blocks.push(block);
      }
      // Retain line boundaries, including hyphenation, exactly in the extracted text.
      block.lines.push({ text: line.text, rect: line.rect });
      block.rects.push(line.rect);
      block.text += (block.text ? '\n' : '') + line.text;
      block.uncertain ||= line.uncertain;
    });
  });
  blocks.sort((a, b) => Number(a.region.slice(1)) - Number(b.region.slice(1)) || b.rects[0][3] - a.rects[0][3] || a.offset - b.offset);
  blocks.forEach((block, index) => {
    block.label = `B${index + 1}`;
    block.blockId = `${block.label}_${hash(JSON.stringify([STRUCTURE_VERSION, documentId, page, block.rects, block.text]))}`;
    block.bounds = boundsOf(block.rects);
    block.paragraph = index;
  });
  return { page, version: STRUCTURE_VERSION, bounds: pageBounds, blocks };
}

export function searchStructure(structure, query, limit = 6, allOccurrences = false) {
  const groups = new Map();
  for (const block of structure.blocks) {
    const key = block.uncertain ? block.blockId : `${block.region}/${block.kind}`;
    if (!groups.has(key)) groups.set(key, []);
    groups.get(key).push(block);
  }
  const matches = [];
  const needle = clean(query).toLowerCase();
  for (const blocks of groups.values()) {
    let text = '';
    let previous;
    const spans = blocks.map(block => {
      if (text && (!block.offset || /\s$/u.test(previous.text) || /^\s/u.test(block.text))) text += ' ';
      previous = block;
      const start = text.length;
      text += clean(block.text);
      return { block, start, end: text.length };
    });
    if (!needle) continue;
    const haystack = text.toLowerCase();
    for (let index = haystack.indexOf(needle); index >= 0; index = haystack.indexOf(needle, index + needle.length)) {
      const overlapping = spans.filter(span => span.start < index + needle.length && span.end > index);
      for (const span of overlapping) {
        matches.push({ ...span.block, text: text.slice(Math.max(span.start, index - 100), Math.min(span.end, index + needle.length + 160)) });
        if (matches.length === limit) return matches;
      }
      if (!allOccurrences) break;
    }
  }
  return matches;
}
