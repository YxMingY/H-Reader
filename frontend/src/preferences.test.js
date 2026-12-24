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
