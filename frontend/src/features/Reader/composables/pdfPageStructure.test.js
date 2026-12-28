import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { shallowRef, ref } from 'vue';
import { buildPageStructure, searchStructure } from './pdfPageStructure.js';
import { usePdfEvidence, pdfRectToPercent, percentRectToViewport } from './usePdfEvidence.js';
import { buildPageReading, readPagePart, selectionPart } from './pdfPageReading.js';

const line = (text, x, y, width = 200, height = 12) => ({ text, rect: [x, y, x + width, y + height] });
const build = (items, id = 'document') => buildPageStructure(items, 1, id, [0, 0, 612, 792]);
const fixtures = JSON.parse(readFileSync(new URL('./fixtures/pageStructureGeometry.json', import.meta.url)));

for (const fixture of fixtures) {
  test(`real geometry keeps selected column separate: ${fixture.name}`, () => {
    // Coordinates come from real papers. Every text item has been replaced
    // with a synthetic label, so the fixture contains no article passages.
    const structure = buildPageStructure(fixture.items, fixture.page, 'fixture', fixture.bounds);
    const target = fixture.items.find(item => item.text.startsWith(`column${fixture.expectedColumn}_`) &&
      item.rect[0] <= fixture.target[2] && item.rect[2] >= fixture.target[0] &&
      item.rect[1] <= fixture.target[3] && item.rect[3] >= fixture.target[1]);
    assert.ok(target);
    const result = searchStructure(structure, target.text);
    assert.ok(result.length);
    const columns = [...result.map(block => block.text).join(' ').matchAll(/column(\d+)_/gu)].map(match => Number(match[1]));
    assert.ok(columns.length);
    assert.ok(columns.every(column => column === fixture.expectedColumn), JSON.stringify(result));
  });
}

test('four columns and full-width heading retain separate regions and original line breaks', () => {
  const items = [line('Full-width heading', 20, 750, 570)];
  for (let col = 0; col < 4; col++) {
    for (let row = 0; row < 8; row++) items.push(line(`Column ${col} line ${row}`, 20 + col * 145, 700 - row * 18, 125));
  }
  const structure = build(items);
  for (let col = 0; col < 4; col++) {
    const result = searchStructure(structure, `Column ${col} line 2`);
    assert.ok(result.length);
    assert.ok(result.every(block => !block.text.match(new RegExp(`Column [^${col}]`))));
    assert.ok(structure.blocks.some(block => block.text.includes(`Column ${col}`) && block.text.includes('\n')));
  }
});

function readerFor(items, viewportOverride, navigation = {}) {
  const draws = [];
  const proxy = {
    view: [0, 0, 612, 792],
    streamTextContent() {
      let done = false;
      return { getReader: () => ({ async read() {
        if (done) return { done: true };
        done = true;
        return { done: false, value: { items: items.map(item => ({
          str: item.text, transform: [12, 0, 0, 12, item.rect[0], item.rect[1]], width: item.rect[2] - item.rect[0], hasEOL: true,
        })) } };
      }, releaseLock() {} }) };
    },
    getViewport({ scale }) {
      return viewportOverride || { width: 612 * scale, height: 792 * scale, convertToPdfPoint: (x, y) => [x / scale, 792 - y / scale], convertToViewportRectangle: ([x1, y1, x2, y2]) => [x1 * scale, (792 - y1) * scale, x2 * scale, (792 - y2) * scale] };
    },
    render(args) { draws.push(args); return { promise: Promise.resolve(), cancel() {} }; },
  };
  const pdfDoc = shallowRef({ fingerprints: ['document'], numPages: 1, async getPage() { return proxy; } });
  const reader = usePdfEvidence({ pdfDoc, bookPath: ref('/test.pdf'), pageCanvasRefs: {}, ...navigation });
  const run = (name, args, signal) => reader.executeTool({ name, args, documentId: 'document' }, '/test.pdf', signal);
  return { reader, run, pdfDoc, draws };
}

