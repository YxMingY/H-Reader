const citationPattern = /\[\s*\d+(?:\s*[,;–—-]\s*\d+)*\s*\]/g;
const formulaPattern = /[（(]\s*(\d+(?:\.\d+)*)\s*[）)]/g;
const referencesHeading = /^(?:references(?: and notes)?|bibliography|works cited|参考文献)\s*[:：]?$/i;
const mathPattern = /[=≈≠≤≥∑∫√±×÷∂∞]|\s[+−-]\s/u;

function extractLines(items, pageNum, viewport) {
  const lines = [];
  let line;
  for (const [itemIndex, item] of items.entries()) {
    if (!item.str && !item.hasEOL) continue;
    const [x, y] = viewport.convertToViewportPoint(item.transform[4], item.transform[5]);
    const fontHeight = item.height || 10;
    // PDF.js may emit equation numbers and superscripts as separate items.
    if (!line || Math.abs(line.y - y) > Math.max(3, fontHeight * 0.55)) {
      line = { pageNum, x, y, text: '', parts: [], width: viewport.width, height: viewport.height };
      lines.push(line);
    }
    const start = line.text.length;
    line.text += item.str;
    if (item.str) line.parts.push({ itemIndex, start, end: line.text.length, x, width: item.width });
    if (item.hasEOL) line = null;
  }
  return lines;
}

function spansFor(line, start = 0, end = line.text.length) {
  return line.parts.filter(part => part.end > start && part.start < end).map(part => ({
    pageNum: line.pageNum,
    itemIndex: part.itemIndex,
    start: Math.max(start, part.start) - part.start,
    end: Math.min(end, part.end) - part.start,
  }));
}

function sourcePosition(line, index) {
  const part = line.parts.find(part => index >= part.start && index < part.end);
  return part ? part.x + part.width * (index - part.start) / (part.end - part.start) : line.x;
}

async function readTextItems(page) {
  const reader = page.streamTextContent({ disableNormalization: true, includeMarkedContent: true }).getReader();
  const items = [];
  try {
    while (true) {
      const { done, value } = await reader.read();
      if (done) return items;
      for (const item of value.items) {
        if (typeof item.str === 'string') items.push(item);
      }
    }
  } finally {
    reader.releaseLock();
  }
}

async function readPage(pdf, pageNum) {
  const page = await pdf.getPage(pageNum);
  const viewport = page.getViewport({ scale: 1 });
  const [items, annotations] = await Promise.all([
    readTextItems(page),
    page.getAnnotations().catch(() => []),
  ]);
  const links = annotations.filter(item => item.subtype === 'Link' && item.dest && item.rect).map(item => {
    const [x1, y1, x2, y2] = viewport.convertToViewportRectangle(item.rect);
    return {
      dest: item.dest,
      left: Math.min(x1, x2), right: Math.max(x1, x2),
      top: Math.min(y1, y2), bottom: Math.max(y1, y2),
    };
  });
  return { viewport, links, lines: extractLines(items, pageNum, viewport) };
}

function findReferences(lines) {
  let heading = lines.length - 1;
  while (heading >= 0 && !referencesHeading.test(lines[heading].text.trim())) heading--;
  const references = new Map();
  const body = heading >= 0 ? lines.slice(0, heading) : lines;
  const bibliography = heading >= 0 ? lines.slice(heading + 1) : [];
  const entryPattern = bibliography.some(line => /^\s*\[\d+\]\s*\S/.test(line.text))
    ? /^\s*\[(\d+)\]\s*(?=\S)/
    : /^\s*(\d+)[.)]\s+(?=\S)/;
  let entry;
  for (const line of bibliography) {
    const match = line.text.match(entryPattern);
    if (match) {
      const number = match[1];
      entry = { number, kind: 'citation', pageNum: line.pageNum, y: line.y, yRatio: line.y / line.height, lines: [] };
      if (!references.has(number)) references.set(number, []);
      references.get(number).push(entry);
    } else if (/^\s*(?:appendix\b|supplementary material\b)/i.test(line.text)) {
      break;
    }
    if (entry && line.text.trim()) entry.lines.push(line);
  }
  for (const entries of references.values()) {
    for (const target of entries) {
      target.preview = target.lines.map(line => line.text.trim()).join(' ');
      target.spans = target.lines.flatMap(line => spansFor(line));
      delete target.lines;
    }
  }
  return { body, references };
}

