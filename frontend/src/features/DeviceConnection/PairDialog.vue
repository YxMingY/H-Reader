<script setup>
import SyncPreview from './SyncPreview.vue'
import { Events } from '@wailsio/runtime'
import AccessOptions from './AccessOptions.vue'
import { BookService } from "../../../bindings/hreader/services/book"
import { ref, watch, computed, onMounted, onUnmounted } from 'vue'
import { api, notice, poll, run, show, state } from './devices'
const emit = defineEmits(['auto-synced'])
const request = computed(() => state.value.pending)
const sources = ref([])
const access = ref(null)
const loadingError = ref('')
const deciding = ref(false)
const now = ref(Date.now())
watch(() => request.value?.Token, async token => {
  access.value = null
  sources.value = []
  loadingError.value = ''
  if (!token) return
  try {
    const list = await BookService.GetLibraryList()
    if (request.value?.Token !== token) return
    sources.value = list.entries.filter(e => ['folder', 'zotero'].includes(e.kind))
    access.value = { libraries: sources.value.map(e => e.id), allow: true, auto: true }
  } catch (err) {
    if (request.value?.Token === token) loadingError.value = String(err)
  }
}, { immediate: true })
let timer, stopped = false
async function refresh() {
  await poll()
  now.value = Date.now()
  if (!stopped) timer = setTimeout(refresh, request.value ? 300 : 800)
}
let stopResults
onMounted(() => {
  void refresh()
  stopResults = Events.On('sync:auto-result', ({ data }) => {
    const device = state.value.peers?.[data.Peer]?.Name || '另一台设备'
    if (data.PendingUnknown) show(`与 ${device} 的同步已确认，待处理状态暂时未知。`)
    else if (data.Pending) show(`与 ${device} 的同步部分完成，${data.Pending} 项配置待处理。`)
    else emit('auto-synced')
  })
})
onUnmounted(() => { stopped = true; clearTimeout(timer); stopResults?.() })
async function decide(yes) {
  const token = request.value.Token
  const { libraries, allow, auto } = access.value || {}
  deciding.value = true
  if (await run(() => api.Decide(token, yes, yes ? libraries : [], yes && allow, yes && auto))) await poll()
  deciding.value = false
}
</script>
<template>
  <SyncPreview />
  <Teleport to="body">
    <div v-if="request" class="pair-mask">
      <div role="dialog" aria-modal="true" aria-label="确认设备配对" class="pair-box">
        <h3>与 {{ request.Name }} 配对</h3>
        <p>请核对两台设备上的验证码，只有完全一致时才在双方确认。</p>
        <strong>{{ request.Code }}</strong>
        <p v-if="!request.Consent">对方版本较旧，升级后才能使用共享和同步。</p>
        <AccessOptions v-if="access" :sources="sources" :access="access" :disabled="request.Confirmed || deciding"
          @change="access = $event" />
        <p v-else role="status">{{ loadingError || '正在读取书库…' }}</p>
        <p>配对后可在设备管理中修改授权。</p>
        <p v-if="notice" role="alert">{{ notice }}</p>
        <footer>
          <button @click="decide(false)">拒绝</button>
          <button :disabled="!access || request.Confirmed || deciding" @click="decide(true)">{{ request.Confirmed ? '等待对方确认' : '确认配对' }} · {{ Math.max(0, Math.ceil((request.Expires - now) / 1000)) }} 秒</button>
        </footer>
      </div>
    </div>
    <div v-else-if="notice" role="status" class="device-toast">{{ notice }}</div>
  </Teleport>
</template>
<style scoped>
.pair-mask,.device-toast {position:fixed;z-index:100000; font:14px/1.6 system-ui;overflow-wrap:anywhere}
.pair-mask {inset:0;background:var(--overlay);display:grid;place-items:center}
.pair-box {width:min(460px,80vw);max-height:84vh;overflow:auto;padding:24px;border-radius:18px;background:var(--surface);color:var(--text-primary);box-shadow:0 14px 50px #152b4830}
h3 {margin:0}
p {color:var(--text-secondary)}
strong {display:block;text-align:center;letter-spacing:.18em;font:600 32px monospace;letter-spacing:.18em;background:var(--reader-tint);padding:12px;color:var(--accent-color);border-radius:10px}
footer {display:flex;gap:10px;justify-content:flex-end}
button {cursor:pointer;border:none;border-radius:8px;padding:9px 14px}
button:last-child {background:var(--accent-color);color:var(--on-accent)}
.device-toast {bottom:36px;left:50%;transform:translateX(-50%);background:var(--text-primary);color:var(--surface);border-radius:10px;padding:10px 18px;pointer-events:none}
</style>
