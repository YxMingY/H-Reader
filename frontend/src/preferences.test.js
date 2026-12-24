import test from 'node:test';
import assert from 'node:assert/strict';
import { initializePreferences, preferences } from './preferences.js';

test('native preferences override legacy values and serialize edits', async t => {
  const original = Object.getOwnPropertyDescriptor(globalThis, 'localStorage');
  Object.defineProperty(globalThis, 'localStorage', { configurable: true, value: {
    'hreader.pdfReadingMode': 'allowed', unrelated: 'ignored', getItem(key) { return this[key]; },
  } });
  t.after(() => {
    if (original) Object.defineProperty(globalThis, 'localStorage', original);
    else delete globalThis.localStorage;
  });
  const saved = [];
  await initializePreferences({
    Initialize(legacy) {
      assert.deepEqual(legacy, { 'hreader.pdfReadingMode': 'allowed' });
      return { 'hreader.pdfReadingMode': 'disabled' };
    },
    async Save(values) { saved.push(values); },
  });
  const key = 'hreader.pdfReadingMode';
  assert.equal(preferences.getItem(key), 'disabled');
  preferences.setItem(key, 'encouraged');
  await preferences.setItem(key, 'allowed');
  assert.deepEqual(saved.map(s => s[key]), ['encouraged', 'allowed']);
});

test('explicit saves publish only on success, delete overrides and serialize with other preferences', async t => {
  const original = Object.getOwnPropertyDescriptor(globalThis, 'localStorage');
  Object.defineProperty(globalThis, 'localStorage', { configurable: true, value: {} });
  t.after(() => {
    if (original) Object.defineProperty(globalThis, 'localStorage', original);
    else delete globalThis.localStorage;
  });
  const sidebar = 'hreader.sidebarSystemPrompt';
  const inline = 'hreader.inlineSystemPrompt';
  let disk = { other: 'initial', [sidebar]: 'existing' };
  let fail = true;
  await initializePreferences({
    Initialize: () => disk,
    async Save(snapshot) {
      if (fail) throw new Error('write failure');
      disk = snapshot;
    },
  });
  const failed = preferences.saveItem(sidebar, 'bad draft');
  assert.equal(preferences.getItem(sidebar), 'existing');
  await assert.rejects(failed, /write failure/);
  assert.equal(preferences.getItem(sidebar), 'existing');
  assert.equal(disk[sidebar], 'existing');
  fail = false;
  const custom = '中文\nExplain $x^2$.';
  const save = preferences.saveItem(sidebar, custom);
  preferences.setItem('other', 'updated');
  await preferences.saveItem(inline, 'inline only');
  await save;
  assert.deepEqual(disk, { other: 'updated', [sidebar]: custom, [inline]: 'inline only' });
  await preferences.saveItem(sidebar, null);
  assert.deepEqual(disk, { other: 'updated', [inline]: 'inline only' });
  await initializePreferences({ Initialize: () => disk, Save() {} });
  assert.equal(preferences.getItem(sidebar), null);
  assert.equal(preferences.getItem(inline), 'inline only');
});
