import { reactive, ref } from 'vue';
import { Application, Browser } from '@wailsio/runtime';
import { Service as UpdateService } from '../../bindings/hreader/services/update';

export function useAppUpdate(saveReadingState) {
  const update = reactive({
    currentVersion: '',
    version: '',
    releaseURL: '',
    canInstall: false,
    checked: false,
    checking: false,
    installing: false,
    checkError: '',
    installError: '',
  });
  const updateOpen = ref(false);

  async function checkUpdate() {
    if (update.checking || update.installing) return;
    update.checking = true;
    update.checkError = '';
    try {
      const status = await UpdateService.Check();
      Object.assign(update, {
        currentVersion: status.currentVersion,
        version: status.version,
        releaseURL: status.releaseURL,
        canInstall: status.canInstall,
        checked: !status.error,
        checkError: status.error,
        installError: status.installError,
      });
      updateOpen.value = Boolean(status.version || status.installError);
    } catch {
      update.version = '';
      update.releaseURL = '';
      update.canInstall = false;
      update.checked = false;
      update.checkError = '检查更新失败，请稍后重试';
    } finally {
      update.checking = false;
    }
  }

  async function installUpdate() {
    if (update.installing || update.checking || !update.canInstall) return;
    update.installing = true;
    update.installError = '';
    try {
      await saveReadingState();
      await UpdateService.Install(update.version);
      await Application.Quit();
    } catch (error) {
      update.installError = error?.message || String(error);
      update.installing = false;
    }
  }

  async function openUpdateRelease() {
    try {
      await Browser.OpenURL(update.releaseURL);
    } catch {
      update.installError = '无法打开发行页面';
    }
  }

  return { update, updateOpen, checkUpdate, installUpdate, openUpdateRelease };
}
