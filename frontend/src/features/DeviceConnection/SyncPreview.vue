<script setup>
import { computed, onUnmounted, ref, watch } from 'vue'
import { api, state, syncDevice } from './devices'

const result = ref(null)
const failure = ref('')
const busy = ref(false)
const updating = ref(false)
const committing = ref(false)
const receipt = ref(null)
const selections = ref({})
function promptLabel(id) {
  if (id === 'prompts:sidebar') return '右侧栏 AI';
  if (id === 'prompts:inline') return '原地问 AI';
  return '';
}
const unresolved = computed(() => (result.value?.ChoiceProfiles || []).some(id => !selections.value[id]))
const complete = computed(() => receipt.value?.Local === 'confirmed' && receipt.value?.Peer === 'confirmed')
const sideName = computed(() => state.value.peers?.[syncDevice.value]?.Name || '另一台设备')
const states = { prepared: '已准备', committed: '已写入', confirmed: '已确认', abandoned: '待重新比较' }
const statusLabel = state => states[state] || '待核实'
const prompt = ref(null)
const dialog = ref(null)
let previousFocus
let seenPair = ''
let generation = 0
let pending
let timer

const categories = {
  books: '书籍',
  reading_progress: '阅读进度',
  notes: '笔记',
  highlights: '高亮',
  annotations: '大头针',
  chat_sessions: '聊天会话',
  settings: '供应商与设置',
}
const operations = { Added: '新增', Updated: '更新', Deleted: '删除' }
const size = new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 1 })
function bytes(value) {
  if (value < 1024) return `${value} B`
  if (value < 1048576) return `${size.format(value / 1024)} KB`
  return `${size.format(value / 1048576)} MB`
}

watch(dialog, (current, previous) => {
  if (current) {
    if (!previous) previousFocus = document.activeElement
    current.focus()
  } else {
    previousFocus?.focus()
    previousFocus = null
  }
}, { flush: 'post' })

function trapFocus(event) {
  const buttons = dialog.value?.querySelectorAll('button:not(:disabled), input:not(:disabled)')
  if (!buttons?.length) return
  const first = buttons[0]
  const last = buttons[buttons.length - 1]
  const active = document.activeElement
  if (event.shiftKey && (active === first || active === dialog.value)) {
    event.preventDefault()
    last.focus()
  } else if (!event.shiftKey && active === last) {
    event.preventDefault()
    first.focus()
  }
}

watch(() => state.value.paired, pair => {
  if (!pair || pair.Token === seenPair) return
  seenPair = pair.Token
  if (!syncDevice.value) prompt.value = pair
})
function releasePreview(id, data = result.value) {
  if (id && data?.Confirmation) void api.CancelSyncPreview(id, data.Confirmation)
}
watch(syncDevice, (id, prior) => {
  if (!committing.value) releasePreview(prior)
  generation++
  pending?.cancel?.()
  pending = null
  clearTimeout(timer)
  result.value = null
  receipt.value = null
  selections.value = {}
  failure.value = ''
  busy.value = false
  updating.value = false
  if (id) {
    prompt.value = null
    void load(id, generation)
  }
})
watch(() => state.value.preview?.[prompt.value?.ID], enabled => {
  if (!enabled) prompt.value = null
})
watch(() => state.value.preview?.[syncDevice.value] ?? state.value.online?.[syncDevice.value], online => {
  if (!syncDevice.value || committing.value) return
  if (!online) {
    generation++
    pending?.cancel?.()
    clearTimeout(timer)
    busy.value = false
    updating.value = false
    result.value = null
    failure.value = '连接或授权已变更，请重新检查。'
  }
})
onUnmounted(() => {
  if (!committing.value) releasePreview(syncDevice.value)
  generation++
  pending?.cancel?.()
  clearTimeout(timer)
})

function previewError(error) {
  let message = error?.message || String(error)
  if (message.startsWith('{')) {
    try {
      message = JSON.parse(message).message || ''
    } catch {
      message = ''
    }
  }
  if (/context deadline exceeded|timeout/i.test(message)) return '比较超时，请稍后重试。'
  if (/已取消或超时|context canceled/i.test(message)) return '预览已取消或超时，可以重新尝试。'
  if (/failed to (read|write)|closed network/i.test(message)) {
    return '设备连接已中断，请在重新连接后重试。'
  }
  return message || '同步预览失败，请重试。'
}

