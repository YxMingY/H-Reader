import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import { mermaidTheme } from '../features/ChatPanel/diagrams/mermaidTheme.js';
import { readingThemes, themeFor } from './themes.js';

const read = file => readFileSync(new URL(file, import.meta.url), 'utf8');
// Public palette contract, independent of any specific theme.
const required = [
  'desk', 'surface', 'ink', 'accent', 'active', 'tint', 'group', 'line', 'muted',
  'note', 'pin', 'highlight-ink', 'highlight-fill', 'highlight-line', 'danger',
  'flash-fill', 'bubble', 'field', 'paper', 'mark',
].map(name => '--reader-' + name).concat([
  '--title-font', '--on-accent', '--search-on-light', '--search-on-dark', '--success', '--warning',
  '--syntax-ink', '--syntax-comment', '--syntax-keyword', '--syntax-title', '--syntax-string', '--syntax-literal',
]);

test('the registry and bundled palettes agree in both directions', () => {
  const ids = readingThemes.map(theme => theme.id);
  assert.equal(new Set(ids).size, ids.length);
  assert.equal(themeFor('unknown').id, 'mist');
  const files = readdirSync(new URL('themes/', import.meta.url)).filter(file => file.endsWith('.css'));
  assert.deepEqual(files.sort(), ids.map(id => id + '.css').sort());
  const paperStyles = read('paper.css');
  for (const { id, scheme, paper, label } of readingThemes) {
    assert.match(id, /^[a-z][a-z0-9-]*$/);
    assert.ok(label.trim());
    assert.ok(['light', 'dark'].includes(scheme), id);
    assert.ok(paperStyles.includes('[data-pdf-paper="' + paper + '"]'), id + ' ' + paper);
  }
  for (const file of ['controls.css', 'tokens.css', 'paper.css', 'syntax.css']) {
    assert.doesNotMatch(read(file), /\[data-reading-theme\s*=/, file);
  }
});

test('all selectable palettes provide the required tokens and readable text', () => {
  const tokens = css => Object.fromEntries([...css.matchAll(/(--[\w-]+):\s*([^;]+);/g)]
    .map(([, name, value]) => [name, value]));
  function luminance(hex) {
    const rgb = hex.slice(1).match(/../g).map(channel => {
      const x = parseInt(channel, 16) / 255;
      return x <= .04045 ? x / 12.92 : ((x + .055) / 1.055) ** 2.4;
    });
    return rgb[0] * .2126 + rgb[1] * .7152 + rgb[2] * .0722;
  }
  for (const { id, scheme } of readingThemes) {
    const css = read('themes/' + id + '.css');
    assert.ok(css.includes('[data-reading-theme="' + id + '"]'));
    const palette = tokens(css);
    for (const key of required) assert.ok(palette[key]?.trim(), id + ' ' + key);
    for (const key of ['--reader-surface', '--reader-ink']) {
      assert.match(palette[key], /^#[0-9a-f]{6}$/i, id + ' Windows caption ' + key);
    }
    const diagram = mermaidTheme({
      colorScheme: scheme,
      getPropertyValue: name => palette[name],
    });
    assert.equal(diagram.darkMode, scheme === 'dark');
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
