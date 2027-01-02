import { test } from 'node:test';
import assert from 'node:assert/strict';
import { nextTick } from 'vue';
import { initializePreferences, preferences } from '../preferences.js';

test('paper follows the theme, temporary changes never overwrite saved preferences', async () => {
  Object.defineProperty(globalThis, 'localStorage', { value: {} });
  let store = { 'hreader.pdfAppearance': 'unknown', 'hreader.pdfReadingMode': 'images' };
  await initializePreferences({ Initialize: () => store, Save: values => { store = values; } });
  const { readingTheme } = await import('./useReadingTheme.js');
  const { pdfAppearance, displayedPaper, togglePaper } = await import('./usePdfAppearance.js');
  assert.equal(pdfAppearance.value, 'auto');
  for (const [theme, paper] of Object.entries({
    mist: 'original', sand: 'original', ink: 'dark', celadon: 'jade', wisteria: 'violet',
  })) {
    readingTheme.value = theme;
    await nextTick();
    assert.equal(displayedPaper.value, paper);
    togglePaper();
    assert.equal(displayedPaper.value, paper === 'original' ? 'dark' : 'original');
    togglePaper();
    assert.equal(displayedPaper.value, paper);
  }
  pdfAppearance.value = 'dark';
  await nextTick();
  togglePaper();
  await preferences.whenSaved();
  assert.equal(displayedPaper.value, 'original');
  assert.equal(store['hreader.pdfAppearance'], 'dark');
  assert.equal(store['hreader.pdfReadingMode'], 'images');
  const restarted = await import('./usePdfAppearance.js?restart');
  assert.equal(restarted.displayedPaper.value, 'dark');
  readingTheme.value = 'mist';
  await nextTick();
  assert.equal(displayedPaper.value, 'dark');
});
