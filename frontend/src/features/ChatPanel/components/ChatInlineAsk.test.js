import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { createRenderer, h, nextTick, shallowReactive, toRaw } from 'vue';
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
      builder.onResolve({ filter: /^vue$/ }, () => ({
        path: pathToFileURL(require.resolve('vue/dist/vue.runtime.esm-bundler.js')).href, external: true,
      }));
      // Match Vite's ?raw import for the sandboxed Mermaid bundle.
      builder.onLoad({ filter: /mermaid\.min\.js$/ }, ({ path }) => ({ contents: readFileSync(path), loader: 'text' }));
      builder.onLoad({ filter: /useAppSettings\.js$/ }, () => ({ contents: 'export const inlineAnswerSize = { value: 18 }' }));
      builder.onLoad({ filter: /PanelHandles\.vue$/ }, () => ({ contents: "export default 'handles'" }));
      builder.onLoad({ filter: /PdfReadingMode\.vue$/ }, () => ({ contents: "export default 'reading-mode'" }));
      builder.onLoad({ filter: /PdfSourceList\.vue$/ }, () => ({ contents: "export default 'sources'" }));
      builder.onLoad({ filter: /ModelReasoningPicker\.vue$/ }, () => ({ contents: "export default 'model-picker'" }));
      builder.onLoad({ filter: /ReasoningBlock\.vue$/ }, () => ({ contents: "export default 'reasoning-block'" }));
      builder.onLoad({ filter: /SelectionActionIcon\.vue$/ }, () => ({ contents: "export default 'action-icon'" }));
      builder.onLoad({ filter: /useToast\.js$/ }, () => ({ contents: 'export const confirmDelete = text => window.confirmDelete(text), confirmEdit = text => window.confirmEdit(text)' }));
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
  const observers = new Map();
  const create = (type, text = '') => ({
    type, text, props: {}, children: [], style: {}, getBoundingClientRect: () => rect,
    offsetWidth: 360, offsetHeight: 260, scrollTop: 0, scrollHeight: 0, clientHeight: 0,
    focus() {}, getRootNode: () => document, addEventListener() {}, contains: () => false,
    querySelector: () => null,
    querySelectorAll(selector) {
      return selector === '.inline-question' ? this.children.filter(node => node.props.class === 'inline-question') : [];
    },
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
    onStop: () => calls.push('stop'), onDeleteRound: id => calls.push(['round', id]),
    onDelete: id => calls.push(['delete', id]),
  });
  const globals = {
    window: { getSelection: () => null, innerWidth: 800, innerHeight: 700, addEventListener() {}, removeEventListener() {} },
    document: { activeElement: null, addEventListener: (type, fn) => events.set(type, fn), removeEventListener: type => events.delete(type) },
    requestAnimationFrame: callback => callback(),
    Document: class {}, ShadowRoot: class {},
    ResizeObserver: class {
      constructor(callback) { this.callback = callback; }
      observe(element) { observers.set(toRaw(element), this.callback); }
      disconnect() {
        for (const [element, callback] of observers) {
          if (callback === this.callback) observers.delete(element);
        }
      }
    },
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
    patchProp(node, key, _, value) {
      node.props[key] = value;
      if (key === 'data-question-id') node.dataset = { questionId: value };
    },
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
  const actionRows = () => find(node => node.props.class === 'inline-history').children[0].children
    .map(node => node.props.class === 'inline-question'
      ? node.children.find(child => child.props.class === 'actions')
      : node.props.class === 'actions answer-actions' ? node : null)
    .filter(Boolean)
    .map(row => row.children.filter(node => node.type === 'button'));
  const byType = type => find(node => node.type === type);
  const tool = label => find(node => node.type === 'button' && node.props['aria-label'] === label);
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
    const mark = { getClientRects: () => [rect], dataset: { askRoots: JSON.stringify(ids) }, nodeType: 1,
      closest: selector => selector.includes('inline-quote') ? mark : source };
    let prevented = false;
    events.get(type)({ target: mark, type, clientX: 200, clientY: 300,
      preventDefault() { prevented = true; }, stopPropagation() {} });
    return prevented;
  }
  const clickQuote = (...ids) => quoteEvent('click', ids);
  const rightClick = (...ids) => quoteEvent('contextmenu', ids);
  return { byType, tool, byText, actionRows, source, props, calls, select, ask, find, clickQuote, rightClick, observers };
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
  assert.equal(view.tool('原地问'), undefined);
  await view.select();
  for (const [label, icon] of [['复制', 'copy'], ['原地问', 'ask-in-place']]) {
    const button = view.tool(label);
    assert.equal(button.props.title, label);
    assert.equal(button.text, '');
    assert.equal(button.children[0].props.name, icon);
  }
  view.tool('复制').props.onClick();
  assert.equal(window.copied, '权重');
  await view.select();
  view.tool('原地问').props.onClick();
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
  view.tool('原地问').props.onClick();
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
  view.tool('原地问').props.onClick();
  await nextTick();
  view.props.messages = [];
  await nextTick();
  assert.equal(view.byType('section'), undefined);
});

