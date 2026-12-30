import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { pathToFileURL } from 'node:url';
import { createRenderer, h, nextTick, reactive, toRaw } from 'vue';
import { compileScript, compileStyle, parse } from '@vue/compiler-sfc';
import { setToastInstance } from '../../../composables/useToast.js';

const require = createRequire(import.meta.url);
const file = new URL('./ConversationTree.vue', import.meta.url);
const { descriptor, errors } = parse(readFileSync(file, 'utf8'));
assert.deepEqual(errors, []);
const script = compileScript(descriptor, { id: 'tree', inlineTemplate: true }).content
  .replace(/from (['"])vue\1/g, `from '${pathToFileURL(require.resolve('vue/dist/vue.runtime.esm-bundler.js')).href}'`)
  .replace('../../../composables/useToast.js', new URL('../../../composables/useToast.js', file).href);
const Tree = (await import(`data:text/javascript;base64,${Buffer.from(script).toString('base64')}`)).default;

function mount(t, initial) {
  const props = reactive(initial);
  const events = [];
  const scrolled = [];
  const create = (type, text = '') => ({
    type, text, children: [], props: {},
    querySelector(selector) {
      return findAll(node => node.props.class?.split(' ').includes(selector.slice(1)), this)[0];
    },
    scrollIntoView(options) { scrolled.push({ node: toRaw(this), options }); },
    contains(target) { return findAll(node => node === target, this).length > 0; },
    focus() {},
  });
  const root = create('root');
  const renderer = createRenderer({
    createElement: create,
    createText: text => create('#text', text),
    createComment: text => create('#comment', text),
    insert(node, parent, anchor) {
      if (node.parent) node.parent.children.splice(node.parent.children.indexOf(node), 1);
      const index = anchor ? parent.children.indexOf(anchor) : parent.children.length;
      parent.children.splice(index, 0, node);
      node.parent = parent;
    },
    remove(node) { node.parent.children.splice(node.parent.children.indexOf(node), 1); },
    setText(node, text) { node.text = text; },
    setElementText(node, text) { node.text = text; node.children = []; },
    parentNode: node => node.parent,
    nextSibling: node => node.parent?.children[node.parent.children.indexOf(node) + 1] || null,
    patchProp(node, key, _, value) { node.props[key] = value; },
  });
  const app = renderer.createApp({
    render: () => h(Tree, {
      ...props,
      onJump: id => events.push(['jump', id]),
      onBranch: id => events.push(['branch', id]),
      onRemove: id => events.push(['remove', id]),
    }),
  });
  app.mount(root);
  t.after(() => app.unmount());
  function findAll(predicate, node = root) {
    return [
      ...(predicate(node) ? [node] : []),
      ...node.children.flatMap(child => findAll(predicate, child)),
    ];
  }
  const byClass = name => findAll(node => node.props.class?.split(' ').includes(name));
  return { props, events, scrolled, byClass, trigger: () => byClass('index-trigger')[0], rows: () => byClass('index-row') };
}

function question(nodeId, parentId = '', extra = {}) {
  return { role: 'user', nodeId, parentId, content: nodeId, ...extra };
}

test('scoped theme styles compile', () => {
  const style = compileStyle({ source: descriptor.styles[0].content, filename: file.pathname, id: 'data-v-tree', scoped: true });
  assert.deepEqual(style.errors, []);
});

test('one row per turn, ordered by ancestry, with distinct current and active markers', async t => {
  const fullQuestion = '这段推导使用了哪些假设？'.repeat(20);
  const view = mount(t, {
    messages: [
      question('B', 'A'), question('C', 'B'), question('F', 'B', { content: fullQuestion }),
      question('G', 'F'), question('H', 'B', { kind: 'inline', quote: '假设' }),
      { role: 'assistant', nodeId: 'B', parentId: 'A', content: '回答' },
      question('A'), question('orphan', 'missing'), question('gone', 'A'),
      question('child', 'gone'), { role: 'assistant', nodeId: 'gone', deleted: true },
    ],
    activeId: 'G', currentId: 'B',
  });
  assert.equal(view.rows().length, 0);
  view.trigger().props.onClick();
  await nextTick();
  assert.deepEqual(view.byClass('question').map(node => node.props.title), ['A', 'B', fullQuestion, 'G', 'C']);
  assert.deepEqual(view.byClass('fold').map(n => n.props['aria-expanded']), [true, false]);
  assert.equal(view.byClass('fold')[0].props.title, fullQuestion);
  assert.equal(view.byClass('fold')[1].props.title, '假设');
  view.byClass('fold')[1].props.onClick();
  await nextTick();
  assert.deepEqual(view.byClass('question').map(node => node.props.title), ['A', 'B', fullQuestion, 'G', 'H', 'C']);
  assert.deepEqual(view.rows().map(row => row.props.class.includes('active')), [true, true, true, true, false, false]);
  assert.equal(view.byClass('current')[0], view.rows()[1]);
  assert.equal(view.byClass('inline')[0], view.rows()[4]);
  assert.equal(view.byClass('remove').length, 5);
  view.byClass('question')[4].props.onClick();
  await nextTick();
  assert.deepEqual(view.events, [['jump', 'H']]);
  view.trigger().props.onClick();
  await nextTick();
  view.byClass('action')[0].props.onClick();
  assert.deepEqual(view.events, [['jump', 'H'], ['branch', 'A']]);
});

test('stable numbered spine, single inline heading and independent jumps for all questions', async t => {
  const view = mount(t, {
    messages: [
      question('A'), question('B', 'A'), question('F', 'A'), question('G', 'F'),
      question('H', 'B', { kind: 'inline', quote: 'Softmax 饱和' }),
      question('I', 'H', { kind: 'inline', quote: 'Softmax 饱和' }), question('C', 'B'),
    ],
    activeId: 'C', currentId: 'B',
  });
  const spine = () => view.byClass('main').map(row => [row.querySelector('.marker-number').text, row.children[0].props.title]);
  const main = [['1', 'A'], ['2', 'B'], ['3', 'C']];
  view.trigger().props.onClick();
  await nextTick();
  assert.deepEqual(spine(), main);
  assert.equal(view.rows().length, 3);
  assert.deepEqual(view.byClass('fold').map(n => n.props['aria-label']), ['展开分支：F，2 轮', '展开原地问：Softmax 饱和，2 轮']);
  for (const fold of view.byClass('fold')) fold.props.onClick();
  await nextTick();
  assert.deepEqual(spine(), main);
  assert.equal(view.byClass('marker-number').length, 3);
  assert.equal(view.byClass('group-type').length, 2);
  assert.deepEqual(view.byClass('question').map(n => n.props.title), ['A', 'F', 'G', 'B', 'H', 'I', 'C']);
  for (const id of ['H', 'I', 'F', 'G']) {
    view.byClass('question').find(n => n.props.title === id).props.onClick();
    await nextTick();
    assert.deepEqual(view.events.at(-1), ['jump', id]);
    view.trigger().props.onClick();
    await nextTick();
  }
  view.props.activeId = 'G';
  view.props.currentId = 'F';
  await nextTick();
  assert.deepEqual(spine(), main);
  assert.deepEqual(view.byClass('fold').map(n => n.props['aria-expanded']), [true, false]);
  assert.equal(view.byClass('current')[0].children[0].props.title, 'F');
});

test('nested groups count descendants and reveal the current turn after navigation', async t => {
  const view = mount(t, {
    messages: [question('A'), question('B', 'A'), question('F', 'A'), question('G', 'F'),
      question('H', 'F'), question('I', 'H'), question('J')],
    activeId: 'B',
  });
  view.trigger().props.onClick();
  await nextTick();
  assert.deepEqual(view.byClass('count').map(n => n.text), ['4 轮', '1 轮']);
  view.byClass('fold')[0].props.onClick();
  await nextTick();
  assert.deepEqual(view.byClass('count').map(n => n.text), ['4 轮', '2 轮', '1 轮']);
  view.byClass('fold')[0].props.onClick();
  await nextTick();
  assert.equal(view.rows().length, 2);
  view.props.activeId = 'I';
  view.props.currentId = 'H';
  await nextTick();
  await nextTick();
  assert.deepEqual(view.byClass('fold').map(n => n.props['aria-expanded']), [true, true, false]);
  assert.equal(view.scrolled.at(-1).node.children[0].props.title, 'H');
  assert.equal(view.byClass('terminal')[0].children[0].props.title, 'I');
});

test('hover opens, pinning survives mouse leave, navigation reveals the current turn', async t => {
  const view = mount(t, { messages: [question('A'), question('B', 'A'), question('C', 'B')], currentId: 'A' });
  const container = view.byClass('conversation-index')[0];
  container.props.onMouseenter();
  await nextTick();
  assert.equal(view.rows().length, 3);
  view.trigger().props.onClick();
  container.props.onMouseleave();
  await nextTick();
  assert.equal(view.trigger().props['aria-pressed'], true);
  assert.equal(view.scrolled[0].node.props.class, view.rows()[0].props.class);
  assert.equal(view.byClass('fold').length, 0);
  view.props.currentId = 'C';
  await nextTick();
  await nextTick();
  assert.equal(view.rows().length, 3);
  assert.equal(view.byClass('current')[0], view.rows()[2]);
  assert.equal(view.scrolled.at(-1).node.props.class, view.rows()[2].props.class);
  assert.equal(view.scrolled.at(-1).options.block, 'nearest');
  view.trigger().props.onClick();
  await nextTick();
  assert.equal(view.rows().length, 0);
});

test('hover closes after a delay and Escape dismisses a pinned tree', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const view = mount(t, { messages: [question('A')] });
  const container = view.byClass('conversation-index')[0];
  container.props.onMouseenter();
  await nextTick();
  container.props.onMouseleave();
  t.mock.timers.tick(100);
  container.props.onMouseenter();
  t.mock.timers.tick(300);
  await nextTick();
  assert.equal(view.rows().length, 1);
  container.props.onMouseleave();
  t.mock.timers.tick(300);
  await nextTick();
  assert.equal(view.rows().length, 0);
  view.trigger().props.onClick();
  await nextTick();
  container.props.onKeydown({ key: 'Escape', stopPropagation() {} });
  await nextTick();
  assert.equal(view.rows().length, 0);
  assert.equal(view.trigger().props['aria-pressed'], false);
});

test('branch removal is anchored and only emits a live node ID after confirmation', async t => {
  const view = mount(t, { messages: [question('A'), question('B', 'A'), question('C', 'B')] });
  view.trigger().props.onClick();
  await nextTick();
  let settle;
  let options;
  setToastInstance({ show: value => {
    options = value;
    return new Promise(resolve => { settle = resolve; });
  } });
  t.after(() => setToastInstance(null));
  const remove = view.byClass('remove')[0];
  const click = () => remove.props.onClick({ currentTarget: remove, detail: 1, clientX: 12, clientY: 20 });
  const cancelled = click();
  assert.equal(options.danger, true);
  assert.equal(options.anchor.trigger, remove);
  assert.deepEqual(options.anchor.pointer, { x: 12, y: 20 });
  assert.match(options.message, /B.*后续对话/);
  settle(false);
  await cancelled;
  assert.deepEqual(view.events, []);
  const confirmed = click();
  settle(true);
  await confirmed;
  assert.deepEqual(view.events, [['remove', 'B']]);
  await nextTick();
  view.trigger().props.onClick();
  await nextTick();
  const stale = view.byClass('remove')[0].props.onClick({ detail: 0, currentTarget: remove });
  view.props.messages[1].deleted = true;
  settle(true);
  await stale;
  assert.deepEqual(view.events, [['remove', 'B']]);
  assert.equal(view.rows().length, 1);
});

test('main numbering resizes the whole column at digit boundaries, ignoring side turns', async t => {
  const view = mount(t, { messages: [question('1')] });
  view.trigger().props.onClick();
  for (const [count, width, height] of [[9, 20, 20], [10, 24, 24], [99, 24, 24],
    [100, 30, 24], [999, 30, 24], [1000, 36, 24], [1, 20, 20]]) {
    view.props.messages = Array.from({ length: count }, (_, i) => question(String(i + 1), i ? String(i) : ''));
    view.props.messages.push(question('side', '1', { kind: 'inline' }));
    await nextTick();
    const style = view.byClass('index-list')[0].props.style;
    assert.equal(style['--marker-width'], width + 'px');
    assert.equal(style['--marker-height'], height + 'px');
    assert.equal(view.byClass('marker-number').at(-1).text, String(count));
  }
});

test('promoted inline question has distinct source and branch entries sharing one record', async t => {
  const view = mount(t, { messages: [question('A'), question('I', 'A', { kind: 'inline' }),
    question('B', 'I')], activeId: 'B', currentId: 'B' });
  view.trigger().props.onClick();
  await nextTick();
  assert.deepEqual(view.byClass('fold').map(n => n.props['aria-expanded']), [false, true]);
  view.byClass('fold')[0].props.onClick();
  await nextTick();
  assert.deepEqual(view.byClass('question').map(n => n.props.title), ['A','I','I','B']);
  assert.equal(view.byClass('remove').length, 2);
  view.byClass('question')[2].props.onClick();
  assert.deepEqual(view.events.at(-1), ['jump', { nodeId: 'B', start: 'I' }]);
  view.trigger().props.onClick();
  await nextTick();
  view.byClass('question')[1].props.onClick();
  assert.deepEqual(view.events.at(-1), ['jump', 'I']);
});
