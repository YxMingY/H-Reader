import { ref, watch } from 'vue';

const gap = 8;
const clamp = (n, lo, hi) => Math.max(lo, Math.min(n, hi));

export function panelRect(start, edge, dx, dy, viewport, minimum) {
  const right = viewport.width - gap;
  const bottom = viewport.height - gap;
  let { left, top, width, height } = start;
  if (!edge) {
    left += dx;
    top += dy;
  } else {
    if (edge.includes('w')) {
      const end = left + width;
      left = clamp(left + dx, gap, end - Math.min(width, minimum.width));
      width = end - left;
    }
    if (edge.includes('n')) {
      const end = top + height;
      top = clamp(top + dy, gap, end - Math.min(height, minimum.height));
      height = end - top;
    }
    if (edge.includes('e')) width = clamp(width + dx, Math.min(width, minimum.width), right - left);
    if (edge.includes('s')) height = clamp(height + dy, Math.min(height, minimum.height), bottom - top);
  }
  return { left: clamp(left, gap, right - width), top: clamp(top, gap, bottom - height), width, height };
}

export function useFloatingPanel(element, kind, anchor, onMove) {
  const key = 'hreader.panel.' + kind;
  const minimum = kind === 'note' ? { width: 200, height: 100 } : { width: 300, height: 240 };
  const position = ref({ visibility: 'hidden' });
  let fixed, size, drag;

  function placePopup() {
    const el = element.value;
    if (!el) return;
    const width = el.offsetWidth;
    const height = el.offsetHeight;
    const point = fixed ? null : anchor(width, height);
    if (!fixed && !point) return;
    const left = fixed?.left ?? point.leftOverride ??
      (point.right + width <= window.innerWidth - gap ? point.right : point.left - width);
    const top = fixed?.top ?? point.top;
    position.value = {
      left: clamp(left, gap, window.innerWidth - gap - width) + 'px',
      top: clamp(top, gap, window.innerHeight - gap - height) + 'px',
      ...(size && { width: size.width + 'px', height: size.height + 'px' }),
    };
  }

  function saveSize() {
    try {
      if (size) localStorage.setItem(key, JSON.stringify(size));
      else localStorage.removeItem(key);
    } catch { /* Storage may be unavailable in the WebView. */ }
  }

  function reset(event) {
    if (event.target.closest('button')) return;
    fixed = size = null;
    saveSize();
    placePopup();
  }

  function start(event, edge = '') {
    if (drag?.id === event.pointerId) finish(event);
    if (drag || event.button !== 0 || !event.isPrimary || event.target.closest('button')) return;
    event.preventDefault();
    const target = event.currentTarget;
    target.setPointerCapture(event.pointerId);
    // Some WebKit input sources report zero buttons even on the initial press.
    // For these captures, rely on pointerup, pointercancel and lostpointercapture.
    drag = { id: event.pointerId, x: event.clientX, y: event.clientY, edge,
      trackRelease: kind !== 'chat-inline' || event.buttons !== 0,
      rect: element.value.getBoundingClientRect() };
  }

  function move(event) {
    if (!drag || drag.id !== event.pointerId) return;
    // WebKit may report release as a move before pointer capture is lost.
    if (drag.trackRelease && event.type === 'pointermove' && !(event.buttons & 1)) {
      finish(event);
      return;
    }
    const dx = event.clientX - drag.x;
    const dy = event.clientY - drag.y;
    if (!drag.moved && Math.abs(dx) + Math.abs(dy) < 3) return;
    if (!drag.moved) onMove?.();
    drag.moved = true;
    fixed = panelRect(drag.rect, drag.edge, dx, dy,
      { width: window.innerWidth, height: window.innerHeight }, minimum);
    if (drag.edge) size = { width: fixed.width, height: fixed.height };
    placePopup();
  }

  function finish(event) {
    if (!drag || drag.id !== event.pointerId) return;
    if (drag.moved && drag.edge) saveSize();
    drag = null;
  }

  watch(element, (el, _, cleanup) => {
    fixed = size = drag = null;
    position.value = { visibility: 'hidden' };
    if (!el) return;
    try {
      const saved = JSON.parse(localStorage.getItem(key));
      if (Number.isFinite(saved?.width) && saved.width > 0 && Number.isFinite(saved.height) && saved.height > 0) size = saved;
    } catch { /* Use the natural content size. */ }
    const observer = new ResizeObserver(placePopup);
    observer.observe(el);
    window.addEventListener('resize', placePopup);
    window.addEventListener('scroll', placePopup, true);
    placePopup();
    cleanup(() => {
      observer.disconnect();
      window.removeEventListener('resize', placePopup);
      window.removeEventListener('scroll', placePopup, true);
    });
  }, { flush: 'post' });

  return { position, placePopup, start, reset,
    panelEvents: { pointermove: move, pointerup: finish, pointercancel: finish, lostpointercapture: finish } };
}
