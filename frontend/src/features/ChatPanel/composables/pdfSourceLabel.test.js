import test from 'node:test';
import assert from 'node:assert/strict';
import { pdfSourceLabel } from './pdfSourceLabel.js';

test('search labels take precedence over half-page location', () => {
  for (const part of ['full', 'left', 'right', 'top', 'bottom']) {
    assert.equal(pdfSourceLabel({ page: 3, part, sourceType: 'search' }), '第 3 页');
  }
});

test('read labels show every page range and handle older unspecified sources', () => {
  for (const [part, label] of Object.entries({ full: '整页', left: '左半页', right: '右半页', top: '上半页', bottom: '下半页' })) {
    assert.equal(pdfSourceLabel({ page: 4, part }), `第 4 页·${label}`);
  }
  assert.equal(pdfSourceLabel({ page: 4 }), '第 4 页');
});

test('typed citations use icons alone for the type and keep spatial labels', () => {
  for (const sourceType of ['text', 'screenshot', 'selection']) {
    assert.equal(pdfSourceLabel({ page: 3, part: 'full', sourceType }), '第 3 页');
  }
  assert.equal(pdfSourceLabel({ page: 3, sourceType: 'screenshot' }), '第 3 页·区域');
  assert.equal(pdfSourceLabel({ page: 3, sourceType: 'text', part: 'top' }), '第 3 页·上半页');
});