test('search and page reading reject cancelled, invalid and switched requests', async () => {
  const { run, pdfDoc } = readerFor([line('Selected target', 50, 650)]);
  const search = await run('search_pdf', { query: 'target' });
  assert.equal(search.sources[0].part, 'top');
  assert.equal(search.sources[0].sourceType, 'search');
  for (const name of ['get_pdf_structure', 'read_pdf_blocks', 'read_pdf_context']) {
    await assert.rejects(run(name, { page: 1 }), /未知/);
  }
  await assert.rejects(run('read_pdf_page', { page: 2 }), /页码/);
  await assert.rejects(run('search_pdf', { query: '' }), /查找/);
  await assert.rejects(run('read_pdf_page', { page: 1 }, AbortSignal.abort()), /abort/i);
  pdfDoc.value = null;
  await assert.rejects(run('search_pdf', { query: 'target' }), /切换/);
});

test('blank page reading returns an empty source with its page range', async () => {
  const { run } = readerFor([]);
  const result = await run('read_pdf_page', { page: 1 });
  assert.equal(result.sources[0].text, '');
  assert.equal(result.sources[0].part, 'full');
  assert.equal(result.sources[0].page, 1);
  const initial = await run('read_pdf_page', { page: 1, part: 'full' });
  assert.equal(initial.sources[0].text, '');
});

test('whole page, half-page and PDF-coordinate screenshots render the requested regions', async () => {
  const { run, draws } = readerFor([line('Target', 50, 650)]);
  const labels = [];
  const previous = globalThis.document;
  globalThis.document = { createElement() {
    const context = { strokeRect() {}, fillRect() {}, measureText() { return { width: 15 }; }, fillText(text) { labels.push(text); } };
    return { getContext() { return context; }, toDataURL() { return 'data:image/jpeg;base64,test'; } };
  } };
  try {
    const whole = await run('render_pdf_region', { page: 1 });
    const crop = await run('render_pdf_region', { page: 1, part: 'top' });
    const raw = await run('render_pdf_region', { page: 1, rect: [153, 396, 306, 594] });
    assert.ok(whole.image && crop.image && raw.image);
    assert.deepEqual(raw.sources[0], { page: 1, coordinateSpace: 'percent', rects: [[25, 25, 50, 50]] });
    assert.equal(crop.sources[0].part, 'top');
    assert.equal(crop.structures, undefined);
    assert.deepEqual(labels, []);
    assert.equal(draws.length, 3);
    assert.equal(draws[0].intent, 'print');
    assert.notDeepEqual(whole.sources[0].rects, crop.sources[0].rects);
    await assert.rejects(run('render_pdf_region', { page: 1, part: 'invalid' }), /读取范围/);
  } finally { globalThis.document = previous; }
});

test('percentage screenshots crop the displayed page and preserve the exact citation rectangle', async () => {
  const positions = [];
  const { reader, run, draws } = readerFor([], {
    width: 792,
    height: 612,
  }, {
    getReadingPosition: () => ({ page: 1 }),
    GoToPage: (...position) => positions.push(position),
  });
  const previous = globalThis.document;
  globalThis.document = { createElement: () => ({
    getContext() { return { canvas: this }; },
    toDataURL() { return 'data:image/jpeg;base64,test'; },
  }) };
  try {
    const rectPercent = [25, 25, 50, 50];
    const { image, sources: [source] } = await run('render_pdf_region', { page: 1, rectPercent });
    assert.ok(image);
    assert.deepEqual(source, { page: 1, coordinateSpace: 'percent', rects: [rectPercent] });
    const { canvasContext, transform } = draws.at(-1);
    assert.deepEqual(transform, [1, 0, 0, 1, -594, -459]);
    assert.equal(canvasContext.canvas.width, 594);
    assert.equal(canvasContext.canvas.height, 459);
    await reader.showSource({ ...source, documentId: 'document' });
    assert.deepEqual(positions.at(-1), [1, 0.25]);
    assert.deepEqual(reader.highlight.value.rects[0], {
      key: 'pdf-source-0', x: 0.25, y: 0.25, width: 0.25, height: 0.25,
    });
    await assert.rejects(run('render_pdf_region', { page: 1, rectPercent: [0, 0, 101, 50] }), /百分比/);
    await assert.rejects(run('render_pdf_region', { page: 1, rectPercent: [0, 0, 0, 50] }), /大于零/);
    await assert.rejects(run('render_pdf_region', { page: 1, rectPercent, part: 'left' }), /同时使用/);
  } finally {
    reader.clearSourceHighlight();
    globalThis.document = previous;
  }
});

