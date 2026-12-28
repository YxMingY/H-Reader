import assert from 'node:assert/strict';
import test from 'node:test';
import { nextTick } from 'vue';

test('the shared PDF reading mode migrates the legacy preference and persists changes', async t => {
  const original = Object.getOwnPropertyDescriptor(globalThis, 'localStorage');
  const storage = new Map();
  Object.defineProperty(globalThis, 'localStorage', {
    configurable: true,
    value: { getItem: key => storage.get(key) ?? null, setItem: (key, value) => storage.set(key, value) },
  });
  t.after(() => {
    if (original) Object.defineProperty(globalThis, 'localStorage', original);
    else delete globalThis.localStorage;
  });

  const defaults = await import('./usePdfReadingMode.js?default');
  assert.equal(defaults.pdfReadingMode.value, 'allowed');
  assert.equal(defaults.pdfToolLimit.value, 50);
  defaults.pdfToolLimit.value = 200;
  await nextTick();
  assert.equal(defaults.savedPdfToolLimit(), 200);
  storage.set('hreader.pdfToolLimit', '201');
  assert.equal(defaults.savedPdfToolLimit(), 50);
  storage.set('hreader.pdfReadingMode', 'encouraged');
  const migrated = await import('./usePdfReadingMode.js?legacy');
  assert.equal(migrated.pdfReadingMode.value, 'allowed');
  assert.equal(migrated.pdfToolsEnabled.value, true);
  assert.equal(migrated.pdfVisionEnabled.value, false);
  migrated.pdfReadingMode.value = 'images';
  await nextTick();
  assert.equal(migrated.pdfVisionEnabled.value, true);
  assert.equal(storage.get('hreader.pdfReadingMode'), 'images');

  migrated.pdfReadingMode.value = 'disabled';
  await nextTick();
  const reopened = await import('./usePdfReadingMode.js?reopened');
  assert.equal(reopened.pdfReadingMode.value, 'disabled');
  assert.equal(reopened.pdfToolsEnabled.value, false);
  assert.equal(reopened.pdfVisionEnabled.value, false);
});
