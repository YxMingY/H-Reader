import assert from 'node:assert/strict';
import test from 'node:test';

import {
  canInstallCatalogItem, canReinstallCatalogItem, catalogRepair,
  catalogUpdateVersion, filterCatalogAgents, installedAgentFor, localAgentFor,
} from './agentCatalog.js';

const catalog = [
  { id: 'opencode', name: 'OpenCode', description: 'coding agent', featured: true },
  { id: 'codex-acp', name: 'Codex', featured: true, local: { found: true } },
  { id: 'other', name: 'Other Agent', description: 'unrelated' },
  { id: 'installed-only', name: 'Installed Only', installed: true },
];

test('catalog returns all platform entries and only filters when searching', () => {
  assert.deepEqual(filterCatalogAgents(catalog).map(item => item.id), [
    'opencode', 'codex-acp', 'other', 'installed-only',
  ]);
  assert.deepEqual(filterCatalogAgents(catalog, { query: 'codex' }).map(item => item.id), ['codex-acp']);
  assert.deepEqual(filterCatalogAgents(catalog, { query: 'unrelated' }).map(item => item.id), ['other']);
  assert.deepEqual(filterCatalogAgents(catalog, { query: 'OPENCODE' }).map(item => item.id), ['opencode']);
});

test('installed and locally connected entries are found by registry id', () => {
  const agents = [
    { id: 'a', source: 'registry', registryId: 'codex-acp', version: '1.0.0', status: 'ready' },
    { id: 'b', source: 'local', registryId: 'codex-acp' },
  ];
  assert.equal(installedAgentFor({ id: 'codex-acp' }, agents)?.id, 'a');
  assert.equal(localAgentFor({ id: 'codex-acp' }, agents)?.id, 'b');
  assert.equal(installedAgentFor({ id: 'opencode' }, agents), undefined);
});

test('update version appears only for a different ready registry install', () => {
  const catalogAgents = [
    { id: 'codex-acp', version: '2.0.0' },
    { id: 'opencode', version: '1.0.0' },
  ];
  assert.equal(catalogUpdateVersion({ source: 'registry', registryId: 'codex-acp', version: '1.0.0', status: 'ready' }, catalogAgents), '2.0.0');
  assert.equal(catalogUpdateVersion({ source: 'registry', registryId: 'codex-acp', version: '2.0.0', status: 'ready' }, catalogAgents), '');
  assert.equal(catalogUpdateVersion({ source: 'registry', registryId: 'codex-acp', version: '1.0.0', status: 'missing' }, catalogAgents), '');
  assert.equal(catalogUpdateVersion({ source: 'local', registryId: 'opencode', version: '' }, catalogAgents), '');
});

test('install actions repair a managed entry whose files are missing', () => {
  assert.equal(canInstallCatalogItem({ installable: true, installed: false }), true);
  assert.equal(canInstallCatalogItem({ installable: true, installed: true, installedReady: true }), false);
  assert.equal(canReinstallCatalogItem({ installable: true, installed: true, installedReady: false }), true);
  assert.equal(canReinstallCatalogItem({ installable: false, installed: true, installedReady: false }), false);
});

test('agent-list repair uses the loaded catalog and its availability reason', () => {
  const runtimeHint = '安装此 Agent 需要 Node.js，请先安装 Node.js。';
  const catalogAgents = [
    { id: 'opencode', installable: true, installed: true, installedReady: false },
    { id: 'elsewhere', installable: false, installed: true, installedReady: false, unavailableReason: runtimeHint },
  ];
  const loaded = { agents: catalogAgents, fetchedAt: '2026-01-01T00:00:00Z' };
  const agent = { source: 'registry', status: 'missing', registryId: 'opencode' };
  assert.deepEqual(catalogRepair(agent, loaded), { item: catalogAgents[0] });
  assert.deepEqual(catalogRepair({ ...agent, registryId: 'elsewhere' }, loaded), { hint: runtimeHint });
  assert.deepEqual(catalogRepair({ ...agent, source: 'custom' }, loaded), {});
  assert.match(catalogRepair(agent, { ...loaded, agents: [] }).hint, /目录中没有此 Agent/);
  assert.match(catalogRepair(agent, { agents: [] }).hint, /目录尚未加载/);
});
