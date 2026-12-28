import { computed, ref, watch, onScopeDispose } from 'vue';

const MIN_READING_STATUS_MS = 1000;
const isReadingStatus = text => /^正在(?:获取|读取|搜索|查看|截取|查找)/u.test(text);

// Keep short tool activity readable without delaying streamed text or completion.
export function useStreamStatus(input) {
  const displayed = ref(null);
  let shownAt = 0;
  let timer;
  let tick;
  const seconds = ref(0);

  function cancelTimer() {
    clearTimeout(timer);
    timer = undefined;
  }

  function show(status) {
    displayed.value = status;
    shownAt = Date.now();
    clearTimeout(tick);
    seconds.value = 0;
    if (!status) return;
    function updateElapsed() {
      seconds.value = Math.floor((Date.now() - shownAt) / 1000);
      tick = setTimeout(updateElapsed, 1000);
    }
    tick = setTimeout(updateElapsed, 1000);
  }

  watch(input, (state, previous) => {
    cancelTimer();
    if (state.sessionId !== previous?.sessionId ||
        (state.index >= 0 && state.index !== displayed.value?.index)) {
      show(null);
    }
    const next = state.index >= 0 && state.text ? { index: state.index, text: state.text } : null;
    const current = displayed.value;
    if (current?.index === next?.index && current?.text === next?.text) return;
    const remaining = current && isReadingStatus(current.text)
      ? Math.max(0, MIN_READING_STATUS_MS - (Date.now() - shownAt))
      : 0;
    if (remaining > 0) {
      timer = setTimeout(() => show(next), remaining);
    } else {
      show(next);
    }
  }, { immediate: true, flush: 'sync' });

  onScopeDispose(() => {
    cancelTimer();
    clearTimeout(tick);
  });
  return computed(() => {
    const status = displayed.value;
    if (!status || seconds.value < 3) return status;
    return { ...status, text: `${status.text} · ${seconds.value} 秒` };
  });
}
