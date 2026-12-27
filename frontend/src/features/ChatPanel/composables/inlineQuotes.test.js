import test from 'node:test';
import assert from 'node:assert/strict';
import { captureQuote, inlineThreads, locateQuote } from './inlineQuotes.js';
import { indexTurns } from './useMessageActions.js';

test('duplicate terms are disambiguated by offset and context, never by first match', () => {
  const text = '权重 A；权重 B';
  const anchor = { start: 5, end: 7, prefix: '权重 A；', suffix: ' B' };
  assert.equal(locateQuote(text, '权重', anchor).start, 5);
  assert.equal(locateQuote('注：' + text, '权重', anchor).start, 7);
  assert.equal(locateQuote('权重 A；概率 B', '权重', anchor), null);
  assert.equal(locateQuote(text, '权重'), null);
  assert.deepEqual(locateQuote(text, '权重 B'), { start: 5, end: 9 });
  assert.equal(locateQuote(text, '丢失'), null);
});

test('a selection spans formatted text and ignores copy buttons and hidden math', t => {
  const nodes = ['🔎 ', '复制', '权重', '的', 'x', 'x', '后文'].map((data, i) => ({
    data, length: data.length, parentElement: { closest: () => i === 1 || i === 4 },
  }));
  const previous = globalThis.document;
  t.after(() => { globalThis.document = previous; });
  let i = 0;
  globalThis.document = { createTreeWalker: () => ({ nextNode: () => nodes[i++] }) };
  const range = { startContainer: nodes[2], startOffset: 0, endContainer: nodes[5], endOffset: 1,
    intersectsNode: n => nodes.indexOf(n) >= 2 && nodes.indexOf(n) <= 5 };
  assert.deepEqual(captureQuote({}, range), {
    quote: '权重的x', quoteAnchor: { start: 3, end: 7, prefix: '🔎 ', suffix: '后文' },
  });
});

test('two threads may share a quote; follow-ups reopen at the latest live turn', () => {
  const row = (nodeId, parentId) => ({ role: 'user', nodeId, parentId, kind: parentId ? 'inline' : '', quote: 'x' });
  const source = [row('s'), row('a','s'), row('b','a'), row('c','s')];
  const threads = () => inlineThreads(indexTurns(source)).get('s').map(t => [t.root,t.id]);
  assert.deepEqual(threads(), [['a','b'],['c','c']]);
  source[2].deleted = true;
  assert.deepEqual(threads(), [['a','a'],['c','c']]);
});
