<template>
  <Teleport to="body">
    <Transition name="library-dialog">
      <div v-if="open" class="sources-layer" @click.self="close">
        <section ref="panel" class="sources-panel" role="dialog" aria-modal="true" aria-labelledby="sources-title" aria-describedby="sources-description" :aria-busy="busy">
          <header class="sources-header">
            <div class="sources-symbol" aria-hidden="true">
              <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5"><path d="M4 4h5v16H4zM9 4h5v16H9zM16 4l4-1 4 16-4 1z" transform="translate(-1 0)" /></svg>
            </div>
            <button ref="closeButton" class="icon-button" type="button" :disabled="busy" aria-label="关闭书库窗口" @click="close">×</button>
          </header>
          <h2 id="sources-title">{{ discoveredPath ? '发现你的 Zotero 书库' : '我的书库' }}</h2>
          <p id="sources-description" class="description">{{ discoveredPath ? '可以按 Zotero 的分类浏览本地 PDF，原有文件不会被移动。' : '在常用的 PDF 文件夹与 Zotero 书库之间切换。' }}</p>

          <template v-if="discoveredPath">
            <div class="discovered-source"><span class="source-kind">ZOTERO</span><p>{{ discoveredPath }}</p></div>
            <p class="footnote">仅在本机读取。你也可以稍后手动选择文件夹。</p>
          </template>
          <template v-else>
            <ul v-if="entries.length" class="sources-list" aria-label="已保存的书库">
              <li v-for="entry in entries" :key="entry.id" class="source-row" :class="{ active: activeId === entry.id }">
                <template v-if="removing === entry.id">
                  <div class="remove-copy"><strong>移除「{{ entry.name }}」？</strong><small>仅移除书库记录，不会删除任何文件。</small></div>
                  <div class="remove-actions"><button class="text-button" type="button" :disabled="busy" @click="removing = ''">取消</button><button class="text-button danger" type="button" :disabled="busy" @click="remove(entry.id)">移除</button></div>
                </template>
                <template v-else>
                  <button class="source-open" type="button" :disabled="busy" :aria-label="'打开书库 ' + entry.name" @click="emit('open', entry)">
                    <span class="source-heading"><strong>{{ entry.name }}</strong><span v-if="activeId === entry.id" class="current-label">当前</span></span>
                    <span class="source-path" :title="entry.path">{{ entry.path }}</span>
                    <span class="source-kind">{{ entry.kind === 'zotero' ? 'Zotero' : entry.kind === 'pending' ? '等待重新连接' : 'PDF 文件夹' }}</span>
                  </button>
                  <button class="icon-button source-remove" type="button" :disabled="busy" :aria-label="'移除书库 ' + entry.name" @click="removing = entry.id">×</button>
                </template>
              </li>
            </ul>
            <div v-else class="empty-sources">还没有保存的书库。<br><span>添加文件夹后，它会出现在这里。</span></div>
            <template v-if="remote.length">
              <h3>已连接设备</h3>
              <ul class="sources-list">
                <li v-for="source in remote" :key="source.id" class="source-row" :class="{active:activeId===source.id}">
                  <button class="source-open" :disabled="busy" @click="emit('remoteOpen',source)">
                    <span class="source-heading"><strong>{{source.Name}}</strong></span>
                    <span class="source-path">{{source.device}} · {{source.Kind==='zotero'?'Zotero':'PDF 文件夹'}}{{source.Local?' · 同账号':''}}</span>
                  </button>
                  <button class="text-button" :disabled="busy" @click="emit('download',source)">下载整库</button>
                </li>
              </ul>
            </template>
            <p class="footnote">移除书库不会删除文件；Zotero 也始终可以切回文件夹模式。</p>
          </template>
          <p v-if="error" class="sources-error" role="alert">{{ error }}</p>
          <footer class="sources-footer">
            <template v-if="discoveredPath">
              <button class="source-button secondary" type="button" :disabled="busy" @click="close">暂时不用</button>
              <button class="source-button primary" type="button" :disabled="busy" @click="emit('accept')">{{ busy ? '正在打开…' : '打开 Zotero' }}</button>
            </template>
            <template v-else>
              <button class="source-button secondary" type="button" :disabled="busy" @click="close">完成</button>
              <button class="source-button primary" type="button" :disabled="busy" @click="emit('add')">{{ busy ? '请稍候…' : '添加书库' }}</button>
            </template>
          </footer>
        </section>
      </div>
    </Transition>
  </Teleport>