test('superscripts stay with their text line and search crosses fragment boundaries', () => {
 const structure = build([line('x', 50, 700, 8), line('2', 59, 704, 4, 6), line(' plus y', 65, 700, 40)]);
 assert.equal(structure.blocks.length, 1);
 assert.equal(structure.blocks[0].text, 'x 2 plus y');
 const long = build([line('a'.repeat(595)+'hello world'+'b'.repeat(50),50,700)]);
 assert.equal(searchStructure(long,'hello world').length, 2);
});

test('page reading detects columns and selects left/right without mixing text', () => {
  const items = [];
  for (let row = 0; row < 9; row++) {
    items.push(line(`LEFT ${row}`, 30, 720 - row * 22, 240));
    items.push(line(`RIGHT ${row}`, 330, 720 - row * 22, 240));
  }
  const reading = buildPageReading(items, 1, 'test', [0, 0, 612, 792]);
  assert.equal(reading.layout, 'left-right');
  assert.equal(selectionPart(reading, [[50, 710, 200, 735]]), 'left');
  assert.equal(selectionPart(reading, [[350, 710, 450, 735]]), 'right');
  assert.equal(selectionPart(reading, [[200, 710, 400, 735]]), 'full');
  assert.doesNotMatch(readPagePart(reading, 'left').text, /RIGHT/);
  assert.doesNotMatch(readPagePart(reading, 'right').text, /LEFT/);
  assert.equal(readPagePart(reading).text.match(/LEFT|RIGHT/g).length, 18);
});

test('single column uses top/bottom and the midpoint retains whole lines exactly once', () => {
  const reading = buildPageReading([line('TOP', 40, 700), line('MID', 40, 392), line('BOTTOM', 40, 100)], 1, 'test', [0, 0, 612, 792]);
  assert.equal(reading.layout, 'top-bottom');
  assert.equal(selectionPart(reading, [[40, 700, 100, 712]]), 'top');
  assert.equal(selectionPart(reading, [[40, 100, 100, 112]]), 'bottom');
  assert.equal(selectionPart(reading, [[40, 390, 100, 402]]), 'full');
  assert.equal(readPagePart(reading, 'top').text, 'TOP\nMID');
  assert.equal(readPagePart(reading, 'bottom').text, 'BOTTOM');
});

test('four-column bilingual geometry keeps the two displayed halves separate', () => {
  const fixture = fixtures.find(fixture => fixture.name.includes('Bilingual'));
  const reading = buildPageReading(fixture.items, fixture.page, 'test', fixture.bounds);
  assert.equal(reading.layout, 'left-right');
  const left = readPagePart(reading, 'left', 0, 100000).text;
  const right = readPagePart(reading, 'right', 0, 100000).text;
  const leftColumns = new Set([...left.matchAll(/column(\d+)_/g)].map(match => match[1]));
  const rightColumns = new Set([...right.matchAll(/column(\d+)_/g)].map(match => match[1]));
  assert.ok(leftColumns.size && rightColumns.size);
  assert.ok([...leftColumns].every(column => !rightColumns.has(column)));
});

test('page title precedes columns and selecting a spanning title reads the whole page', () => {
  const items = [line('TITLE', 20, 750, 570)];
  for (let row = 0; row < 8; row++) {
    items.push(line(`LEFT ${row}`, 30, 700 - row * 22, 240));
    items.push(line(`RIGHT ${row}`, 330, 700 - row * 22, 240));
  }
  const reading = buildPageReading(items, 1, 'test', [0, 0, 612, 792]);
  assert.ok(readPagePart(reading).text.startsWith('TITLE\nLEFT'));
  assert.equal(selectionPart(reading, [[30, 750, 80, 760]]), 'full');
});

