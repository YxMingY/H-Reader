import assert from 'node:assert/strict';
import test from 'node:test';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { JSDOM } from 'jsdom';
import { parse, compileScript } from '@vue/compiler-sfc';
import { build } from 'esbuild';
import { applyStreamChunks, createStreamEventBuffer } from '../composables/streamChunks.js';

const { window } = new JSDOM('<!doctype html><div id="app"></div>', { url: 'http://localhost' });
for (const key of ['document', 'Element', 'SVGElement', 'DOMParser', 'XMLSerializer', 'Image']) {
  globalThis[key] = window[key];
}
globalThis.window = window;
Object.defineProperty(globalThis, 'localStorage', { value: window.localStorage, configurable: true });
const { createApp, h, reactive, nextTick } = await import('vue');

// Compile the real message row, Markdown renderer and diagram. Stub only the
// desktop bridge and unrelated controls. jsdom has no image decoder.
const { outputFiles } = await build({
  stdin: {
    resolveDir: fileURLToPath(new URL('.', import.meta.url)),
    contents: "export { default } from './MessageDisplay.vue'",
  },
  bundle: true, write: false, format: 'esm', external: ['file:*'], loader: { '.css': 'empty' },
  plugins: [{
    name: 'message-display',
    setup(builder) {
      builder.onResolve({ filter: /^vue$/ }, () => ({ path: import.meta.resolve('vue'), external: true }));
      builder.onLoad({ filter: /(?:ReasoningBlock|PdfSourceList|DiagramViewer)\.vue$/ },
        () => ({ contents: 'export default {}' }));
      builder.onLoad({ filter: /(?:useNotice|useToast|useImagePreview|chatCopy|exportservice|mermaid)\.js$/ },
        () => ({ contents: `export const showNotice = () => {}, confirmDelete = () => {}, confirmEdit = () => {},
          previewImage = () => {}, copyCodeBlock = () => {}, copyText = text => window.copied = text,
          SaveDiagram = data => window.saved = data,
          renderMermaid = () => ({ svg: '<svg/>', width: 100, height: 50 })` }));
      builder.onLoad({ filter: /\.vue$/ }, ({ path }) => {
        const { descriptor } = parse(readFileSync(path, 'utf8'));
        return { contents: descriptor.scriptSetup
          ? compileScript(descriptor, { id: 'diagram-test', inlineTemplate: true }).content
          : descriptor.script.content };
      });
    },
  }],
});
const { default: MessageDisplay } = await import('data:text/javascript;base64,' +
  Buffer.from(outputFiles[0].text).toString('base64'));

const open = '<svg viewBox="0 0 320 120">';
const start = '```svg\n' + open;
const end = '</svg>\n```';
const settle = async () => {
  await new Promise(resolve => setImmediate(resolve));
  await nextTick();
};

function mount(t, content = '') {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const frames = new Map();
  const painted = new WeakMap();
  t.mock.method(window.HTMLCanvasElement.prototype, 'getContext', function () {
    const canvas = this;
    return {
      drawImage(image, x, y, width, height) {
        assert.equal(this.globalCompositeOperation, 'copy');
        assert.deepEqual([x, y, width, height], [0, 0, canvas.width, canvas.height]);
        painted.set(canvas, image);
      },
    };
  });
  const decode = [];
  t.mock.method(URL, 'createObjectURL', blob => {
    const url = 'blob:test/' + decode.length;
    frames.set(url, blob);
    return url;
  });
  t.mock.method(URL, 'revokeObjectURL', url => frames.delete(url));
  window.HTMLImageElement.prototype.decode = () =>
    new Promise((resolve, reject) => decode.push({ resolve, reject }));
  const props = reactive({
    messages: [{ role: 'assistant', content }],
    sessionId: 'qa', streamingMessageIndex: content ? -1 : 0, isLastRound: () => false,
  });
  const app = createApp({ render: () => h(MessageDisplay, props) });
  app.mount('#app');
  t.after(() => app.unmount());
  const accept = createStreamEventBuffer();
  let sequence = 0;
  return {
    props, frames, decode,
    async feed(text, reset = false) {
      applyStreamChunks(props.messages[0], accept({ sequence: sequence++, text, reset }));
      await nextTick();
      t.mock.timers.tick(150);
      await settle();
    },
    async finish(index) {
      decode[index].resolve();
      await settle();
    },
    frame: () => document.querySelector('.drawing'),
    image: () => painted.get(document.querySelector('.drawing canvas')) ?? document.querySelector('.drawing img'),
  };
}

