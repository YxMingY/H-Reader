import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import { mermaidTheme } from '../features/ChatPanel/diagrams/mermaidTheme.js';
import { initializePreferences } from '../preferences.js';

const read = file => readFileSync(new URL(file, import.meta.url), 'utf8');
test('all selectable palettes provide the same tokens and readable text', async () => {
  Object.defineProperty(globalThis, "localStorage", { value: {} });
  await initializePreferences({ Initialize: () => ({}), Save() {} });
  const { readingThemes } = await import('../composables/useReadingTheme.js');
  const tokens = css => Object.fromEntries([...css.matchAll(/(--[\w-]+|color-scheme): ([^;]+);/g)]
    .map(([, name, value]) => [name, value]));
  const required = Object.keys(tokens(read('themes/mist.css'))).sort();
  function luminance(hex) {
    const rgb = hex.slice(1).match(/../g).map(channel => {
      const x = parseInt(channel, 16) / 255;
      return x <= .04045 ? x / 12.92 : ((x + .055) / 1.055) ** 2.4;
    });
    return rgb[0] * .2126 + rgb[1] * .7152 + rgb[2] * .0722;
  }
  for (const { id } of readingThemes) {
    assert.ok(read('index.css').includes('./themes/' + id + '.css'));
    const css = read('themes/' + id + '.css');
    assert.ok(css.includes('[data-reading-theme="' + id + '"]'));
    const palette = tokens(css);
    assert.deepEqual(Object.keys(palette).sort(), required, id);
    const diagram = mermaidTheme({
      colorScheme: palette['color-scheme'],
      getPropertyValue: name => palette[name],
    });
    assert.equal(diagram.darkMode, palette['color-scheme'] === 'dark');
    assert.equal(diagram.background, palette['--reader-surface']);
    for (const key of ['lineColor', 'defaultLinkColor', 'arrowheadColor', 'signalColor']) {
      assert.equal(diagram[key], palette['--reader-muted'], id + ' ' + key);
    }
    assert.equal(diagram.primaryTextColor, palette['--reader-ink']);
    assert.equal(diagram.primaryBorderColor, palette['--reader-accent']);
    for (const [fg, bg] of [['--reader-ink', '--reader-surface'], ['--reader-muted', '--reader-surface'],
      ['--reader-ink', '--reader-bubble'], ['--reader-muted', '--reader-field'],
      ['--reader-accent', '--reader-tint'], ['--reader-active', '--reader-tint'],
      ['--reader-accent', '--reader-group'], ['--reader-muted', '--reader-group'],
      ['--on-accent', '--reader-accent'], ['--on-accent', '--reader-active']]) {
      const [low, high] = [fg, bg].map(k => luminance(palette[k])).sort((a, b) => a - b);
      assert.ok((high + .05) / (low + .05) >= 4.5, id + ' ' + fg + ' on ' + bg);
    }
  }
});

test('component styles use palette colors', () => {
  // Migration runs before preferences load. Image preview and PDF overlays
  // use fixed media colors. Shadows and translucent scrims are independent.
  const exceptions = ['features/Migration/Migration.vue', 'components/ImagePreview.vue',
    'features/Reader/components/PdfPageShell.vue'];
  for (const file of readdirSync(new URL('../', import.meta.url), { recursive: true })) {
    const path = file.replaceAll('\\', '/');
    if (!path.endsWith('.vue') || exceptions.includes(path)) continue;
    for (const [, css] of read('../' + path).matchAll(/<style[^>]*>([\s\S]*?)<\/style>/g)) {
      const rules = css.replace(/\/\*[\s\S]*?\*\//g, '').replace(/box-shadow:[^;}]+/g, '');
      assert.doesNotMatch(rules, /#[0-9a-f]{3,8}\b|:\s*(?:white|black)\b/i, path);
    }
  }
});
