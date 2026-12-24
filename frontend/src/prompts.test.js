import test from 'node:test';
import assert from 'node:assert/strict';
import { initializePrompts, reloadPrompts, savedPrompt, savePrompt } from './prompts.js';

test('prompt saves and sync reloads run in order and recover from a failed save', async () => {
  let disk = { sidebar: 'initial' };
  await initializePrompts({
    Load: () => disk,
    async Save(entry, value) {
      if (value === 'failed') throw new Error('write failed');
      await Promise.resolve();
      disk = { ...disk, [entry]: value };
      if (value === null) delete disk[entry];
      return disk;
    },
  });
  await assert.rejects(savePrompt('sidebar', 'failed'), /write failed/);
  assert.equal(savedPrompt('sidebar'), 'initial');
  await Promise.all([savePrompt('sidebar', null), savePrompt('inline', 'new'), reloadPrompts()]);
  assert.equal(savedPrompt('sidebar'), null);
  assert.equal(savedPrompt('inline'), 'new');
  assert.deepEqual(disk, { inline: 'new' });
});
