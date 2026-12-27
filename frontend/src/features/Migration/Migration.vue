<script setup>
import { computed, ref, onMounted, onUnmounted } from 'vue'
import { Application, Clipboard } from '@wailsio/runtime'
import * as api from '../../../bindings/hreader/internal/app/migrationservice.js'

const props = defineProps({ initial: Object })
const emit = defineEmits(['ready'])
const status = ref(props.initial)
const p = computed(() => status.value.progress)
const failed = computed(() => status.value.state === 'failed')
const done = computed(() => status.value.state === 'done')
const stages = { open:'打开阅读数据', scan:'检查旧版阅读数据', backup:'备份旧版数据', prepare:'准备升级文件', import:'迁移阅读记录、对话和图片', resume:'核对上次升级的文件', verify:'校验数据完整性', publish:'保存升级结果' }
const percent = computed(() => Math.min(100, Math.floor(100*p.value.current/p.value.total)))
const stats = computed(() => [
 ['书籍',p.value.books],['笔记与高亮',p.value.notes+p.value.highlights],['批注',p.value.annotations],
 ['会话',p.value.sessions],['聊天消息',p.value.messages],done.value?['图片附件',p.value.assets]:['阅读进度',p.value.progress]
])
const feedback = ref('')
const entering = ref(false)
let timer
async function enter() {
  if (entering.value) return
  clearTimeout(timer)
  entering.value = true
  try { await api.EnterLibrary(); emit('ready') }
  catch (e) { feedback.value = String(e); entering.value = false }
}
async function poll() {
  try {
    status.value = await api.Status()
    if (status.value.state === 'ready') return enter()
    if (done.value) timer = setTimeout(enter, 3000)
    else if (!failed.value) timer = setTimeout(poll, 150)
  } catch (e) { fail(e) }
}
function fail(e) {
  status.value = { ...status.value, state:'failed', detail:String(e) }
}
async function start() {
  feedback.value = ''
  status.value = {...status.value,state:'running'}
  try { await api.Start(); await poll() } catch (e) { fail(e) }
}
async function action(copy) {
  clearTimeout(timer)
  try {
    if (copy) { await Clipboard.SetText(status.value.detail); feedback.value='已复制错误详情' }
    else await api.OpenDataFolder()
  } catch (e) { feedback.value=String(e) }
}
onMounted(() => status.value.state==='waiting' ? start() : poll())
onUnmounted(() => clearTimeout(timer))
</script>

<template>
  <main class="upgrade">
    <header>
      <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 6Q7 3 2 5v14q5-2 10 1 5-3 10-1V5q-5-2-10 1v14"/></svg>
      H-Reader
    </header>
    <h1>{{ failed ? '阅读数据升级未完成' : done ? '阅读数据升级完成' : '正在升级您的阅读数据' }}</h1>
    <template v-if="failed">
      <p role="alert">在「{{ stages[p.stage] }}」阶段遇到了问题。原始数据已保留，请检查错误详情后重试。</p>
      <details>
        <summary>查看详细错误信息</summary>
        <pre>{{ status.detail }}</pre>
        <button @click="action(true)">复制错误详情</button>
      </details>
    </template>
    <template v-else>
      <p v-if="done">数据完整性校验通过。旧版数据已保留，PDF 文件未被修改。</p>
      <p v-else>新版采用了全新的数据存储方式，提升阅读、搜索和数据管理的效率，并为多设备同步和数据备份提供支持。</p>
      <section v-if="!done">
        <div class="stage"><span role="status">正在{{ stages[p.stage] }}</span>
          <span v-if="p.total">{{ p.current }} / {{ p.total }} 个文件 · {{ percent }}%</span>
          <span v-else-if="p.current">已处理 {{ p.current }} 个文件</span>
        </div>
        <progress :value="p.total ? p.current : undefined" :max="p.total || 1" :aria-label="stages[p.stage]"/>
      </section>
      <dl v-if="done || ['import','verify','publish'].includes(p.stage)">
        <div v-for="[label,count] in stats" :key="label"><dt>{{ label }}</dt><dd>{{ count.toLocaleString() }}</dd></div>
      </dl>
    </template>
    <small role="status">{{ feedback }}</small>
    <footer v-if="failed || done">
      <button @click="action(false)">打开数据目录</button>
      <button v-if="failed" @click="Application.Quit()">退出</button>
      <button class="primary" :disabled="entering" @click="failed ? start() : enter()">{{ failed ? '重新尝试' : '进入书架' }}</button>
    </footer>
    <footer v-else>原有数据将完整保留，PDF 文件不会被修改。升级过程中请勿关闭应用。</footer>
  </main>
</template>

<style scoped>
.upgrade{box-sizing:border-box;height:100%;overflow:auto;background:#f9fafc;color:#192c46;padding:0 36px 26px;display:flex;flex-direction:column;font:14px/1.65 system-ui;font-variant-numeric:tabular-nums}
header{--wails-draggable:drag;display:flex;align-items:center;justify-content:center;gap:8px;padding:23px 0 19px;font-weight:650}
svg{width:23px;fill:none;stroke:#1457c7;stroke-width:1.8;stroke-linejoin:round}
h1{font-size:23px;line-height:1.4;margin:8px 0}
p{margin:0 0 20px;color:#53647b}
.stage,footer{display:flex;align-items:center;justify-content:space-between;gap:10px}
.stage{font-size:13px;font-weight:550}
progress{display:block;width:100%;accent-color:#1457c7;margin:6px 0 16px;height:12px}
dl{display:grid;grid-template-columns:repeat(3,1fr);gap:14px;margin:0;background:white;border:1px solid #dfe5ed;border-radius:14px;padding:16px 20px}
dt,footer,small{font-size:12px;color:#53647b}
dd{margin:0;font-size:20px;font-weight:600;line-height:1.4}
footer{margin-top:auto;padding-top:14px;border-top:1px solid #dfe5ed}
button,summary{cursor:pointer;color:#1457c7}
button{font:inherit;font-size:13px;padding:8px 15px;border-radius:8px;border:1px solid #dce3ec;background:white}
button:hover{background:#eef4ff}
footer button:first-child{margin-right:auto}
.primary{background:#1457c7;color:white;border-color:transparent}
.primary:hover{background:#0f4aa8}
pre{white-space:pre-wrap;overflow-wrap:anywhere;max-height:96px;overflow:auto;user-select:text;-webkit-user-select:text;font:12px/1.6 monospace}
small{overflow-wrap:anywhere}
</style>