test('a stable frame reserves the root ratio and retains each decoded image through partial tags', async t => {
  const view = mount(t);
  await view.feed(start.slice(0, -2));
  const frame = view.frame();
  assert.ok(frame.disabled);
  await view.feed(start.slice(-2));
  assert.equal(frame.style.aspectRatio, '2400 / 900');
  await view.feed('<rect width="3');
  assert.equal(view.decode.length, 0);
  await view.feed('0"/>');
  await view.finish(0);
  const first = view.image();
  const canvas = frame.querySelector('canvas');
  assert.deepEqual([canvas.width, canvas.height], [2400, 900]);
  await view.feed('<circ');
  await view.feed('le r="5');
  assert.equal(view.image(), first);
  await view.feed('"/>');
  assert.equal(view.image(), first);
  await view.finish(1);
  const second = view.image();
  assert.notEqual(second, first);
  assert.equal(frame.firstElementChild, canvas);
  await view.feed(end);
  assert.equal(view.frame(), frame);
  assert.equal(view.image(), second);
  assert.equal(view.decode.length, 2);
  assert.equal(view.frames.size, 1);
  assert.equal(document.querySelector('.more').getAttribute('aria-expanded'), 'false');
});

test('slow decode publishes progress, coalesces bursts and prioritizes the final source', async t => {
  const view = mount(t);
  await view.feed(start + '<rect/>');
  for (let i = 0; i < 12; i++) await view.feed('<circle r="' + i + '"/>');
  assert.equal(view.decode.length, 1);
  await view.finish(0);
  const first = view.image();
  assert.ok(first);
  assert.equal(document.querySelector('.more'), null);
  assert.equal(view.decode.length, 2);
  await view.feed('<line/>');
  await view.feed(end);
  assert.equal(view.image(), first);
  await view.finish(1);
  assert.match(await view.frames.get(view.image().src).text(), /r="11"/);
  assert.equal(view.decode.length, 3);
  await view.finish(2);
  assert.match(await view.frames.get(view.image().src).text(), /<line\b/);
  assert.ok(document.querySelector('.more'));
});

test('invalid previews, rejected decodes and unsafe final markup retain the last safe image', async t => {
  const view = mount(t);
  await view.feed(start + '<rect/>');
  await view.finish(0);
  const first = view.image();
  await view.feed('<circle/>');
  view.decode[1].reject(new Error('decode failed'));
  await settle();
  await view.feed('<path onload="bad"/>');
  assert.equal(view.decode.length, 2);
  await view.feed(end);
  assert.equal(view.image(), first);
  assert.equal(view.frames.size, 1);
  assert.match(document.body.textContent, /事件或外部引用/);
  document.querySelector('.more').click();
  await nextTick();
  assert.match(document.body.textContent, /查看源码复制源码/);
  assert.doesNotMatch(document.body.textContent, /下载 PNG/);
});

test('a provisional closing fence can reopen without clearing the drawing', async t => {
  const view = mount(t);
  await view.feed(start + '<rect/>\n');
  await view.finish(0);
  const first = view.image();
  await view.feed('```');
  assert.equal(view.image(), first);
  await view.feed('text');
  assert.equal(view.image(), first);
  assert.match(document.body.textContent, /正在绘制/);
  assert.equal(document.querySelector('.more'), null);
  assert.doesNotMatch(document.body.textContent, /下载 PNG/);
});

test('independent diagrams survive trailing Markdown and restored history', async t => {
  const view = mount(t);
  const first = open + '<rect/></svg>';
  await view.feed(first);
  await view.finish(0);
  const image = view.image();
  await view.feed(' **说明**\n\n' + start + '<circle/>');
  await view.finish(1);
  assert.equal(view.image(), image);
  assert.equal(document.querySelectorAll('.drawing canvas').length, 2);
  assert.equal(document.querySelector('strong').textContent, '说明');
  await view.feed(end);
  view.props.streamingMessageIndex = -1;
  view.props.messages = [{ ...view.props.messages[0] }];
  await settle();
  assert.equal(view.image(), image);
  assert.equal(view.decode.length, 2);
});

