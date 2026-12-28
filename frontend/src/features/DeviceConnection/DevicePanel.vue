<script setup>
import { ref, watch, computed } from 'vue'
import { BookService } from "../../../bindings/hreader/services/book"
import { state, error, api, run, syncDevice } from './devices'
const name = ref(''), port = ref(0), publicAccess = ref(false)
const host = ref(''), target = ref(19132), editing = ref('')
const connecting = ref(false)
const defaults = ref(null), updatingDefault = ref(false)
const defaultLabel = { on: '开启', off: '关闭', pending: '待核对', unknown: '状态未知', unsupported: '版本不支持', offline: '离线', repair: '配对记录较旧' }
// Device discovery polls every 800 ms. Reuse the displayed status between
// checks, and refresh immediately after a connection or preview changes.
let nextCheck = 0
let checkingDefault = false
let revision = 0
async function checkDefault(id) {
  if (!id || checkingDefault || updatingDefault.value || syncDevice.value === id || Date.now() < nextCheck) return
  const request = revision
  checkingDefault = true
  try {
    const status = await api.DefaultSyncStatus(id)
    if (request === revision) {
      defaults.value = status
      nextCheck = Date.now() + (status.PendingUnknown || status.Peer === 'unknown' ? 1500 : 5000)
    }
  } catch {
    if (request === revision) defaults.value = null
  } finally {
    checkingDefault = false
    if (request !== revision) void checkDefault(editing.value)
  }
}
function invalidateDefault() {
  revision++
  nextCheck = 0
}
watch([editing, () => state.value.online?.[editing.value], syncDevice], ([id], [previous]) => {
  invalidateDefault()
  if (id !== previous) defaults.value = null
  void checkDefault(id)
})
watch(state, () => { void checkDefault(editing.value) })
async function disableDefault(id) {
  updatingDefault.value = true
  invalidateDefault()
  await run(() => api.DisableDefaultSync(id), '已关闭本机默认同步')
  updatingDefault.value = false
  await checkDefault(editing.value)
}
watch(() => state.value.name, () => {
  name.value = state.value.name
  port.value = state.value.port
  publicAccess.value = state.value.public
}, { immediate: true })
const nearby = computed(() => Object.entries(state.value.nearby || {}).filter(([addr]) =>
  !Object.values(state.value.peers).some(peer => peer.Address === addr || peer.Public === addr)))
