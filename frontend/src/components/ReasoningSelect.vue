<script setup>
import { computed, ref, watch } from 'vue';
import { reasoningOptions } from '../composables/useAppSettings.js';
import ComposerPicker from './ComposerPicker.vue';

const props = defineProps({ selection: { type: Object, required: true }, disabled: Boolean, saving: Boolean, modelLabel: String });
const emit = defineEmits(['change','open']);
const models = ref(false);
const levels = reasoningOptions.filter(option => option.value);
const level = computed(() => props.selection.reasoningLevel || '');
const current = ref('');
watch(level, value => { current.value = value; }, { immediate:true });
const label = computed(() => reasoningOptions.find(o => o.value === current.value)?.label || '默认');
const index = computed(() => levels.findIndex(o => o.value === current.value));
const name = computed(() => props.modelLabel || props.selection.model);
const track = computed(() => {
  const pos = i => `calc(${100*i/(levels.length-1)}% + ${13.5-27*i/(levels.length-1)}px)`;
  const dots = levels.map((_, i) => `radial-gradient(circle at ${pos(i)} 50%, ${i<index.value?'#ffffff80':'#68748280'} 2px, transparent 2.6px)`);
  return [...dots, `linear-gradient(to right,var(--reader-accent) ${index.value<0?'0%':pos(index.value)},transparent 0)`].join(',');
});
function open() {
  current.value = level.value;
  models.value = !props.selection.model;
  emit('open');
}
watch(() => props.saving, saving => {
  if (!saving) current.value = level.value;
});
function save(value) {
  if (value !== level.value) emit('change', value);
}
</script>

<template>
  <ComposerPicker wide title="模型与思考强度" :label="name + ' ' + label" :disabled="disabled" :saving="saving" @open="open">
    <template #label>{{ name }} <span v-if="selection.model" class="level">{{ label }}</span></template>
    <template #default>
      <template v-if="models && $slots.default">
        <button v-if="selection.model" class="back" type="button" @click="models=false"><span aria-hidden="true">‹</span>返回</button>
        <slot />
      </template>
      <div v-else class="tune">
        <div class="heading">思考强度<strong>{{ label }}</strong></div>
        <input type="range" :disabled="saving" min="0" :max="levels.length-1" :value="Math.max(0,index)"
          :class="{ automatic:index<0 }" :style="{ backgroundImage:track }"
          aria-label="思考强度" :aria-valuetext="label"
          @input="current=levels[$event.target.valueAsNumber].value"
          @change="save(current)" @click="index<0 && save(levels[0].value)">
        <button v-if="$slots.default" type="button" @click="models=true">{{ name }} <span aria-hidden="true">›</span></button>
        <div v-else>{{ name }}</div>
        <button v-if="index>=0" type="button" @click="save('')">使用默认强度</button>
      </div>
    </template>
  </ComposerPicker>
</template>

<style scoped>
.level { opacity:.65; }
.tune { overflow-wrap: anywhere; }
.heading { display: flex; justify-content: space-between; font-weight: 500; }
button.back.back { justify-content: flex-start; margin-bottom: 4px; }
.back span, .tune button span { font-size: 18px; }
.tune strong { color:var(--reader-active); font-weight: 500; }

.tune input { appearance:none; width:100%; margin:10px 0; height:23px; border-radius:24px; background-color:var(--reader-group); cursor:pointer; }
.tune input::-webkit-slider-thumb { appearance:none; width:27px; height:27px; background:white; border-radius:50%; box-shadow:0 1px 5px #0003,0 0 0 1px #0001; }
.tune input.automatic::-webkit-slider-thumb { opacity:0; }
</style>
