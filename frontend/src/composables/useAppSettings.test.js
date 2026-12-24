import test from 'node:test';
import assert from 'node:assert/strict';
import { useAppSettings } from './useAppSettings.js';

test('同步后的模型选择不受较早发出的配置请求影响', async () => {
  const pending = [];
  const settings = useAppSettings({
    chatService: {
      GetAPISettings: () => new Promise(resolve => pending.push(resolve)),
    },
  });
  const opening = settings.loadApiSettings();
  const synced = settings.loadApiSettings();
  pending[1]({ selections: { sidebar: { model: 'new' } } });
  await synced;
  pending[0]({ selections: { sidebar: { model: 'old' } } });
  await opening;
  assert.equal(settings.apiSettings.value.selections.sidebar.model, 'new');
  assert.equal(settings.settingsLoading.value, false);
  assert.equal(settings.settingsError.value, '');
});

test('快速切换右侧栏模型时保留已保存的思考强度', async () => {
  let received;
  const current = {
    sidebar: { profileId: 'profile-1', model: 'gpt-5.2', reasoningLevel: 'high' },
    inline: { profileId: 'profile-2', model: 'deepseek-flash', reasoningLevel: 'medium' },
  };
  const profiles = [{ id: 'profile-1', reasoningLevels: { 'gpt-5.1': { high: 'high' } } }];
  const settings = useAppSettings({
    chatService: {
      SaveAPISelections: async selections => {
        received = selections;
        return { profiles, selections };
      },
    },
  });
  settings.apiSettings.value = { profiles, selections: current };
  assert.equal(await settings.saveSidebarModel({ profileId: 'profile-1', model: 'gpt-5.1' }), true);
  assert.deepEqual(received, {
    sidebar: { profileId: 'profile-1', model: 'gpt-5.1', reasoningLevel: 'high' },
    inline: current.inline,
  });
  assert.equal(await settings.saveSidebarModel({ profileId: 'profile-1', model: 'gpt-4o-mini' }), true);
  assert.equal(received.sidebar.reasoningLevel, 'high');
  assert.deepEqual(received.inline, current.inline);
});
