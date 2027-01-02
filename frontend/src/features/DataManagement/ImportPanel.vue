<template>
  <section class="import-panel" aria-label="导入备份">
    <h4>导入备份</h4>
    <p>先检查 .hreader 文件并预览变化。确认前不会修改本机数据。</p>
    <button v-if="!preview" type="button" :disabled="busy || exporting" @click="choose">选择备份文件</button>
    <template v-else>
      <strong>{{ preview.file }}</strong>
      <p>{{ preview.scope === 'full' ? '完整备份' : '选书备份' }} · {{ preview.books }} 本书 · {{ new Date(preview.created).toLocaleString() }}<br>来源设备 {{ preview.device }}</p>
      <label>导入方式
        <select :value="preview.mode" :disabled="!!busy" @change="update($event.target.value)">
          <option value="merge">智能合并</option>
          <option value="new">仅新增</option>
          <option value="restore">完整恢复</option>
        </select>
      </label>
      <p v-if="preview.mode === 'restore'" class="warning">将先备份本机数据，再恢复{{ preview.scope === 'full' ? '全部阅读数据' : '包内书籍' }}。范围内未收录的记录将删除。恢复结果可能通过同步影响其他设备。</p>
      <p v-else-if="preview.mode === 'new'">保留已有记录及删除标记，只导入本机没有的内容。</p>
      <p v-else>按修改时间合并阅读记录，保留本机聊天和新增的侧栏分支。</p>
      <dl>
        <div v-for="(label, key) in labels" :key="key"><dt>{{ label }}</dt><dd>{{ preview[key] }}</dd></div>
      </dl>
      <p v-if="preview.providers">包含供应商、模型选择和 API Key，请确认备份来源可信。</p>
      <label v-if="preview.preferences"><input type="checkbox" v-model="prefs" :disabled="!!busy"> 同时应用备份中的本机偏好</label>
      <fieldset v-for="c in preview.conflicts" :key="c.ProfileID" :disabled="!!busy">
        <legend>API Key 冲突 · {{ c.ProfileID }}</legend>
        <label><input type="radio" v-model="choices[c.ProfileID]" value="local"> 使用本机 {{ c.LocalHint }}</label>
        <label><input type="radio" v-model="choices[c.ProfileID]" value="other"> 使用备份 {{ c.OtherHint }}</label>
      </fieldset>
      <div class="actions">
        <button type="button" :disabled="!!busy" @click="cancel">取消</button>
        <button v-if="error" type="button" :disabled="!!busy" @click="update(preview.mode)">重新预览</button>
        <button class="confirm" type="button" :disabled="busy || !!error || unresolved" @click="confirm">{{ preview.mode === 'restore' ? '备份并恢复' : '确认导入' }}</button>
      </div>
    </template>
    <p v-if="busy || result" role="status">{{ busy || result }}</p>
    <p v-if="error" role="alert" class="warning">{{ error }}</p>
  </section>
</template>

<script setup>
import { computed, onBeforeUnmount, ref } from 'vue';
import { ImportService } from '../../../bindings/hreader/internal/app';
import { exporting } from './export.js';

const props = defineProps({ beforeImport: Function, afterImport: Function });
const emit = defineEmits(['busy']);
const labels = { added: '新增', updated: '更新', deleted: '删除', skipped: '跳过', branches: '分支' };
const preview = ref(null);
const busy = ref('');
const error = ref('');
const result = ref('');
const prefs = ref(false);
const choices = ref(Object.create(null));
const unresolved = computed(() => preview.value?.conflicts?.some(c => !choices.value[c.ProfileID]));
async function run(message, operation) {
  if (busy.value) return;
  busy.value = message;
  emit('busy', true);
  result.value = error.value = '';
  try { await operation(); }
  catch (e) { error.value = e.message || String(e); }
  finally { busy.value = ''; emit('busy', false); }
}
function show(next) {
  preview.value = next;
  choices.value = Object.create(null);
  prefs.value = false;
}
function choose() {
  return run('正在校验文件并比较数据…', async () => show(await ImportService.Choose()));
}
function update(mode) {
  return run('正在重新比较数据…', async () => show(await ImportService.Preview(mode)));
}
function cancel() {
  return run('正在取消…', async () => { await ImportService.Cancel(); show(null); });
}
function confirm() {
  return run('正在写入数据，请勿退出应用…', async () => {
    await props.beforeImport();
    const saved = await ImportService.Confirm({ ...choices.value }, prefs.value);
    show(null);
    result.value = saved ? '恢复完成。原数据备份已保存到 ' + saved : '导入完成。';
    await props.afterImport();
  });
}
onBeforeUnmount(() => { if (preview.value) void ImportService.Cancel(); });
</script>

<style scoped>
.import-panel { border-top: 1px solid var(--border-color); padding-top: 16px; font-size: 14px; overflow-wrap: anywhere; }
h4 { margin: 0; }
p { color: var(--text-secondary); font-size: 13px; line-height: 1.65; margin: 8px 0; }
button, select { cursor: pointer; padding: 8px 12px; border-radius: 7px; color: var(--text-primary); border: 1px solid var(--border-color); background: var(--surface); }
button:disabled { opacity: .5; cursor: default; }
select { margin-left: 8px; }
.confirm { color: var(--on-accent); background: var(--accent-color); border-color: transparent; }
.warning { color: var(--warning); }
dl { display: flex; text-align: center; background: var(--reader-group); border-radius: 9px; padding: 12px 0; }
dl div { flex: 1; }
dt { font-size: 12px; color: var(--text-secondary); }
dd { margin: 5px 0 0; font-size: 18px; font-weight: 600; }
fieldset { border: 1px solid var(--border-color); border-radius: 8px; margin: 12px 0; }
label { margin-right: 12px; }
.actions { display: flex; justify-content: flex-end; gap: 8px; margin-top: 14px; }
</style>