async function load(id, request) {
  busy.value = true
  failure.value = ''
  receipt.value = null
  selections.value = {}
  try {
    pending = api.PendingSync(id)
    const prior = await pending
    if (request !== generation) return
    if (prior?.ID) {
      receipt.value = prior
      return
    }
    pending = api.PreviewSync(id)
    const data = JSON.parse(await pending)
    if (request !== generation) {
      releasePreview(id, data)
      return
    }
    result.value = data
    timer = setTimeout(() => check(id, request), 10000)
  } catch (error) {
    if (request === generation) failure.value = previewError(error)
  } finally {
    if (request === generation) {
      busy.value = false
      pending = null
    }
  }
}

async function check(id, request) {
  const data = result.value
  updating.value = true
  try {
    pending = api.SyncPreviewCurrent(id, data.LocalSummary, data.RemoteSummary, data.LocalVersion || '', data.RemoteVersion || '')
    const current = await pending
    if (request !== generation) return
    if (current) timer = setTimeout(() => check(id, request), 10000)
    else {
      releasePreview(id, data)
      result.value = null
      await load(id, request)
    }
  } catch (error) {
    if (request === generation) {
      releasePreview(id, data)
      result.value = null
      failure.value = previewError(error)
    }
  } finally {
    if (request === generation) {
      updating.value = false
      pending = null
    }
  }
}

async function write(resume = false) {
  if (committing.value || busy.value || updating.value || !resume && (!result.value?.Confirmation || unresolved.value)) return
  clearTimeout(timer)
  committing.value = true
  failure.value = ''
  const id = syncDevice.value
  const preview = result.value
  try {
    const response = resume
      ? await api.ResumeSync(id)
      : await api.ConfirmSync(id, result.value.Confirmation, selections.value)
    result.value = null
    receipt.value = response.Result?.ID ? response.Result : null
    failure.value = response.Error || ''
    if (failure.value && state.value.online?.[id]) {
      const prior = await api.PendingSync(id)
      if (!prior?.ID && receipt.value && !complete.value) {
        receipt.value = { ...receipt.value, Local: 'abandoned' }
      } else if (prior?.ID && !receipt.value?.ID) {
        receipt.value = prior
      }
    }
  } catch (error) {
    result.value = null
    failure.value = previewError(error)
  } finally {
    if (!resume) releasePreview(id, preview)
    committing.value = false
  }
}

async function refreshPending() {
  const current = receipt.value
  const request = generation
  const id = syncDevice.value
  if (!current?.PendingUnknown || updating.value) return
  updating.value = true
  try {
    const status = await api.DefaultSyncStatus(id)
    if (receipt.value === current && !status.PendingUnknown) {
      receipt.value = { ...current, PendingUnknown: false, Pending: status.Pending ?? 0 }
    }
  } catch {
    // Keep the confirmed receipt and offer a read-only retry.
  } finally {
    if (request === generation) updating.value = false
  }
}

function close() {
  if (committing.value) return
  syncDevice.value = ''
  prompt.value = null
}
</script>

