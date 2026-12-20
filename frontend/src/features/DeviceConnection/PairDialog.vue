<script setup>
import SyncPreview from './SyncPreview.vue'
import { Events } from '@wailsio/runtime'
import { computed, onMounted, onUnmounted } from 'vue'
import { api, notice, poll, run, show, state } from './devices'
const emit = defineEmits(['auto-synced'])
const request = computed(() => state.value.pending)
let timer, stopped = false
async function refresh() {
  await poll()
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
function decide(yes) {
  run(() => api.Decide(request.value.Token, yes))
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
        <p>配对后默认共享现有和新增书库，对方可阅读和下载 PDF。可在设备管理中取消共享。后续同步将包含 API Key，任一端均可为双方开启默认同步。</p>
        <footer>
          <button @click="decide(false)">拒绝</button>
          <button :disabled="request.Confirmed" @click="decide(true)">{{ request.Confirmed ? '等待对方确认' : '确认配对' }} · {{ Math.max(0, Math.ceil((request.Expires - Date.now()) / 1000)) }} 秒</button>
        </footer>
      </div>
    </div>
    <div v-else-if="notice" role="status" class="device-toast">{{ notice }}</div>
  </Teleport>
</template>
<style scoped>
.pair-mask,.device-toast {position:fixed;z-index:100000; font:14px/1.6 system-ui;overflow-wrap:anywhere}
.pair-mask {inset:0;background:#12233c66;display:grid;place-items:center}
.pair-box {width:min(360px,80vw);padding:24px;border-radius:18px;background:white;color:#253550;box-shadow:0 14px 50px #152b4830}
h3 {margin:0}
p {color:#52647d}
strong {display:block;text-align:center;letter-spacing:.18em;font:600 32px monospace;letter-spacing:.18em;background:#edf4ff;padding:12px;color:#255cca;border-radius:10px}
footer {display:flex;gap:10px;justify-content:flex-end}
button {cursor:pointer;border:none;border-radius:8px;padding:9px 14px}
button:last-child {background:#2665cb;color:white}
.device-toast {bottom:36px;left:50%;transform:translateX(-50%);background:#23364a;color:white;border-radius:10px;padding:10px 18px;pointer-events:none}
</style>
