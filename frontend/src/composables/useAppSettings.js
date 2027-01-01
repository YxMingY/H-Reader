import { computed, ref } from 'vue';
import { preferences } from '../preferences.js';

export const defaultAnswerSize = 13;
export const minAnswerSize = 12;
export const maxAnswerSize = 24;

function answerSize(key) {
  return computed({
    get() {
      const size = Number(preferences.getItem(key));
      return Number.isInteger(size) && size >= minAnswerSize && size <= maxAnswerSize
        ? size : defaultAnswerSize;
    },
    set(size) {
      preferences.setItem(key, String(size));
    },
  });
}

export const sidebarAnswerSize = answerSize('hreader.sidebarAnswerSize');
export const inlineAnswerSize = answerSize('hreader.inlineAnswerSize');

export const reasoningOptions = [
  { value: '', label: '默认' },
  { value: 'off', label: '关闭' },
  { value: 'low', label: '低' },
  { value: 'medium', label: '中' },
  { value: 'high', label: '高' },
];

export function useAppSettings({ chatService }) {
  const apiSettings = ref({ profiles: [], selections: { sidebar: { profileId: '', model: '' }, inline: { profileId: '', model: '' } } });
  const settingsOpen = ref(false);
  const settingsLoading = ref(false);
  const settingsSaving = ref(false);
  const settingsError = ref('');

  let loadGeneration = 0;
  const loadApiSettings = async () => {
    const generation = ++loadGeneration;
    settingsLoading.value = true;
    settingsError.value = '';
    try {
      const next = await chatService.GetAPISettings();
      if (generation === loadGeneration) apiSettings.value = next;
      return true;
    } catch (err) {
      if (generation !== loadGeneration) return;
      settingsError.value = '读取 API 配置失败：' + (err?.message || String(err));
      return false;
    } finally {
      if (generation === loadGeneration) settingsLoading.value = false;
    }
  };

  const toggleSettings = () => {
    if (settingsSaving.value) return;
    settingsOpen.value = !settingsOpen.value;
    if (settingsOpen.value && !settingsLoading.value) void loadApiSettings();
  };

  const save = async (operation) => {
    if (settingsSaving.value) return false;
    // An earlier settings refresh must not overwrite a quick selection.
    ++loadGeneration;
    settingsLoading.value = false;
    settingsSaving.value = true;
    settingsError.value = '';
    try {
      apiSettings.value = await operation();
      return true;
    } catch (err) {
      settingsError.value = '保存失败：' + (err?.message || String(err));
      return false;
    } finally {
      settingsSaving.value = false;
    }
  };

  const deleteApiProfile = (id) => save(() => chatService.DeleteAPIProfile(id));
  const saveApiProfile = (profile) => save(() => chatService.SaveAPIProfile(profile));

  const saveReasoningLevel = (route, reasoningLevel) => save(() => {
    const { selections } = apiSettings.value;
    return chatService.SaveAPISelections({
      ...selections,
      [route]: { ...selections[route], reasoningLevel },
    });
  });

  const saveModel = (route, selection) => save(() => {
    const { selections } = apiSettings.value;
    return chatService.SaveAPISelections({
      ...selections,
      [route]: apiSettings.value.preferences?.[`${route}/${selection.profileId}/${selection.model}`] || { ...selection, reasoningLevel: selections[route].reasoningLevel || '' },
    });
  });

  const saveApiSelections = async (selections) => {
    if (await save(() => chatService.SaveAPISelections(selections))) {
      settingsOpen.value = false;
    }
  };

  return {
    apiSettings,
    settingsOpen,
    settingsLoading,
    settingsSaving,
    settingsError,
    loadApiSettings,
    toggleSettings,
    saveApiProfile,
    deleteApiProfile,
    saveApiSelections,
    saveReasoningLevel,
    saveSidebarModel: selection => saveModel('sidebar', selection),
    saveInlineModel: selection => saveModel('inline', selection),
  };
}
