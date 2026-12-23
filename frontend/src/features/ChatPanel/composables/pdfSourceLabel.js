const parts = { left: '左半页', right: '右半页', top: '上半页', bottom: '下半页' };
export const sourceIcons = {
  text: { name: '文字', path: 'M5 3h9l5 5v13H5z M14 3v6h5 M9 13h6 M9 17h4' },
  screenshot: { name: '截图', path: 'M3 7h4l2-3h6l2 3h4v13H3z M16 13a4 4 0 1 1-8 0 4 4 0 1 1 8 0' },
  search: { name: '搜索命中', path: 'M17 10a7 7 0 1 1-14 0 7 7 0 1 1 14 0 M15 15l6 6' },
  selection: { name: '选文', path: 'M3 8V4h4 M17 4h4v4 M21 16v4h-4 M7 20H3v-4 M7 10h10 M7 14h7' },
};

export function pdfSourceLabel({ page, part, sourceType }) {
  let range = parts[part];
  if (sourceType === 'search' || sourceType === 'selection') range = '';
  else if (sourceType === 'screenshot' && !part) range = '区域';
  else if (!sourceType && part === 'full') range = '整页';
  return `第 ${page} 页${range ? '·' + range : ''}`;
}
