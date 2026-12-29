import { reactive, watch } from 'vue';
import { preferences } from '../preferences.js';
import { showNotice } from './useNotice.js';

const day = 24 * 60 * 60 * 1000;
const prefix = 'hreader.update.';

function failureMessage(error) {
  const message = error?.message || String(error);
  if (!message.startsWith('{')) return message;
  try {
    const detail = JSON.parse(message);
    if (typeof detail.message === 'string') return detail.message;
  } catch { /* Fall back to a readable message for malformed Wails errors. */ }
  return '检查更新失败，请稍后重试。';
}

export function createUpdates(store = preferences, notify = showNotice) {
  const get = key => store.getItem(prefix + key);
  const save = (key, value) => store.setItem(prefix + key, String(value));
  const state = reactive({
    phase: 'idle', received: 0, info: null, auto: get('auto') !== 'false', channel: '', source: get('source') || 'auto',
    last: Number(get('last')) || 0, busy: false, error: '', result: null, status: '',
  });
  let api;
  let initialized = false;
  let activeDownload;
  watch(() => state.auto, value => save('auto', value));
  for (const key of ['channel', 'source']) {
    watch(() => state[key], value => {
      if (initialized) save(key, value);
      state.phase = 'idle';
      state.result = null;
      state.error = state.status = '';
    }, { flush: 'sync' });
  }

  async function start(service) {
    api = service;
    try {
      state.info = await api.Info();
      state.channel = get('channel') || (state.info.channel === 'beta' ? 'beta' : 'stable');
      initialized = true;
      const elapsed = Date.now() - (Number(get('attempt')) || 0);
      if (state.auto && (elapsed < 0 || elapsed >= day)) await check(true);
    } catch {
      state.error = '无法读取当前版本。';
    }
  }

  async function check(background = false) {
    if (!state.info || state.info.disabled || state.busy) return;
    state.phase = 'idle';
    state.busy = true;
    state.error = state.status = '';
    state.result = null;
    save('attempt', Date.now());
    try {
      const next = await api.Check(state.source, state.channel);
      state.last = Date.now();
      save('last', state.last);
      if (!next.build) {
        state.status = '已是当前通道的最新版本';
      } else if (!background || Number(get('skipped')) !== next.build) {
        state.result = next;
        if (background) notify('发现 H-Reader ' + next.version + '，可在设置中查看更新。', { once: 'update.' + next.build });
      }
    } catch (error) {
      if (!background) state.error = failureMessage(error);
    } finally {
      state.busy = false;
    }
  }

  function skip() {
    save('skipped', state.result.build);
    state.status = '已跳过 ' + state.result.version + '，手动检查仍可查看。';
    state.result = null;
  }
  async function download() {
    if (state.busy || !state.result || !state.info?.canInstall) return;
    state.error = state.status = '';
    state.received = 0;
    state.busy = true;
    state.phase = 'downloading';
    let pending = false;
    const timer = setInterval(async () => {
      if (pending) return;
      pending = true;
      try {
        const bytes = await api.Progress();
        if (state.phase === 'downloading') state.received = Math.min(bytes, state.result.size);
      } catch { /* The download call reports terminal errors. */ }
      finally { pending = false; }
    }, 300);
    try {
      activeDownload = api.Download(state.result.build);
      await activeDownload;
      if (state.phase === 'downloading') state.phase = 'ready';
    } catch (error) {
      if (state.phase !== 'cancelling') {
        state.error = failureMessage(error);
        state.phase = 'idle';
      }
    } finally {
      clearInterval(timer);
      activeDownload = null;
      if (state.phase !== 'cancelling') state.busy = false;
    }
  }

  async function cancel() {
    if (state.phase !== 'downloading') return;
    state.phase = 'cancelling';
    try {
      const active = activeDownload;
      await api.CancelDownload();
      await active?.catch(() => {});
      state.status = '已取消下载';
    } catch (error) {
      state.error = failureMessage(error);
    } finally {
      state.phase = 'idle';
      state.busy = false;
    }
  }

  async function macUpdate(prepare) {
    if (state.busy || !state.info?.sparkle || !state.result) return;
    let ready = state.phase === 'mac-ready';
    state.busy = true;
    state.error = state.status = '';
    state.phase = 'mac-active';
    try {
      if (!ready) {
        await prepare();
        await api.StartMacUpdate(state.result.build);
        for (;;) {
          const phase = await api.MacUpdateState();
          if (phase === 'ready') { ready = true; break; }
          if (phase === 'failed') throw new Error('更新未完成，请重试或手动下载。');
          if (phase !== 'active') return;
          await new Promise(resolve => setTimeout(resolve, 500));
        }
      }
      await prepare();
      await api.ResumeMacUpdate();
    } catch (error) {
      state.error = failureMessage(error);
      if (ready) {
        state.phase = 'mac-ready';
        notify('更新已就绪，请先处理未完成的任务，再到设置中继续。');
      }
    } finally {
      if (state.phase === 'mac-active') state.phase = 'idle';
      state.busy = false;
    }
  }

  async function restart(prepare) {
    if (state.busy || state.phase !== 'ready') return;
    state.error = '';
    state.busy = true;
    state.phase = 'restarting';
    try {
      await prepare();
      await api.RestartAndInstall();
    } catch (error) {
      state.error = failureMessage(error);
      state.phase = 'ready';
      state.busy = false;
    }
  }

  return { state, start, check, skip, download, cancel, restart, macUpdate };
}
