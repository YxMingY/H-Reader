import { strict as assert } from 'node:assert';
import test from 'node:test';
import { branchSuffix, useSessionTitleEditing } from './useSessionTitleEditing.js';

test('branch suffix is empty for originals and numbered from the second branch', () => {
  assert.equal(branchSuffix(undefined), '');
  assert.equal(branchSuffix(0), '');
  assert.equal(branchSuffix(1), '（分支）');
  assert.equal(branchSuffix(2), '（分支 2）');
});

test('title editing focuses the active input, saves once, and ignores cancellation and composition', async () => {
  const calls = [];
  const editor = useSessionTitleEditing(() => 'Original', (...args) => calls.push(args));
  const starting = editor.startEditing('session');
  editor.setTitleInput('session', {
    focus: () => calls.push('focus'),
    select: () => calls.push('select'),
  });
  await starting;
  assert.deepEqual(calls, ['focus', 'select']);

  editor.titleDraft.value = '  Renamed  ';
  editor.handleTitleKey({ key: 'Enter', isComposing: true }, 'session');
  assert.equal(editor.editingSessionId.value, 'session');
  editor.handleTitleKey({ key: 'Enter', preventDefault() {} }, 'session');
  editor.finishEditing('session');
  assert.deepEqual(calls, ['focus', 'select', ['session', 'Renamed']]);

  await editor.startEditing('session');
  editor.titleDraft.value = 'Discarded';
  editor.handleTitleKey({ key: 'Escape', stopPropagation() {} }, 'session');
  editor.finishEditing('session');
  assert.equal(calls.length, 3);
});
