<script setup>
import { ref, watch, computed } from 'vue'
import { state, error, api, run } from './devices'
const name = ref(''), port = ref(0), publicAccess = ref(false)
const host = ref(''), target = ref(''), editing = ref(''), address = ref(''), remotePort = ref('')
const connecting = ref(false)
watch(() => state.value.name, () => {
  name.value = state.value.name
  port.value = state.value.port
  publicAccess.value = state.value.public
}, { immediate: true })
const nearby = computed(() => Object.entries(state.value.nearby || {}).filter(([addr]) =>
  !Object.values(state.value.peers).some(peer => peer.Address === addr || peer.Public === addr)))
function split(addr) {
  const i = addr.lastIndexOf(':')
  return [addr.slice(0,i), Number(addr.slice(i+1))]
}
async function connect(h,p) {
  connecting.value = true
  await run(() => api.Connect(h,p))
  connecting.value = false
}
function manage(id, peer) {
  editing.value = editing.value === id ? '' : id
  const [h,p] = split(peer.Public || peer.Address)
  address.value = peer.Public ? h : ''
  remotePort.value = p
}
async function update(id, remove) {
  if (await run(() => api.Update(id,address.value.trim(),Number(remotePort.value),remove),remove?'已解除配对':'已保存公网地址')) editing.value = ''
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
          <span>{{ peer.Name }}<small>{{ peer.Public || peer.Address }}</small></span>
          <b :class="{up:state.online[id]}">{{ state.online[id]?'已连接':'离线' }}</b>
          <button @click="manage(id,peer)">管理</button>
        </div>
        <template v-if="editing===id">
          <p>优先连接公网地址，留空可清除。</p>
          <form @submit.prevent="update(id,false)">
            <input v-model="address" placeholder="公网 IP 或域名" aria-label="公网地址">
            <input type="number" v-model.number="remotePort" min="1" max="65535" :required="!!address" aria-label="公网端口">
            <button>保存</button>
          </form>
          <button class="danger" @click="update(id,true)">解除配对</button>
        </template>
      </div>
      <h4>手动连接</h4>
      <form @submit.prevent="connect(host,target)">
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
