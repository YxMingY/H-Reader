import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { JSDOM } from 'jsdom';
import { effectScope, nextTick } from 'vue';
import { readingThemes } from '../styles/themes.js';

test('theme changes update the document, isolated previews and Windows caption', async t => {
  const css = [...readingThemes.map(({ id }) => 'themes/' + id), 'tokens', 'paper']
    .map(file => readFileSync(new URL('../styles/' + file + '.css', import.meta.url), 'utf8')).join('\n');
  const { window } = new JSDOM(`<style>${css}</style>
    <div data-reading-theme="mist" data-scheme="light"></div>
    <div data-reading-theme="new-palette" data-scheme="dark"></div>`);
  const scope = effectScope();
  t.after(() => {
    scope.stop();
    window.close();
  });
  const { document } = window;
  const getComputedStyle = window.getComputedStyle.bind(window);
  Object.defineProperty(globalThis, 'localStorage', { value: { getItem: () => null, setItem() {} } });

  const { useThemeSync } = await import('./useThemeSync.js');
  const { readingTheme } = await import('./useReadingTheme.js');
  const { togglePaper } = await import('./usePdfAppearance.js');
  const events = [];
  let windows = true;
  scope.run(() => useThemeSync({
    System: { IsWindows: () => windows },
    Events: { Emit: async (name, data) => events.push({ name, data }) },
  }, document));
  const root = document.documentElement;
  assert.equal(events.length, 1);
  const devices = element => {
    const style = getComputedStyle(element);
    return ['--device-connected', '--device-sync'].map(key => style.getPropertyValue(key));
  };
  const [lightPreview, darkPreview] = document.querySelectorAll('div');
  const light = devices(lightPreview);
  const dark = devices(darkPreview);
  assert.ok(light.every((color, i) => color && dark[i] && color !== dark[i]));
  for (const { id, scheme, paper } of readingThemes) {
    readingTheme.value = id;
    await nextTick();
    assert.equal(root.dataset.readingTheme, id);
    assert.equal(root.dataset.pdfPaper, paper);
    const style = getComputedStyle(root);
    assert.equal(style.colorScheme, scheme);
    assert.deepEqual(devices(root), scheme === 'light' ? light : dark);
    assert.deepEqual(devices(lightPreview), light);
    assert.deepEqual(devices(darkPreview), dark);
    const match = paper === 'original' || paper === 'jade' ? 'light' : 'dark';
    assert.equal(style.getPropertyValue('--paper-match'), `var(--search-on-${match})`);
    assert.deepEqual(events.at(-1), {
      name: 'reader:window-theme',
      data: {
        dark: scheme === 'dark',
        background: style.getPropertyValue('--reader-surface').trim(),
        text: style.getPropertyValue('--reader-ink').trim(),
      },
    });
    const count = events.length;
    togglePaper();
    await nextTick();
    assert.equal(root.dataset.pdfPaper, paper === 'original' ? 'dark' : 'original');
    assert.equal(events.length, count);
    togglePaper();
    await nextTick();
  }
  windows = false;
  const count = events.length;
  readingTheme.value = 'mist';
  await nextTick();
  assert.equal(events.length, count);
  assert.equal(root.dataset.scheme, 'light');
});