test('dense page continuation returns every Unicode character without block metadata', () => {
  const original = '测😀试'.repeat(4200);
  const reading = buildPageReading([line(original, 40, 700)], 1, 'test', [0, 0, 612, 792]);
  const first = readPagePart(reading);
  assert.equal([...first.text].length, 6000);
  assert.equal(first.nextOffset, 6000);
  let recovered = first.text;
  let next = first;
  while (next.nextOffset !== undefined) {
    next = readPagePart(reading, 'full', next.nextOffset);
    recovered += next.text;
  }
  assert.equal(recovered, original);
  assert.equal(next.truncated, false);
  assert.equal(first.blockId, undefined);
  assert.throws(() => readPagePart(reading, 'full', -1), /续读/);
});

test('page and half reading return percentage positions', async () => {
  const items = [];
  for (let row = 0; row < 8; row++) {
    items.push(line(`LEFT ${row}`, 30, 700 - row * 22, 240));
    items.push(line(`RIGHT ${row}`, 330, 700 - row * 22, 240));
  }
  const { run } = readerFor(items);
  const initial = await run('read_pdf_half', { page: 1, part: 'left' });
  assert.equal(initial.sources[0].part, 'left');
  assert.equal(initial.structures, undefined);
  const result = await run('read_pdf_half', { page: 1, part: 'left' });
  assert.deepEqual(result.sources[0], initial.sources[0]);
  assert.equal(result.sources[0].rects[0][0], 0);
  const search = await run('search_pdf', { query: 'RIGHT 3' });
  assert.equal(search.sources[0].part, 'right');
  assert.equal(search.sources[0].blockId, undefined);
  await assert.rejects(run('read_pdf_page', { page: 2 }), /页码/);
  await assert.rejects(run('read_pdf_page', { page: 1, part: 'invalid' }), /读取范围/);
});

test('rotated PDF half reading uses displayed percentage coordinates', async () => {
  const viewport = { width: 792, height: 612,
    convertToViewportRectangle: ([x1, y1, x2, y2]) => [y1, x1, y2, x2],
    convertToPdfPoint: (x, y) => [y, x],
  };
  const { run } = readerFor([line('ROTATED TOP', 40, 200, 100)], viewport);
  const initial = await run('read_pdf_page', { page: 1, part: 'top' });
  assert.equal(initial.sources[0].part, 'top');
  assert.deepEqual(initial.sources[0].rects[0], [0, 0, 100, 50]);
  assert.equal(initial.sources[0].coordinateSpace, 'percent');
});

test('source highlight expires after one second while return position survives', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  let returned;
  const position = { page: 7, offset: 0.4 };
  const { reader, pdfDoc } = readerFor([line('Target', 50, 650)], undefined, {
    GoToPage() {}, getReadingPosition: () => position, restoreReadingPosition: value => { returned = value; },
  });
  const source = { documentId: 'document', page: 1, rects: [[50, 650, 250, 662]] };
  await reader.showSource(source);
  assert.ok(reader.highlight.value);
  t.mock.timers.tick(500);
  await reader.showSource(source);
  t.mock.timers.tick(999);
  assert.ok(reader.highlight.value);
  t.mock.timers.tick(1);
  assert.equal(reader.highlight.value, null);
  assert.deepEqual(reader.origin.value, position);
  reader.returnFromSource();
  assert.deepEqual(returned, position);
  assert.equal(reader.origin.value, null);
  await reader.showSource(source);
  pdfDoc.value = null;
  assert.equal(reader.highlight.value, null);
  assert.equal(reader.origin.value, null);
  t.mock.timers.tick(1000);
});

test('captured selection contains geometry and layout without page text', async () => {
  const previous = globalThis.window;
  globalThis.window = { getSelection: () => ({ rangeCount: 1,
    getRangeAt: () => ({ getClientRects: () => [{ left: 40, right: 140, top: 80, bottom: 92, width: 100, height: 12 }] }),
  }) };
  try {
    const { pdfDoc } = readerFor([line('PAGE TEXT MUST STAY LOCAL', 40, 700)]);
    const reader = usePdfEvidence({ pdfDoc, bookPath: ref('/test.pdf'), pageCanvasRefs: {
      1: { getBoundingClientRect: () => ({ left: 0, top: 0, width: 612, height: 792 }) },
    } });
    const anchor = await reader.captureLocation('selected words');
    assert.equal(anchor.quote, 'selected words');
    assert.equal(anchor.regions[0].part, 'top');
    assert.equal(anchor.regions[0].layout, 'top-bottom');
    assert.equal(anchor.regions[0].coordinateSpace, 'percent');
    assert.deepEqual(anchor.regions[0].rects, [[6.5359, 10.101, 22.8758, 11.6162]]);
    assert.doesNotMatch(JSON.stringify(anchor), /PAGE TEXT MUST STAY LOCAL/);
  } finally { globalThis.window = previous; }
});