test('inline leaf actions keep the old round and images until replacement succeeds', async t => {
  const rows = turn('a', 'root', 'original', '**raw**');
  const quoteAnchor = { start: 4, end: 6 };
  Object.assign(rows[0], { quoteAnchor, attachments: ['data:image/png;base64,AA=='] });
  const view = mount(t, { openId: 'a', treeMessages: [...rootMessages, ...rows] });
  await nextTick();
  const [[copyQuestion, edit, deleteQuestion], [copyAnswer]] = view.actionRows();
  copyAnswer.props.onClick();
  assert.equal(window.copied, '**raw**');
  copyQuestion.props.onClick();
  assert.equal(window.copied, 'original');
  window.confirmEdit = () => true;
  await edit.props.onClick({});
  await nextTick();
  assert.equal(view.byType('textarea').value, 'original');
  assert.ok(view.find(node => node.props['aria-label'] === '预览待发送图片 1'));
  await view.ask('edited');
  const request = view.calls.at(-1);
  assert.equal(request.replaceId, 'a');
  assert.equal(request.parentId, 'root');
  assert.deepEqual(request.quoteAnchor, quoteAnchor);
  assert.equal(request.inlineAttachments[0].compressedDataUrl, rows[0].attachments[0]);
  view.props.sending = true;
  await nextTick();
  Object.assign(view.props, { sending: false, error: 'failed' });
  await nextTick();
  assert.ok(view.byText('original'));
  view.byText('重试').props.onClick();
  assert.deepEqual(view.calls.at(-1), request);
  view.props.sending = true;
  await nextTick();
  view.byType('form').props.onSubmit({ preventDefault() {} });
  assert.equal(view.calls.at(-1), 'stop');
  Object.assign(view.props, { sending: false, error: 'stopped' });
  await nextTick();
  view.byText('取消编辑').props.onClick();
  await nextTick();
  assert.equal(view.byType('textarea').value, '');
  window.confirmDelete = () => true;
  await deleteQuestion.props.onClick({});
  assert.deepEqual(view.calls.at(-1), ['round', 'a']);
  view.props.treeMessages = [...view.props.treeMessages, ...turn('b', 'a', 'follow', 'next')];
  await nextTick();
  assert.deepEqual(view.actionRows().map(row => row.length), [1, 1]);
});

test('only the inline stream can stop, continuation preserves a separate draft', async t => {
  const rows = turn('a', 'root', 'first', 'partial');
  rows[1].answerStatus = 'length';
  const view = mount(t, { openId: 'a', treeMessages: [...rootMessages, ...rows], busy: true });
  await nextTick();
  view.byType('textarea').props['onUpdate:modelValue']('draft');
  await nextTick();
  assert.ok(view.byText('继续回答').props.disabled);
  assert.deepEqual(view.actionRows().map(row => row.map(button => !!button.props.disabled)), [
    [false, true, true], [false, true],
  ]);
  assert.equal(view.byText('停止'), undefined);
  view.props.busy = false;
  await nextTick();
  view.byText('继续回答').props.onClick();
  assert.equal(view.calls.at(-1).parentId, 'a');
  assert.equal(view.calls.at(-1).reuseContext, true);
  view.props.sending = true;
  await nextTick();
  Object.assign(view.props, { sending: false, openId: 'b', treeMessages: [
    ...view.props.treeMessages, ...turn('b', 'a', 'continue', 'done'),
  ] });
  await nextTick();
  assert.equal(view.byType('textarea').value, 'draft');
});