<template>
  <Teleport to="body">
    <div v-if="(syncDevice || prompt) && !state.pending" class="preview-backdrop" @keydown.esc.stop="close" @keydown.tab="trapFocus">
      <section v-if="syncDevice" ref="dialog" class="preview-dialog" tabindex="-1" role="dialog" aria-modal="true" aria-label="双向同步预览">
        <h3>与 {{ state.peers?.[syncDevice]?.Name || '设备' }} 同步预览</h3>
        <p v-if="committing" role="status">正在准备并核对两台设备的写入结果…</p>
        <p v-else-if="busy" role="status">正在比较两台设备…</p>
        <p v-else-if="updating && !receipt" role="status">正在检查预览是否有更新…</p>
        <p v-if="failure" role="alert">{{ failure }}</p>
        <p v-if="complete && receipt.PendingUnknown" role="status">
          本轮已确认，暂时无法核对待处理配置。
          <button :disabled="updating" @click="refreshPending">重新核对</button>
        </p>
        <p v-else-if="complete && receipt.Pending" role="status">本轮部分完成，还有 {{ receipt.Pending }} 项配置待处理。</p>
        <p v-else-if="complete" role="status">两台设备已完成同步。</p>
        <template v-if="receipt">
          <dl class="receipt">
            <dt>{{ state.name || '本机' }}</dt><dd>{{ statusLabel(receipt.Local) }}</dd>
            <dt>{{ sideName }}</dt><dd>{{ statusLabel(receipt.Peer) }}</dd>
            <template v-if="receipt.AttachmentBytes != null">
              <dt>本机接收的附件</dt><dd>{{ bytes(receipt.AttachmentBytes) }}</dd>
              <dt>{{ sideName }}接收的附件</dt><dd>{{ bytes(receipt.PeerAttachmentBytes || 0) }}</dd>
            </template>
          </dl>
        </template>
         <template v-if="result && !committing">
           <p v-if="result.Diagnostics?.Pending" role="status">仍有 {{ result.Diagnostics.Pending }} 项配置待处理。</p>
           <details class="diagnostics">
             <summary>诊断信息</summary>
             <dl>
               <dt>本轮</dt><dd>{{ result.Diagnostics?.RoundID || '不可用' }}</dd>
               <dt>尝试次数</dt><dd>{{ result.Diagnostics?.Attempts || 0 }}</dd>
               <template v-if="result.Diagnostics?.Mode">
                 <dt>比较方式</dt><dd>{{ result.Diagnostics.Mode }}<span v-if="result.Diagnostics.Fallback">（{{ result.Diagnostics.Fallback }}）</span></dd>
                 <dt v-if="result.Diagnostics.Mode !== '分组核对'">分页</dt><dd v-if="result.Diagnostics.Mode !== '分组核对'">清单 {{ result.Diagnostics.ManifestPages }} 页，正文 {{ result.Diagnostics.BodyPages }} 页 / {{ result.Diagnostics.BodyRecords }} 条</dd>
               </template>
               <dt>总耗时</dt><dd>{{ result.Diagnostics?.ElapsedMS ?? '不可用' }} ms</dd>
               <dt>本机快照</dt><dd>{{ result.Diagnostics?.LocalMetrics?.Snapshots ?? '不可用' }} 次</dd>
               <dt>对端快照</dt><dd>{{ result.RemoteVersion ? result.Diagnostics.RemoteMetrics.Snapshots + ' 次' : '不可用' }}</dd>
               <dt>本机收发</dt><dd>{{ bytes(result.Diagnostics?.SentBytes || 0) }} / {{ bytes(result.Diagnostics?.ReceivedBytes || 0) }}</dd>
               <dt>对端收发</dt><dd v-if="!result.RemoteVersion">不可用</dd><dd v-else>{{ bytes(result.Diagnostics?.PeerSentBytes || 0) }} / {{ bytes(result.Diagnostics?.PeerReceivedBytes || 0) }}</dd>
               <dt>阶段耗时</dt><dd>本机 {{ result.Diagnostics?.LocalMS ?? '不可用' }} ms，对端 {{ result.Diagnostics?.RemoteMS ?? '不可用' }} ms，比较 {{ result.Diagnostics?.CompareMS ?? '不可用' }} ms，复核 {{ result.Diagnostics?.ValidateMS ?? '不可用' }} ms</dd>
             </dl>
           </details>
           <table>
            <caption>记录变更</caption>
            <thead><tr><th scope="col">项目</th><th scope="col">本机接收</th><th scope="col">对方接收</th></tr></thead>
            <tbody>
              <template v-for="(label, type) in categories" :key="type">
                <template v-for="(action, field) in operations" :key="field">
                  <tr v-if="result.Local.ByType[type]?.[field] || result.Remote.ByType[type]?.[field]">
                    <th scope="row">{{ action }}{{ label }}</th>
                    <td>{{ result.Local.ByType[type]?.[field] || 0 }}</td>
                    <td>{{ result.Remote.ByType[type]?.[field] || 0 }}</td>
                  </tr>
                </template>
              </template>
              <tr><th scope="row">聊天分支</th><td>{{ result.Local.Branches }}</td><td>{{ result.Remote.Branches }}</td></tr>
              <tr><th scope="row">跳过</th><td>{{ result.Local.Skipped }}</td><td>{{ result.Remote.Skipped }}</td></tr>
              <tr><th scope="row">缺少的附件</th><td>{{ bytes(result.Local.AttachmentBytes) }}</td><td>{{ bytes(result.Remote.AttachmentBytes) }}</td></tr>
              <tr><th scope="row">配置冲突</th><td>{{ result.Local.KeyConflicts?.length || 0 }}</td><td>{{ result.Remote.KeyConflicts?.length || 0 }}</td></tr>
            </tbody>
          </table>
          <fieldset v-for="profile in result.ChoiceProfiles || []" :key="profile">
            <legend v-if="promptLabel(profile)">选择要保留的{{ promptLabel(profile) }}提示词</legend>
            <legend v-else>为 {{ result.ChoiceDetails?.[profile]?.LocalName || result.ChoiceDetails?.[profile]?.RemoteName || profile }} 选择接口与 Key</legend>
            <label>
              <input v-model="selections[profile]" type="radio" :name="'key-' + profile" value="local">
              {{ state.name || '本机' }}（本机）
              <span v-if="promptLabel(profile)" class="prompt-choice">{{ result.ChoiceDetails?.[profile]?.LocalName }}</span>
              <small v-if="result.ChoiceDetails?.[profile]?.LocalEndpoint">{{ result.ChoiceDetails[profile].LocalEndpoint }}</small>
            </label>
            <label>
              <input v-model="selections[profile]" type="radio" :name="'key-' + profile" value="other">
              {{ sideName }}（另一台设备）
              <span v-if="promptLabel(profile)" class="prompt-choice">{{ result.ChoiceDetails?.[profile]?.RemoteName }}</span>
              <small v-if="result.ChoiceDetails?.[profile]?.RemoteEndpoint">{{ result.ChoiceDetails[profile].RemoteEndpoint }}</small>
            </label>
          </fieldset>
          <p v-if="result.DefaultSyncAvailable">双方已开启默认同步。确认首次同步后将自动同步，包括供应商配置和 API Key。</p>
          <p v-if="!result.Confirmation">此连接支持只读预览。</p>
          <template v-for="(direction, side) in { 本机: result.Local, 对方: result.Remote }" :key="side">
            <ul v-if="direction.KeyConflicts?.length" :aria-label="`${side} 配置冲突`">
              <li v-for="conflict in direction.KeyConflicts" :key="conflict.ProfileID">
                <template v-if="promptLabel(conflict.ProfileID)">{{ promptLabel(conflict.ProfileID) }} 提示词冲突</template>
                <template v-else>{{ side }}配置 {{ conflict.ProfileID }} 的 Key 冲突（本机 {{ side === '本机' ? conflict.LocalHint : conflict.OtherHint }}，对方 {{ side === '本机' ? conflict.OtherHint : conflict.LocalHint }}）</template>
              </li>
            </ul>
          </template>
        </template>
        <footer>
          <button v-if="failure && state.preview?.[syncDevice]" :disabled="busy || committing" @click="load(syncDevice, generation)">重新检查</button>
          <button v-if="receipt && !complete && receipt.Local !== 'abandoned'" :disabled="committing || !state.preview?.[syncDevice]" @click="write(true)">继续未完成的同步</button>
          <button v-if="result?.Confirmation" :disabled="busy || updating || committing || unresolved" @click="write()">确认并同步</button>
          <button :disabled="committing" @click="close">{{ busy || result ? '取消' : '关闭' }}</button>
        </footer>
      </section>
      <section v-else ref="dialog" class="preview-dialog" tabindex="-1" role="dialog" aria-modal="true" aria-label="尝试同步">
        <h3>是否尝试与 {{ prompt.Name }} 同步？</h3>
        <p>可以先查看双向差异。</p>
        <footer>
          <button @click="close">稍后</button>
          <button @click="syncDevice = prompt.ID">尝试同步</button>
        </footer>
      </section>
    </div>
  </Teleport>
