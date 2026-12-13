function matchesQuery(item, search) {
  return item.name.toLowerCase().includes(search) ||
    item.id.toLowerCase().includes(search) ||
    (item.description || '').toLowerCase().includes(search);
}

export function filterCatalogAgents(agents, { query = '' } = {}) {
  const list = Array.isArray(agents) ? agents : [];
  const search = query.trim().toLowerCase();
  return search ? list.filter(item => matchesQuery(item, search)) : list;
}

export function installedAgentFor(catalogItem, agents) {
  return (agents || []).find(agent => agent.source === 'registry' && agent.registryId === catalogItem.id);
}

export function localAgentFor(catalogItem, agents) {
  return (agents || []).find(agent => agent.source === 'local' && agent.registryId === catalogItem.id);
}

export function catalogAgentFor(agent, catalogAgents) {
  return (catalogAgents || []).find(item => item.id === agent.registryId);
}

export function catalogUpdateVersion(agent, catalogAgents) {
  if (agent.source !== 'registry' || agent.status === 'missing') return '';
  const item = catalogAgentFor(agent, catalogAgents);
  if (!item || !item.version || item.version === agent.version) return '';
  return item.version;
}

// canInstallCatalogItem reports whether the item needs a first-time install.
export function canInstallCatalogItem(item) {
  return !!item?.installable && !item.installed;
}

// canReinstallCatalogItem reports whether a managed version needs repair.
export function canReinstallCatalogItem(item) {
  return !!item?.installable && !!item.installed && !item.installedReady;
}

export function catalogRepair(agent, catalog) {
  if (agent.source !== 'registry' || agent.status !== 'missing') return {};

  const item = catalogAgentFor(agent, catalog.agents);
  if (canReinstallCatalogItem(item)) return { item };
  if (item?.installedReady) return {};
  if (item?.unavailableReason) return { hint: item.unavailableReason };
  if (!catalog.fetchedAt) return { hint: '目录尚未加载，请刷新目录后重试。' };
  if (!item) return { hint: '当前目录中没有此 Agent，可刷新目录或移除此配置。' };
  return {};
}
