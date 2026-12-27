import { ref } from 'vue';
import { ExportService } from '../../../bindings/hreader/internal/app';

export const exporting = ref(false);
export const status = ref(null);

export async function exportData(options) {
  if (exporting.value) return;
  exporting.value = true;
  status.value = { stage: '请选择保存位置' };
  let timer;
  async function poll() {
    try {
      const next = await ExportService.Progress();
      if (timer && next.stage) status.value = next;
    } catch {
      // Export itself reports errors. Progress is best effort.
    }
    if (timer) timer = setTimeout(poll, 200);
  }
  timer = setTimeout(poll, 200);
  try {
    const path = await ExportService.Export(options);
    status.value = path ? { stage: '导出完成', detail: path } : null;
    return Boolean(path);
  } catch (error) {
    status.value = { stage: '导出失败', detail: error.message || String(error) };
    return false;
  } finally {
    clearTimeout(timer);
    timer = null;
    exporting.value = false;
  }
}

export async function cancelExport() {
  await ExportService.Cancel();
}