function connectionLabel(connection) {
  const route = connection.Local ? '局域网' : '公网'
  return route + ' · ' + connection.Address + (connection.Incoming ? '（对方发起）' : '')
}
function split(addr) {
  const i = addr.lastIndexOf(':')
  return [addr.slice(0,i), Number(addr.slice(i+1))]
}
async function connect(h,p,manual = false) {
  connecting.value = true
  await run(() => manual ? api.ConnectManual(h,p) : api.Connect(h,p))
  connecting.value = false
}
const sources = ref([])
async function manage(id) {
  editing.value = editing.value === id ? '' : id
  sources.value=[]
  if(editing.value) await run(async()=>{sources.value=(await BookService.GetLibraryList()).entries.filter(e=>e.kind!=='pending')})
}
async function remove(id) {
  if (await run(() => api.Update(id,'',0,true),'已解除配对')) editing.value = ''
}
</script>
<template>
  <section class="devices">
    <p v-if="error" role="alert">{{ error }}</p>
    <template v-if="state.name">
      <h4>本机设备</h4>
      <form @submit.prevent="run(() => api.Configure(name,port,publicAccess),'已保存设备设置')">
        <input v-model.trim="name" aria-label="设备名称" placeholder="设备名称" required>
        <input type="number" v-model.number="port" aria-label="监听端口" min="1" max="65535" required>
        <button>保存</button>
      </form>
      <label><input type="checkbox" v-model="publicAccess"> 允许公网连接</label>
      <p>默认仅接受局域网和本机连接。公网访问可能需要配置端口转发。</p>
      <label>
        <input type="checkbox" :checked="state.periodicSyncChecks"
          @change="run(() => api.ConfigurePeriodicSyncChecks($event.target.checked))">
        为已开启默认同步的设备定期补查更新
      </label>
      <h4>附近设备 <button @click="run(api.Refresh)">刷新</button></h4>
      <p v-if="state.warning">{{ state.warning }}</p>
      <p v-else-if="!nearby.length">暂未发现新设备，可手动输入地址。</p>
      <div class="row" v-for="[addr,label] in nearby" :key="addr">
        <span>{{ label }}<small>{{ addr }}</small></span>
        <button :disabled="connecting" @click="connect(...split(addr))">配对</button>
      </div>
      <h4>已配对设备</h4>
      <p v-if="!Object.keys(state.peers).length">暂无配对设备</p>
      <div v-for="(peer,id) in state.peers" :key="id">
        <div class="row">
          <span>{{ peer.Name }}
            <small v-if="state.connections?.[id]">{{ connectionLabel(state.connections[id]) }}</small>
          </span>
          <b :class="{up:state.online[id]}">{{ state.online[id]?'已连接':'离线' }}</b>
          <button v-if="state.preview?.[id]" @click="syncDevice = id">同步预览</button>
          <button @click="manage(id)">管理</button>
        </div>
        <template v-if="editing===id">
          <p>共享给此设备的书库 · 对方可阅读和下载 PDF，已下载的副本会保留。</p>
          <p v-if="state.online[id] && !state.libraries?.[id]">对方需升级 H-Reader 才能访问书库。</p>
          <div v-for="entry in sources" :key="entry.id">
          <label style="display:block" :title="entry.path">
            <input type="checkbox" :checked="!peer.Excluded?.split(',').includes(entry.id)"
              @change="run(()=>api.ShareLibrary(id,entry.id,$event.target.checked))">
            {{entry.name}} · {{entry.kind==='zotero'?'Zotero':entry.path}}
          </label>
          <label v-if="!peer.Excluded?.split(',').includes(entry.id)">AI 会话
            <select :value="peer.Chats?.split(',').find(x=>x.startsWith(entry.id+':'))?.split(':')[1] || ''"
              @change="run(()=>api.ShareChats(id,entry.id,$event.target.value))">
              <option value="">不共享</option><option value="read">只读</option><option value="write">查看与续聊</option>
            </select>
          </label>
          </div>
          <p>允许续聊后，对方可将历史和资料发送给其所选模型，并可新建会话、追加回答和改标题。</p>
          <p v-if="defaults">默认同步 · 本机{{ defaultLabel[defaults.Local] }} · 对方{{ defaultLabel[defaults.Peer] }}</p>
          <p v-if="defaults?.Peer === 'repair'">配对记录较旧，请重新配对以启用默认同步。</p>
          <p v-if="defaults?.PendingUnknown">暂时无法核对待处理配置，稍后自动重试。</p>
          <p v-else-if="defaults?.Pending">
            {{ defaults.Pending }} 项配置待处理
            <button :disabled="!state.preview?.[id]" @click="syncDevice = id">处理配置冲突</button>
          </p>
          <button v-if="defaults && defaults.Local !== 'off'" :disabled="updatingDefault" @click="disableDefault(id)">关闭默认同步</button>
          <p v-if="peer.Public">已保存的公网入口　{{ peer.Public }}（{{ state.publicStatus?.[id] || '本次启动尚无连接结果' }}）</p>
          <p v-if="peer.Address">已保存的局域网地址　{{ peer.Address }}</p>
          <button class="danger" @click="remove(id)">解除配对</button>
        </template>
      </div>
      <h4>手动连接</h4>
      <form @submit.prevent="connect(host,target,true)">
        <input v-model.trim="host" placeholder="IP 地址或域名" required aria-label="IP 地址或域名">
        <input type="number" v-model.number="target" placeholder="端口" min="1" max="65535" required aria-label="目标端口">
        <button :disabled="connecting">{{ connecting?'连接中':'连接' }}</button>
      </form>
    </template>
  </section>
</template>
<style scoped>
.devices {color:#293951;font-size:14px;overflow-wrap:anywhere}
h4,.row,form {display:flex;align-items:center;gap:10px;justify-content:space-between;margin:10px 0}
h4:not(:first-of-type) {border-top:1px solid #e2e8f1;padding-top:15px;margin-top:16px}
input:not([type=checkbox]),button {border-radius:8px;padding:8px 10px;border:1px solid #d5dfea;font:inherit;background:white;color:inherit}
input:first-child:not([type=checkbox]),span {flex:1;min-width:0}
input[type=number] {width:80px}
button {cursor:pointer;background:#edf4ff;color:#225bbf}
button:hover {background:#dbe9ff}
p,small,b {display:block;font-size:13px;color:#687a91;margin:6px 0;font-weight:400}
.up {color:#087557}
.danger,[role=alert] {color:#b43838}
</style>
