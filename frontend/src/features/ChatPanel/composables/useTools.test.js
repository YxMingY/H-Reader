import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import { compileScript, parse } from '@vue/compiler-sfc';
import { build } from 'esbuild';
import { JSDOM } from 'jsdom';

const { window } = new JSDOM('<!doctype html><div id="app"></div>', { url: 'http://localhost' });
globalThis.window = window;
for (const key of ['document', 'Element', 'SVGElement']) globalThis[key] = window[key];
Object.defineProperty(globalThis, 'localStorage', { value: window.localStorage, configurable: true });
globalThis.ResizeObserver = class {
  observe() {}
  disconnect() {}
};
const { createApp, nextTick } = await import('vue');

const { outputFiles } = await build({
  stdin: {
    resolveDir: fileURLToPath(new URL('.', import.meta.url)),
    contents: `
      export { useTools } from './useTools.js';
      export { default as MarkdownAnswer } from '../components/MarkdownAnswer.vue';
      export { default as NoteMarker } from '../../Reader/components/NoteMarker.vue';
    `,
  },
  bundle: true, write: false, format: 'esm', loader: { '.css': 'empty' },
  plugins: [{
    name: 'markdown-components',
    setup(builder) {
      builder.onResolve({ filter: /^vue$/ }, () => ({ path: import.meta.resolve('vue'), external: true }));
      builder.onLoad({ filter: /DiagramBlock\.vue$/ }, () => ({ contents: 'export default {}' }));
      builder.onLoad({ filter: /mermaid\.js$/ }, () => ({ contents: 'export const renderMermaid = () => {}' }));
      builder.onLoad({ filter: /\.vue$/ }, ({ path }) => {
        const { descriptor } = parse(readFileSync(path, 'utf8'));
        const script = compileScript(descriptor, { id: 'markdown-test', inlineTemplate: true });
        return { contents: script.content };
      });
    },
  }],
});
const { useTools, MarkdownAnswer, NoteMarker } = await import(
  'data:text/javascript;base64,' + Buffer.from(outputFiles[0].text).toString('base64')
);
const { renderMarkdown } = useTools();
const content = '**工作原理：**先读取';

test('中英文标点后的加粗结束符可以紧接中文、空格或行尾', () => {
  for (const label of ['工作原理：', '说明:', '完成！', '示例（甲）']) {
    for (const suffix of ['先读取', ' 先读取', '']) {
      assert.equal(renderMarkdown(`**${label}**${suffix}`), `<p><strong>${label}</strong>${suffix}</p>\n`);
    }
  }
  assert.equal(renderMarkdown('**说明：**甲，**结果：**乙'),
    '<p><strong>说明：</strong>甲，<strong>结果：</strong>乙</p>\n');
  assert.equal(renderMarkdown('**Key:**value'), '<p>**Key:**value</p>\n');
});

test('保留代码和转义星号', () => {
  assert.equal(renderMarkdown('`' + content + '`'), `<p><code>${content}</code></p>\n`);
  const block = document.createElement('div');
  block.innerHTML = renderMarkdown('~~~\n' + content + '\n~~~');
  assert.equal(block.querySelector('code').textContent.trim(), content);
  assert.equal(block.querySelector('strong'), null);
  assert.equal(renderMarkdown('\\*\\*工作原理：\\*\\*先读取'), `<p>${content}</p>\n`);
});

function checkBold(container) {
  assert.equal(container.querySelector('strong').textContent, '工作原理：');
  assert.equal(container.textContent, '工作原理：先读取');
}

test('聊天回答在流式输出和完成后都只加粗标题', t => {
  for (const streaming of [true, false]) {
    const app = createApp(MarkdownAnswer, { content, streaming });
    t.after(() => app.unmount());
    const container = document.createElement('div');
    app.mount(container);
    checkBold(container.querySelector('p'));
  }
});

test('悬停笔记标记后，弹窗只加粗标题', async t => {
  const app = createApp(NoteMarker, { note: { x: 0.5, y: 0.5, text: content } });
  app.mount('#app');
  t.after(() => app.unmount());
  document.querySelector('.pdf-note-marker').dispatchEvent(new window.Event('pointerenter'));
  await nextTick();
  checkBold(document.querySelector('.note-content p'));
});
