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
