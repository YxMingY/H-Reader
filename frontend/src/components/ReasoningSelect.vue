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
const dragging = ref(false);
const position = i => `${100 * Math.max(0, i) / (levels.length - 1)}%`;
function open() {
  dragging.value = false;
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
        <div class="slider" :class="{ dragging, automatic: index < 0 }" :style="{ '--position': position(index) }">
          <div class="track" aria-hidden="true">
            <span class="fill"></span>
            <span v-for="(option, i) in levels" :key="option.value" class="dot"
              :class="{ passed: i < index }" :style="{ left: position(i) }"></span>
            <span class="thumb"></span>
          </div>
          <input type="range" :disabled="saving" min="0" :max="levels.length-1" :value="Math.max(0,index)"
            aria-label="思考强度" :aria-valuetext="label"
            @pointermove="dragging = !!$event.buttons" @pointerup="dragging = false"
            @pointercancel="dragging = false" @blur="dragging = false"
            @input="current=levels[$event.target.valueAsNumber].value"
            @change="save(current)" @click="index<0 && save(levels[0].value)">
        </div>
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

.slider {
  position: relative;
  height: 23px;
  margin: 10px 0;
  border-radius: 24px;
  background: var(--reader-group);
}
.track {
  position: absolute;
  inset: 0 13.5px;
  pointer-events: none;
}
.fill {
  position: absolute;
  inset: 0 auto 0 -13.5px;
  width: calc(13.5px + var(--position));
  border-radius: 24px 0 0 24px;
  background: var(--reader-accent);
  transition: width 180ms ease-out, opacity 120ms ease-out;
}
.dot, .thumb {
  position: absolute;
  top: 50%;
  transform: translate(-50%, -50%);
  border-radius: 50%;
}
.dot {
  width: 4px;
  height: 4px;
  background: color-mix(in srgb, var(--text-secondary) 50%, transparent);
  transition: background-color 180ms ease-out;
}
.dot.passed { background: color-mix(in srgb, var(--on-accent) 50%, transparent); }
.thumb {
  left: var(--position);
  width: 27px;
  height: 27px;
  background: var(--reasoning-thumb, var(--surface));
  box-shadow: 0 1px 5px #0003, 0 0 0 1px var(--reasoning-thumb-outline, #0001);
  transition: left 180ms ease-out, opacity 120ms ease-out;
}
.automatic .fill, .automatic .thumb { opacity: 0; }
.dragging .track > * { transition: none; }
@media (prefers-reduced-motion: reduce) {
  .track > * { transition: none; }
}
.tune input {
  appearance: none;
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  padding: 0;
  margin: 0;
  border: 0;
  border-radius: inherit;
  background: transparent;
  cursor: pointer;
}
.tune input::-webkit-slider-thumb { appearance: none; width: 27px; height: 27px; opacity: 0; }
.tune input::-moz-range-thumb { width: 27px; height: 27px; opacity: 0; }
</style>
