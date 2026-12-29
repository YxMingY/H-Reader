import test from 'node:test';
import assert from 'node:assert/strict';
import { createUpdates } from './useAppUpdate.js';

function setup() {
  const values = new Map();
  const store = { getItem: key => values.get(key), setItem: (key, value) => values.set(key, value) };
  const calls = [], notices = [];
  const api = {
    Info: async () => ({ channel: 'beta' }),
    Check: async (...args) => {
      calls.push(args);
      return { version: '1.5.3', build: 301 };
    },
  };
  const create = () => createUpdates(store, text => notices.push(text));
  return { api, create, values, calls, notices };
}

test('每次启动检查一次，旧限频记录和手动检查不影响下一次启动', async () => {
  const { api, create, values, calls } = setup();
  const legacy = String(Date.now() - 1000);
  values.set('hreader.update.attempt', legacy);
  const first = create();
  await first.start(api);
  await create().start(api);
  assert.deepEqual(calls, [['auto', 'beta'], ['auto', 'beta']]);
  first.state.channel = 'stable';
  first.state.source = 'gitee';
  assert.equal(first.state.result, null);
  await first.check();
  await create().start(api);
  assert.deepEqual(calls.slice(2), [['gitee', 'stable'], ['gitee', 'stable']]);
  assert.equal(values.get('hreader.update.attempt'), legacy);
});

test('同一实例并发和重复启动共用一次初始化与检查', async () => {
  const { api, create, calls } = setup();
  let infoCalls = 0;
  api.Info = async () => { infoCalls++; return { channel: 'stable' }; };
  const updates = create();
  const pending = updates.start(api);
  assert.equal(updates.start(api), pending);
  await pending;
  await updates.start(api);
  assert.equal(infoCalls, 1);
  assert.deepEqual(calls, [['auto', 'stable']]);
});

test('跳过版本仅屏蔽自动提醒，手动检查仍可查看', async () => {
  const { api, create, calls, notices } = setup();
  const first = create();
  await first.start(api);
  first.skip();
  const next = create();
  await next.start(api);
  assert.equal(calls.length, 2);
  assert.equal(next.state.result, null);
  assert.equal(notices.length, 1);
  await next.check();
  assert.equal(next.state.result.build, 301);
});

test('启动失败只显示设置错误，保留成功时间，重启立即重试', async () => {
  const { api, create, values, notices } = setup();
  values.set('hreader.update.last', '123');
  let attempts = 0;
  api.Check = async () => {
    if (++attempts <= 2) throw new Error(JSON.stringify({ message: '检查网络', kind: 'RuntimeError' }));
    return { build: 0 };
  };
  const first = create();
  await first.start(api);
  assert.equal(first.state.error, '检查网络');
  assert.equal(first.state.busy, false);
  assert.equal(first.state.last, 123);
  assert.deepEqual(notices, []);
  const next = create();
  await next.start(api);
  assert.equal(attempts, 2);
  assert.equal(next.state.error, '检查网络');
  await next.check();
  assert.equal(next.state.error, '');
  assert.ok(next.state.last > 123);
  assert.equal(values.has('hreader.update.attempt'), false);
});

test('开关立即持久化，关闭后可手动检查，重新开启后下次启动生效', async () => {
  const { api, create, calls } = setup();
  const first = create();
  await first.start(api);
  first.state.auto = false;
  const next = create();
  await next.start(api);
  assert.equal(calls.length, 1);
  await next.check();
  next.state.auto = true;
  assert.equal(calls.length, 2);
  await create().start(api);
  assert.equal(calls.length, 3);
});

test('不支持的平台和缺少公钥的版本不联网', async () => {
  const { api, create, calls } = setup();
  for (const disabled of ['未配置公钥', '此平台暂不支持检查更新']) {
    api.Info = async () => ({ disabled });
    const updates = create();
    await updates.start(api);
    await updates.check();
    assert.equal(updates.state.info.disabled, disabled);
  }
  assert.equal(calls.length, 0);
});

test('安装版下载完成后需明确重启，保存失败不退出，可重试', async () => {
  const { api, create } = setup();
  let restarts = 0;
  api.Info = async () => ({ channel: 'stable', canInstall: true });
  api.Download = async build => assert.equal(build, 301);
  api.RestartAndInstall = async () => { restarts++; };
  const updates = create();
  await updates.start(api);
  await updates.download();
  assert.equal(updates.state.phase, 'ready');
  await updates.restart(async () => { throw new Error('未保存'); });
  assert.equal(updates.state.error, '未保存');
  assert.equal(updates.state.phase, 'ready');
  assert.equal(restarts, 0);
  await updates.restart(async () => {});
  assert.equal(restarts, 1);
  assert.equal(updates.state.phase, 'restarting');
});

test('下载取消与失败都允许重试，未就绪不能安装', async () => {
  const { api, create } = setup();
  api.Info = async () => ({ canInstall: true });
  let reject;
  api.Download = () => new Promise((_, fail) => { reject = fail; });
  api.CancelDownload = async () => reject(new Error('cancelled'));
  const updates = create();
  await updates.start(api);
  const pending = updates.download();
  assert.equal(updates.state.phase, 'downloading');
  await updates.cancel();
  await pending;
  assert.equal(updates.state.phase, 'idle');
  assert.equal(updates.state.busy, false);
  assert.equal(updates.state.error, '');
  api.Download = async () => { throw new Error('校验失败'); };
  await updates.download();
  await updates.restart(() => assert.fail('cannot install'));
  assert.equal(updates.state.error, '校验失败');
});

test('便携版和其他平台不能调用下载服务', async () => {
  const { api, create } = setup();
  let calls = 0;
  api.Download = async () => { calls++; };
  const updates = create();
  await updates.start(api);
  await updates.download();
  assert.equal(calls, 0);
});

test('macOS 原生更新在下载前和重启前检查未保存任务，失败后只恢复安装', async () => {
  const { api, create, notices } = setup();
  api.Info = async () => ({ sparkle: true });
  const calls = [];
  api.StartMacUpdate = async build => calls.push(build);
  api.MacUpdateState = async () => 'ready';
  api.ResumeMacUpdate = async () => calls.push('resume');
  const updates = create();
  await updates.start(api);
  let prepared = 0;
  const prepare = async () => {
    if (++prepared === 2) throw new Error('请先保存笔记');
  };
  await updates.macUpdate(prepare);
  assert.equal(updates.state.phase, 'mac-ready');
  assert.equal(updates.state.error, '请先保存笔记');
  assert.match(notices.at(-1), /更新已就绪/);
  assert.deepEqual(calls, [301]);
  await updates.macUpdate(prepare);
  assert.deepEqual(calls, [301, 'resume']);
  assert.equal(prepared, 3);
});

test('macOS 取消或校验失败时不发出安装命令', async () => {
  const { api, create } = setup();
  api.Info = async () => ({ sparkle: true });
  api.StartMacUpdate = async () => {};
  const updates = create();
  await updates.start(api);
  let count = 0;
  api.ResumeMacUpdate = async () => count++;
  for (const status of ['idle', 'failed']) {
    api.MacUpdateState = async () => status;
    await updates.macUpdate(async () => {});
    assert.equal(updates.state.busy, false);
    assert.equal(updates.state.phase, 'idle');
    assert.equal(!!updates.state.error, status === 'failed');
  }
  assert.equal(count, 0);
});
