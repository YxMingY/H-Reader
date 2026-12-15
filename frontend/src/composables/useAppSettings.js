import { ref } from 'vue';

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

  const saveApiProfile = (profile) => save(() => chatService.SaveAPIProfile(profile));

  const saveSidebarModel = (sidebar) => save(() => chatService.SaveAPISelections({
    ...apiSettings.value.selections,
    sidebar,
  }));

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
    saveApiSelections,
    saveSidebarModel,
  };
}
