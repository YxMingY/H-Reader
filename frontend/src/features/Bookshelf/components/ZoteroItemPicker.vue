<template>
  <div class="sheet picker" ref="panel" role="dialog" aria-label="选择目标文献">
    <input ref="input" v-model.trim="query" placeholder="搜索文献标题或作者" @keydown.enter.prevent="rows.length===1 && picker.pick(rows[0],picker)">
    <div class="results">
      <button v-for="row in rows" :key="row.key" @click="picker.pick(row,$event)">{{ row.title || '无标题' }}<small>{{ row.author }} · {{ row.key }}</small></button>
      <p v-if="!rows.length">没有匹配的文献</p>
    </div>
  </div>
</template>
<script setup>
import { ref, computed, onMounted } from 'vue';
import { place } from './position.js';
const props=defineProps({picker:Object});
const query=ref(''), panel=ref(null), input=ref(null);
const rows=computed(()=>props.picker.targets.filter(t=>`${t.title} ${t.author} ${t.key}`.toLowerCase().includes(query.value.toLowerCase())).slice(0,80));
onMounted(()=>{place(panel.value,props.picker); input.value.focus();});
</script>
<style scoped>
.picker{width:286px;padding:8px}.results{max-height:220px;overflow:auto}input,button{box-sizing:border-box;width:100%;padding:7px;font:inherit;color:inherit;border:0;background:transparent;text-align:left;border-radius:6px;overflow-wrap:anywhere}input,button:hover{background:var(--reader-group)}button{cursor:pointer}small{display:block;opacity:.68;margin-top:3px}
</style>
