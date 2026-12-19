import { onMounted, onBeforeUnmount, watch, ref } from 'vue';

// Coalesce bursts and periodically reconcile changes missed by the OS.
export function useShelfUpdates(service, active, root, mode, busy, refresh) {
  const refreshError = ref('');
  let timer, previous, lastScan = 0, running = false, again = false, disposed = false;
  async function check(force = false) {
    if (disposed) return;
    if (running) { again ||= force; return; }
    if (!active() || busy()) { if (force) lastScan = 0; return; }
    running = true;
    try {
      const path = root.value;
      const revision = await service.LibraryRevision(path);
      if (!path || path !== root.value || disposed) return;
      if (previous === undefined && !force) {
        previous = revision;
        lastScan = Date.now();
      } else if (force || revision !== previous || Date.now() - lastScan > 30000) {
        await refresh();
        refreshError.value = '';
        previous = revision;
        lastScan = Date.now();
      }
    } catch (error) {
      refreshError.value = '自动刷新失败，已保留原列表。' + (error?.message || String(error));
      lastScan = Date.now() - 20000;
    } finally {
      running = false;
      if (again) { again = false; void check(true); }
    }
  }
  const resume = () => check(true);
  watch([root, mode], () => {
    previous = undefined;
    refreshError.value = '';
    void check();
  });
  watch(active, resume);
  onMounted(() => {
    timer = setInterval(check, 1500);
    window.addEventListener('focus', resume);
  });
  onBeforeUnmount(() => {
    disposed = true;
    clearInterval(timer);
    window.removeEventListener('focus', resume);
    void service.LibraryRevision('');
  });
  return { update: resume, refreshError };
}
