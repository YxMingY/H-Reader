import assert from 'node:assert/strict';
import test from 'node:test';

import {
  agentChoiceFromKey, agentDisplayName, agentKey, buildAgentOptions, defaultAgentChoice, isExternalAgent,
} from './acpAgents.js';

const settings = {
  defaultAgent: 'agent-b',
  agents: [
    { id: 'agent-a', name: 'Agent A' },
    { id: 'agent-b', name: 'Agent B' },
  ],
};

test('external agents append to built-in and preserve configured order', () => {
  assert.deepEqual(buildAgentOptions(settings), [
    { key: 'builtin', label: 'H-Reader 内置', kind: 'builtin' },
    { key: 'acp:agent-a', label: 'Agent A', kind: 'acp' },
    { key: 'acp:agent-b', label: 'Agent B', kind: 'acp' },
  ]);
});

test('agent keys round-trip and unknown or removed profiles fall back safely', () => {
  assert.deepEqual(agentChoiceFromKey('acp:agent-b'), { kind: 'acp', profileId: 'agent-b' });
  assert.deepEqual(agentChoiceFromKey('builtin'), { kind: 'builtin', profileId: '' });
  assert.deepEqual(agentChoiceFromKey('acp:missing'), { kind: 'acp', profileId: 'missing' });
  assert.equal(agentKey({ kind: 'acp', profileId: 'agent-b' }), 'acp:agent-b');
  assert.equal(agentKey({ kind: 'acp', profileId: '' }), 'builtin');
  assert.deepEqual(defaultAgentChoice({ ...settings, defaultAgent: 'removed' }), { kind: 'builtin', profileId: '' });
  assert.deepEqual(defaultAgentChoice(settings), { kind: 'acp', profileId: 'agent-b' });
});

test('agent display names and external detection use the live settings list', () => {
  assert.equal(isExternalAgent({ kind: 'acp', profileId: 'agent-a' }), true);
  assert.equal(isExternalAgent({ kind: 'builtin' }), false);
  assert.equal(agentDisplayName({ kind: 'acp', profileId: 'agent-a' }, settings), 'Agent A');
  assert.equal(agentDisplayName({ kind: 'acp', profileId: 'removed', name: 'Old name' }, settings), 'Old name');
  assert.equal(agentDisplayName({ kind: 'builtin' }, settings), 'H-Reader 内置');
});
