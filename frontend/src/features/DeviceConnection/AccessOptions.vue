<script setup>
defineProps({ sources: Array, access: Object, disabled: Boolean })
const emit = defineEmits(['change'])

function toggle(access, key, checked) {
  const next = { ...access, [key]: checked }
  if (!next.allow) next.auto = false
  emit('change', next)
}

function share(access, id, checked) {
  const libraries = checked ? [...access.libraries, id] : access.libraries.filter(item => item !== id)
  emit('change', { ...access, libraries })
}
</script>

<template>
  <fieldset :disabled="disabled">
    <legend>共享给对方的书库</legend>
    <p>对方可阅读和下载 PDF、查看和续聊书库会话。已下载的副本会保留。续聊可将历史和资料发送给对方选择的模型。</p>
    <label v-for="entry in sources" :key="entry.id" :title="entry.path">
      <input type="checkbox" :checked="access.libraries.includes(entry.id)"
        @change="share(access, entry.id, $event.target.checked)">
      {{ entry.name }} · {{ entry.kind === 'zotero' ? 'Zotero' : entry.path }}
    </label>
    <p v-if="!sources.length">暂无可共享的书库</p>
    <label>
      <input type="checkbox" :checked="access.allow" @change="toggle(access, 'allow', $event.target.checked)">
      允许同步数据
    </label>
    <p>双方都允许才可双向同步全部会话（含全局和未共享书库）、笔记、阅读进度和所有可同步设置，包括供应商配置、API Key 和提示词。</p>
    <label>
      <input type="checkbox" :checked="access.auto" :disabled="!access.allow"
        @change="toggle(access, 'auto', $event.target.checked)">
      默认同步
    </label>
    <p>双方都开启时，首次仍需预览并确认，之后自动同步。关闭后可手动同步。</p>
  </fieldset>
</template>

<style scoped>
fieldset {border:0;padding:0;margin:14px 0;min-width:0}
legend,label {font-weight:500}
label {display:block;margin:5px 0;cursor:pointer;overflow-wrap:anywhere}
p {color:var(--text-secondary);font-size:13px;line-height:1.5;margin:5px 0 12px}
</style>