</template>

<script setup>
import { nextTick, onBeforeUnmount, ref, watch } from 'vue';

const props = defineProps({
  open: Boolean,
  remote: {type:Array,default:()=>[]},
  discoveredPath: { type: String, default: '' },
  entries: { type: Array, default: () => [] },
  activeId: { type: String, default: '' },
  busy: Boolean,
  error: { type: String, default: '' },
});
const emit = defineEmits(['remoteOpen','download','close', 'accept', 'add', 'open', 'remove']);
const panel = ref(null);
const closeButton = ref(null);
const removing = ref('');
let previousFocus;

function close() { if (!props.busy) emit('close'); }
function remove(id) { emit('remove', id); removing.value = ''; }
function handleKeydown(event) {
  if (event.key === 'Escape') {
    event.preventDefault();
    event.stopPropagation();
    if (removing.value) removing.value = '';
    else close();
  } else if (event.key === 'Tab') {
    const buttons = [...panel.value.querySelectorAll('button:not(:disabled)')];
    if (!buttons.length) { event.preventDefault(); return; }
    const first = buttons[0], last = buttons.at(-1);
    if (!panel.value.contains(document.activeElement)) { event.preventDefault(); (event.shiftKey ? last : first).focus(); }
    else if (event.shiftKey && document.activeElement === first) { event.preventDefault(); last.focus(); }
    else if (!event.shiftKey && document.activeElement === last) { event.preventDefault(); first.focus(); }
  }
}
watch(() => props.open, async open => {
  removing.value = '';
  if (open) {
    previousFocus = document.activeElement;
    document.addEventListener('keydown', handleKeydown, true);
    await nextTick();
    if (props.open) closeButton.value?.focus({ preventScroll: true });
  } else {
    document.removeEventListener('keydown', handleKeydown, true);
    if (previousFocus?.isConnected) previousFocus.focus({ preventScroll: true });
  }
}, { immediate: true });
onBeforeUnmount(() => {
  document.removeEventListener('keydown', handleKeydown, true);
  if (props.open && previousFocus?.isConnected) previousFocus.focus({ preventScroll: true });
});
</script>

