import test from 'node:test';
import assert from 'node:assert/strict';
import { readCover } from './coverCache.js';

const encoded = '/9j/4AAQ';
const url = `data:image/jpeg;base64,${encoded}`;
const decode = async value => { if (value !== url) throw new Error('decode failed'); };

test('cold start restores the JPEG URL from bare disk base64', async () => {
  assert.equal(await readCover(new Map(), 'a', async () => encoded, decode), url);
});

test('memory hit keeps its URL and skips disk', async () => {
  const cache = new Map([['a', url]]);
  assert.equal(await readCover(cache, 'a', () => assert.fail(), decode), url);
});

test('invalid memory entry falls back to disk before rendering', async () => {
  const cache = new Map([['a', 'broken']]);
  assert.equal(await readCover(cache, 'a', async () => encoded, decode), url);
  assert.equal(cache.has('a'), false);
});

test('invalid disk JPEG triggers a miss without disturbing other books', async () => {
  const cache = new Map([['b', url]]);
  assert.equal(await readCover(cache, 'a', async () => 'invalid', decode), '');
  assert.equal(cache.get('b'), url);
});

test('stale snapshot errors do not request PDF.js fallback', async () => {
  await assert.rejects(readCover(new Map(), 'a', async () => { throw new Error('stale'); }, decode), /stale/);
});