test('drag and resize stay fixed during streaming and reset to the selection', async t => {
  const view = mount(t);
  await view.select();
  view.tool('原地问').props.onClick();
  await nextTick();
  const panel = view.byType('section');
  const grip = view.byType('header');
  const pointer = { pointerId: 1, isPrimary: true, button: 0, clientX: 0, clientY: 0,
    preventDefault() {}, target: { closest: () => null }, currentTarget: { setPointerCapture() {} } };
  const move = { ...pointer, type: 'pointermove', buttons: 1, clientX: 50, clientY: 30 };
  grip.props.onPointerdown({ ...pointer, buttons: 0 });
  panel.props.onPointermove({ ...move, buttons: 0 });
  panel.props.onPointerup(pointer);
  await nextTick();
  assert.equal(panel.props.style.left, '150px');
  await view.ask('test');
  Object.assign(view.props, { sending: true, streamText: 'new content' });
  await nextTick();
  assert.equal(panel.props.style.left, '150px');
  view.byType('handles').props.onResize(pointer, 'se');
  panel.props.onPointermove(move);
  panel.props.onPointerup(pointer);
  await nextTick();
  assert.equal(panel.props.style.width, '350px');
  grip.props.onDblclick(pointer);
  await nextTick();
  assert.equal(panel.props.style.width, undefined);
  assert.equal(panel.props.style.left, '70px');
});

test('a new branch during confirmation invalidates the edit and deletion', async t => {
  const rows = turn('a', 'root', 'first', 'old');
  const view = mount(t, { openId: 'a', treeMessages: [...rootMessages, ...rows] });
  await nextTick();
  let resolve;
  window.confirmEdit = window.confirmDelete = () => new Promise(done => { resolve = done; });
  const edit = view.actionRows()[0][1].props.onClick({});
  view.props.treeMessages = [...view.props.treeMessages, ...turn('b', 'a', 'follow', 'reply')];
  await nextTick();
  resolve(true);
  await edit;
  assert.equal(view.byType('textarea').value, '');
  view.props.treeMessages = [...rootMessages, ...rows];
  await nextTick();
  const deletion = view.actionRows()[1][1].props.onClick({});
  view.props.treeMessages = [...view.props.treeMessages, ...turn('c', 'a', 'promoted', 'reply').map(m => ({ ...m, kind: '' }))];
  await nextTick();
  resolve(true);
  await deletion;
  assert.deepEqual(view.calls, []);
});

test('source buttons use the current reader or shelf navigation', async t => {
  const rows = turn('a', 'root', 'first', 'answer');
  const pdf = { documentId: 'doc' };
  const shelf = { shelfId: 'library' };
  rows[1].pdfSources = [pdf, shelf];
  const opened = [];
  const view = mount(t, { openId: 'a', treeMessages: [...rootMessages, ...rows],
    readerRef: { getPdfDocumentId: () => 'doc', showPdfSource: source => opened.push(source) },
    openShelfSource: source => opened.push(source),
  });
  await nextTick();
  assert.ok(view.byType('reading-mode'));
  const sources = view.byType('sources');
  assert.equal(sources.props['document-id'], 'doc');
  sources.props.onLocate(pdf);
  sources.props.onLocate(shelf);
  assert.deepEqual(opened, [pdf, shelf]);
  view.props.readerRef = null;
  await nextTick();
  assert.equal(view.byType('reading-mode'), undefined);
});

