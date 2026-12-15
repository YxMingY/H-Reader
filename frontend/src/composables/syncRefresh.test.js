import assert from 'node:assert/strict';
import test from 'node:test';
import { createSyncRefresh } from './syncRefresh.js';

test('a failed commit can be retried and a missed notice is read once on resume', async () => {
  const records = [{ Entity: 'notes', ID: 'book:note' }];
  const calls = [];
  const errors = [];
  let version = 1;
  let versionReads = 0;
  const queue = createSyncRefresh({
    readVersion: async () => { ++versionReads; return version; },
    refresh: async keys => {
      calls.push(keys);
      if (calls.length === 1) throw new Error('read failed');
    },
    onError: error => errors.push(error.message),
  });
  const notice = { DisplayVersion: 1, Records: records };
  await queue.committed(notice);
  assert.deepEqual(errors, ['read failed']);
  await queue.committed(notice);
  await queue.committed(notice);
  assert.deepEqual(calls, [records, records]);
  version = 2;
  await Promise.all([queue.resume(), queue.resume(), queue.resume()]);
  assert.equal(versionReads, 1);
  assert.deepEqual(calls, [records, records, null]);
  await queue.resume();
  assert.deepEqual(calls, [records, records, null]);
});

test('a later notice reconciles a gap without consuming a failed refresh', async () => {
  const calls = [];
  let failed = true;
  const queue = createSyncRefresh({
    readVersion: async () => 2,
    refresh: async keys => {
      calls.push(keys);
      if (failed) { failed = false; throw new Error('read failed'); }
    },
    onError: () => {},
  });
  await queue.committed({ DisplayVersion: 2, Records: [] });
  await queue.resume();
  await queue.committed({ DisplayVersion: 1, Records: [] });
  assert.deepEqual(calls, [null, null]);
});