</template>

<style scoped>
.prompt-choice { display: block; margin: 6px 0 6px 22px; white-space: pre-wrap; overflow-wrap: anywhere; max-height: 10em; overflow: auto; font: inherit; }
.preview-backdrop { position: fixed; inset: 0; z-index: 100001; display: grid; place-items: center; background: var(--overlay); }
.preview-dialog { box-sizing: border-box; width: min(540px, 92vw); max-height: 85vh; overflow: auto; padding: 22px; border-radius: 14px; background: var(--surface); color: var(--text-primary); font-size: 14px; overflow-wrap: anywhere; }
h3 { margin: 0 0 14px; }
table { width: 100%; border-collapse: collapse; }
.diagnostics { margin: 14px 0; padding: 10px 12px; border: 1px solid var(--border-color); border-radius: 8px; }
.diagnostics summary { cursor: pointer; font-weight: 600; }
.diagnostics dl { display: grid; grid-template-columns: auto 1fr; gap: 5px 12px; margin: 10px 0 0; }
.diagnostics dt { color: var(--text-secondary); }
.diagnostics dd { margin: 0; text-align: right; }
caption { text-align: left; margin-bottom: 8px; }
th, td { padding: 8px; text-align: right; border-bottom: 1px solid var(--border-color); }
th:first-child { text-align: left; }
tbody th { font-weight: 400; }
footer { display: flex; justify-content: flex-end; gap: 8px; margin-top: 16px; }
button { padding: 7px 12px; border: 1px solid var(--border-color); border-radius: 8px; background: var(--reader-tint); color: var(--accent-color); font: inherit; cursor: pointer; }
[role="alert"] { color: var(--danger); }
fieldset { min-width: 0; margin: 12px 0 0; border: 1px solid var(--border-color); border-radius: 8px; }
fieldset label { display: block; padding: 4px 0; }
.receipt { display: grid; grid-template-columns: 1fr auto; gap: 6px 14px; }
.receipt dd { margin: 0; }
button:disabled { cursor: default; opacity: .6; }
</style>