test('percentage rectangles round-trip across page sizes, rotations and crop origins', () => {
  const viewports = [
    { width: 612, height: 792, convertToViewportRectangle: ([a,b,c,d]) => [a,792-b,c,792-d] },
    { width: 200, height: 400, convertToViewportRectangle: ([a,b,c,d]) => [a-50,450-b,c-50,450-d] },
    { width: 792, height: 612, convertToViewportRectangle: ([a,b,c,d]) => [b,a,d,c] },
  ];
  const rectangles = [[61.2, 554.4, 275.4, 633.6], [70, 330, 140, 370], [122.4, 79.2, 183.6, 356.4]];
  viewports.forEach((viewport, index) => {
    const percent = pdfRectToPercent(rectangles[index], viewport);
    assert.deepEqual(percent, [10,20,45,30]);
    const display = percentRectToViewport(JSON.parse(JSON.stringify(percent)), viewport);
    const original = viewport.convertToViewportRectangle(rectangles[index]);
    const expected = [Math.min(original[0], original[2]), Math.min(original[1], original[3]), Math.max(original[0], original[2]), Math.max(original[1], original[3])];
    display.forEach((value, i) => assert.ok(Math.abs(value - expected[i]) < 0.001));
  });
  for (const rect of [[-1,0,10,10], [0,0,101,10], [50,0,10,10], [0,0,NaN,10], [0,0,10]]) {
    assert.throws(() => percentRectToViewport(rect, viewports[0]), /百分比/);
  }
});

test('percentage source highlights the same displayed area after saving', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  let jump;
  const { reader } = readerFor([], undefined, {
    GoToPage: (page, y) => { jump = { page, y }; }, getReadingPosition: () => ({ page: 1, offset: 0 }),
  });
  const source = JSON.parse(JSON.stringify({documentId:'document', page:1, coordinateSpace:'percent', rects:[[10,20,45,30]]}));
  await reader.showSource(source);
  assert.deepEqual(jump, {page:1, y:0.2});
  const rect = reader.highlight.value.rects[0];
  assert.equal(rect.x, 0.1);
  assert.equal(rect.y, 0.2);
  assert.ok(Math.abs(rect.width - 0.35) < 0.000001);
  assert.ok(Math.abs(rect.height - 0.1) < 0.000001);
  t.mock.timers.tick(1000);
  assert.equal(reader.highlight.value, null);
});

test('cross-page selections use each displayed page size and rotation at any zoom', async () => {
  const previous = globalThis.window;
  globalThis.window = { getSelection: () => ({ rangeCount: 1,
    getRangeAt: () => ({ getClientRects: () => [
      { left: 61.2, right: 275.4, top: 158.4, bottom: 237.6, width: 214.2, height: 79.2 },
      { left: 739.6, right: 878.2, top: 61.2, bottom: 91.8, width: 138.6, height: 30.6 },
    ] }),
  }) };
  try {
    const first = readerFor([line('first page text', 40, 600)]);
    const second = readerFor([line('second page text', 40, 200)], {
      width: 792, height: 612,
      convertToViewportRectangle: ([a,b,c,d]) => [b,a,d,c],
      convertToPdfPoint: (x,y) => [y,x],
    });
    const pdfDoc = shallowRef({ fingerprints: ['document'], numPages: 2,
      getPage: number => (number === 1 ? first : second).pdfDoc.value.getPage(1),
    });
    const reader = usePdfEvidence({ pdfDoc, bookPath: ref('/test.pdf'), pageCanvasRefs: {
      1: { getBoundingClientRect: () => ({left:0,top:0,width:612,height:792}) },
      2: { getBoundingClientRect: () => ({left:700,top:0,width:396,height:306}) },
    } });
    const anchor = await reader.captureLocation('cross-page quote');
    assert.equal(anchor.regions.length, 2);
    const saved = JSON.parse(JSON.stringify({ pageNum: 1, x: 0.1, y: 0.2, selection: anchor }));
    assert.deepEqual(reader.inlinePdfContext(saved, '/test.pdf'), {
      documentId: 'document', pageCount: 2, anchor,
    });
    for (const [index, region] of anchor.regions.entries()) {
      assert.equal(region.page, index + 1);
      assert.equal(region.coordinateSpace, 'percent');
      assert.deepEqual(region.rects, [[10,20,45,30]]);
      assert.equal(region.part, 'top');
    }
  } finally { globalThis.window = previous; }
});

