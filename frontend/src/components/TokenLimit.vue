<script setup>
import { ref } from 'vue';
const props = defineProps({ value: Number, label: String, hint: String, input: Boolean, max: Number, settings: Boolean });
const emit = defineEmits(['change']);
const presets = props.input ? [32, 64, 128, 256, 512, 1024] : [4, 8, 16, 32, 64, 128];
const custom = ref(!!props.value && !presets.includes(props.value / 1024));
function choose(event) {
  custom.value = event.target.value === 'custom';
  if (!custom.value) emit('change', Number(event.target.value));
}
</script>
<template>
  <div class="limit">
    <label>
      <span :class="{ 'settings-label': settings }">{{ label }}</span>
      <select :class="{ 'settings-select': settings }" :aria-label="label" :value="custom ? 'custom' : (value || 0)" @change="choose">
        <option value="0">{{ hint }}</option>
        <option v-for="n in presets" :key="n" :disabled="max && n*1024 > max" :value="n*1024">{{ n }}K</option>
        <option value="custom">自定义</option>
      </select>
    </label>
    <input v-if="custom" :class="{ 'settings-input': settings }" type="number" required step="1" :min="input ? 4096 : 1" :max="max" :value="value || ''"
      :aria-label="'自定义' + label" placeholder="token" @input="emit('change', Number($event.target.value))">
  </div>
</template>
<style scoped>
.limit { display: flex; gap: 6px; align-items: end; flex-wrap: wrap; margin-top: 10px; font-size: 13px; color: var(--reader-ink); }
.limit label { display: grid; gap: 4px; flex: 1 1 115px; min-width: 0; }
.limit select:not(.settings-select), .limit input:not(.settings-input) { font: inherit; color: inherit; background: var(--reader-surface); border: 1px solid var(--reader-line); border-radius: 7px; padding: 6px; width: 100%; min-width: 0; box-sizing: border-box; }
.limit input { flex: 1 1 86px; min-width: 0; }
.limit .settings-input { flex-basis: 100%; }
.limit .settings-label { margin-bottom: 4px; }
.limit :focus-visible:not(.settings-select, .settings-input) { outline: 2px solid var(--reader-accent); }
</style>
