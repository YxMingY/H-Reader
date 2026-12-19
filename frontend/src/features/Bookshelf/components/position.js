export function place(el, {x, y, left}) {
  const { offsetWidth: w, offsetHeight: h } = el;
  if (x + w > innerWidth - 8 && left != null) x = left - w;
  el.style.left = Math.max(8, Math.min(x, innerWidth - w - 8)) + 'px';
  el.style.top = Math.max(8, Math.min(y, innerHeight - h - 8)) + 'px';
}