test('outline resolves named, numeric and broken bookmarks with depth, pagination and caching', async () => {
  const { pdfDoc, run } = readerFor([]);
  let calls = 0;
  Object.assign(pdfDoc.value, {
    numPages: 12,
    getOutline() {
      calls++;
      return [{ title: 'A', dest: 'chapter', items: [{ title: 'B', dest: [4] }] },
        { title: 'C', dest: 'broken' }];
    },
    getDestination: name => name === 'chapter' ? [{ num: 1 }] : null,
    getPageIndex: () => 1,
  });
  const get = async args => (await run('get_pdf_outline', args)).outline;
  assert.deepEqual(await get({ depth: 1, limit: 1 }), {
    offset: 0, total: 2, entries: [{ title: 'A', level: 1, page: 2 }],
  });
  assert.deepEqual((await get({ offset: 1 })).entries.map(item => item.page), [5, null]);
  assert.equal(calls, 1);
  await assert.rejects(get({ limit: 101 }));
  pdfDoc.value = { ...pdfDoc.value, getOutline: () => null };
  assert.equal((await get({})).total, 0);
});

test('batch reads preserve order, bound output, mark empty pages and reject invalid requests', async () => {
  const { pdfDoc, run } = readerFor([line('字'.repeat(6010), 20, 650)]);
  pdfDoc.value.numPages = 15;
  const read = args => run('read_pdf_pages', args);
  const resumed = await read({ pages: [1], offset: 6000 });
  assert.equal(resumed.sources[0].text, '字'.repeat(10));
  await assert.rejects(read({ pages: [1, 2], offset: 1 }), /单页/);
  await assert.rejects(read({ pages: [1], offset: -1 }), /偏移/);
  await assert.rejects(run('read_pdf_half', { page: 1, part: 'full' }), /半页/);
  const batch = await read({ startPage: 2, endPage: 8 });
  assert.deepEqual(batch.sources.map(s => s.page), [2,3,4,5,6]);
  assert.deepEqual(batch.unreadPages, [7,8]);
  assert.ok(batch.sources.every(s => s.nextOffset === 6000 && s.coordinateSpace === 'percent'));
  assert.deepEqual((await read({ pages: [8,2] })).sources.map(s => s.page), [8,2]);
  for (const args of [{}, { pages: [0] }, { pages: [1,1] }, { pages: [16] },
    { startPage: 1, endPage: 11 }, { pages: [1], startPage: 2 }]) await assert.rejects(read(args));
  await assert.rejects(run('read_pdf_pages', { pages: [1] }, AbortSignal.abort()), /abort/i);
  const empty = await readerFor([]).run('read_pdf_pages', { pages: [1] });
  assert.equal(empty.sources[0].text, '');
});

test('shelf search resumes inside one page and reports unread pages on timeout', async () => {
  const { reader } = readerFor([line('test '.repeat(7), 50, 650)]);
  const search = (offset, deadline = Date.now() + 5000) => reader.executeTool({
    name: 'search_pdf', args: { query: 'test', offset }, deadline, documentId: 'document',
  }, '/test.pdf');
  const first = await search(0);
  assert.equal(first.sources.length, 6);
  assert.equal(first.nextPage, 1);
  assert.equal(first.nextOffset, 6);
  assert.equal((await search(first.nextOffset)).sources.length, 1);
  assert.equal((await search(3, 1)).nextOffset, 3);
});