function findFormulas(lines) {
  const candidates = new Map();
  for (const [index, line] of lines.entries()) {
    const matches = [...line.text.matchAll(formulaPattern)];
    const match = matches[matches.length - 1];
    if (!match || line.text.slice(match.index + match[0].length).trim()) continue;
    const before = line.text.slice(0, match.index).trim();
    const previous = lines[index - 1];
    const separateNumber = !before && previous?.pageNum === line.pageNum &&
      Math.abs(previous.y - line.y) < 10 && line.x > previous.x;
    const equation = separateNumber ? previous.text.trim() : before;
    const offset = sourcePosition(line, match.index);
    const separated = separateNumber || /\s{2,}$/.test(line.text.slice(0, match.index));
    if (!mathPattern.test(equation) || (!separated && offset < line.width * 0.55)) continue;
    const number = match[1];
    const target = {
      number, kind: 'formula', pageNum: line.pageNum, y: line.y, yRatio: line.y / line.height,
      preview: `公式 (${number}) · 第 ${line.pageNum} 页`,
      spans: spansFor(line, match.index, match.index + match[0].length),
    };
    if (!candidates.has(number)) candidates.set(number, []);
    candidates.get(number).push(target);
  }
  return candidates;
}

function candidateAtDestination(candidates, destination) {
  if (!destination) return candidates.length === 1 ? candidates[0] : null;
  const matches = candidates.filter(candidate => candidate.pageNum === destination.pageNum);
  if (matches.length <= 1) return matches[0] ?? null;
  if (destination.y === null) return null;
  return matches.reduce((best, target) =>
    Math.abs(target.y - destination.y) < Math.abs(best.y - destination.y) ? target : best);
}

async function destinationFor(pdf, pages, link, cache) {
  if (!link) return null;
  const key = JSON.stringify(link.dest);
  if (!cache.has(key)) {
    cache.set(key, (async () => {
      const dest = typeof link.dest === 'string' ? await pdf.getDestination(link.dest) : link.dest;
      if (!dest) return null;
      const pageNum = (typeof dest[0] === 'number' ? dest[0] : await pdf.getPageIndex(dest[0])) + 1;
      const [, mode, x, y] = dest;
      const pdfY = mode?.name === 'XYZ' ? y : mode?.name === 'FitH' || mode?.name === 'FitBH' ? x : null;
      const viewport = pages.get(pageNum)?.viewport;
      return { pageNum, y: viewport && Number.isFinite(pdfY) ? viewport.convertToViewportPoint(0, pdfY)[1] : null };
    })().catch(() => null));
  }
  return cache.get(key);
}

