import { shallowRef } from 'vue';

const saved = shallowRef({});
let service;
let pending = Promise.resolve();

// Serialize sync/import reloads with saves so a delayed read cannot undo an edit.
function update(read) {
  const operation = pending.then(async () => { saved.value = await read(); });
  pending = operation.catch(() => {});
  return operation;
}

export function initializePrompts(native) {
  service = native;
  return reloadPrompts();
}

export function reloadPrompts() {
  return update(() => service.Load());
}

export function savedPrompt(entry) {
  return saved.value[entry] ?? null;
}

export function savePrompt(entry, value) {
  return update(() => service.Save(entry, value));
}
