export function markerRows(notes, markers, highlights, recovered, pins = []) {
  const rows = [];
  function add(type, item, point, title, detail = '') {
    rows.push({ type, key: type + item.id, point, title, detail,
      search: (title + '\n' + detail).toLowerCase() });
  }
  for (const pin of pins) add('pin', pin, pin, pin.note?.trim() || 'AI 对话标记');
  for (const note of notes) add('note', note, note, note.text, note.quote);
  for (const marker of markers) {
    const questions = marker.questions?.filter(Boolean) ?? [];
    add('ask', marker, marker, questions[0] || marker.quote || '原地问',
      questions.length ? [marker.quote, ...questions.slice(1)].filter(Boolean).join(' · ') : '');
  }
  for (const item of highlights) {
    if (item.rects.length) add('highlight', item, item.rects[0],
      item.text || recovered[item.id] || '高亮区域');
  }
  return rows.sort(({ point: a }, { point: b }) =>
    a.pageNum - b.pageNum || a.y - b.y || a.x - b.x);
}

// Legacy highlights only have normalized rectangles. Approximate glyph positions
// within horizontal PDF.js text runs without rendering a canvas.
export function extractHighlight(items, viewport, rects) {
  const parts = [];
  for (const item of items) {
    if (!item.str || item.dir !== 'ltr') continue;
    const [x, baseline] = viewport.convertToViewportPoint(...item.transform.slice(4));
    const y = (baseline - item.height * .35) / viewport.height;
    const line = rects.filter(r => r.y <= y && y <= r.y + r.height);
    if (!line.length) continue;
    const chars = Array.from(item.str);
    const text = chars.filter((_, i) => {
      const mid = (x + item.width * (i + .5) / chars.length) / viewport.width;
      return line.some(r => r.x <= mid && mid <= r.x + r.width);
    }).join('');
    if (text) parts.push(text);
  }
  return parts.join(' ').trim();
}
