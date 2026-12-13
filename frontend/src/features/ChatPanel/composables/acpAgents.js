export const BUILTIN_AGENT = { kind: 'builtin', profileId: '', name: 'H-Reader 内置' };

export function agentKey(agent) {
  return agent?.kind === 'acp' && agent.profileId ? `acp:${agent.profileId}` : 'builtin';
}

export function agentChoiceFromKey(key) {
  if (typeof key === 'string' && key.startsWith('acp:')) {
    const profileId = key.slice(4);
    return profileId ? { kind: 'acp', profileId } : { ...BUILTIN_AGENT, profileId: '' };
  }
  return { kind: 'builtin', profileId: '' };
}

export function buildAgentOptions(acpSettings) {
  const agents = Array.isArray(acpSettings?.agents) ? acpSettings.agents : [];
  return [
    { key: 'builtin', label: BUILTIN_AGENT.name, kind: 'builtin' },
    ...agents.map(agent => ({ key: `acp:${agent.id}`, label: agent.name || '外部 Agent', kind: 'acp' })),
  ];
}

export function defaultAgentChoice(acpSettings) {
  const id = acpSettings?.defaultAgent || '';
  const exists = Array.isArray(acpSettings?.agents) && acpSettings.agents.some(agent => agent.id === id);
  return exists ? { kind: 'acp', profileId: id } : { kind: 'builtin', profileId: '' };
}

export function isExternalAgent(agent) {
  return agent?.kind === 'acp';
}

export function agentDisplayName(agent, acpSettings) {
  if (!isExternalAgent(agent)) return BUILTIN_AGENT.name;
  const match = (acpSettings?.agents || []).find(item => item.id === agent.profileId);
  return match?.name || agent?.name || '外部 Agent';
}
