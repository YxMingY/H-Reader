import { Events } from '@wailsio/runtime';
import { onMounted, onBeforeUnmount } from 'vue';

export function useShelfImport(service, local, refresh, library, mode, zotero, folders, enabled) {
  function dropTarget(path) {
    const entry = library.value;
    if (!enabled() || !entry?.id) return {};
    const folder = folders.value.get(path);
    if (path && (!folder || folder.protected)) return {};
    let target = path, server = '';
    if (mode.value) {
      server = zotero.value?.offline ? 'offline' : zotero.value?.server;
      if (entry.kind !== 'zotero' || !server) return {};
      const unfiled = !path || path === 'zotero:unfiled';
      if (!unfiled && !folder.key) return {};
      target = unfiled ? '' : folder.key;
    } else if (entry.kind !== 'folder') return {};
    return {
      'data-file-drop-target': '',
      'data-import-target': JSON.stringify({ id: entry.id, server, path, target }),
    };
  }

  async function run(id, task) {
    if (local.busy.value || id !== library.value?.id) return;
    local.busy.value = true;
    local.notice.value = null;
    try {
      const [message, undo] = await task();
      if (id === library.value?.id) local.notify(message, undo);
    } catch (error) {
      if (id === library.value?.id) local.notify(error.message || String(error));
    } finally {
      local.busy.value = false;
      await refresh();
    }
  }

  function receive({ data }) {
    if (!data?.files?.length || !data.target) return;
    const { id, server, path, target } = JSON.parse(data.target);
    if (dropTarget(path)['data-import-target'] !== data.target) return;
    return run(id, async () => {
      const result = await service.ImportPDFs(id, server, target, data.files);
      const parts = [];
      if (result.done) parts.push(server === 'offline' ? `已暂存 ${result.done} 份 PDF，待同步` : `已导入 ${result.done} 份 PDF`);
      if (result.skipped) parts.push(`已跳过 ${result.skipped} 项`);
      if (result.problem) parts.push(result.problem);
      const undo = () => run(id, async () => {
        const count = server === 'offline' ? (await service.ChangeZotero(id,server,[],result.undo)).done : await service.UndoImport(id, result.undo);
        return [count === result.done ? '已撤销导入' : `已撤销 ${count} 份，其余文件请核对`];
      });
      return [parts.join('，'), result.undo ? undo : undefined];
    });
  }
  let stop;
  onMounted(() => { stop = Events.On('shelf:files-dropped', receive); });
  onBeforeUnmount(() => stop?.());
  return dropTarget;
}
