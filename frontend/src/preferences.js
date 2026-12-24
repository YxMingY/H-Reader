import { ref } from 'vue';

// Read legacy WebView values only until the native store has initialized.
const values = ref(null);
let persist;
let desired = {};
const optimistic = new Map();
let pending = Promise.resolve();

export async function initializePreferences(service) {
  const legacy = {};
  try {
    for (const key of Object.keys(localStorage)) {
      if (key.startsWith('hreader.notice.') ||
          ['hreader.pdfReadingMode', 'hreader.sidebarSendShortcut', 'hreader.proactivePdfReading'].includes(key)) {
        legacy[key] = localStorage.getItem(key);
      }
    }
  } catch (error) {
    console.warn('无法读取旧版偏好', error);
  }
  // Order reloads with saves so imported preferences cannot race pending writes.
  const operation = pending.then(async () => {
    const loaded = await service.Initialize(legacy);
    desired = { ...loaded };
    values.value = { ...loaded, ...Object.fromEntries([...optimistic].map(([key, change]) => [key, change.value])) };
    persist = service.Save;
  });
  pending = operation.catch(() => {});
  await operation;
}

export const preferences = {
  getItem(key) {
    return values.value ? values.value[key] ?? null : localStorage.getItem(key);
  },
  setItem(key, value) {
    if (!values.value) return localStorage.setItem(key, value);
    values.value[key] = value;
    const change = { value };
    optimistic.set(key, change);
    // Preserve optimistic updates for existing preferences and retry their
    // values on a later save if persistence fails.
    pending = pending.then(() => {
      desired[key] = value;
      return persist({ ...desired });
    }).catch(error => {
      console.error('保存偏好失败', error);
    }).finally(() => {
      if (optimistic.get(key) === change) optimistic.delete(key);
    });
    return pending;
  },
  // Commit an explicitly saved preference only after native persistence succeeds.
  // A null value deletes the key. Callers receive errors and can retain drafts.
  saveItem(key, value) {
    const operation = pending.then(async () => {
      if (!persist) throw new Error('偏好设置尚未初始化');
      const snapshot = { ...desired };
      if (value === null) delete snapshot[key];
      else snapshot[key] = value;
      await persist(snapshot);
      desired = snapshot;
      if (value === null) delete values.value[key];
      else values.value[key] = value;
    });
    pending = operation.catch(() => {});
    return operation;
  },
};
