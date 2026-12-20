import { onScopeDispose, shallowReactive, watch } from 'vue';

// ReadingState hashes the PDF. Queue only visible rows, and never start a
// second hash while the previous one is still reading the file.
export function useShelfProgress(props, readState) {
  const pages = shallowReactive(new Map());
  const hashes = new Map();
  const dirty = new Set();
  const visible = new Map();
  const paths = new WeakMap();
  let generation = 0;
  let running = false;
  let disposed = false;

  async function drain() {
    if (running || disposed || !props.active) return;
    running = true;
    const request = generation;
    try {
      for (const path of visible.values()) {
        if (disposed || !props.active) break;
        if (pages.has(path) && !dirty.has(path)) continue;
        try {
          const state = await readState(path);
          if (request === generation) {
            hashes.set(path, state.BookHash);
            pages.set(path, (state.Revision || state.Page > 1) ? state.Page : 0);
          }
        } catch {
          // An inaccessible file has unknown progress, not an unread record.
          if (request === generation) pages.set(path, null);
        }
        if (request !== generation) break;
        dirty.delete(path);
      }
    } finally {
      running = false;
      if (request !== generation) void drain();
    }
  }

  // Keep the displayed page until its replacement arrives. Offscreen rows
  // stay dirty until visible. A missed notice invalidates all cached pages.
  function refreshProgress(changed) {
    for (const path of pages.keys()) {
      const hash = hashes.get(path);
      if (!changed || !hash || changed.has(hash)) dirty.add(path);
    }
    generation++;
    void drain();
  }

  const observer = new IntersectionObserver(entries => {
    for (const entry of entries) {
      const path = paths.get(entry.target);
      if (path && entry.isIntersecting) visible.set(entry.target, path);
      else visible.delete(entry.target);
    }
    void drain();
  });
  const vProgress = {
    mounted(el, { value }) {
      paths.set(el, value);
      observer.observe(el);
    },
    unmounted(el) {
      observer.unobserve(el);
      paths.delete(el);
      visible.delete(el);
    },
  };

  watch([() => props.active, () => props.coverCache, () => props.books], () => {
    generation++;
    pages.clear();
    hashes.clear();
    dirty.clear();
    void drain();
  });
  onScopeDispose(() => {
    disposed = true;
    generation++;
    observer.disconnect();
    visible.clear();
  });
  return { pages, vProgress, refreshProgress };
}
