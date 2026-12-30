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

test('输入框分别保存两处思考强度，切回模型时恢复原有额度和强度', async () => {
  const sidebar = { profileId: 'a', model: 'first', inputLimit: 65536, outputLimit: 8192 };
  const inline = { profileId: 'a', model: 'first', reasoningLevel: 'low' };
  const preferences = { 'sidebar/a/second': { profileId: 'a', model: 'second', reasoningLevel: 'off' } };
  const settings = useAppSettings({
    chatService: {
      SaveAPISelections: async selections => {
        for (const [route, selection] of Object.entries(selections)) {
          preferences[route + '/' + selection.profileId + '/' + selection.model] = selection;
        }
        return { selections, preferences };
      },
    },
  });
  settings.apiSettings.value = { selections: { sidebar, inline }, preferences };
  const saving = settings.saveReasoningLevel('sidebar', 'high');
  assert.equal(settings.settingsSaving.value, true);
  assert.equal(await saving, true);
  assert.deepEqual(settings.apiSettings.value.selections, { sidebar: { ...sidebar, reasoningLevel: 'high' }, inline });
  await settings.saveReasoningLevel('inline', 'medium');
  await settings.saveInlineModel({ profileId: 'a', model: 'second' });
  await settings.saveReasoningLevel('inline', 'low');
  await settings.saveInlineModel({ profileId: 'a', model: 'first' });
  assert.equal(settings.apiSettings.value.selections.inline.reasoningLevel, 'medium');
  assert.equal(settings.apiSettings.value.selections.sidebar.model, 'first');
  await settings.saveSidebarModel({ profileId: 'a', model: 'second' });
  assert.equal(settings.apiSettings.value.selections.sidebar.reasoningLevel, 'off');
  await settings.saveSidebarModel({ profileId: 'a', model: 'first' });
  assert.deepEqual(settings.apiSettings.value.selections, {
    sidebar: { ...sidebar, reasoningLevel: 'high' },
    inline: { ...inline, reasoningLevel: 'medium' },
  });
});
