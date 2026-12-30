import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { createRenderer, h, nextTick, shallowReactive } from 'vue';
import { parse, compileScript } from '@vue/compiler-sfc';
import { build } from 'esbuild';

const require = createRequire(import.meta.url);
const { descriptor } = parse(readFileSync(new URL('./ChatInlineAsk.vue', import.meta.url), 'utf8'));
const script = compileScript(descriptor, { id: 'inline-test', inlineTemplate: true }).content
  .replace(/from (['"])vue\1/g, `from '${pathToFileURL(require.resolve('vue/dist/vue.runtime.esm-bundler.js')).href}'`)
  .replace(/import .* from '..\/composables\/chatCopy.js';/, 'const copyText = text => window.copied = text, copyCodeBlock = () => {};');
const { outputFiles } = await build({
  stdin: { contents: script, resolveDir: fileURLToPath(new URL('.', import.meta.url)) },
  plugins: [{
    name: 'markdown-answer',
    setup(builder) {
      // Match Vite's ?raw import for the sandboxed Mermaid bundle.
      builder.onLoad({ filter: /mermaid\.min\.js$/ }, ({ path }) => ({ contents: readFileSync(path), loader: 'text' }));
      builder.onLoad({ filter: /ModelReasoningPicker\.vue$/ }, () => ({ contents: "export default 'model-picker'" }));
      builder.onLoad({ filter: /ReasoningBlock\.vue$/ }, () => ({ contents: "export default 'reasoning-block'" }));
      builder.onLoad({ filter: /SelectionActionIcon\.vue$/ }, () => ({ contents: "export default 'action-icon'" }));
      builder.onLoad({ filter: /useToast\.js$/ }, () => ({ contents: 'export const confirmDelete = text => window.confirmDelete(text)' }));
      builder.onLoad({ filter: /MarkdownAnswer\.vue$/ }, ({ path }) => ({
        contents: parse(readFileSync(path, 'utf8')).descriptor.script.content
          .replace("import DiagramBlock from './DiagramBlock.vue';", "const DiagramBlock = 'diagram-block';")
          .replace("from 'vue'", `from '${pathToFileURL(require.resolve('vue/dist/vue.runtime.esm-bundler.js')).href}'`),
      }));
    },
  }],
  bundle: true, write: false, format: 'esm', external: ['file:*'], loader: { '.css': 'empty' },
});
const { default: ChatInlineAsk } = await import(`data:text/javascript;base64,${Buffer.from(outputFiles[0].text).toString('base64')}`);

const rootMessages = [
  { nodeId: 'root', role: 'user', content: '介绍注意力' },
  { nodeId: 'root', role: 'assistant', content: '注意力的权重' },
];
function turn(nodeId, parentId, content, answer, quote = '权重') {
  const meta = { nodeId, parentId, kind: 'inline', quote };
  return [{ ...meta, role: 'user', content }, { ...meta, role: 'assistant', content: answer }];
}

function mount(t, initial = {}) {
  const rect = { left: 100, top: 100, right: 400, bottom: 600, width: 300, height: 500 };
  const events = new Map();
  const calls = [];
  const create = (type, text = '') => ({
    type, text, props: {}, children: [], style: {}, getBoundingClientRect: () => rect,
    focus() {}, getRootNode: () => document, addEventListener() {}, contains: () => false,
    querySelector: () => null, querySelectorAll: () => [],
  });
  const body = create('body');
  const source = create('answer');
  source.dataset = { nodeId: 'root' };
  source.closest = () => source;
  const container = { getBoundingClientRect: () => rect, querySelectorAll: () => [source] };
  const props = shallowReactive({
    container, messages: rootMessages, treeMessages: rootMessages, ...initial,
    onAsk: request => calls.push(request), onOpen: id => calls.push(['open', id]),
    onPromote: id => calls.push(['promote', id]), onClose: () => calls.push('close'),
    onDelete: id => calls.push(['delete', id]),
  });
  const globals = {
    window: { getSelection: () => null, innerWidth: 800, innerHeight: 700, addEventListener() {}, removeEventListener() {} },
    document: { activeElement: null, addEventListener: (type, fn) => events.set(type, fn), removeEventListener: type => events.delete(type) },
    requestAnimationFrame: callback => callback(),
    Document: class {}, ShadowRoot: class {},
    MutationObserver: class { observe() {} disconnect() {} },
  };
  const previous = Object.fromEntries(Object.keys(globals).map(key => [key, globalThis[key]]));
  Object.assign(globalThis, globals);
  const renderer = createRenderer({
    createElement: create, createText: text => create('#text', text), createComment: text => create('#comment', text),
    querySelector: () => body,
    insert(node, parent, anchor) {
      if (node.parent) node.parent.children.splice(node.parent.children.indexOf(node), 1);
      const index = anchor ? parent.children.indexOf(anchor) : parent.children.length;
      parent.children.splice(index, 0, node);
      node.parent = parent;
    },
    remove(node) { node.parent.children.splice(node.parent.children.indexOf(node), 1); },
    setText(node, text) { node.text = text; }, setElementText(node, text) { node.text = text; node.children = []; },
    parentNode: node => node.parent, nextSibling: node => node.parent?.children[node.parent.children.indexOf(node) + 1] || null,
    patchProp(node, key, _, value) { node.props[key] = value; },
  });
  const app = renderer.createApp({ render: () => h(ChatInlineAsk, props) });
  app.mount(create('root'));
  t.after(() => {
    app.unmount();
    Object.assign(globalThis, previous);
    assert.equal(events.size, 0);
    assert.equal(source.children.length, 0);
  });
  function find(predicate, node = body) {
    return predicate(node) ? node : node.children.map(child => find(predicate, child)).find(Boolean);
  }
  const byType = type => find(node => node.type === type);
  const byText = text => find(node => node.text === text);
  function select(end = source) {
    const range = {
      startContainer: { parentElement: source }, endContainer: { parentElement: end },
      cloneRange() { return this; }, getClientRects: () => [rect],
    };
    window.getSelection = () => ({
      rangeCount: 1, getRangeAt: () => range, toString: () => ' 权重 ', removeAllRanges() {},
    });
    events.get('pointerup')({ target: source });
    return nextTick();
  }
  async function ask(text) {
    byType('textarea').props['onUpdate:modelValue'](text);
    await nextTick();
    byType('form').props.onSubmit({ preventDefault() {} });
    await nextTick();
  }
  function quoteEvent(type, ids) {
    const mark = { dataset: { askRoots: JSON.stringify(ids) }, nodeType: 1,
      closest: selector => selector.includes('inline-quote') ? mark : source };
    let prevented = false;
    events.get(type)({ target: mark, type, clientX: 200, clientY: 300,
      preventDefault() { prevented = true; }, stopPropagation() {} });
    return prevented;
  }
  const clickQuote = (...ids) => quoteEvent('click', ids);
  const rightClick = (...ids) => quoteEvent('contextmenu', ids);
  return { byType, byText, source, props, calls, select, ask, find, clickQuote, rightClick };
}

test('right click offers only the trash icon and deletes the whole thread after confirmation', async t => {
  const view = mount(t, { treeMessages: [
    ...rootMessages, ...turn('a', 'root', '第一问', '回答'), ...turn('b', 'a', '追问', '回答'),
  ] });
  await nextTick();
  const remove = async () => {
    assert.ok(view.rightClick('a'));
    await nextTick();
    const button = view.find(node => node.props['aria-label'] === '删除原地问');
    assert.equal(button.children[0].props.name, 'trash');
    assert.equal(button.text, '');
    await button.props.onClick();
    await nextTick();
    assert.equal(view.byType('button'), undefined);
  };
  window.confirmDelete = () => false;
  await remove();
  assert.deepEqual(view.calls, []);
  window.confirmDelete = text => {
    assert.match(text, /第一问.*追问和分支/);
    return true;
  };
  await remove();
  assert.deepEqual(view.calls, [['delete', 'a']]);
});

test('overlapping marks require choosing a root and busy chats block deletion', async t => {
  const view = mount(t, { treeMessages: [
    ...rootMessages, ...turn('a', 'root', '第一问', '回答'), ...turn('b', 'root', '另一问', '回答'),
  ] });
  await nextTick();
  view.rightClick('a', 'b');
  await nextTick();
  view.byType('button').props.onClick();
  await nextTick();
  assert.ok(view.byText('另一问'));
  window.confirmDelete = () => true;
  await view.byType('select').props.onChange({ target: { value: 'b' } });
  assert.deepEqual(view.calls, [['delete', 'b']]);
  view.props.sending = true;
  await nextTick();
  view.rightClick('a');
  await nextTick();
  assert.equal(view.byType('button'), undefined);
});

test('only a selection inside one answer offers copy and inline ask', async t => {
  const view = mount(t);
  await view.select({ closest: () => null });
  assert.equal(view.byText('原地问'), undefined);
  await view.select();
  view.byText('复制').props.onClick();
  assert.equal(window.copied, '权重');
  await view.select();
  view.byText('原地问').props.onClick();
  await nextTick();
  assert.equal(view.byType('blockquote').text, '权重');
  await view.ask(' 什么意思？ ');
  assert.deepEqual(view.calls, [{ parentId: 'root', quote: '权重', text: '什么意思？' }]);
  Object.assign(view.props, { sending: true, streamText: '**概率**' });
  await nextTick();
  assert.match(view.find(node => node.props.innerHTML).props.innerHTML, /<strong>概率<\/strong>/);
  view.find(node => node.props['aria-label'] === '关闭原地问').props.onClick();
  Object.assign(view.props, { sending: false, openId: '', treeMessages: [...rootMessages, ...turn('a', 'root', '什么意思？', '概率')] });
  await nextTick();
  assert.equal(view.byType('section'), undefined);
  assert.equal(view.calls.at(-1), 'close');
});

test('markers reopen the last inline turn, excluding siblings and tombstones', async t => {
  const treeMessages = [
    ...rootMessages, ...turn('a', 'root', '第一问', '解释 $x$'),
    ...turn('b', 'a', '第二问', '解释 **概率**'),
    ...turn('c', 'root', '另一问', '另一个回答', '注意力'),
    ...turn('d', 'root', '已删', '删除').map(item => ({ ...item, deleted: true })),
  ];
  const view = mount(t, { treeMessages });
  await nextTick();
  assert.equal(view.source.children.length, 0, 'no trailing quote buttons');
  view.clickQuote('d');
  assert.equal(view.calls.length, 0);
  view.clickQuote('a');
  assert.deepEqual(view.calls, [['open', 'b']]);
  view.props.openId = 'b';
  await nextTick();
  assert.ok(view.byText('第一问'));
  assert.ok(view.byText('第二问'));
  assert.equal(view.byText('另一问'), undefined);
  assert.match(view.find(node => node.props.innerHTML).props.innerHTML, /katex/);
  view.props.staging = true;
  await nextTick();
  assert.ok(view.byText('转为分支').props.disabled);
  view.props.staging = false;
  await nextTick();
  view.byText('转为分支').props.onClick();
  assert.deepEqual(view.calls.at(-1), ['promote', 'b']);
  await view.ask('追问');
  assert.deepEqual(view.calls.at(-1), { parentId: 'b', quote: '权重', text: '追问' });
  view.props.sending = true;
  await nextTick();
  Object.assign(view.props, { sending: false, error: '网络错误' });
  await nextTick();
  assert.equal(view.byType('textarea').value, '追问');
  assert.ok(view.byText('网络错误'));
});

test('a saved turn replaces the streaming placeholder and becomes the next parent', async t => {
  const view = mount(t);
  await view.select();
  view.byText('原地问').props.onClick();
  await nextTick();
  await view.ask('权重是什么？');
  Object.assign(view.props, { sending: true, streamText: '部分回答' });
  await nextTick();
  Object.assign(view.props, {
    treeMessages: [...rootMessages, ...turn('a', 'root', '权重是什么？', '完整回答')],
    sending: false, openId: 'a', streamText: '',
  });
  await nextTick();
  assert.match(view.find(node => node.props.innerHTML).props.innerHTML, /完整回答/);
  await view.ask('继续');
  assert.deepEqual(view.calls.at(-1), { parentId: 'a', quote: '权重', text: '继续' });
});

test('switching paths discards a draft anchored to a hidden answer', async t => {
  const view = mount(t);
  await view.select();
  view.byText('原地问').props.onClick();
  await nextTick();
  view.props.messages = [];
  await nextTick();
  assert.equal(view.byType('section'), undefined);
});
