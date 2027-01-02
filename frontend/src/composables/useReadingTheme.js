import { ref, watch } from 'vue';
import { preferences } from '../preferences.js';

const key = 'hreader.readingTheme';
export const readingThemes = [
  { id: 'mist', paper: 'original', label: '雾蓝' },
  { id: 'sand', paper: 'original', label: '暖砂' },
  { id: 'celadon', paper: 'jade', label: '暮瓷' },
  { id: 'wisteria', paper: 'violet', label: '藤灰' },
  { id: 'ink', paper: 'dark', label: '墨茶' },
];

const saved = preferences.getItem(key);
export const readingTheme = ref(readingThemes.find(theme => theme.id === saved)?.id ?? 'mist');

watch(readingTheme, value => preferences.setItem(key, value));
