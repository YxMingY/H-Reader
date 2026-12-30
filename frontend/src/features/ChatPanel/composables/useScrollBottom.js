import { ref, nextTick } from 'vue';

const BOTTOM_TOLERANCE = 2;

export function useScrollBottom() {
  const userScrolledAway = ref(false);
  let lastScrollTop;
  let pendingFrame;
  let observedViewport;

  const maxScrollTop = (container) => Math.max(0, container.scrollHeight - container.clientHeight);
  const captureScrollPosition = (container) => Math.max(0, container?.scrollTop || 0);

  const pauseFollowing = () => {
    userScrolledAway.value = true;
    pendingFrame = undefined;
  };

  // Clamp the previous position when content shrinks, so the browser's
  // adjustment to the new maximum doesn't count as a manual upward scroll.
  const recordScrollPosition = (container) => {
    const maximum = maxScrollTop(container);
    const position = Math.min(maximum, captureScrollPosition(container));
    const previous = lastScrollTop == null ? position : Math.min(maximum, lastScrollTop);
    lastScrollTop = position;
    if (position < previous) {
      pauseFollowing();
    } else if (position > previous && maximum - position <= BOTTOM_TOLERANCE) {
      userScrolledAway.value = false;
    }
  };

  const handleScroll = (event) => recordScrollPosition(event.currentTarget || event.target);

  const handleWheel = (event) => {
    // Wheel input arrives before the scroll event. Pause before a queued
    // update can move the viewport, even for a subpixel trackpad gesture.
    const container = event.currentTarget;
    if (event.deltaY >= 0 || event.ctrlKey || captureScrollPosition(container) <= 0) return;
    // Scrolling inside an expanded reasoning block can leave the chat still.
    for (let el = event.target; el && el !== container; el = el.parentElement) {
      if (el.scrollTop > 0 && /auto|scroll/.test(getComputedStyle(el).overflowY)) return;
    }
    pauseFollowing();
  };

  const setScrollPosition = (container, position) => {
    container.scrollTop = position;
    lastScrollTop = captureScrollPosition(container);
  };

  const setReadingPosition = (container, position, { pauseAtBottom = false } = {}) => {
    pendingFrame = undefined;
    setScrollPosition(container, Math.min(maxScrollTop(container), position));
    // A question can be at the current bottom while its answer is still laying out.
    userScrolledAway.value = pauseAtBottom || maxScrollTop(container) - lastScrollTop > BOTTOM_TOLERANCE;
  };

  const restoreScrollPosition = async (container, position) => {
    if (!container) return;
    await nextTick();
    pendingFrame = undefined;
    setScrollPosition(container, Math.min(maxScrollTop(container), position));
  };

  const follow = (container) => {
    if (userScrolledAway.value) return;
    // A scrollbar drag can change scrollTop before its scroll event arrives.
    recordScrollPosition(container);
    if (userScrolledAway.value) return;
    const bottom = maxScrollTop(container);
    if (lastScrollTop < bottom) setScrollPosition(container, bottom);
  };

  const scrollToBottom = async (container) => {
    if (!container || userScrolledAway.value || pendingFrame) return;
    const frame = {};
    pendingFrame = frame;
    await nextTick();
    if (pendingFrame !== frame) return;
    follow(container);
    if (pendingFrame !== frame) return;
    const finish = () => {
      if (pendingFrame !== frame) return;
      pendingFrame = undefined;
      follow(container);
    };
    requestAnimationFrame(() => {
      if (pendingFrame !== frame) return;
      if (observedViewport === container) return finish();
      // The inline popup uses the same composable without a size observer.
      follow(container);
      if (pendingFrame === frame) requestAnimationFrame(finish);
    });
  };

  const observeSize = (container, content) => {
    if (!container || !content || typeof ResizeObserver === 'undefined') return;
    observedViewport = container;
    // Diagrams, fonts and images can settle long after the last stream chunk.
    const observer = new ResizeObserver(() => follow(container));
    observer.observe(container);
    observer.observe(content);
    return () => {
      observer.disconnect();
      observedViewport = undefined;
      pendingFrame = undefined;
    };
  };

  const resetScrollState = () => {
    pendingFrame = undefined;
    lastScrollTop = undefined;
    userScrolledAway.value = false;
  };

  const forceScrollToBottom = (container) => {
    resetScrollState();
    return scrollToBottom(container);
  };

  return {
    userScrolledAway,
    handleScroll,
    handleWheel,
    captureScrollPosition,
    restoreScrollPosition,
    setReadingPosition,
    observeSize,
    scrollToBottom,
    forceScrollToBottom,
    resetScrollState,
  };
}