test('a tree jump shows all five turns, aligns the question and keeps actions and follow-ups on the leaf', async t => {
  const treeMessages = [...rootMessages];
  for (let i = 1; i <= 5; i++) {
    treeMessages.push(...turn(String(i), i === 1 ? 'root' : String(i - 1), 'Q' + i, 'A' + i));
  }
  treeMessages.push(...turn('fork', '2', 'Sibling', 'Other'));
  const view = mount(t, { treeMessages });
  await nextTick();
  Object.assign(view.props, { openId: '5', inlineJump: { questionId: '2' } });
  await nextTick();
  const history = view.find(node => node.props.class === 'inline-history');
  Object.assign(history, { clientHeight: 200, scrollHeight: 1000 });
  const content = history.children[0];
  const questions = content.children.filter(node => node.props.class === 'inline-question');
  assert.deepEqual(questions.map(node => node.children[0].text), ['Q1', 'Q2', 'Q3', 'Q4', 'Q5']);
  assert.equal(view.byText('Sibling'), undefined);
  questions.forEach((node, index) => {
    node.getBoundingClientRect = () => ({ top: 100 + index * 200 - history.scrollTop });
  });
  const resize = view.observers.get(content);
  resize();
  assert.equal(history.scrollTop, 0);
  history.scrollHeight = 400;
  view.props.inlineJump = { questionId: '2' };
  await nextTick();
  assert.equal(history.scrollTop, 200);
  history.scrollHeight = 1200;
  resize();
  assert.equal(history.scrollTop, 200);
  history.scrollTop = 620;
  history.props.onScroll({ currentTarget: history });
  view.props.inlineJump = { questionId: '2' };
  await nextTick();
  assert.equal(history.scrollTop, 200);
  const rows = view.actionRows();
  const copy = '复制 Markdown 原文';
  const remove = '删除本轮对话';
  assert.deepEqual(rows.map(row => row.map(button => button.props['aria-label'])), [
    [copy], [copy], [copy], [copy], [copy], [copy], [copy], [copy],
    [copy, '重新编辑这条消息', remove], [copy, remove],
  ]);
  for (const button of rows.flat()) {
    assert.equal(button.props.title, button.props['aria-label']);
    assert.equal(button.props.class, 'chat-copy-btn');
    assert.equal(button.children[0].type, 'svg');
  }
  window.confirmDelete = () => false;
  await rows.at(-1)[1].props.onClick({});
  assert.deepEqual(view.calls, []);
  window.confirmDelete = () => true;
  await rows.at(-1)[1].props.onClick({});
  assert.deepEqual(view.calls, [['round', '5']]);
  history.scrollTop = 1000;
  history.props.onScroll({ currentTarget: history });
  history.scrollHeight = 1300;
  resize();
  assert.equal(history.scrollTop, 1100);
  view.props.inlineJump = { questionId: '2' };
  await nextTick();
  await view.ask('Q6');
  assert.equal(view.calls.at(-1).parentId, '5');
  assert.equal(history.scrollTop, 1100);
});

test('late diagram layout follows while at the bottom, pauses on upward scroll and resumes', async t => {
  const view = mount(t, { openId: 'a', treeMessages: [...rootMessages, ...turn('a', 'root', 'first', 'answer')] });
  await nextTick();
  const history = view.find(node => node.props.class === 'inline-history');
  Object.assign(history, { clientHeight: 200, scrollHeight: 500, scrollTop: 0 });
  const resize = view.observers.get(history.children[0]);
  resize();
  assert.equal(history.scrollTop, 300);
  history.scrollHeight = 570;
  resize();
  assert.equal(history.scrollTop, 370);
  history.scrollTop = 220;
  history.props.onScroll({ currentTarget: history });
  history.scrollHeight = 650;
  resize();
  assert.equal(history.scrollTop, 220);
  history.scrollTop = 450;
  history.props.onScroll({ currentTarget: history });
  history.scrollHeight = 700;
  resize();
  assert.equal(history.scrollTop, 500);
});

test('index navigation centers and flashes the original quote and keeps branch replies out of the popup', async t => {
  let position, jump, flashed = false;
  const view = mount(t, {
    treeMessages: [...rootMessages, ...turn('a', 'root', '第一问', '回答'),
      ...turn('b', 'a', '分支追问', '分支回答').map(row => ({ ...row, kind: '' }))],
    onLocate: (_, top) => { position = top; },
    onJump: target => { jump = target; },
  });
  await nextTick();
  const rect = { top: 800, bottom: 820, height: 20, width: 60, left: 120 };
  const mark = {
    dataset: { askRoots: '["a"]' }, isConnected: true,
    classList: { toggle() {}, contains: () => true },
    getClientRects: () => [rect], getBoundingClientRect: () => rect,
    animate() { flashed = true; },
  };
  view.props.container.scrollTop = 50;
  view.source.querySelectorAll = () => [mark];
  Object.assign(view.props, { openId: 'a', inlineJump: { questionId: 'a' } });
  await nextTick();
  assert.equal(position, 510);
  assert.ok(flashed);
  assert.ok(view.byText('第一问'));
  assert.equal(view.byText('分支追问'), undefined);
  view.byText('进入已有分支').props.onClick();
  assert.deepEqual(jump, { nodeId: 'b', start: 'a' });
});