test('stop and retry release stale decodes and keep only the current attempt', async t => {
  const view = mount(t);
  await view.feed(start + '<rect/>');
  view.props.streamingMessageIndex = -1;
  await settle();
  await view.finish(0);
  assert.ok(view.image());
  assert.match(document.body.textContent, /未闭合/);
  document.querySelector('.more').click();
  await nextTick();
  assert.match(document.querySelector('.actions').textContent, /查看源码复制源码/);
  view.props.streamingMessageIndex = 0;
  await view.feed(start + '<circle/>', true);
  await view.feed(start + '<line/>', true);
  await view.finish(2);
  const current = view.image();
  await view.finish(1);
  assert.equal(view.image(), current);
  assert.match(await view.frames.get(current.src).text(), /<line\b/);
  assert.equal(view.frames.size, 1);
});

for (const [language, source] of [['svg', open + '<rect/></svg>\n'], ['mermaid', 'flowchart LR\n  A --> B\n']]) {
  test(language + ' menu supports keyboard, dismissal, source and PNG actions', async t => {
    let now = Date.now();
    t.mock.method(Date, 'now', () => ++now);
    const view = mount(t, '```' + language + '\n' + source + '```');
    await settle();
    assert.equal(document.querySelector('.more'), null);
    await view.finish(0);
    const image = view.image();
    const trigger = document.querySelector('.more');
    assert.equal(trigger.getAttribute('aria-label'), '示意图更多操作');
    const menu = () => document.querySelector('.actions');
    t.mock.method(view.frame(), 'getBoundingClientRect', () => ({ left: 480, right: 800, bottom: 410 }));
    t.mock.method(trigger, 'getBoundingClientRect', () => ({ left: 772, right: 796, top: 300, bottom: 324 }));
    t.mock.getter(window.HTMLElement.prototype, 'offsetWidth', () => 120);
    t.mock.getter(window.HTMLElement.prototype, 'offsetHeight', () => 106);
    async function show() {
      assert.equal(trigger.getAttribute('aria-expanded'), 'false');
      trigger.click();
      await nextTick();
      assert.equal(menu().parentElement, document.body);
      assert.equal(trigger.getAttribute('aria-expanded'), 'true');
      assert.equal(document.activeElement, menu().firstElementChild);
    }
    const key = key => document.activeElement.dispatchEvent(new window.KeyboardEvent('keydown', { key, bubbles: true }));
    await show();
    assert.equal(menu().style.left, '808px');
    t.mock.method(view.frame(), 'getBoundingClientRect', () => ({ left: 480, right: 1024, bottom: 410 }));
    window.dispatchEvent(new window.Event('resize'));
    assert.equal(menu().style.left, '352px');
    key('ArrowDown');
    assert.equal(document.activeElement.textContent, '复制源码');
    key('Escape');
    await nextTick();
    assert.equal(document.activeElement, trigger);
    assert.equal(menu(), null);
    await show();
    document.body.dispatchEvent(new window.Event('pointerdown', { bubbles: true }));
    await nextTick();
    assert.equal(menu(), null);
    await show();
    document.activeElement.click();
    await nextTick();
    assert.equal(document.querySelector('pre code').textContent, source);
    await show();
    assert.equal(document.activeElement.textContent, '隐藏源码');
    document.activeElement.click();
    await nextTick();
    assert.equal(document.querySelector('pre'), null);
    await show();
    key('ArrowDown');
    document.activeElement.click();
    await nextTick();
    assert.equal(window.copied, source);
    const drawImage = t.mock.fn();
    t.mock.method(window.HTMLCanvasElement.prototype, 'getContext', () => ({ fillRect() {}, drawImage }));
    t.mock.method(window.HTMLCanvasElement.prototype, 'toDataURL', type => 'data:' + type + ';base64,qa');
    await show();
    key('ArrowUp');
    assert.equal(document.activeElement.textContent, '下载 PNG');
    document.activeElement.click();
    await view.finish(1);
    assert.equal(window.saved, 'qa');
    assert.equal(drawImage.mock.calls[0].arguments[0], image);
    assert.equal(view.image(), image);
    assert.equal(menu(), null);
  });
}
