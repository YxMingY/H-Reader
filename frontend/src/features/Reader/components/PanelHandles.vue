<script setup>
defineEmits(['resize']);
</script>

<template>
  <span v-for="edge in ['n','e','s','w','ne','nw','se','sw']" :key="edge"
    aria-hidden="true" class="panel-edge" :class="edge" :style="{ cursor: edge + '-resize' }"
    @pointerdown.stop="$emit('resize', $event, edge)" />
</template>

<style>
.panel-grip {
  cursor: grab;
  touch-action: none;
  user-select: none;
  -webkit-user-select: none;
}
.panel-grip:active { cursor: grabbing; }
.panel-edge { position: absolute; z-index: 2; touch-action: none; user-select: none; }
.panel-edge:is(.n,.s) { left: 12px; right: 12px; height: 6px; }
.panel-edge:is(.e,.w) { top: 12px; bottom: 12px; width: 6px; }
.panel-edge:is(.ne,.nw,.se,.sw) { width: 12px; height: 12px; }
.panel-edge:is(.n,.ne,.nw) { top: 0; }
.panel-edge:is(.s,.se,.sw) { bottom: 0; }
.panel-edge:is(.e,.ne,.se) { right: 0; }
.panel-edge:is(.w,.nw,.sw) { left: 0; }
.panel-edge.se::after {
  content: '';
  position: absolute;
  inset: 0;
  pointer-events: none;
  background: repeating-linear-gradient(135deg, transparent 0 2px, currentColor 2px 3px);
  clip-path: polygon(0 85%, 85% 0, 85% 85%);
  opacity: .32;
}
</style>
