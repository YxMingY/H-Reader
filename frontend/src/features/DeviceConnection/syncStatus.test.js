import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { compileScript, parse } from '@vue/compiler-sfc'
import { createRenderer, nextTick, ref, shallowRef } from 'vue'

// Render the actual panel and dialog with isolated device state and no Wails calls.
let mountID = 0
async function mount(t, name, api, props = {}) {
  const { descriptor } = parse(readFileSync(new URL(name, import.meta.url), 'utf8'))
  const code = compileScript(descriptor, { id: 'sync-status', inlineTemplate: true }).content
    .replaceAll(/from ['"]vue['"]/g, `from '${import.meta.resolve('vue')}'`)
    .replace(/import (\{[^}]+\}) from '.\/devices'/, 'const $1 = globalThis.testDevices')
    .replace('import { BookService } from "../../../bindings/hreader/services/book"', 'const BookService = globalThis.testDevices.books')
    .replace("import SyncPreview from './SyncPreview.vue'", 'const SyncPreview = { render: () => null }')
    .replace("import { Events } from '@wailsio/runtime'", 'const Events = globalThis.testDevices.events')
  const state = shallowRef({ name: 'A', peers: { b: { Name: 'B' } }, online: { b: true } })
  const syncDevice = ref('')
  const listeners = new Map()
  const events = { On(name, listener) {
    listeners.set(name, listener)
    return () => listeners.delete(name)
  } }
  const notice = ref('')
  const show = text => { notice.value = text }
  const books = { GetLibraryList: async () => ({entries:[{id:'library-a',kind:'folder',name:'Test PDF',path:'/test'}]}) }
  globalThis.testDevices = { api, books, run: action => action(), state, syncDevice, error: ref(''), events, notice, show, poll: async () => {} }
  const component = await import('data:text/javascript;base64,' + Buffer.from(code + `\n// mount ${++mountID}`).toString('base64'))
  delete globalThis.testDevices
  const node = (text = '') => ({ text, children: [], focus() {}, addEventListener() {} })
  const body = node()
  const renderer = createRenderer({
    querySelector: () => body,
    createElement: () => node(), createText: node, createComment: () => node(),
    insert(el, parent, anchor) {
      parent.children.splice(anchor ? parent.children.indexOf(anchor) : parent.children.length, 0, el)
      el.parent = parent
    },
    remove(el) { el.parent.children.splice(el.parent.children.indexOf(el), 1) },
    parentNode: el => el.parent,
    nextSibling: el => el.parent.children[el.parent.children.indexOf(el) + 1],
    patchProp(el, key, _, value) { el[key] = value },
    setElementText(el, text) { el.text = text },
    setText(el, text) { el.text = text },
  })
  const app = renderer.createApp(component.default, props)
  const previous = globalThis.document
  globalThis.document = { activeElement: null }
  t.after(() => { app.unmount(); globalThis.document = previous })
  app.mount(body)
  const all = el => [el, ...el.children.flatMap(all)]
  return { state, syncDevice, body, click: text => all(body).find(el => el.text === text).onClick(),
    text: () => all(body).map(el => el.text).join(''),
    emit: (name, data) => listeners.get(name)({ data }) }
}

test('状态读取失败时保留确认结果，重查只读取待处理项', async t => {
  let reads = 0
  const view = await mount(t, 'SyncPreview.vue', {
    PendingSync: async () => ({ ID: 'round', Local: 'confirmed', Peer: 'confirmed', PendingUnknown: true }),
    DefaultSyncStatus: async () => {
      if (++reads === 1) throw new Error('offline')
      return { Pending: 1 }
    },
  })
  view.syncDevice.value = 'b'
  await nextTick()
  await nextTick()
  assert.match(view.text(), /暂时无法核对/)
  assert.doesNotMatch(view.text(), /两台设备已完成同步|继续未完成/)
  await view.click('重新核对')
  assert.match(view.text(), /暂时无法核对/)
  await view.click('重新核对')
  await nextTick()
  assert.match(view.text(), /部分完成，还有 1 项配置待处理/)
  assert.equal(reads, 2)
})

test('管理面板复用状态，预览期间暂停查询，关闭后重新读取', async t => {
  let reads = 0
  const view = await mount(t, 'DevicePanel.vue', {
    DefaultSyncStatus: async () => { reads++; return { Local: 'on', Peer: 'on' } },
  })
  view.click('管理')
  await nextTick()
  for (const [id, expected] of [['', 1], ['b', 1], ['b', 1], ['', 2]]) {
    view.syncDevice.value = id
    view.state.value = { ...view.state.value }
    await nextTick()
    assert.equal(reads, expected)
  }
})

test('自动同步提示区分确认完成、部分完成和待处理状态未知', async t => {
  let successes = 0
  const view = await mount(t, 'PairDialog.vue', {}, { onAutoSynced: () => successes++ })
  view.emit('sync:auto-result', { Peer: 'b', Pending: 0 })
  await nextTick()
  assert.equal(successes, 1)
  assert.equal(view.text(), '')
  view.emit('sync:auto-result', { Peer: 'b', Pending: 0, PendingUnknown: true })
  await nextTick()
  assert.match(view.text(), /与 B 的同步已确认，待处理状态暂时未知/)
  assert.doesNotMatch(view.text(), /完成同步/)
  view.emit('sync:auto-result', { Peer: 'b', Pending: 1 })
  await nextTick()
  assert.match(view.text(), /与 B 的同步部分完成，1 项配置待处理/)
  view.emit('sync:auto-result', { Peer: 'b', Pending: 0 })
  await nextTick()
  assert.equal(successes, 2)
  assert.doesNotMatch(view.text(), /已与 B 完成同步/)
  assert.match(view.text(), /1 项配置待处理/)
})

test('设置齿轮只统计已连接的配对设备，动画期间可点击，断线后更新', async t => {
  let clicks = 0, finished = 0
  const view = await mount(t, 'SettingsButton.vue', {}, {
    syncFeedback: true, onClick: () => clicks++, onFeedbackEnd: () => finished++,
  })
  const button = view.body.children[0]
  const gear = button.children[0]
  assert.equal(button.title, '设置 · 已连接 1 台设备')
  assert.match(gear.class, /online/)
  assert.match(gear.class, /sync-feedback/)
  button.onClick()
  assert.equal(clicks, 1)
  view.state.value = { peers: { a: {}, b: {} }, online: { a: true, b: true, unknown: true } }
  await nextTick()
  assert.equal(button.title, '设置 · 已连接 2 台设备')
  view.state.value = { peers: { a: {}, b: {} }, online: {} }
  await nextTick()
  assert.doesNotMatch(gear.class, /online/)
  assert.equal(button.title, '设置 · 已连接 0 台设备')
  gear.onAnimationend()
  assert.equal(finished, 1)
})

for (const [peer, expected] of [
  ['repair', '配对记录较旧，请重新配对以启用默认同步'],
  ['unsupported', '对方版本不支持'],
  ['offline', '对方离线'],
  ['unknown', '对方状态未知'],
  ['on', '对方开启'],
]) {
  test(`设备管理显示默认同步状态 ${peer}`, async t => {
    // Each mount loads its own module and synthetic connection state.
    const view = await mount(t, 'DevicePanel.vue', {
      DefaultSyncStatus: async () => ({ Local: 'off', Peer: peer }),
    })
    if (peer === 'offline') view.state.value = { ...view.state.value, online: {} }
    view.click('管理')
    await nextTick()
    await nextTick()
    assert.match(view.text(), new RegExp(expected))
    if (peer !== 'repair') assert.doesNotMatch(view.text(), /请重新配对/)
  })
}

test('书库授权只修改当前管理的设备和书库', async t => {
  let grant
  const view = await mount(t,'DevicePanel.vue',{
    DefaultSyncStatus: async () => ({ Local:'off', Peer:'off' }),
    ShareLibrary: async (...args) => { grant=args },
  })
  await view.click('管理')
  await nextTick()
  const walk = el => [el,...el.children.flatMap(walk)]
  const checkbox = walk(view.body).find(el=>el.parent?.children.some(node=>node.text.includes('Test PDF')) && el.onChange)
  assert.ok(checkbox)
  assert.equal(grant,undefined)
  view.state.value = {...view.state.value, peers:{b:{Name:'B',Shared:'older-library'}}}
  await nextTick()
  assert.equal(checkbox.checked,true)
  view.state.value = {...view.state.value, peers:{b:{Name:'B',Excluded:'library-a'}}}
  await nextTick()
  assert.equal(checkbox.checked,false)
  await checkbox.onChange({target:{checked:true}})
  assert.deepEqual(grant,['b','library-a',true])
})
