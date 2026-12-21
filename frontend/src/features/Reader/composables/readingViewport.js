// Mirror the reader's 20px gutters and its supported page-width range.
export function fittedWidth(clientWidth) {
  return Math.max(200, Math.min(4800, clientWidth - 40));
}

export function restoredWidth(view, clientWidth) {
  const fit = fittedWidth(clientWidth);
  if (view.fit) return fit;
  if (!Number.isFinite(view.ratio) || view.ratio <= 0) return view.width;
  return Math.max(200, Math.min(4800, fit * view.ratio));
}
