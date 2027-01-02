import test from 'node:test';
import assert from 'node:assert/strict';
import { markerRows, extractHighlight } from './markerIndex.js';

test('sort by reading position and keep a single result for multiple rectangles', () => {
  const point = { pageNum: 2, x: .4, y: .1 };
  const rows = markerRows(
    [{ ...point, id: '1', text: 'Note' }],
    [{ ...point, id: '1', x: .1, questions: ['First', 'Follow up'], quote: 'Excerpt' }],
    [{ id: 'a', rects: [{ ...point, pageNum: 1 }, point] }], { a: 'Recovered' });
  assert.deepEqual(rows.map(row => row.type), ['highlight', 'ask', 'note']);
  assert.equal(rows[0].title, 'Recovered');
  assert.match(rows[1].search, /first.*\nexcerpt.*follow up/);
  assert.equal(new Set(rows.map(row => row.key)).size, 3);
});

test('recover the selected part of a text run and tolerate an image-only page', () => {
  const viewport = { width: 100, height: 100, convertToViewportPoint: () => [0, 50] };
  const rects = [{ x: .2, y: .4, width: .3, height: .1 }];
  const item = { str: 'abcdef', dir: 'ltr', transform: [], width: 60, height: 10 };
  assert.equal(extractHighlight([item], viewport, rects), 'cde');
  assert.equal(extractHighlight([], viewport, rects), '');
});

test('pins retain message targets, searchable previews and a legacy fallback', () => {
  const point = { pageNum: 2, x: .3, y: .4 };
  const pin = { ...point, id: '1', sessionId: 's', nodeId: 'n', messageIndex: 2, note: 'Saved Answer' };
  const legacy = { ...point, id: '2', pageNum: 3, sessionId: 's', messageIndex: 0 };
  const rows = markerRows([{ ...point, id: '1', y: .8, text: 'Note' }], [], [], {}, [legacy, pin]);
  assert.deepEqual(rows.map(row => row.key), ['pin1', 'note1', 'pin2']);
  assert.equal(rows[0].point, pin);
  assert.match(rows[0].search, /saved answer/);
  assert.equal(rows[2].title, 'AI 对话标记');
  assert.equal(rows[2].point.messageIndex, 0);
});
