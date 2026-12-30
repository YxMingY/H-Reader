<template>
  <div class="branch-switcher" role="group" aria-label="切换分支">
    <button type="button" aria-label="上一分支" :disabled="disabled || index <= 0"
      @click="choose(index - 1)">‹</button>
    <label :title="turns[index]?.content">
      {{ index + 1 }} / {{ turns.length }} {{ turns[index]?.label }}
      <select aria-label="选择分支" :value="turns[index]?.nodeId" :disabled="disabled"
        @change="choose($event.target.selectedIndex)">
        <option v-for="(turn, i) in turns" :key="turn.nodeId" :value="turn.nodeId">
          {{ i + 1 }}. {{ turn.label }} {{ turn.content || turn.quote || (turn.label ? '' : '图片附件') }}
        </option>
      </select>
    </label>
    <button type="button" aria-label="下一分支" :disabled="disabled || index >= turns.length - 1"
      @click="choose(index + 1)">›</button>
  </div>
</template>

<script setup>
import { computed } from 'vue';

const props = defineProps({ turns: Array, nodeId: String, disabled: Boolean });
const emit = defineEmits(['jump']);
const index = computed(() => Math.max(0, props.turns.findIndex(turn => turn.selected || turn.nodeId === props.nodeId)));
function choose(i) {
  const turn = props.turns[i];
  if (turn) emit('jump', turn.start ? turn : turn.nodeId);
}
</script>

<style scoped>
.branch-switcher {
  display: flex;
  align-items: center;
  gap: 6px;
  color: var(--text-secondary);
  font-size: 12px;
  font-variant-numeric: tabular-nums;
}
.branch-switcher::before, .branch-switcher::after {
  content: "";
  flex: 1;
  border-top: 1px solid var(--reader-line);
}
label { position: relative; padding: 3px; }
label:focus-within { outline: 2px solid var(--accent-color); border-radius: 4px; }
select { position: absolute; inset: 0; width: 100%; opacity: 0; cursor: pointer; }
button { color: inherit; font-size: 18px; background: none; border: 0; cursor: pointer; border-radius: 6px; }
button:hover:enabled { background: var(--reader-tint); color: var(--accent-color); }
button:disabled { opacity: .4; cursor: default; }
</style>