<style scoped>
.sources-layer { position: fixed; inset: 0; z-index: 10000; display: grid; place-items: center; padding: 24px; background: rgb(15 23 42 / 24%); backdrop-filter: blur(5px); }
.sources-panel { box-sizing: border-box; width: min(480px, 100%); max-height: calc(100dvh - 48px); overflow-y: auto; padding: 26px; border: 1px solid var(--border-color); border-radius: 16px; background: var(--header-bg); color: var(--text-primary); box-shadow: 0 24px 80px rgb(0 0 0 / 18%); font-size: 13px; }
.sources-header { display: flex; justify-content: space-between; align-items: flex-start; margin-bottom: 18px; }
.sources-symbol { display: grid; place-items: center; width: 38px; height: 38px; border: 1px solid var(--border-color); border-radius: 10px; background: var(--bg-color); color: var(--accent-color); }
.sources-symbol svg { width: 22px; height: 22px; }
h3 { margin: 18px 0 6px; font-family: var(--title-font, inherit); font-size: 12px; font-weight: 500; line-height: 1.5; color: var(--text-secondary); }
h2 { margin: 0; font-size: 20px; font-weight: 650; letter-spacing: -.3px; }
.description { margin: 9px 0 22px; color: var(--text-secondary); line-height: 1.7; }
.icon-button { display: grid; place-items: center; flex: 0 0 28px; width: 28px; height: 28px; padding: 0; border: 0; border-radius: 6px; background: transparent; color: var(--text-secondary); font-size: 22px; cursor: pointer; }
.icon-button:hover { color: var(--text-primary); background: var(--bg-color); }
.discovered-source { padding: 15px 16px; border: 1px solid var(--border-color); border-radius: 10px; background: var(--bg-color); }
.discovered-source p { margin: 7px 0 0; overflow-wrap: anywhere; font-size: 13px; line-height: 1.6; }
.source-kind { color: var(--text-secondary); font-size: 11px; letter-spacing: .4px; }
.footnote { margin: 16px 0 0; color: var(--text-secondary); font-size: 12px; line-height: 1.7; }
.sources-list { display: grid; gap: 8px; max-height: 320px; overflow-y: auto; padding: 0; margin: 0; list-style: none; }
.source-row { display: flex; align-items: center; gap: 8px; min-width: 0; padding: 12px; border: 1px solid var(--border-color); border-radius: 10px; background: var(--bg-color); }
.source-row.active { border-color: var(--accent-color); }
.source-open { display: grid; gap: 5px; flex: 1; min-width: 0; text-align: left; padding: 0; border: 0; background: transparent; color: inherit; cursor: pointer; font: inherit; }
.source-heading { display: flex; align-items: center; gap: 8px; }
.source-heading strong { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-weight: 600; }
.current-label { flex-shrink: 0; color: var(--accent-color); font-size: 11px; }
.source-path { display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--text-secondary); font-size: 12px; }
.remove-copy { flex: 1; min-width: 0; line-height: 1.6; overflow-wrap: anywhere; }
.remove-copy small { display: block; color: var(--text-secondary); font-size: 12px; margin-top: 4px; }
.remove-actions { display: flex; gap: 8px; }
.text-button { border: 0; background: transparent; color: var(--text-secondary); padding: 4px; font: inherit; cursor: pointer; }
.danger { color: var(--danger); }
.empty-sources { padding: 25px 16px; border: 1px dashed var(--border-color); border-radius: 10px; text-align: center; line-height: 1.9; }
.empty-sources span { color: var(--text-secondary); font-size: 12px; }
.sources-error { color: var(--danger); line-height: 1.6; overflow-wrap: anywhere; }
.sources-footer { display: flex; justify-content: flex-end; gap: 10px; margin-top: 24px; padding-top: 18px; border-top: 1px solid var(--border-color); }
.source-button { min-height: 34px; padding: 0 15px; border: 1px solid var(--border-color); border-radius: 8px; font: inherit; cursor: pointer; }
.secondary { background: var(--bg-color); color: var(--text-primary); }
.primary { background: var(--accent-color); border-color: var(--accent-color); color: var(--on-accent); }
button:hover:not(:disabled) { filter: brightness(.96); }
button:focus-visible { outline: 2px solid var(--accent-color); outline-offset: 3px; }
button:disabled { opacity: .5; cursor: default; }
.library-dialog-enter-active, .library-dialog-leave-active { transition: opacity .16s ease; }
.library-dialog-enter-active .sources-panel, .library-dialog-leave-active .sources-panel { transition: transform .16s ease; }
.library-dialog-enter-from, .library-dialog-leave-to { opacity: 0; }
.library-dialog-enter-from .sources-panel, .library-dialog-leave-to .sources-panel { transform: translateY(6px); }
@media (prefers-reduced-motion: reduce) { .library-dialog-enter-active, .library-dialog-leave-active, .library-dialog-enter-active .sources-panel, .library-dialog-leave-active .sources-panel { transition: none; } }
@media (max-width: 520px) { .sources-layer { padding: 16px; } .sources-panel { padding: 20px; } }
</style>
