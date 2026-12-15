import test from 'node:test';
import assert from 'node:assert/strict';
import { nextTick } from 'vue';
import { initializePreferences } from '../preferences.js';

test('reading theme defaults to mist and persists separately from PDF reading mode', async () => {
  let stored = { 'hreader.pdfReadingMode': 'allowed' };
  const load = async name => {
    await initializePreferences({
      Initialize: () => ({ ...stored }),
      Save: values => { stored = values; },
    });
    return (await import(`./useReadingTheme.js?${name}`)).readingTheme;
  };

  const theme = await load('initial');
  assert.equal(theme.value, 'mist');
  theme.value = 'sand';
  await nextTick();
  assert.equal((await load('restart')).value, 'sand');
  assert.equal(stored['hreader.pdfReadingMode'], 'allowed');
  theme.value = 'mist';
  await nextTick();
  assert.equal(stored['hreader.readingTheme'], 'mist');
  stored['hreader.readingTheme'] = 'unknown';
  assert.equal((await load('invalid')).value, 'mist');
});
