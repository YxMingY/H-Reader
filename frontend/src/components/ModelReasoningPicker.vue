<script setup>
import { computed, ref } from 'vue';
import ReasoningSelect from './ReasoningSelect.vue';

const props = defineProps({
  modelProfiles: { type: Array, default: () => [] },
  modelSelection: { type: Object, default: () => ({}) },
  disabled: Boolean,
  savingSelection: Boolean,
});
const emit = defineEmits(['select-model', 'change-reasoning']);
const expandedModelGroups = ref(new Set());
const modelGroups = computed(() => props.modelProfiles.filter(profile => profile.hasKey && profile.models.length));

const isSelectedModel = (profileId, model) =>
  props.modelSelection.profileId === profileId && props.modelSelection.model === model;

function expandCurrentProfile() {
  const { profileId, model } = props.modelSelection;
  const defaultGroup = modelGroups.value.find(profile => profile.id === profileId && profile.models.includes(model))
    ?? modelGroups.value[0];
  expandedModelGroups.value = new Set(defaultGroup ? [defaultGroup.id] : []);
}

function toggleModelGroup(profileId, event) {
  event.currentTarget.focus();
  if (expandedModelGroups.value.has(profileId)) expandedModelGroups.value.delete(profileId);
  else expandedModelGroups.value.add(profileId);
}

function chooseModel(profileId, model) {
  if (!isSelectedModel(profileId, model)) emit('select-model', { profileId, model });
}
</script>

<template>
  <ReasoningSelect v-if="modelGroups.length || modelSelection.model" :selection="modelSelection"
    :model-label="modelSelection.model || '选择模型'"
    :disabled="disabled" :saving="savingSelection" @open="expandCurrentProfile" @change="emit('change-reasoning', $event)">
    <template #default>
      <div v-for="profile in modelGroups" :key="profile.id" class="model-group" role="group" :aria-label="profile.name">
        <button class="model-group-label" type="button" :aria-expanded="expandedModelGroups.has(profile.id)"
          @click="toggleModelGroup(profile.id, $event)">
          {{ profile.name }}
          <svg width="12" height="12" viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.4" aria-hidden="true"><path d="m4.5 3 3 3-3 3"/></svg>
        </button>
        <template v-if="expandedModelGroups.has(profile.id)">
          <button v-for="model in profile.models" :key="model" type="button"
            :aria-pressed="isSelectedModel(profile.id, model)"
            @click="chooseModel(profile.id, model)">{{ model }}</button>
        </template>
      </div>
    </template>
  </ReasoningSelect>
</template>

<style scoped>
.model-group + .model-group { border-top: 1px solid var(--reader-line); margin-top: 4px; }
.model-group-label[aria-expanded="true"] svg { transform: rotate(90deg); }
</style>
