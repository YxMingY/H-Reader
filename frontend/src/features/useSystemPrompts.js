import { computed, reactive, ref, watch } from 'vue';
import { preferences } from '../preferences.js';

export const promptEntries = [
  { id: 'sidebar', label: '右侧栏 AI', key: 'hreader.sidebarSystemPrompt', scope: '用于书籍和书架中的右侧栏对话。' },
  { id: 'inline', label: '原地问 AI', key: 'hreader.inlineSystemPrompt', scope: '用于 PDF 内的原地问对话。' },
];

export function useSystemPrompts(getDefaults) {
  const editors = reactive({});
  const loading = ref(false);
  const loadError = ref('');
  let generation = 0;
  const dirty = computed(() => Object.values(editors).some(editor => editor.draft !== editor.saved));
  const saving = computed(() => Object.values(editors).some(editor => editor.saving));

  function clear() {
    generation++;
    loading.value = false;
    loadError.value = '';
    for (const { id } of promptEntries) delete editors[id];
  }

  async function load() {
    if (loading.value || Object.keys(editors).length) return;
    const current = ++generation;
    loading.value = true;
    loadError.value = '';
    try {
      const defaults = await getDefaults();
      if (current !== generation) return;
      if (promptEntries.some(({ id }) => typeof defaults?.[id] !== 'string' || !defaults[id].trim())) {
        throw new Error('默认提示词内容无效');
      }
      for (const { id, key } of promptEntries) {
        const custom = preferences.getItem(key);
        const saved = custom ?? defaults[id];
        editors[id] = { defaultValue: defaults[id], saved, custom: custom !== null, draft: saved, saving: false, error: '' };
      }
    } catch (error) {
      if (current === generation) loadError.value = `读取默认提示词失败：${error?.message || String(error)}`;
    } finally {
      if (current === generation) loading.value = false;
    }
  }

  // A backup import or preference reload may change the saved value while the
  // settings dialog is open. Refresh clean editors and keep unsaved drafts.
  for (const { id, key } of promptEntries) {
    watch(() => preferences.getItem(key), custom => {
      const editor = editors[id];
      if (!editor) return;
      const wasDirty = editor.draft !== editor.saved;
      editor.custom = custom !== null;
      editor.saved = custom ?? editor.defaultValue;
      if (!wasDirty) editor.draft = editor.saved;
    });
  }

  async function save(entry, reset = false) {
    const editor = editors[entry.id];
    if (!editor || editor.saving) return;
    const value = reset ? null : editor.draft;
    if (value !== null && !value.trim()) {
      editor.error = '提示词不能为空。';
      return;
    }
    // Editing the displayed default back to its exact original text uses the
    // built-in value, leaving no local override to freeze on future upgrades.
    const custom = value === editor.defaultValue ? null : value;
    editor.saving = true;
    editor.error = '';
    try {
      await preferences.saveItem(entry.key, custom);
      editor.custom = custom !== null;
      editor.saved = custom ?? editor.defaultValue;
      editor.draft = editor.saved;
    } catch (error) {
      editor.error = `保存提示词失败：${error?.message || String(error)}`;
    } finally {
      editor.saving = false;
    }
  }

  return { editors, loading, loadError, dirty, saving, clear, load, save };
}