export async function buildPdfLinkIndex(pdf, isCurrent = () => true) {
  const pages = new Map();
  for (let pageNum = 1; pageNum <= pdf.numPages && isCurrent(); pageNum++) {
    try {
      pages.set(pageNum, await readPage(pdf, pageNum));
    } catch (error) {
      if (isCurrent()) console.warn('读取 PDF 链接失败', pageNum, error);
    }
  }
  const linksByPage = new Map();
  const { body, references } = findReferences([...pages.values()].flatMap(page => page.lines));
  const formulas = findFormulas(body);
  const formulaLabels = new Map();
  for (const line of body) {
    for (const match of line.text.matchAll(formulaPattern)) {
      const number = match[1];
      if (!formulaLabels.has(number)) formulaLabels.set(number, []);
      formulaLabels.get(number).push({
        number, kind: 'formula', pageNum: line.pageNum, y: line.y, yRatio: line.y / line.height,
        preview: `公式 (${number}) · 第 ${line.pageNum} 页`,
        spans: spansFor(line, match.index, match.index + match[0].length),
      });
    }
  }
  const cache = new Map();

  async function addLink(line, number, start, end, candidates = [], labels, nativeLink) {
    if ((!candidates.length && !labels?.length) || !isCurrent()) return;
    const spans = spansFor(line, start, end);
    const first = spans[0];
    if (!first) return;
    if (candidates.some(target => target.spans[0]?.pageNum === first.pageNum &&
      target.spans[0]?.itemIndex === first.itemIndex && target.spans[0]?.start === first.start)) return;
    const x = sourcePosition(line, (start + end) / 2);
    const annotation = nativeLink ?? pages.get(line.pageNum)?.links.find(link =>
      (labels || typeof link.dest !== 'string' || !/^cite\.bib\d+$/.test(link.dest) || link.dest === `cite.bib${number}`) &&
      x >= link.left - 2 && x <= link.right + 2 && line.y >= link.top - 3 && line.y <= link.bottom + 3);
    const destination = await destinationFor(pdf, pages, annotation, cache);
    let target = candidateAtDestination(candidates, destination);
    if (!target && labels && destination?.y != null) {
      const nearDestination = labels.filter(label => Math.abs(label.y - destination.y) < 48 &&
        !(label.pageNum === first.pageNum && label.spans[0]?.itemIndex === first.itemIndex
          && label.spans[0]?.start === first.start));
      target = candidateAtDestination(nearDestination, destination);
    }
    if (!target) return;
    const hitRect = destination && target.kind === 'citation' ? {
      x: annotation.left / line.width, y: annotation.top / line.height,
      width: (annotation.right - annotation.left) / line.width,
      height: (annotation.bottom - annotation.top) / line.height,
    } : null;
    if (!linksByPage.has(line.pageNum)) linksByPage.set(line.pageNum, []);
    linksByPage.get(line.pageNum).push({
      id: `${line.pageNum}:${first.itemIndex}:${first.start}`, number, spans, target, hitRect,
    });
  }

  for (const line of body) {
    if (!isCurrent()) break;
    const groups = [...line.text.matchAll(citationPattern)];
    const lineRight = Math.max(...line.parts.map(part => part.x + part.width));
    const annotations = pages.get(line.pageNum).links.filter(link =>
      link.left >= line.x - 2 && link.right <= lineRight + 2 &&
      line.y >= link.top - 3 && line.y <= link.bottom + 3).sort((a, b) => a.left - b.left);
    for (const [groupIndex, group] of groups.entries()) {
      const numbers = [...group[0].matchAll(/\d+/g)];
      for (const [index, number] of numbers.entries()) {
        const previous = numbers[index - 1];
        const start = group.index + (index === 0 ? 0 : number.index);
        const end = group.index + (index === numbers.length - 1 ? group[0].length : number.index + number[0].length);
        if (previous && /^\s*[-–—]\s*$/.test(group[0].slice(previous.index + previous[0].length, number.index))
          && Number(number[0]) - Number(previous[0]) === 2) {
          const middle = String(Number(previous[0]) + 1);
          await addLink(line, middle, group.index + previous.index + previous[0].length,
            group.index + number.index, references.get(middle));
        }
        const namedAnnotations = annotations.filter(link => link.dest === `cite.bib${number[0]}`);
        const matchingAnnotation = namedAnnotations.length === 1 &&
          groups.filter(match => [...match[0].matchAll(/\d+/g)].some(value => value[0] === number[0])).length === 1
          ? namedAnnotations[0] : null;
        const orderedAnnotation = numbers.length === 1 && annotations.length === groups.length &&
          groups.every(match => /^\[\s*\d+\s*\]$/.test(match[0])) ? annotations[groupIndex] : null;
        await addLink(line, number[0], start, end, references.get(number[0]), undefined,
          matchingAnnotation ?? (typeof orderedAnnotation?.dest === 'string' &&
            /^cite\.bib\d+$/.test(orderedAnnotation.dest) && orderedAnnotation.dest !== `cite.bib${number[0]}`
            ? null : orderedAnnotation));
      }
    }
    for (const match of line.text.matchAll(formulaPattern)) {
      await addLink(line, match[1], match.index, match.index + match[0].length, formulas.get(match[1]), formulaLabels.get(match[1]));
    }
  }
  const formulaTargets = new Map([...formulas].filter(([, targets]) => targets.length === 1)
    .map(([number, targets]) => [number, targets[0]]));
  return { linksByPage, formulaTargets };
}
