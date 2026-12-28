import assert from 'node:assert/strict';
import test from 'node:test';
import { readFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { build } from 'esbuild';
import { parse, compileScript } from '@vue/compiler-sfc';
import { createRenderer, nextTick } from 'vue';

// Mount the real panel, index, message display and composer together. In
// particular the cancellation button is rendered through InputArea's slot.
async function compilePanel() {
  const vue = pathToFileURL(createRequire(import.meta.url).resolve('vue/dist/vue.runtime.esm-bundler.js')).href;
  const { outputFiles } = await build({
    entryPoints: [fileURLToPath(new URL('../ChatPanel.vue', import.meta.url))],
    bundle: true, write: false, format: 'esm', loader: { '.css': 'empty' },
    plugins: [{ name: 'panel-test', setup(builder) {
      // Match Vite's ?raw import for the sandboxed Mermaid bundle.
      builder.onLoad({ filter: /mermaid\.min\.js$/ }, ({ path }) => ({ contents: readFileSync(path), loader: 'text' }));
      builder.onResolve({ filter: /^vue$/ }, () => ({ path: vue, external: true }));
      builder.onResolve({ filter: /bindings\/hreader\/services\/chat$|^@wailsio\/runtime$/ },
        () => ({ path: 'desktop', namespace: 'mock' }));
      builder.onLoad({ filter: /.*/, namespace: 'mock' }, () => ({ contents:
        'export const Events = { On: () => () => {} }, Clipboard = {}, ChatService = globalThis.panelTestBridge;' }));
      builder.onLoad({ filter: /\.vue$/ }, ({ path }) => {
        if (!/(ChatPanel|InputArea|MessageDisplay|ConversationTree|BranchSwitcher)\.vue$/.test(path)) {
          return { contents: 'export default { render: () => null }' };
        }
        const { descriptor } = parse(readFileSync(path, 'utf8'));
        return { contents: compileScript(descriptor, { id: 'panel', inlineTemplate: true }).content };
      });
    } }],
  });
  return (await import('data:text/javascript;base64,' + Buffer.from(outputFiles[0].text).toString('base64'))).default;
}

function mount(Panel) {
  let focused;
  const create = (type, text = '') => ({
    type, text, children: [], style: {}, props: {}, value: '', scrollTop: 0, clientHeight: 500, scrollHeight: 600,
    classList: { add() {}, remove() {} }, getBoundingClientRect: () => ({ top: 0, bottom: 100 }),
    scrollTo() {}, scrollIntoView() {}, querySelector: () => null, querySelectorAll: () => [],
    focus() { focused = this.type; }, setSelectionRange() {},
  });
  const root = create('root');
  const renderer = createRenderer({
    createElement: create, createText: text => create('#text', text), createComment: () => create('#comment'),
    insertStaticContent(text, parent, anchor) {
      const node = create('#static', text);
      parent.children.splice(anchor ? parent.children.indexOf(anchor) : parent.children.length, 0, node);
      node.parent = parent;
      return [node, node];
    },
    insert(node, parent, anchor) {
      if (node.parent) node.parent.children.splice(node.parent.children.indexOf(node), 1);
      parent.children.splice(anchor ? parent.children.indexOf(anchor) : parent.children.length, 0, node);
      node.parent = parent;
    },
    remove(node) { node.parent.children.splice(node.parent.children.indexOf(node), 1); },
    setText(node, text) { node.text = text; }, setElementText(node, text) { node.text = text; node.children = []; },
    parentNode: node => node.parent, nextSibling: node => node.parent?.children[node.parent.children.indexOf(node) + 1],
    patchProp(node, key, _, value) { node.props[key] = value; if (key === 'value') node.value = value; },
  });
  const app = renderer.createApp(Panel, {
    apiSettings: { profiles: [], selections: { sidebar: {} } }, saveSidebarModel() {}, saveReasoningLevel() {},
  });
  const panel = app.mount(root);
  function find(predicate, node = root) {
    return predicate(node) ? node : node.children.map(child => find(predicate, child)).find(Boolean);
  }
  const by = (key, value) => find(node => node.props[key] === value);
  return { panel, app, find, by, focus: () => focused };
}

test('QA: index → sibling → first answer → branch → cancel by click and by Escape', async t => {
  const turn = (nodeId, parentId) => ['user', 'assistant'].map(role => ({ role, nodeId, parentId, content: role + nodeId }));
  const treeMessages = [...turn('A'), ...turn('B', 'A'), ...turn('C', 'A')];
  const summary = { session_id: 'session', title: 'test', message_count: 6 };
  const detail = id => ({ summary, treeMessages, messages: treeMessages.filter(m => ['A', id].includes(m.nodeId)) });
  const requested = [];
  const globals = {
    requestAnimationFrame: fn => fn(), localStorage: { getItem: () => null },
    panelTestBridge: {
      ListSessions: async () => [summary], LoadSession: async () => detail('B'),
      LoadSessionPath: async (_scope, _path, _session, id) => { requested.push(id); return detail(id); },
    },
  };
  for (const [key, value] of Object.entries(globals)) {
    const previous = Object.getOwnPropertyDescriptor(globalThis, key);
    Object.defineProperty(globalThis, key, { configurable: true, value });
    t.after(() => previous ? Object.defineProperty(globalThis, key, previous) : delete globalThis[key]);
  }
  const view = mount(await compilePanel());
  t.after(() => view.app.unmount());
  const flush = async () => { await new Promise(resolve => setImmediate(resolve)); await nextTick(); };
  await view.panel.loadSession('session');
  await flush();
  const { by } = view;
  const trigger = by('aria-label', '会话索引');
  assert.equal(trigger.parent.parent.props.class, 'chat-header-actions');
  trigger.props.onClick();
  await flush();
  const branch = by('aria-label', '展开分支：userC，1 轮');
  assert.equal(branch.props['aria-expanded'], false);
  branch.props.onClick();
  await flush();
  by('aria-label', '分支：userC').props.onClick();
  await flush();
  const input = by('class', 'chat-input');
  input.props.onInput({ target: { value: 'saved C' } });
  for (const method of ['click', 'Escape']) {
    assert.ok(by('data-node-id', 'C'));
    by('aria-label', '从此处分支').props.onClick();
    await flush();
    assert.equal(view.focus(), 'textarea');
    assert.equal(input.value, '');
    assert.equal(by('data-node-id', 'C'), undefined);
    const cancel = by('aria-label', '取消并返回原路径');
    assert.equal(cancel.props.disabled, false);
    if (method === 'click') cancel.props.onClick({ stopPropagation() {} });
    else by('class', 'chat-body').props.onKeydown({ key: 'Escape' });
    await flush();
    assert.equal(by('aria-label', '取消并返回原路径'), undefined);
    assert.equal(input.value, 'saved C');
    assert.ok(by('data-node-id', 'C'));
    assert.equal(by('data-node-id', 'B'), undefined);
  }
  assert.deepEqual(requested, ['C', 'A', 'A']);
});
