export const readingThemes = [
  { id: 'mist', scheme: 'light', paper: 'original', label: '雾蓝' },
  { id: 'sand', scheme: 'light', paper: 'original', label: '暖砂' },
  { id: 'celadon', scheme: 'light', paper: 'jade', label: '暮瓷' },
  { id: 'wisteria', scheme: 'dark', paper: 'violet', label: '藤灰' },
  { id: 'ink', scheme: 'dark', paper: 'dark', label: '墨茶' },
];

export function themeFor(id) {
  return readingThemes.find(theme => theme.id === id) ?? readingThemes[0];
}
