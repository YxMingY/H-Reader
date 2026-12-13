import { ref } from 'vue';

export function useAppSettings({ chatService }) {
  const apiSettings = ref({ profiles: [], selections: { sidebar: { profileId: '', model: '' }, inline: { profileId: '', model: '' } } });
  const acpSettings = ref({ agents: [], defaultAgent: '' });
  const settingsOpen = ref(false);
  const settingsLoading = ref(false);
  const settingsSaving = ref(false);
  const settingsError = ref('');

  const loadSettings = async () => {
    settingsLoading.value = true;
    settingsError.value = '';
    try {
      const [api, acp] = await Promise.all([
        chatService.GetAPISettings(),
        chatService.GetACPSettings(),
      ]);
      apiSettings.value = api;
      acpSettings.value = acp;
    } catch (err) {
      settingsError.value = '读取设置失败：' + (err?.message || String(err));
    } finally {
      settingsLoading.value = false;
    }
  };

  const toggleSettings = () => {
    if (settingsSaving.value) return;
    settingsOpen.value = !settingsOpen.value;
    if (settingsOpen.value && !settingsLoading.value) void loadSettings();
  };

  const run = async (operation, failureLabel) => {
    if (settingsSaving.value) return false;
    settingsSaving.value = true;
    settingsError.value = '';
    try {
      const result = await operation();
      if (result && Array.isArray(result.agents)) acpSettings.value = result;
      else apiSettings.value = result;
      return true;
    } catch (err) {
      settingsError.value = failureLabel + (err?.message || String(err));
      return false;
    } finally {
      settingsSaving.value = false;
    }
  };

  const save = (operation) => run(operation, '保存失败：');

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

  const saveAcpAgent = (agent) => save(() => chatService.SaveACPAgent(agent));
  const removeAcpAgent = (id) => run(() => chatService.RemoveACPAgent(id), '移除失败：');
  const setDefaultAcpAgent = (id) => save(() => chatService.SetDefaultACPProfile(id));
  const installAcpAgent = (id) => run(() => chatService.InstallACPAgent(id), '安装失败：');
  const updateAcpAgent = (id) => run(() => chatService.UpdateACPAgent(id), '更新失败：');
  const connectLocalAcpAgent = (id) => run(() => chatService.ConnectACPLocalAgent(id), '连接失败：');

  return {
    apiSettings,
    acpSettings,
    settingsOpen,
    settingsLoading,
    settingsSaving,
    settingsError,
    loadSettings,
    loadApiSettings: loadSettings,
    toggleSettings,
    saveApiProfile,
    saveApiSelections,
    saveSidebarModel,
    saveAcpAgent,
    removeAcpAgent,
    setDefaultAcpAgent,
    installAcpAgent,
    updateAcpAgent,
    connectLocalAcpAgent,
  };
}
